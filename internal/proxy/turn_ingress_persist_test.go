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

// 本文件钉住 /v1/messages 与 /v1/responses 的轮次记录走生产写入点：轮次信息来自刚解析的原始
// 请求体（Agent 改写、转换与历史合并之前），/v1/messages 的普通多轮与工具续跑不受注入影响；
// Responses 仅凭 previous_response_id / conversation 续接的请求无头时为单条。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// anthropicMessagesBody 构造指定 messages 的 Anthropic 请求体（model + max_tokens + messages）。
func anthropicMessagesBody(t *testing.T, modelID string, msgs []map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"model": modelID, "max_tokens": 64, "messages": msgs})
	if err != nil {
		t.Fatalf("marshal anthropic body: %v", err)
	}
	return string(b)
}

// postResponsesWithHeaders 向被测网关发出一次 /v1/responses 请求并附加请求头。
func postResponsesWithHeaders(t *testing.T, e *env, token, body string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+responsesPath, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build responses request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("do responses request: %v", err)
	}
	return resp
}

// assertAnthropicTurnLoopGrouping 依次发出「初始提问 → 工具续跑 → 新真人提问」三次
// /v1/messages 请求，断言前两次（同一轮）轮次键一致、第三次（新提问）轮次键变化。
func assertAnthropicTurnLoopGrouping(t *testing.T, e *env, modelID string, headers map[string]string) {
	t.Helper()
	msgs := []map[string]any{{"role": "user", "content": "first"}}
	resp := e.postMessages(t, anthropicMessagesBody(t, modelID, msgs), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "tool_use", "id": "t1", "name": "lookup", "input": map[string]any{}},
		}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "ok"},
		}},
	)
	resp = e.postMessages(t, anthropicMessagesBody(t, modelID, msgs), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": "done"},
		map[string]any{"role": "user", "content": "second"},
	)
	resp = e.postMessages(t, anthropicMessagesBody(t, modelID, msgs), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 3 {
		t.Fatalf("usage rows = %d, want 3", len(rows))
	}
	for i := 0; i < 3; i++ {
		if rows[i].TurnSource != "inferred" {
			t.Fatalf("rows[%d].TurnSource = %q, want inferred", i, rows[i].TurnSource)
		}
		if rows[i].TurnID != "" {
			t.Fatalf("rows[%d].TurnID = %q, want empty", i, rows[i].TurnID)
		}
		if len(rows[i].TurnKey) != 64 {
			t.Fatalf("rows[%d].TurnKey = %q, want 64 hex chars", i, rows[i].TurnKey)
		}
	}
	if rows[0].TurnKey != rows[1].TurnKey {
		t.Fatalf("Anthropic tool loop changed TurnKey: %q -> %q", rows[0].TurnKey, rows[1].TurnKey)
	}
	if rows[1].TurnKey == rows[2].TurnKey {
		t.Fatalf("second Anthropic human ask kept TurnKey %q", rows[1].TurnKey)
	}
}

// TestUsageTurns_AnthropicInferredGrouping：/v1/messages 的普通多轮与工具续跑按原始
// Anthropic 请求体推断轮次：工具续跑保持同一轮，新真人提问开启新轮。
func TestUsageTurns_AnthropicInferredGrouping(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okOpenAIChatForAnthropic))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-gpt", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{
		"x-api-key":                     token,
		"x-deepseek-harness-session-id": "sess-anthropic",
	}
	assertAnthropicTurnLoopGrouping(t, e, "mock-gpt", headers)
}

// TestUsageTurns_AnthropicMultiTurnGrouping：/v1/messages 普通多轮（无工具调用）中，同一会话
// 的两条真实用户提问各自成轮；同一最新提问的续发（含相同历史）保持同一轮次键。
func TestUsageTurns_AnthropicMultiTurnGrouping(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okOpenAIChatForAnthropic))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-gpt", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{
		"x-api-key":                     token,
		"x-deepseek-harness-session-id": "sess-anthropic-multi",
	}

	msgs := []map[string]any{{"role": "user", "content": "first"}}
	resp := e.postMessages(t, anthropicMessagesBody(t, "mock-gpt", msgs), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": "ok"},
		map[string]any{"role": "user", "content": "second"},
	)
	for i := 0; i < 2; i++ {
		resp = e.postMessages(t, anthropicMessagesBody(t, "mock-gpt", msgs), headers)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
	}
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 3 {
		t.Fatalf("usage rows = %d, want 3", len(rows))
	}
	for i, row := range rows {
		if row.TurnSource != "inferred" || len(row.TurnKey) != 64 {
			t.Fatalf("rows[%d] = %+v, want inferred with 64-char key", i, row)
		}
	}
	if rows[0].TurnKey == rows[1].TurnKey {
		t.Fatalf("second human ask kept TurnKey %q, want a different turn", rows[1].TurnKey)
	}
	if rows[1].TurnKey != rows[2].TurnKey {
		t.Fatalf("repeated same conversation changed TurnKey: %q vs %q", rows[1].TurnKey, rows[2].TurnKey)
	}
}

