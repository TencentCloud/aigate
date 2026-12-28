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

package proxy

// 本文件钉住轮次判定的纯函数口径：请求头优先、会话 + 最新真人提问推断（含提问序号）、
// 单条请求随机键，以及上下文持有器的读写。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestComputeTurnInfo_HeaderWins：X-Conversation-Request-ID 优先，去空白、按 API key 作用域，
// 超长忽略并退回推断/单条。
func TestComputeTurnInfo_HeaderWins(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Set("X-Conversation-Request-ID", "  turn-1  ")
	body := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hello"}}}
	got := computeTurnInfo(r, 7, KindChat, body)
	if got.Source != "header" || got.TurnID != "turn-1" || len(got.Key) != 64 {
		t.Fatalf("got %+v", got)
	}
	if again := computeTurnInfo(r, 7, KindChat, body); again.Key != got.Key {
		t.Fatal("same header must be stable")
	}
	if other := computeTurnInfo(r, 8, KindChat, body); other.Key == got.Key {
		t.Fatal("api key must scope the key")
	}
	r.Header.Set("X-Conversation-Request-ID", strings.Repeat("a", maxSessionIDLen+1))
	if over := computeTurnInfo(r, 7, KindChat, body); over.Source == "header" {
		t.Fatal("oversized header must be ignored")
	}
}

// TestComputeTurnInfo_MessagesInferenceStableAcrossToolLoop：会话 + 最新真人提问推断在同一条
// 提问的续跑（工具调用、tool_result、reminder-only 消息）中键稳定；出现第二条真人提问或换会话后键变化。
func TestComputeTurnInfo_MessagesInferenceStableAcrossToolLoop(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Set("x-deepseek-harness-session-id", "sess-1")
	msgs := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "hello"},
	}
	body := map[string]any{"messages": msgs}
	got := computeTurnInfo(r, 7, KindChat, body)
	if got.Source != "inferred" || got.TurnID != "" || len(got.Key) != 64 {
		t.Fatalf("got %+v", got)
	}
	if again := computeTurnInfo(r, 7, KindChat, body); again.Key != got.Key {
		t.Fatal("same conversation must be stable")
	}

	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "tool_use", "id": "t1", "name": "lookup", "input": map[string]any{}},
		}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "ok"},
		}},
	)
	body = map[string]any{"messages": msgs}
	if tool := computeTurnInfo(r, 7, KindChat, body); tool.Key != got.Key {
		t.Fatalf("tool result loop changed the key: %+v, want key %q", tool, got.Key)
	}

	msgs = append(msgs, map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "<system-reminder>ctx</system-reminder>"},
	}})
	body = map[string]any{"messages": msgs}
	if reminder := computeTurnInfo(r, 7, KindChat, body); reminder.Key != got.Key {
		t.Fatalf("reminder-only message changed the key: %+v, want key %q", reminder, got.Key)
	}

	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": "sure"},
		map[string]any{"role": "user", "content": "hello"},
	)
	body = map[string]any{"messages": msgs}
	if next := computeTurnInfo(r, 7, KindChat, body); next.Key == got.Key {
		t.Fatal("a second human ask must change the turn key")
	}

	other := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	other.Header.Set("x-deepseek-harness-session-id", "sess-2")
	if switched := computeTurnInfo(other, 7, KindChat, body); switched.Key == got.Key {
		t.Fatal("session change must change the turn key")
	}
}

