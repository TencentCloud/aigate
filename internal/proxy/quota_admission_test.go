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

// 本文件以黑盒方式覆盖数据面配额准入：准入预占、成功结算、失败退回、
// 配额先于限流/护栏判定、模型日配额降级跳过与链尽优先级、后台 Responses 预占转移。

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/proxy"
	"aigate/internal/ratelimit"
)

// chatBodyUsage40 是 usage total=40 的 chat 成功响应，用于验证预占按实际用量结算。
const chatBodyUsage40 = `{"id":"chatcmpl-40","object":"chat.completion","model":"mock-a",` +
	`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
	`"usage":{"prompt_tokens":20,"completion_tokens":20,"total_tokens":40}}`

// quotaReservations 读取全部配额预占主记录（按 ID 升序）。
func quotaReservations(t *testing.T, e *env) []model.QuotaReservation {
	t.Helper()
	var rows []model.QuotaReservation
	if err := openReadDB(t, e.dsn).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("read quota reservations: %v", err)
	}
	return rows
}

// quotaReservationItems 读取全部预占桶明细。
func quotaReservationItems(t *testing.T, e *env) []model.QuotaReservationItem {
	t.Helper()
	var rows []model.QuotaReservationItem
	if err := openReadDB(t, e.dsn).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("read quota reservation items: %v", err)
	}
	return rows
}

// activeQuotaReservations 统计仍为 active 的预占数量。
func activeQuotaReservations(t *testing.T, e *env) int {
	t.Helper()
	n := 0
	for _, row := range quotaReservations(t, e) {
		if row.Status == model.QuotaReservationActive {
			n++
		}
	}
	return n
}

// waitNoActiveQuotaReservations 轮询等待预占全部离开 active（后台 goroutine 兜底退回是异步的）。
func waitNoActiveQuotaReservations(t *testing.T, e *env) []model.QuotaReservation {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rows := quotaReservations(t, e)
		active := false
		for _, row := range rows {
			if row.Status == model.QuotaReservationActive {
				active = true
				break
			}
		}
		if !active {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("quota reservations still active: %+v", rows)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// seedProviderModelUsage 写入一条计入配额的上游模型用量，用于预置模型日配额已用量。
func seedProviderModelUsage(t *testing.T, e *env, providerModelID uint, tokens int) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UserID:          e.user.ID,
		ProviderModelID: providerModelID,
		TotalTokens:     tokens,
		CreatedAt:       time.Now().UTC(),
	}
	entry.SetCountTowardQuota(true)
	if err := e.store.InsertUsageLog(ctx(), entry); err != nil {
		t.Fatalf("seed provider model usage: %v", err)
	}
}

// assertModelReservationSettled 断言只有一条已结算的模型日预占落在指定上游模型桶上。
func assertModelReservationSettled(t *testing.T, e *env, providerModelID uint) {
	t.Helper()
	rows := quotaReservations(t, e)
	if len(rows) != 1 || rows[0].Status != model.QuotaReservationSettled {
		t.Fatalf("quota reservations = %+v, want exactly one settled row", rows)
	}
	found := false
	for _, item := range quotaReservationItems(t, e) {
		if item.Scope == model.QuotaScopeModel && item.ScopeID == providerModelID {
			found = true
			if item.Unit != model.QuotaUnitToken {
				t.Fatalf("model reservation item unit = %q, want %q", item.Unit, model.QuotaUnitToken)
			}
		}
	}
	if !found {
		t.Fatalf("quota reservation items missing model scope %d", providerModelID)
	}
}

// TestChatAdmitsWithReservationAndSettles 覆盖一次成功请求的完整生命周期：
// 准入按估算预留（62 = 输入 2 + max_tokens 60）、记账后按实际用量 40 结算，
// 剩余额度不足下一次估算时第二次请求被配额拒绝（状态码沿用 quotaExceededStatus 默认 429）。
func TestChatAdmitsWithReservationAndSettles(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, chatBodyUsage40))
	m := mustCreateProviderModel(t, e.store, newProviderModel("quota-chat", e.upstream.URL))
	key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
		"token_quota_rules": `[{"mode":"day","limit":100}]`,
	}); err != nil {
		t.Fatalf("update key rules: %v", err)
	}
	body := `{"model":"quota-chat","messages":[{"role":"user","content":"hi"}],"max_tokens":60}`
	resp := e.postChat(t, token, body, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, readBody(t, resp))
	}
	_ = readBody(t, resp)
	if got := e.rec.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
	read := openReadDB(t, e.dsn)
	if n := countRows(t, read, &model.LLMUsageLog{}); n != 1 {
		t.Fatalf("llm_usage_logs rows = %d, want 1", n)
	}
	rows := quotaReservations(t, e)
	if len(rows) != 1 {
		t.Fatalf("quota reservations = %d, want 1", len(rows))
	}
	if rows[0].Status != model.QuotaReservationSettled {
		t.Fatalf("reservation status = %q, want %q", rows[0].Status, model.QuotaReservationSettled)
	}
	found := false
	for _, item := range quotaReservationItems(t, e) {
		if item.Scope == model.QuotaScopeKey && item.ScopeID == key.ID {
			found = true
			if item.ReservedAmount != 62 {
				t.Fatalf("reserved amount = %d, want 62 (input 2 + max_tokens 60)", item.ReservedAmount)
			}
			if item.ActualAmount != 40 {
				t.Fatalf("actual amount = %d, want 40 (usage total)", item.ActualAmount)
			}
		}
	}
	if !found {
		t.Fatalf("quota reservation items missing key scope %d", key.ID)
	}

	// 第二次准入：已用 40 + 估算 61 > 100 → 配额拒绝。
	second := e.postChat(t, token, body, nil)
	if second.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429 (body=%s)", second.StatusCode, readBody(t, second))
	}
	if got := second.Header.Get("Retry-After"); got == "" {
		t.Fatal("Retry-After header missing on quota rejection")
	}
	if out := readBody(t, second); !strings.Contains(out, "Key token quota exceeded") {
		t.Fatalf("second body = %q, want key quota message", out)
	}
	if got := e.rec.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (quota-rejected request must not be forwarded)", got)
	}
}

// TestChatRejectsOverQuotaBeforeRateLimitAndGuardrail 覆盖准入顺序与预占退回：
//   - 同时装配限流（已耗尽）与护栏 pre_call block 时，超配额返回配额响应而非限流/护栏响应；
//   - 配额通过但护栏拒绝时，准入预占被入口 defer 退回，DB 无 active 残留。
func TestChatRejectsOverQuotaBeforeRateLimitAndGuardrail(t *testing.T) {
	t.Run("quota before rate limit and guardrail", func(t *testing.T) {
		lim := ratelimit.NewMemory()
		e := newEnvWithOptions(t, respondConstantJSON(http.StatusOK, okChatBody), func(h *proxy.Handler) {
			h.SetRateLimiter(lim)
		})
		m := mustCreateProviderModel(t, e.store, newProviderModel("quota-priority", e.upstream.URL))
		key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		mustSetKeyRateLimits(t, e.store, key.ID, 1, 0)

		// 先放行一次把密钥 RPM 桶（limit=1）打满。
		first := e.postChat(t, token,
			`{"model":"quota-priority","messages":[{"role":"user","content":"hello"}]}`, nil)
		if first.StatusCode != http.StatusOK {
			t.Fatalf("first status = %d, want 200 (body=%s)", first.StatusCode, readBody(t, first))
		}
		_ = readBody(t, first)

		guard := proxy.StartGuardrailEngineForTest(t, e.store)
		e.handler.SetGuardrailEngine(guard)
		proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
			Name:     "priority-block",
			Hooks:    `["pre_call"]`,
			Config:   `{"words":[{"value":"forbidden","action":"block"}]}`,
			BindSite: true,
		})
		proxy.ReloadGuardrailEngineForTest(t, guard)

		if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
			"token_quota_rules": `[{"mode":"day","limit":5}]`,
		}); err != nil {
			t.Fatalf("update key rules: %v", err)
		}
		if err := e.store.InsertUsageLog(ctx(), &model.LLMUsageLog{
			APIKeyID: key.ID, UserID: e.user.ID, TotalTokens: 100, CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed usage: %v", err)
		}

		// 限流已满、护栏会拦截、配额也超限：必须返回配额响应。
		resp := e.postChat(t, token,
			`{"model":"quota-priority","messages":[{"role":"user","content":"this is forbidden"}]}`, nil)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429 (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		out := readBody(t, resp)
		if !strings.Contains(out, "Key token quota exceeded") {
			t.Fatalf("body = %q, want key quota message (quota must win over rate limit and guardrail)", out)
		}
		if strings.Contains(out, "guardrail_violation") || strings.Contains(out, "rate limit") {
			t.Fatalf("body = %q, want quota response only", out)
		}
		if got := e.rec.Calls(); got != 1 {
			t.Fatalf("upstream calls = %d, want 1 (rejected request must not be forwarded)", got)
		}
	})

	t.Run("quota passed then guardrail blocks releases reservation", func(t *testing.T) {
		e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
		guard := proxy.StartGuardrailEngineForTest(t, e.store)
		e.handler.SetGuardrailEngine(guard)
		proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
			Name:     "quota-block",
			Hooks:    `["pre_call"]`,
			Config:   `{"words":[{"value":"forbidden","action":"block"}]}`,
			BindSite: true,
		})
		proxy.ReloadGuardrailEngineForTest(t, guard)

		m := mustCreateProviderModel(t, e.store, newProviderModel("quota-guard", e.upstream.URL))
		key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
			"token_quota_rules": `[{"mode":"day","limit":1000}]`,
		}); err != nil {
			t.Fatalf("update key rules: %v", err)
		}

		resp := e.postChat(t, token,
			`{"model":"quota-guard","messages":[{"role":"user","content":"this is forbidden"}],"max_tokens":10}`, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		detail := decodeGuardrailError(t, resp)
		if detail.Error.Type != "guardrail_violation" {
			t.Fatalf("error.type = %q, want guardrail_violation", detail.Error.Type)
		}
		if got := e.rec.Calls(); got != 0 {
			t.Fatalf("upstream calls = %d, want 0 (pre_call block must not forward)", got)
		}
		rows := quotaReservations(t, e)
		if len(rows) != 1 || rows[0].Status != model.QuotaReservationReleased {
			t.Fatalf("quota reservations = %+v, want exactly one released row", rows)
		}
		if n := activeQuotaReservations(t, e); n != 0 {
			t.Fatalf("active reservations = %d, want 0", n)
		}
		read := openReadDB(t, e.dsn)
		if n := countRows(t, read, &model.LLMUsageLog{}); n != 0 {
			t.Fatalf("usage rows = %d, want 0 for blocked request", n)
		}
	})
}

// TestModelDailyQuotaFallbackSkipsCandidate 覆盖降级目标的模型日配额：
//   - 候选日配额不足被跳过、后续候选足够时请求成功且目标模型日桶已结算；
//   - 全部候选因模型日配额跳过（无上游尝试）时返回配额响应而非 502；
//   - 配额跳过与限流跳过并存时配额响应优先。
func TestModelDailyQuotaFallbackSkipsCandidate(t *testing.T) {
	for _, failOpen := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback skipped then next succeeds fail_open=%v", failOpen), func(t *testing.T) {
			upA := newCountingUpstream(t, failAll(http.StatusServiceUnavailable, "primary down"))
			upB := newCountingUpstream(t, failThenSucceed(0, 0))
			upC := newCountingUpstream(t, failThenSucceed(0, 0))
			e := newEnvWithOptions(t, respondConstantJSON(http.StatusOK, okChatBody), func(h *proxy.Handler) {
				h.SetQuotaFailOpen(failOpen)
			})
			pm := mustCreateProviderModel(t, e.store, withCompat(newProviderModel("mock-a", upA.URL()),
				compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
			bmModel := newProviderModel("mock-b", upB.URL())
			bmModel.QuotaDay = 50
			bm := mustCreateProviderModel(t, e.store, bmModel)
			cmModel := newProviderModel("mock-c", upC.URL())
			cmModel.QuotaDay = 100000
			cm := mustCreateProviderModel(t, e.store, cmModel)
			seedProviderModelUsage(t, e, bm.ID, 60)
			key, token := mustCreateKey(t, e.store, e.user.ID, 0)
			seedCandidateChain(t, e.store, key, "mock-a", pm, bm, cm)

			resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, readBody(t, resp))
			}
			if out := readBody(t, resp); !strings.Contains(out, "chatcmpl-1") {
				t.Fatalf("body = %q, want backup model success body", out)
			}
			if got := upA.CallsFor("mock-a"); got != 1 {
				t.Fatalf("primary calls = %d, want 1", got)
			}
			if got := upB.CallsFor("mock-b"); got != 0 {
				t.Fatalf("quota-skipped candidate calls = %d, want 0", got)
			}
			if got := upC.CallsFor("mock-c"); got != 1 {
				t.Fatalf("final candidate calls = %d, want 1", got)
			}
			assertModelReservationSettled(t, e, cm.ID)
		})
	}

	t.Run("all candidates quota skipped returns quota response", func(t *testing.T) {
		upA := newCountingUpstream(t, failAll(http.StatusServiceUnavailable, "primary down"))
		upB := newCountingUpstream(t, failThenSucceed(0, 0))
		upC := newCountingUpstream(t, failThenSucceed(0, 0))
		e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
		pm := mustCreateProviderModel(t, e.store, withCompat(newProviderModel("mock-a", upA.URL()),
			compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn, BreakerThreshold: 1})))
		bmModel := newProviderModel("mock-b", upB.URL())
		bmModel.QuotaDay = 50
		bm := mustCreateProviderModel(t, e.store, bmModel)
		cmModel := newProviderModel("mock-c", upC.URL())
		cmModel.QuotaDay = 50
		cm := mustCreateProviderModel(t, e.store, cmModel)
		seedProviderModelUsage(t, e, bm.ID, 60)
		seedProviderModelUsage(t, e, cm.ID, 60)
		key, token := mustCreateKey(t, e.store, e.user.ID, 0)
		seedCandidateChain(t, e.store, key, "mock-a", pm, bm, cm)

		// 第一次请求：主候选失败一次并打开熔断，两个备选都因模型日配额跳过 → 502。
		first := e.postChat(t, token, reqWithModel("mock-a"), nil)
		if first.StatusCode != http.StatusBadGateway {
			t.Fatalf("first status = %d, want 502 (body=%s)", first.StatusCode, readBody(t, first))
		}
		_ = readBody(t, first)
		if got := upA.CallsFor("mock-a"); got != 1 {
			t.Fatalf("primary calls = %d, want 1", got)
		}

		// 第二次请求：主候选熔断跳过、备选全部因模型日配额跳过（零上游尝试）→ 配额响应。
		second := e.postChat(t, token, reqWithModel("mock-a"), nil)
		if second.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("second status = %d, want 429 (body=%s)", second.StatusCode, readBody(t, second))
		}
		if got := second.Header.Get("Retry-After"); got == "" {
			t.Fatal("Retry-After header missing on model daily quota rejection")
		}
		if out := readBody(t, second); !strings.Contains(out, "Model daily token quota exceeded") {
			t.Fatalf("second body = %q, want model quota message", out)
		}
		if upA.CallsFor("mock-a") != 1 || upB.CallsFor("mock-b") != 0 || upC.CallsFor("mock-c") != 0 {
			t.Fatalf("calls = primary %d / backup1 %d / backup2 %d, want 1/0/0",
				upA.CallsFor("mock-a"), upB.CallsFor("mock-b"), upC.CallsFor("mock-c"))
		}
	})

	t.Run("quota skip wins over rate limit skip", func(t *testing.T) {
		lim := ratelimit.NewMemory()
		upA := newCountingUpstream(t, failAll(http.StatusServiceUnavailable, "primary down"))
		upB := newCountingUpstream(t, failThenSucceed(0, 0))
		upC := newCountingUpstream(t, failThenSucceed(0, 0))
		e := newEnvWithLimiter(t, respondConstantJSON(http.StatusOK, okChatBody), lim)
		pm := mustCreateProviderModel(t, e.store, withCompat(newProviderModel("mock-a", upA.URL()),
			compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn, BreakerThreshold: 1})))
		bmModel := newProviderModel("mock-b", upB.URL())
		bmModel.RPMLimit = 1
		bm := mustCreateProviderModel(t, e.store, bmModel)
		cmModel := newProviderModel("mock-c", upC.URL())
		cmModel.QuotaDay = 50
		cm := mustCreateProviderModel(t, e.store, cmModel)
		seedProviderModelUsage(t, e, cm.ID, 60)
		key, token := mustCreateKey(t, e.store, e.user.ID, 0)
		seedCandidateChain(t, e.store, key, "mock-a", pm, bm, cm)
		reserveUpstreamBucket(t, lim, upstreamRateScope(bm.ID, ratelimit.RPM, 1))

		// 第一次请求：主候选失败并打开熔断，备选一限流跳过、备选二配额跳过 → 502。
		first := e.postChat(t, token, reqWithModel("mock-a"), nil)
		if first.StatusCode != http.StatusBadGateway {
			t.Fatalf("first status = %d, want 502 (body=%s)", first.StatusCode, readBody(t, first))
		}
		_ = readBody(t, first)

		// 第二次请求：同时出现限流跳过与配额跳过，配额响应优先。
		second := e.postChat(t, token, reqWithModel("mock-a"), nil)
		if second.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("second status = %d, want 429 (body=%s)", second.StatusCode, readBody(t, second))
		}
		out := readBody(t, second)
		if !strings.Contains(out, "Model daily token quota exceeded") {
			t.Fatalf("body = %q, want model daily quota message (quota must win over rate limit)", out)
		}
		if strings.Contains(out, "Upstream model rate limit exceeded") {
			t.Fatalf("body = %q, want quota response instead of rate limit", out)
		}
		if got := second.Header.Get("Retry-After"); got == "" {
			t.Fatal("Retry-After header missing on quota-priority response")
		}
		if upA.CallsFor("mock-a") != 1 || upB.CallsFor("mock-b") != 0 || upC.CallsFor("mock-c") != 0 {
			t.Fatalf("calls = primary %d / rate-limited %d / quota-skipped %d, want 1/0/0",
				upA.CallsFor("mock-a"), upB.CallsFor("mock-b"), upC.CallsFor("mock-c"))
		}
	})
}

// TestBackgroundQuotaTransfer 覆盖 background:true 的预占句柄转移：
// 成功时后台 logUsage 结算预占；后台失败时强制兜底退回，不遗留 active 预占。
func TestBackgroundQuotaTransfer(t *testing.T) {
	newBackgroundQuotaEnv := func(t *testing.T, respond func(http.ResponseWriter, *http.Request)) (*env, string) {
		t.Helper()
		e := newEnv(t, respond)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
			"token_quota_rules": `[{"mode":"day","limit":100000}]`,
		}); err != nil {
			t.Fatalf("update key rules: %v", err)
		}
		return e, token
	}

	t.Run("success settles transferred reservation", func(t *testing.T) {
		e, token := newBackgroundQuotaEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
		resp := e.postResponses(t, token,
			`{"model":"mock-a","input":"hi","background":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("background status = %d, want 200 (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		out := decodeResponsesBody(t, readBody(t, resp))
		id, _ := out["id"].(string)
		if !strings.HasPrefix(id, "resp_") {
			t.Fatalf("background response id = %q, want resp_ prefix", id)
		}
		waitResponseStatus(t, e, token, id, "completed")
		rows := quotaReservations(t, e)
		if len(rows) != 1 || rows[0].Status != model.QuotaReservationSettled {
			t.Fatalf("quota reservations = %+v, want exactly one settled row after background success", rows)
		}
	})

	t.Run("failure releases transferred reservation", func(t *testing.T) {
		e, token := newBackgroundQuotaEnv(t,
			respondConstantJSON(http.StatusServiceUnavailable, `{"error":{"message":"down"}}`))
		resp := e.postResponses(t, token,
			`{"model":"mock-a","input":"hi","background":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("background status = %d, want 200 queued (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		out := decodeResponsesBody(t, readBody(t, resp))
		id, _ := out["id"].(string)
		if !strings.HasPrefix(id, "resp_") {
			t.Fatalf("background response id = %q, want resp_ prefix", id)
		}
		waitResponseStatus(t, e, token, id, "failed")
		rows := waitNoActiveQuotaReservations(t, e)
		if len(rows) != 1 || rows[0].Status != model.QuotaReservationReleased {
			t.Fatalf("quota reservations = %+v, want exactly one released row after background failure", rows)
		}
		if n := activeQuotaReservations(t, e); n != 0 {
			t.Fatalf("active reservations = %d, want 0", n)
		}
	})
}

// TestFallbackQuotaInfraErrorRespectsFailOpen 用 SQLite 触发器让降级目标的模型日预占
// 写入失败（基础设施错误，非配额超限）：fail-closed 返回 503 终止请求；
// fail-open 告警后放行该候选且不保留错误预占。
func TestFallbackQuotaInfraErrorRespectsFailOpen(t *testing.T) {
	for _, failOpen := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail_open=%v", failOpen), func(t *testing.T) {
			upA := newCountingUpstream(t, failAll(http.StatusServiceUnavailable, "primary down"))
			upB := newCountingUpstream(t, failThenSucceed(0, 0))
			e := newEnvWithOptions(t, respondConstantJSON(http.StatusOK, okChatBody), func(h *proxy.Handler) {
				h.SetQuotaFailOpen(failOpen)
			})
			pm := mustCreateProviderModel(t, e.store, withCompat(newProviderModel("mock-a", upA.URL()),
				compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
			bmModel := newProviderModel("mock-b", upB.URL())
			bmModel.QuotaDay = 100000
			bm := mustCreateProviderModel(t, e.store, bmModel)
			key, token := mustCreateKey(t, e.store, e.user.ID, 0)
			seedCandidateChain(t, e.store, key, "mock-a", pm, bm)
			if err := e.store.UnscopedDB().Exec(
				`CREATE TRIGGER inject_fail_fallback_quota BEFORE INSERT ON quota_reservations
				 BEGIN SELECT RAISE(ABORT, 'injected quota failure'); END`).Error; err != nil {
				t.Fatalf("create quota failure trigger: %v", err)
			}

			resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
			if failOpen {
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, readBody(t, resp))
				}
				if out := readBody(t, resp); !strings.Contains(out, "chatcmpl-1") {
					t.Fatalf("body = %q, want backup success body", out)
				}
				if got := upB.CallsFor("mock-b"); got != 1 {
					t.Fatalf("backup calls = %d, want 1 (fail-open must allow candidate)", got)
				}
				if n := activeQuotaReservations(t, e); n != 0 {
					t.Fatalf("active reservations = %d, want 0 (no reservation kept on failure)", n)
				}
			} else {
				if resp.StatusCode != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, readBody(t, resp))
				}
				if out := readBody(t, resp); !strings.Contains(out, "Quota check temporarily unavailable") {
					t.Fatalf("body = %q, want quota unavailable message", out)
				}
				if got := upB.CallsFor("mock-b"); got != 0 {
					t.Fatalf("backup calls = %d, want 0 (fail-closed must abort before candidate attempt)", got)
				}
				if rows := quotaReservations(t, e); len(rows) != 0 {
					t.Fatalf("quota reservations = %+v, want none", rows)
				}
			}
			if got := upA.CallsFor("mock-a"); got != 1 {
				t.Fatalf("primary calls = %d, want 1", got)
			}
		})
	}
}

// TestEmbeddingsAndRerankAdmitQuota 覆盖嵌入与重排入口同样在准入阶段执行配额预占：
// 密钥级配额超限时按各自入口协议返回配额拒绝，且不触达上游。
func TestEmbeddingsAndRerankAdmitQuota(t *testing.T) {
	t.Run("embeddings", func(t *testing.T) {
		e, token := newEmbeddingIngressEnv(t, respondConstantJSON(http.StatusOK, embeddingUpstreamReply))
		key := mustKeyByToken(t, e, token)
		if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
			"token_quota_rules": `[{"mode":"day","limit":1}]`,
		}); err != nil {
			t.Fatalf("update key rules: %v", err)
		}
		if err := e.store.InsertUsageLog(ctx(), &model.LLMUsageLog{
			APIKeyID: key.ID, UserID: e.user.ID, TotalTokens: 5, CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed usage: %v", err)
		}
		resp := postEmbeddings(t, e, token, `{"model":"up-embed","input":"hello"}`)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429 (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		if out := readBody(t, resp); !strings.Contains(out, "Key token quota exceeded") {
			t.Fatalf("body = %q, want key quota message", out)
		}
		if got := e.rec.Calls(); got != 0 {
			t.Fatalf("upstream calls = %d, want 0", got)
		}
	})

	t.Run("rerank", func(t *testing.T) {
		e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))
		key := mustKeyByToken(t, e, token)
		if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
			"token_quota_rules": `[{"mode":"day","limit":1}]`,
		}); err != nil {
			t.Fatalf("update key rules: %v", err)
		}
		if err := e.store.InsertUsageLog(ctx(), &model.LLMUsageLog{
			APIKeyID: key.ID, UserID: e.user.ID, TotalTokens: 5, CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed usage: %v", err)
		}
		resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["doc"]}`)
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429 (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		if out := readBody(t, resp); !strings.Contains(out, "Key token quota exceeded") {
			t.Fatalf("body = %q, want key quota message", out)
		}
		if got := e.rec.Calls(); got != 0 {
			t.Fatalf("upstream calls = %d, want 0", got)
		}
	})
}