// TestUsageTurns_AnthropicInferredGroupingWithAgentSuffix：配置 user_message_suffix 策略后，
// 注入的合成文本不得被当成人提问拆分工具续跑的轮次。
func TestUsageTurns_AnthropicInferredGroupingWithAgentSuffix(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okOpenAIChatForAnthropic))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-gpt", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{
		"x-api-key":                     token,
		"x-deepseek-harness-session-id": "sess-anthropic-suffix",
		"User-Agent":                    "codex/1.0",
	}
	assertAnthropicTurnLoopGrouping(t, e, "mock-gpt", headers)
}

// TestUsageTurns_ResponsesStatefulContinuationIsSingle：普通 Responses 请求仍按 input 推断；
// 仅凭 conversation（或 previous_response_id）续接的请求无轮次头时一律单条，不从合并后的
// 服务端历史推断。
func TestUsageTurns_ResponsesStatefulContinuationIsSingle(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{"x-deepseek-harness-session-id": "sess-responses"}

	resp := postResponsesWithHeaders(t, e, token, `{"model":"mock-a","input":"first"}`, headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	conversationBody := `{"model":"mock-a","input":"first","conversation":"conv-usage-1"}`
	for i := 0; i < 2; i++ {
		resp = postResponsesWithHeaders(t, e, token, conversationBody, headers)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
	}
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 3 {
		t.Fatalf("usage rows = %d, want 3", len(rows))
	}
	if rows[0].TurnSource != "inferred" || len(rows[0].TurnKey) != 64 {
		t.Fatalf("plain Responses request = %+v, want inferred with 64-char key", rows[0])
	}
	for i := 1; i < 3; i++ {
		if rows[i].TurnSource != "" || rows[i].TurnID != "" {
			t.Fatalf("rows[%d] source/turn_id = %q/%q, want single", i, rows[i].TurnSource, rows[i].TurnID)
		}
		if len(rows[i].TurnKey) != 64 {
			t.Fatalf("rows[%d].TurnKey = %q, want 64 hex chars", i, rows[i].TurnKey)
		}
	}
	if rows[1].TurnKey == rows[0].TurnKey {
		t.Fatal("stateful Responses continuation reused the inferred turn key")
	}
	if rows[2].TurnKey == rows[1].TurnKey {
		t.Fatal("same conversation continuation shared a single-turn key")
	}
}

// TestUsageTurns_ResponsesStatefulHeaderWins：有状态 Responses 请求仍以轮次头优先。
func TestUsageTurns_ResponsesStatefulHeaderWins(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{
		"x-deepseek-harness-session-id": "sess-responses",
		"X-Conversation-Request-ID":     "turn-9",
	}
	body := `{"model":"mock-a","input":"first","conversation":"conv-usage-2"}`
	for i := 0; i < 2; i++ {
		resp := postResponsesWithHeaders(t, e, token, body, headers)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
	}
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 2 {
		t.Fatalf("usage rows = %d, want 2", len(rows))
	}
	for i, row := range rows {
		if row.TurnSource != "header" || row.TurnID != "turn-9" || len(row.TurnKey) != 64 {
			t.Fatalf("rows[%d] = %+v, want header turn-9", i, row)
		}
	}
	if rows[0].TurnKey != rows[1].TurnKey {
		t.Fatalf("same header on stateful requests changed TurnKey: %q vs %q", rows[0].TurnKey, rows[1].TurnKey)
	}
}

// TestUsageTurns_DSHResponsesGrouping：DSH Responses 请求以 prompt_cache_key 作为会话，
// 忽略 DSH 注入的提醒与代理通知；工具续跑保持同一轮，新的真人提问开启新轮。
func TestUsageTurns_DSHResponsesGrouping(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{
		"User-Agent": "deepseek-harness/0.4.0-alpha.1 (+https://github.com/deepseek-harness) dsh-profile/web",
	}
	bodyFor := func(items ...any) string {
		b, err := json.Marshal(map[string]any{"model": "mock-a", "prompt_cache_key": "session-dsh", "input": items})
		if err != nil {
			t.Fatalf("marshal DSH body: %v", err)
		}
		return string(b)
	}
	user := func(text string) map[string]any {
		return map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": text},
		}}
	}

	items := []any{user("hello")}
	resp := postResponsesWithHeaders(t, e, token, bodyFor(items...), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	items = append(items,
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "working"}}},
		map[string]any{"type": "function_call", "call_id": "c1", "name": "tool"},
		map[string]any{"type": "function_call_output", "call_id": "c1"},
		user("<system-reminder>ctx</system-reminder>"),
		user("Agent review sent a message: done"),
	)
	resp = postResponsesWithHeaders(t, e, token, bodyFor(items...), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	items = append(items,
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}},
		user("second question"),
	)
	resp = postResponsesWithHeaders(t, e, token, bodyFor(items...), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 3 {
		t.Fatalf("usage rows = %d, want 3", len(rows))
	}
	for i, row := range rows {
		if row.TurnSource != "inferred" || len(row.TurnKey) != 64 || row.TurnID != "" {
			t.Fatalf("rows[%d] = %+v, want inferred with 64-char key", i, row)
		}
	}
	if rows[0].TurnKey != rows[1].TurnKey {
		t.Fatalf("DSH tool loop changed TurnKey: %q -> %q", rows[0].TurnKey, rows[1].TurnKey)
	}
	if rows[1].TurnKey == rows[2].TurnKey {
		t.Fatalf("second DSH human ask kept TurnKey %q", rows[1].TurnKey)
	}
}