// TestComputeTurnInfo_ResponsesInputInference：Responses 原生 input（数组/字符串）在 KindChat +
// 会话头下推断；无会话头或无人类输入时退化为单条且每次随机。
func TestComputeTurnInfo_ResponsesInputInference(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r.Header.Set("x-deepseek-harness-session-id", "sess-1")
	items := map[string]any{"input": []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": "hi"},
		}},
		map[string]any{"type": "function_call_output", "call_id": "c1", "output": "ok"},
	}}
	got := computeTurnInfo(r, 7, KindChat, items)
	if got.Source != "inferred" || got.TurnID != "" || len(got.Key) != 64 {
		t.Fatalf("items input: got %+v", got)
	}
	if again := computeTurnInfo(r, 7, KindChat, items); again.Key != got.Key {
		t.Fatal("items input must be stable")
	}
	str := map[string]any{"input": "hi"}
	if fromStr := computeTurnInfo(r, 7, KindChat, str); fromStr.Source != "inferred" || fromStr.TurnID != "" {
		t.Fatalf("string input: got %+v", fromStr)
	}

	bare := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	first := computeTurnInfo(bare, 7, KindChat, str)
	second := computeTurnInfo(bare, 7, KindChat, str)
	if first.Source != "" || first.TurnID != "" || len(first.Key) != 64 {
		t.Fatalf("bare request: got %+v", first)
	}
	if first.Key == second.Key {
		t.Fatal("bare requests must each get a random single-turn key")
	}

	if emb := computeTurnInfo(r, 7, KindEmbedding, str); emb.Source != "" {
		t.Fatalf("embedding input must not infer a turn: got %+v", emb)
	}
}

// TestLatestHumanAskWithOrdinal：messages 与 Responses 两种形状都跳过 reminder-only 与
// tool_result 类消息，返回最新真人提问与其提问序号；非 chat 的 input 不抽取。
func TestLatestHumanAskWithOrdinal(t *testing.T) {
	messages := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "old ask"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "<system-reminder>r</system-reminder>"},
		}},
		map[string]any{"role": "assistant", "content": "ok"},
		map[string]any{"role": "user", "content": "refund please"},
	}}
	if text, ordinal := latestHumanAskWithOrdinal(messages, KindChat); text != "refund please" || ordinal != 2 {
		t.Fatalf("messages: got (%q, %d), want (%q, %d)", text, ordinal, "refund please", 2)
	}

	inputItems := map[string]any{"input": []any{
		map[string]any{"role": "user", "content": "old ask"},
		map[string]any{"type": "message", "role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": "<system-reminder>r</system-reminder>"},
		}},
		map[string]any{"type": "message", "role": "assistant", "content": []any{
			map[string]any{"type": "output_text", "text": "ok"},
		}},
		map[string]any{"type": "message", "role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": "refund please"},
		}},
	}}
	if text, ordinal := latestHumanAskWithOrdinal(inputItems, KindChat); text != "refund please" || ordinal != 2 {
		t.Fatalf("input items: got (%q, %d), want (%q, %d)", text, ordinal, "refund please", 2)
	}

	if text, ordinal := latestHumanAskWithOrdinal(map[string]any{"input": "hi"}, KindChat); text != "hi" || ordinal != 1 {
		t.Fatalf("string input: got (%q, %d), want (%q, %d)", text, ordinal, "hi", 1)
	}

	if text, ordinal := latestHumanAskWithOrdinal(map[string]any{"input": "hi"}, KindEmbedding); text != "" || ordinal != 0 {
		t.Fatalf("embedding input: got (%q, %d), want (%q, %d)", text, ordinal, "", 0)
	}
}

// TestTurnInfoContext：上下文持有器记录并读回轮次信息；withTurnInfo 的固定值可读回；
// 未挂载时为零值。
func TestTurnInfoContext(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Set("X-Conversation-Request-ID", "turn-1")
	body := map[string]any{}
	ctx := withTurnRecorder(context.Background(), &turnRecorder{})
	recordTurnInfo(ctx, r, 7, KindChat, body)
	got := turnInfoFromContext(ctx)
	want := computeTurnInfo(r, 7, KindChat, body)
	if got != want {
		t.Fatalf("recorded turn info = %+v, want %+v", got, want)
	}
	if got.Source != "header" || got.TurnID != "turn-1" {
		t.Fatalf("recorded turn info = %+v, want header turn-1", got)
	}

	fixed := turnInfo{Key: "k", Source: "header", TurnID: "t"}
	ctx = withTurnInfo(context.Background(), fixed)
	if got := turnInfoFromContext(ctx); got != fixed {
		t.Fatalf("withTurnInfo = %+v, want %+v", got, fixed)
	}
	if got := turnInfoFromContext(context.Background()); got != (turnInfo{}) {
		t.Fatalf("background turn info = %+v, want zero value", got)
	}
}

