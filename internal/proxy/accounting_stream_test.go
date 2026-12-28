//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package proxy_test

// 本文件钉住「成功终态不得早于记账提交」的流式/护栏/后台路径：
//   - 流式记账失败时尾帧门丢弃成功终态（[DONE] / message_stop / response.completed），
//     但之前的上游内容已送达；成功时终态完整出现且账本/outbox 落库；
//   - 非流式护栏在 post_call 得出最终状态码后先记账再写响应，记账失败回 503 而非上游/护栏响应；
//   - 后台 Responses 记账失败不得写 completed，且预占不遗留 active。

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/billing"
	"aigate/internal/guardrail"
	"aigate/internal/model"
	"aigate/internal/proxy"
)

// newGuardrailUsageEnv 构造带护栏引擎与注入记账入口的数据面夹具。
// 与 guardrail_test.go 的 newGuardrailEnv 唯一的差异是把 UsageRecorder 换成注入实现。
func newGuardrailUsageEnv(
	t *testing.T,
	respond func(w http.ResponseWriter, r *http.Request),
	rec proxy.UsageRecorder,
) (*env, *guardrail.Engine) {
	t.Helper()
	allowPrivateUpstreams(t)

	store, dsn := newTestStore(t)
	upstream, upRec := startUpstream(t, respond)
	eng := proxy.StartGuardrailEngineForTest(t, store)

	mux := http.NewServeMux()
	handler := proxy.NewHandler(store, rec, 429)
	handler.SetAutoPriceSource(billing.NewStoreSource(store))
	handler.SetGuardrailEngine(eng)
	handler.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return &env{
		store:    store,
		dsn:      dsn,
		handler:  handler,
		user:     mustCreateUser(t, store, "guardrail-usage-tester"),
		upstream: upstream,
		rec:      upRec,
		server:   server,
		client:   server.Client(),
	}, eng
}

// bindModelWithQuota 入库模型、建带 token 日配额规则的密钥并返回 token。
func bindModelWithQuota(t *testing.T, e *env, m *model.AIModel) string {
	t.Helper()
	pm := mustCreateProviderModel(t, e.store, m)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0))
	if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
		"token_quota_rules": `[{"mode":"day","limit":100000}]`,
	}); err != nil {
		t.Fatalf("update key quota rules: %v", err)
	}
	return token
}

