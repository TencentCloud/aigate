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

import (
	"encoding/json"
	"testing"
)

// TestResponsesToChat_ClosesDanglingToolCall 覆盖末尾停在工具调用上的历史：
// 上游要求 assistant.tool_calls 必须被 tool 消息应答，网关必须补上占位结果。
func TestResponsesToChat_ClosesDanglingToolCall(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "开始"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "exec_command", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "ok"},
			map[string]any{"type": "function_call", "call_id": "c2", "name": "exec_command", "arguments": "{}"},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	// 末尾必须是应答 c2 的 tool 消息。
	last, _ := messages[len(messages)-1].(map[string]any)
	if last["role"] != "tool" || last["tool_call_id"] != "c2" {
		t.Fatalf("last message = %#v, want a tool message answering c2", last)
	}
	if last["content"] != danglingToolCallPlaceholder {
		t.Fatalf("placeholder content = %#v, want %q", last["content"], danglingToolCallPlaceholder)
	}
}

// TestResponsesToChat_KeepsBalancedToolCalls 确认已经配平的序列不会被改动。
func TestResponsesToChat_KeepsBalancedToolCalls(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "开始"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "exec_command", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "ok"},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	if len(messages) != 3 {
		t.Fatalf("balanced history must stay untouched, got %d messages: %v", len(messages), chatRoles(t, messages))
	}
}

// TestResponsesToChat_ClosesEveryMissingToolCall 覆盖一条 assistant 消息带多个调用、
// 只有部分被应答的情况：缺的都要补，且不重复补已有的。
func TestResponsesToChat_ClosesEveryMissingToolCall(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "开始"},
			map[string]any{"type": "message", "role": "assistant", "content": nil, "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "f", "arguments": "{}"}},
				map[string]any{"id": "c2", "type": "function", "function": map[string]any{"name": "f", "arguments": "{}"}},
			}},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "ok"},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	seen := map[string]int{}
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		if msg["role"] == "tool" {
			id, _ := msg["tool_call_id"].(string)
			seen[id]++
		}
	}
	if seen["c1"] != 1 {
		t.Fatalf("answered call must not be duplicated, got %d", seen["c1"])
	}
	if seen["c2"] != 1 {
		t.Fatalf("missing call must be answered exactly once, got %d", seen["c2"])
	}
}

// TestCloseDanglingToolCalls_NoToolCalls 确认没有工具调用的序列原样返回。
func TestCloseDanglingToolCalls_NoToolCalls(t *testing.T) {
	messages := []any{
		map[string]any{"role": "user", "content": "hi"},
		map[string]any{"role": "assistant", "content": "hello"},
	}
	got := closeDanglingToolCalls(messages)
	if len(got) != len(messages) {
		t.Fatalf("must not change a sequence without tool calls: %v", chatRoles(t, got))
	}
}

// TestCloseDanglingToolCalls_EmptyInput 确认空输入不被改动。
func TestCloseDanglingToolCalls_EmptyInput(t *testing.T) {
	if got := closeDanglingToolCalls(nil); got != nil {
		t.Fatalf("nil in, nil out; got %#v", got)
	}
}