// TestComputeTurnInfo_StatefulResponsesSingle：仅凭 previous_response_id / conversation 续接的
// Responses 请求无轮次头时一律单条（每次随机），不从请求体或服务端合并历史推断；轮次头仍优先。
func TestComputeTurnInfo_StatefulResponsesSingle(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r.Header.Set("x-deepseek-harness-session-id", "sess-1")
	bodies := []map[string]any{
		{"input": "hi", "previous_response_id": "resp_1"},
		{"input": "hi", "conversation": "conv_1"},
		{"input": []any{map[string]any{"role": "user", "content": "hi"}},
			"conversation": map[string]any{"id": "conv_1"}},
	}
	for i, body := range bodies {
		first := computeTurnInfo(r, 7, KindChat, body)
		second := computeTurnInfo(r, 7, KindChat, body)
		if first.Source != "" || first.TurnID != "" || len(first.Key) != 64 {
			t.Fatalf("body[%d]: got %+v, want single", i, first)
		}
		if first.Key == second.Key {
			t.Fatalf("body[%d]: stateful request must be single, got stable key %q", i, first.Key)
		}
	}
	r.Header.Set("X-Conversation-Request-ID", "turn-1")
	got := computeTurnInfo(r, 7, KindChat, bodies[0])
	if got.Source != "header" || got.TurnID != "turn-1" {
		t.Fatalf("header with stateful body: got %+v, want header turn-1", got)
	}
}

// TestRecordTurnInfo_FirstWriteWins：原始请求体阶段先记录的结果不会被 resolve 阶段用改写后的
// body 覆盖；非 chat 入口未提前记录时仍由 resolve 阶段记录。
func TestRecordTurnInfo_FirstWriteWins(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	r.Header.Set("x-deepseek-harness-session-id", "sess-1")
	original := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "first"},
	}}
	rewritten := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "first"},
		map[string]any{"role": "user", "content": "synthetic suffix"},
	}}
	ctx := withTurnRecorder(context.Background(), &turnRecorder{})
	recordTurnInfo(ctx, r, 7, KindChat, original)
	first := turnInfoFromContext(ctx)
	if first.Source != "inferred" || len(first.Key) != 64 {
		t.Fatalf("first record = %+v, want inferred", first)
	}
	recordTurnInfo(ctx, r, 7, KindChat, rewritten)
	if got := turnInfoFromContext(ctx); got != first {
		t.Fatalf("later record overwrote turn info: %+v -> %+v", first, got)
	}

	emb := httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
	emb.Header.Set("X-Conversation-Request-ID", "turn-emb")
	ctx2 := withTurnRecorder(context.Background(), &turnRecorder{})
	recordTurnInfo(ctx2, emb, 7, KindEmbedding, map[string]any{"input": "x"})
	if got := turnInfoFromContext(ctx2); got.Source != "header" || got.TurnID != "turn-emb" {
		t.Fatalf("non-chat resolve-time record = %+v, want header turn-emb", got)
	}
}

const dshTestUA = "deepseek-harness/0.4.0-alpha.1 (+https://github.com/deepseek-harness) dsh-profile/web"

// dshRespUser 构造 Responses 形态的 user input item。
func dshRespUser(text string) map[string]any {
	return map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "input_text", "text": text},
	}}
}

// dshRespAssistant 构造 Responses 形态的 assistant message item。
func dshRespAssistant(text string) map[string]any {
	return map[string]any{"role": "assistant", "content": []any{
		map[string]any{"type": "output_text", "text": text},
	}}
}

// dshRespBody 构造带 prompt_cache_key 与 input items 的 DSH Responses 请求体。
func dshRespBody(promptCacheKey string, items ...any) map[string]any {
	return map[string]any{"prompt_cache_key": promptCacheKey, "input": items}
}