// TestChatStreamAccountingFailureHidesTerminal 覆盖 chat 普通流：
// 记账失败时客户端收不到 [DONE]（但上游内容已送达）；成功时完整收到 [DONE] 且账本/outbox 落库。
func TestChatStreamAccountingFailureHidesTerminal(t *testing.T) {
	const streamChatReq = `{"model":"mock-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`

	t.Run("failure", func(t *testing.T) {
		rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
		e := newEnvWithUsageRecorder(t, respondChatSSE(), rec)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		resp := e.postChat(t, token, streamChatReq, nil)
		assertStatus(t, resp, http.StatusOK)
		body := readBody(t, resp)
		if strings.Contains(body, "[DONE]") {
			t.Fatalf("记账失败时 [DONE] 不得到达客户端:\n%s", body)
		}
		if !strings.Contains(body, `"Hel"`) || !strings.Contains(body, `"lo"`) {
			t.Fatalf("上游已产出的内容必须送达客户端:\n%s", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusOK {
			t.Fatalf("Record calls/entries = %d/%+v, want 1 次 200 记账尝试", calls, entries)
		}
	})

	t.Run("success", func(t *testing.T) {
		e := newEnv(t, respondChatSSE())
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		resp := e.postChat(t, token, streamChatReq, nil)
		assertStatus(t, resp, http.StatusOK)
		body := readBody(t, resp)
		if !strings.Contains(body, `"Hel"`) || !strings.Contains(body, `"lo"`) || !strings.Contains(body, "[DONE]") {
			t.Fatalf("记账成功时完整事件（含 [DONE]）必须到达客户端:\n%s", body)
		}
		read := openReadDB(t, e.dsn)
		if n := countRows(t, read, &model.LLMUsageLog{}); n != 1 {
			t.Fatalf("usage ledger 行数 = %d, want 1", n)
		}
		if n := countRows(t, read, &model.UsageOutbox{}); n != 1 {
			t.Fatalf("usage outbox 行数 = %d, want 1", n)
		}
	})
}

// streamRoute 描述一条流式入口路线的最小夹具。
type streamRoute struct {
	name        string
	respond     func(http.ResponseWriter, *http.Request)
	model       func(*env) *model.AIModel
	modelID     string
	isMessages  bool
	terminal    string
	wantContent string
}

// TestMessagesAndResponsesStreamAccountingFailure 覆盖 /v1/messages（直通/转换）与
// /v1/responses（chat 转换/直通/messages）五条流式成功路线的终态隐藏与释放。
func TestMessagesAndResponsesStreamAccountingFailure(t *testing.T) {
	routes := []streamRoute{
		{
			name:        "messages_passthrough",
			respond:     respondSSE(anthropicSSEChunks),
			model:       func(e *env) *model.AIModel { return newAnthropicProviderModel("mock-a", e.upstream.URL) },
			modelID:     "mock-a",
			isMessages:  true,
			terminal:    "message_stop",
			wantContent: "hello from anthropic",
		},
		{
			name:        "messages_conversion",
			respond:     respondSSE(openAIStreamChunks),
			model:       func(e *env) *model.AIModel { return newProviderModel("mock-a", e.upstream.URL) },
			modelID:     "mock-a",
			isMessages:  true,
			terminal:    "message_stop",
			wantContent: "from mock",
		},
		{
			name:        "responses_chat_conversion",
			respond:     respondChatSSE(),
			model:       func(e *env) *model.AIModel { return newProviderModel("mock-a", e.upstream.URL) },
			modelID:     "mock-a",
			terminal:    "response.completed",
			wantContent: "Hel",
		},
		{
			name:        "responses_passthrough",
			respond:     respondSSE([]string{responsesSSEStream}),
			model:       func(e *env) *model.AIModel { return newResponsesProviderModel("mock-responses", e.upstream.URL) },
			modelID:     "mock-responses",
			terminal:    "response.completed",
			wantContent: "nat",
		},
		{
			name:        "responses_messages_route",
			respond:     respondSSE(claudeTextStream),
			model:       func(e *env) *model.AIModel { return newMessagesRouteModel("mock-msg", e.upstream.URL) },
			modelID:     "mock-msg",
			terminal:    "response.completed",
			wantContent: "hi there",
		},
	}

	post := func(t *testing.T, e *env, token string, route streamRoute, body string) (*http.Response, string) {
		t.Helper()
		var resp *http.Response
		if route.isMessages {
			resp = e.postMessagesAPIKey(t, token, body)
		} else {
			resp = e.postResponses(t, token, body)
		}
		assertStatus(t, resp, http.StatusOK)
		return resp, readBody(t, resp)
	}
	requestBody := func(route streamRoute) string {
		if route.isMessages {
			return fmt.Sprintf(`{"model":%q,"stream":true,"max_tokens":64,`+
				`"messages":[{"role":"user","content":"hi"}]}`, route.modelID)
		}
		return fmt.Sprintf(`{"model":%q,"stream":true,"input":"hi"}`, route.modelID)
	}

	for _, route := range routes {
		route := route
		t.Run(route.name+"/failure", func(t *testing.T) {
			rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
			e := newEnvWithUsageRecorder(t, route.respond, rec)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(mustCreateProviderModel(t, e.store, route.model(e)).ID, 0))
			_, body := post(t, e, token, route, requestBody(route))
			if strings.Contains(body, route.terminal) {
				t.Fatalf("记账失败时成功终态 %q 不得出现:\n%s", route.terminal, body)
			}
			if !strings.Contains(body, route.wantContent) {
				t.Fatalf("上游已产出的内容 %q 必须送达客户端:\n%s", route.wantContent, body)
			}
			calls, entries := rec.snapshot()
			if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusOK {
				t.Fatalf("Record calls/entries = %d/%+v, want 1 次 200 记账尝试", calls, entries)
			}
		})
		t.Run(route.name+"/success", func(t *testing.T) {
			e := newEnv(t, route.respond)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(mustCreateProviderModel(t, e.store, route.model(e)).ID, 0))
			_, body := post(t, e, token, route, requestBody(route))
			if !strings.Contains(body, route.terminal) {
				t.Fatalf("记账成功时必须出现成功终态 %q:\n%s", route.terminal, body)
			}
			if !strings.Contains(body, route.wantContent) {
				t.Fatalf("响应内容 %q 缺失:\n%s", route.wantContent, body)
			}
			if n := countRows(t, openReadDB(t, e.dsn), &model.LLMUsageLog{}); n != 1 {
				t.Fatalf("usage ledger 行数 = %d, want 1", n)
			}
		})
	}
}

