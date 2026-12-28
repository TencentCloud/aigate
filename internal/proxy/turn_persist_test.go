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

// 本文件是数据面用量行写入轮次与请求日志 ID 的黑盒用例：请求头轮次分组、会话 + 最新真人
// 提问推断分组（工具续跑稳定）、无会话头时单条随机键，以及请求日志未采集时 RequestID 为空。

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"testing"

	"aigate/internal/model"
)

// chatMessagesBody 构造指定 messages 的 chat 请求体。
func chatMessagesBody(t *testing.T, msgs []map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"model": "mock-a", "messages": msgs})
	if err != nil {
		t.Fatalf("marshal chat body: %v", err)
	}
	return string(b)
}

// usageRowsByID 读取全部用量行并按自增 ID 升序排列（与请求先后一致）。
func usageRowsByID(t *testing.T, e *env) []model.LLMUsageLog {
	t.Helper()
	rows, _, err := e.store.ListUsageLogs(context.Background(), model.UsageFilter{}, 1, 50)
	if err != nil {
		t.Fatalf("list usage logs: %v", err)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows
}

// TestUsageTurns_HeaderFieldsAndRequestID：轮次头与请求日志采集同时存在时，用量行写入
// header 来源、原始轮次 ID、64 位轮次键，以及与请求日志行一致的请求 ID。
func TestUsageTurns_HeaderFieldsAndRequestID(t *testing.T) {
	logs := &logEntries{}
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody), requestLogMiddleware(logs))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postChat(t, token, reqWithModel("mock-a"), map[string]string{
		"X-Conversation-Request-ID": "turn-1",
		"X-Conversation-ID":         "sess-1",
	})
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.TurnSource != "header" {
		t.Fatalf("TurnSource = %q, want header", row.TurnSource)
	}
	if row.TurnID != "turn-1" {
		t.Fatalf("TurnID = %q, want turn-1", row.TurnID)
	}
	if len(row.TurnKey) != 64 {
		t.Fatalf("TurnKey = %q, want 64 hex chars", row.TurnKey)
	}
	if row.RequestID == "" {
		t.Fatal("RequestID is empty, want the request log entry id")
	}
	if want := logs.last(t).ID; row.RequestID != want {
		t.Fatalf("RequestID = %q, want request log entry id %q", row.RequestID, want)
	}
}

// TestUsageTurns_InferredGroupingAcrossToolRounds：同一会话内追加工具调用与 tool_result
// 不改变轮次键；新增一条真人提问后轮次键变化。未采集请求日志时 RequestID 为空。
func TestUsageTurns_InferredGroupingAcrossToolRounds(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	headers := map[string]string{"x-deepseek-harness-session-id": "sess-1"}

	msgs := []map[string]any{
		{"role": "user", "content": "first"},
	}
	resp := e.postChat(t, token, chatMessagesBody(t, msgs), headers)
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
	resp = e.postChat(t, token, chatMessagesBody(t, msgs), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	msgs = append(msgs, map[string]any{"role": "user", "content": "second"})
	resp = e.postChat(t, token, chatMessagesBody(t, msgs), headers)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 3 {
		t.Fatalf("usage rows = %d, want 3", len(rows))
	}
	for i := 0; i < 2; i++ {
		row := rows[i]
		if row.TurnSource != "inferred" {
			t.Fatalf("rows[%d].TurnSource = %q, want inferred", i, row.TurnSource)
		}
		if len(row.TurnKey) != 64 {
			t.Fatalf("rows[%d].TurnKey = %q, want 64 hex chars", i, row.TurnKey)
		}
		if row.RequestID != "" {
			t.Fatalf("rows[%d].RequestID = %q, want empty without request logging", i, row.RequestID)
		}
	}
	if rows[0].TurnKey != rows[1].TurnKey {
		t.Fatalf("tool round changed TurnKey: %q -> %q", rows[0].TurnKey, rows[1].TurnKey)
	}
	if rows[1].TurnKey == rows[2].TurnKey {
		t.Fatalf("second human ask kept TurnKey %q, want a different key", rows[1].TurnKey)
	}
}

// TestUsageTurns_SingleWhenNoSessionOrHeader：无会话头、无轮次头时，两条相同请求各成单条：
// 来源与 TurnID 为空、轮次键非空且互不相同。
func TestUsageTurns_SingleWhenNoSessionOrHeader(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	for i := 0; i < 2; i++ {
		resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
	}
	e.stopUsage()

	rows := usageRowsByID(t, e)
	if len(rows) != 2 {
		t.Fatalf("usage rows = %d, want 2", len(rows))
	}
	for i, row := range rows {
		if row.TurnSource != "" {
			t.Fatalf("rows[%d].TurnSource = %q, want empty", i, row.TurnSource)
		}
		if row.TurnID != "" {
			t.Fatalf("rows[%d].TurnID = %q, want empty", i, row.TurnID)
		}
		if len(row.TurnKey) != 64 {
			t.Fatalf("rows[%d].TurnKey = %q, want 64 hex chars", i, row.TurnKey)
		}
		if row.RequestID != "" {
			t.Fatalf("rows[%d].RequestID = %q, want empty", i, row.RequestID)
		}
	}
	if rows[0].TurnKey == rows[1].TurnKey {
		t.Fatalf("single-turn requests shared TurnKey %q", rows[0].TurnKey)
	}
}