// TestComputeTurnInfo_DSHOpenersAndInjectedMessages：DSH 按开轮消息识别轮次：会话从
// prompt_cache_key 取得；提醒、技能注入、代理通知不改变当前轮次，模型最终回复之后的通知
// 开启新一轮；工具续跑与新的真人提问按 DSH 语义分组。
func TestComputeTurnInfo_DSHOpenersAndInjectedMessages(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r.Header.Set("User-Agent", dshTestUA)
	items := []any{
		dshRespUser("hello"),
		dshRespUser("<system-reminder>ctx</system-reminder>"),
		dshRespUser("<skill_content name=\"skill\">body</skill_content>"),
		dshRespAssistant("working"),
		map[string]any{"type": "function_call", "call_id": "c1", "name": "tool"},
		map[string]any{"type": "function_call_output", "call_id": "c1"},
		dshRespUser("Background subagent child finished and will do no further work unless you send it more."),
		dshRespUser("Agent review sent a message: done"),
	}
	got := computeTurnInfo(r, 7, KindChat, dshRespBody("session-abc", items...))
	if got.Source != "inferred" || got.TurnID != "" || len(got.Key) != 64 {
		t.Fatalf("got %+v, want inferred with 64-char key", got)
	}
	if again := computeTurnInfo(r, 7, KindChat, dshRespBody("session-abc", items...)); again.Key != got.Key {
		t.Fatalf("same DSH conversation changed key: %q vs %q", again.Key, got.Key)
	}

	opened := append(append([]any{}, items...),
		dshRespAssistant("final answer"),
		dshRespUser("Background subagent child2 finished and will do no further work unless you send it more."),
	)
	if next := computeTurnInfo(r, 7, KindChat, dshRespBody("session-abc", opened...)); next.Key == got.Key {
		t.Fatal("a notice after the model's final reply must open a new turn")
	}

	human := append(append([]any{}, items...),
		dshRespAssistant("final answer"),
		dshRespUser("second question"),
	)
	if next := computeTurnInfo(r, 7, KindChat, dshRespBody("session-abc", human...)); next.Key == got.Key {
		t.Fatal("a second human ask must change the turn key")
	}
}

// TestComputeTurnInfo_DSHSessionSources：DSH 会话键可从 prompt_cache_key、pi-ai 会话头或既有
// 会话头取得并得到同一个轮次键；非 DSH 请求不读取 prompt_cache_key。
func TestComputeTurnInfo_DSHSessionSources(t *testing.T) {
	body := dshRespBody("session-abc", dshRespUser("hello"))
	sources := []struct {
		name string
		set  func(*http.Request)
	}{
		{"prompt_cache_key", func(*http.Request) {}},
		{"x-client-request-id", func(r *http.Request) { r.Header.Set("x-client-request-id", "session-abc") }},
		{"session-id", func(r *http.Request) { r.Header.Set("session-id", "session-abc") }},
		{"session_id", func(r *http.Request) { r.Header.Set("session_id", "session-abc") }},
		{"x-deepseek-harness-session-id", func(r *http.Request) {
			r.Header.Set("x-deepseek-harness-session-id", "session-abc")
		}},
	}
	var wantKey string
	for i, src := range sources {
		r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		r.Header.Set("User-Agent", dshTestUA)
		src.set(r)
		got := computeTurnInfo(r, 7, KindChat, body)
		if got.Source != "inferred" || len(got.Key) != 64 {
			t.Fatalf("%s: got %+v, want inferred", src.name, got)
		}
		if i == 0 {
			wantKey = got.Key
		} else if got.Key != wantKey {
			t.Fatalf("%s: key = %q, want %q", src.name, got.Key, wantKey)
		}
	}

	other := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	other.Header.Set("User-Agent", dshTestUA)
	if switched := computeTurnInfo(other, 7, KindChat, dshRespBody("session-other", dshRespUser("hello"))); switched.Key == wantKey {
		t.Fatal("a different DSH session must change the turn key")
	}

	plain := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	if got := computeTurnInfo(plain, 7, KindChat, dshRespBody("session-abc", dshRespUser("hello"))); got.Source != "" {
		t.Fatalf("non-DSH request must not read prompt_cache_key: %+v", got)
	}
}