// TestGuardrailNonStreamingAccountingBeforeWrite 覆盖 chat 非流式护栏：
// 记账在 post_call 得出结论后、写客户端之前执行；记账失败回 503 且不写护栏/上游响应。
func TestGuardrailNonStreamingAccountingBeforeWrite(t *testing.T) {
	t.Run("failure returns quota error not guardrail response", func(t *testing.T) {
		rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
		e, eng := newGuardrailUsageEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello), rec)
		proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
			Name: "post-block-usage", Hooks: `["post_call"]`,
			Config: `{"words":[{"value":"hello","action":"block"}]}`, BindSite: true,
		})
		proxy.ReloadGuardrailEngineForTest(t, eng)
		_, _, token := bindMockModel(t, e, "mock-a")

		resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "Quota check temporarily unavailable") {
			t.Fatalf("body = %q, want quota unavailable message", body)
		}
		if strings.Contains(body, "guardrail_violation") || strings.Contains(body, `"content":"hello"`) {
			t.Fatalf("记账失败不得写出护栏或上游响应体: %s", body)
		}
		if calls := e.rec.Calls(); calls != 1 {
			t.Fatalf("上游调用次数 = %d, want 1", calls)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusBadRequest {
			t.Fatalf("Record calls/entries = %d/%+v, want 1 次 400（post_call 最终状态码）", calls, entries)
		}
	})

	t.Run("success writes blocked response after accounting", func(t *testing.T) {
		rec := &fakeUsageRecorder{}
		e, eng := newGuardrailUsageEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello), rec)
		proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
			Name: "post-block-usage-ok", Hooks: `["post_call"]`,
			Config: `{"words":[{"value":"hello","action":"block"}]}`, BindSite: true,
		})
		proxy.ReloadGuardrailEngineForTest(t, eng)
		_, _, token := bindMockModel(t, e, "mock-a")

		resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "guardrail_violation") {
			t.Fatalf("success 必须写出护栏阻断响应: %s", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusBadRequest {
			t.Fatalf("Record calls/entries = %d/%+v, want 1 次 400", calls, entries)
		}
	})

	t.Run("success allow writes upstream body after accounting", func(t *testing.T) {
		rec := &fakeUsageRecorder{}
		e, eng := newGuardrailUsageEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello), rec)
		proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
			Name: "post-allow-usage", Hooks: `["post_call"]`,
			Config: `{"words":[{"value":"never-matches-token","action":"block"}]}`, BindSite: true,
		})
		proxy.ReloadGuardrailEngineForTest(t, eng)
		_, _, token := bindMockModel(t, e, "mock-a")

		resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, `"content":"hello"`) {
			t.Fatalf("success 必须写出上游正文: %s", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusOK {
			t.Fatalf("Record calls/entries = %d/%+v, want 1 次 200", calls, entries)
		}
	})
}