// TestComputeTurnInfo_DSHSubagentAndAuxiliaryRequests：子代理会话以代理消息开轮；会话标题、
// 修复摘要与压缩摘要等辅助请求不产生推断轮次；时间线报告沿用对话历史中的开轮消息。
func TestComputeTurnInfo_DSHSubagentAndAuxiliaryRequests(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r.Header.Set("User-Agent", dshTestUA)

	subItems := []any{
		dshRespUser("Agent lead sent a message: task"),
		dshRespAssistant("working"),
		map[string]any{"type": "function_call", "call_id": "c1", "name": "tool"},
		map[string]any{"type": "function_call_output", "call_id": "c1"},
		dshRespUser("Background subagent child finished and will do no further work unless you send it more."),
	}
	sub := computeTurnInfo(r, 7, KindChat, dshRespBody("session-sub", subItems...))
	if sub.Source != "inferred" || len(sub.Key) != 64 {
		t.Fatalf("subagent request = %+v, want inferred", sub)
	}
	if again := computeTurnInfo(r, 7, KindChat, dshRespBody("session-sub", subItems...)); again.Key != sub.Key {
		t.Fatal("subagent tool loop must keep its turn key")
	}

	base := []any{dshRespUser("hello")}
	baseKey := computeTurnInfo(r, 7, KindChat, dshRespBody("session-abc", base...)).Key
	timeline := append(append([]any{}, base...),
		dshRespUser("Write a Timeline report for 2026-12-26T00:00:00.000Z to 2026-12-26T01:00:00.000Z."))
	if got := computeTurnInfo(r, 7, KindChat, dshRespBody("session-abc", timeline...)); got.Key != baseKey {
		t.Fatal("a timeline report must keep the conversation's turn")
	}

	auxOnly := []string{
		"Generate the session title from this JSON array of human messages: [{\"seq\":1,\"text\":\"hello\"}]",
		"Repair the draft to meet the format and writing rules. Preserve its specific results.",
	}
	for _, text := range auxOnly {
		aux := dshRespBody("session-abc", dshRespUser(text))
		first := computeTurnInfo(r, 7, KindChat, aux)
		second := computeTurnInfo(r, 7, KindChat, aux)
		if first.Source != "" || len(first.Key) != 64 || first.Key == second.Key {
			t.Fatalf("auxiliary request %q = %+v / %+v, want independent single keys", text, first, second)
		}
	}

	compaction := dshRespBody("session-abc",
		dshRespUser("hello"),
		dshRespUser("You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM."))
	if got := computeTurnInfo(r, 7, KindChat, compaction); got.Source != "" {
		t.Fatalf("compaction request = %+v, want single", got)
	}
}

// TestComputeTurnInfo_DSHChatMessages：DSH 的 messages 形态也按开轮消息识别：工具续跑中的
// 代理通知保持同一轮，新的真人提问开启新轮。
func TestComputeTurnInfo_DSHChatMessages(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Set("User-Agent", dshTestUA)
	msgs := []any{
		map[string]any{"role": "user", "content": "hello"},
	}
	body := map[string]any{"prompt_cache_key": "session-chat", "messages": msgs}
	got := computeTurnInfo(r, 7, KindChat, body)
	if got.Source != "inferred" || len(got.Key) != 64 {
		t.Fatalf("got %+v, want inferred", got)
	}
	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{
			map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "tool"}},
		}},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": "ok"},
		map[string]any{"role": "user", "content": "Background subagent child finished and will do nothing more."},
	)
	body = map[string]any{"prompt_cache_key": "session-chat", "messages": msgs}
	if tool := computeTurnInfo(r, 7, KindChat, body); tool.Key != got.Key {
		t.Fatalf("tool loop notice changed the key: %+v, want %q", tool, got.Key)
	}
	msgs = append(msgs,
		map[string]any{"role": "assistant", "content": "done"},
		map[string]any{"role": "user", "content": "second question"},
	)
	body = map[string]any{"prompt_cache_key": "session-chat", "messages": msgs}
	if second := computeTurnInfo(r, 7, KindChat, body); second.Key == got.Key {
		t.Fatal("a second human ask must change the turn key")
	}
}