// TestMessagesRouteNonStreamingAccountingBeforeWrite 覆盖 Responses 入口的 messages 路线
// 非流式 + guardrail sink：post_call 最终状态码进入记账，记账失败回 503 且不写成功/阻断正文。
func TestMessagesRouteNonStreamingAccountingBeforeWrite(t *testing.T) {
	newEnv := func(t *testing.T, rec proxy.UsageRecorder) (*env, string) {
		t.Helper()
		e, eng := newGuardrailUsageEnv(t, respondSSE(claudeTextStream), rec)
		proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
			Name: "msg-post-block", Hooks: `["post_call"]`,
			Config: `{"words":[{"value":"hi there","action":"block"}]}`, BindSite: true,
		})
		proxy.ReloadGuardrailEngineForTest(t, eng)
		m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("mock-msg", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		return e, token
	}
	const reqBody = `{"model":"mock-msg","input":"hi"}`

	t.Run("failure", func(t *testing.T) {
		rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
		e, token := newEnv(t, rec)
		resp := e.postResponses(t, token, reqBody)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "Quota check temporarily unavailable") {
			t.Fatalf("body = %q, want quota unavailable message", body)
		}
		if strings.Contains(body, "guardrail_violation") || strings.Contains(body, "hi there") {
			t.Fatalf("记账失败不得写出护栏或上游正文: %s", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusBadRequest {
			t.Fatalf("Record calls/entries = %d/%+v, want 1 次 400（post_call 最终状态码）", calls, entries)
		}
	})

	t.Run("success", func(t *testing.T) {
		rec := &fakeUsageRecorder{}
		e, token := newEnv(t, rec)
		resp := e.postResponses(t, token, reqBody)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "guardrail_violation") {
			t.Fatalf("success 必须写出护栏阻断响应: %s", body)
		}
		if strings.Contains(body, "hi there") {
			t.Fatalf("阻断响应不得泄露上游正文: %s", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusBadRequest {
			t.Fatalf("Record calls/entries = %d/%+v, want 1 次 400", calls, entries)
		}
	})
}

// TestGuardrailStreamingAccountingFailureHidesTerminal 覆盖 guardrail sink 流式成功路径：
// 经 Commit 的 flushPendingUsage 在成功时释放 [DONE]，失败时 abort 隐藏 [DONE]。
func TestGuardrailStreamingAccountingFailureHidesTerminal(t *testing.T) {
	const body = `{"model":"mock-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	run := func(t *testing.T, recErr error) (string, *fakeUsageRecorder) {
		t.Helper()
		rec := &fakeUsageRecorder{err: recErr}
		e, _ := newGuardrailUsageEnv(t, respondChatSSE(), rec)
		_, _, token := bindMockModel(t, e, "mock-a")
		resp := e.postChat(t, token, body, nil)
		assertStatus(t, resp, http.StatusOK)
		return readBody(t, resp), rec
	}

	t.Run("failure", func(t *testing.T) {
		stream, rec := run(t, errors.New("ledger unavailable"))
		if strings.Contains(stream, "[DONE]") {
			t.Fatalf("guardrail 流式记账失败时 [DONE] 不得到达客户端:\n%s", stream)
		}
		if !strings.Contains(stream, `"Hel"`) {
			t.Fatalf("上游内容必须送达客户端:\n%s", stream)
		}
		if calls, _ := rec.snapshot(); calls != 1 {
			t.Fatalf("Record calls = %d, want 1", calls)
		}
	})
	t.Run("success", func(t *testing.T) {
		stream, rec := run(t, nil)
		if !strings.Contains(stream, "[DONE]") {
			t.Fatalf("guardrail 流式记账成功时必须释放 [DONE]:\n%s", stream)
		}
		if calls, _ := rec.snapshot(); calls != 1 {
			t.Fatalf("Record calls = %d, want 1", calls)
		}
	})
}

// TestBackgroundResponseCompletedRequiresAccounting 覆盖四条后台执行路径：
// 记账失败时最终状态为 failed（不是 completed）且预占不遗留 active；
// 记账成功时最终状态为 completed 且 usage ledger 行存在。
func TestBackgroundResponseCompletedRequiresAccounting(t *testing.T) {
	routes := []struct {
		name    string
		respond func(http.ResponseWriter, *http.Request)
		model   func(*env) *model.AIModel
		modelID string
		body    string
	}{
		{
			name:    "conversion_non_stream",
			respond: respondConstantJSON(http.StatusOK, okChatBody),
			model:   func(e *env) *model.AIModel { return newProviderModel("mock-a", e.upstream.URL) },
			modelID: "mock-a",
			body:    `{"model":"mock-a","input":"hi","background":true}`,
		},
		{
			name:    "conversion_stream",
			respond: respondChatSSE(),
			model:   func(e *env) *model.AIModel { return newProviderModel("mock-a", e.upstream.URL) },
			modelID: "mock-a",
			body:    `{"model":"mock-a","input":"hi","background":true,"stream":true}`,
		},
		{
			name:    "passthrough",
			respond: respondConstantJSON(http.StatusOK, okResponsesBody),
			model:   func(e *env) *model.AIModel { return newResponsesProviderModel("mock-responses", e.upstream.URL) },
			modelID: "mock-responses",
			body:    `{"model":"mock-responses","input":"hi","background":true}`,
		},
		{
			name:    "messages_route",
			respond: respondSSE(claudeTextStream),
			model:   func(e *env) *model.AIModel { return newMessagesRouteModel("mock-msg", e.upstream.URL) },
			modelID: "mock-msg",
			body:    `{"model":"mock-msg","input":"hi","background":true}`,
		},
	}

	startBackground := func(t *testing.T, e *env, token, reqBody string) string {
		t.Helper()
		resp := e.postResponses(t, token, reqBody)
		assertStatus(t, resp, http.StatusOK)
		out := decodeResponsesBody(t, readBody(t, resp))
		id, _ := out["id"].(string)
		if !strings.HasPrefix(id, "resp_") {
			t.Fatalf("background response id = %q, want resp_ prefix", id)
		}
		return id
	}

	for _, route := range routes {
		route := route
		t.Run(route.name+"/failure", func(t *testing.T) {
			rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
			e := newEnvWithUsageRecorder(t, route.respond, rec)
			token := bindModelWithQuota(t, e, route.model(e))
			id := startBackground(t, e, token, route.body)
			out := waitTerminal(t, e, token, id)
			if got, _ := out["status"].(string); got == model.ResponseStateStatusCompleted {
				t.Fatalf("记账失败时后台 Responses 状态不得为 completed (seen=%v)", out)
			}
			if got, _ := out["status"].(string); got != model.ResponseStateStatusFailed {
				t.Fatalf("记账失败时后台 Responses 状态 = %q, want failed (seen=%v)", got, out)
			}
			calls, entries := rec.snapshot()
			if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusOK {
				t.Fatalf("Record calls/entries = %d/%+v, want 1 次 200 记账尝试", calls, entries)
			}
			rows := waitNoActiveQuotaReservations(t, e)
			if len(rows) == 0 {
				t.Fatal("后台请求应已创建配额预占")
			}
			for _, row := range rows {
				if row.Status != model.QuotaReservationReleased {
					t.Fatalf("记账失败后预占必须已释放, got %+v", row)
				}
			}
			if n := activeQuotaReservations(t, e); n != 0 {
				t.Fatalf("active quota reservations = %d, want 0", n)
			}
		})
		t.Run(route.name+"/success", func(t *testing.T) {
			e := newEnv(t, route.respond)
			token := bindModelWithQuota(t, e, route.model(e))
			id := startBackground(t, e, token, route.body)
			waitResponseStatus(t, e, token, id, model.ResponseStateStatusCompleted)
			read := openReadDB(t, e.dsn)
			if n := countRows(t, read, &model.LLMUsageLog{}); n != 1 {
				t.Fatalf("usage ledger 行数 = %d, want 1", n)
			}
			if row := latestUsageLog(t, read); row.StatusCode != http.StatusOK {
				t.Fatalf("usage ledger status_code = %d, want 200", row.StatusCode)
			}
			if rows := quotaReservations(t, e); len(rows) == 0 || rows[0].Status != model.QuotaReservationSettled {
				t.Fatalf("记账成功后预占必须已结算, got %+v", rows)
			}
		})
	}
}
