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

// chatRoles 取转换后消息的角色序列，便于断言。
func chatRoles(t *testing.T, messages []any) []string {
	t.Helper()
	roles := make([]string, 0, len(messages))
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("message is not an object: %#v", raw)
		}
		role, _ := msg["role"].(string)
		roles = append(roles, role)
	}
	return roles
}

// TestResponsesToChat_LeadingToolCallGetsUserMessage 覆盖首项就是工具调用的历史：
// 上游要求首条非 system 消息必须是 user，网关必须补一条前置 user 消息。
func TestResponsesToChat_LeadingToolCallGetsUserMessage(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{
				"type":      "function_call",
				"call_id":   "call_1",
				"name":      "view_image",
				"arguments": `{"path":"/tmp/a.png"}`,
			},
			map[string]any{
				"type":    "function_call_output",
				"call_id": "call_1",
				"output":  "ok",
			},
			map[string]any{
				"type":    "message",
				"role":    "user",
				"content": []any{map[string]any{"type": "input_text", "text": "图里是什么"}},
			},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	roles := chatRoles(t, messages)
	if len(roles) == 0 || roles[0] != "user" {
		t.Fatalf("first message must be user, got %v", roles)
	}
	// 补上的消息不能带工具调用，否则会破坏 tool_calls 与 tool 消息的配对。
	lead, _ := messages[0].(map[string]any)
	if _, exists := lead["tool_calls"]; exists {
		t.Fatal("leading user message must not carry tool_calls")
	}
	// 原有历史必须完整保留。
	if len(messages) != 4 {
		t.Fatalf("want lead + 3 history messages, got %d: %v", len(messages), roles)
	}
	if roles[1] != "assistant" || roles[2] != "tool" || roles[3] != "user" {
		t.Fatalf("history order changed: %v", roles)
	}
}

// TestResponsesToChat_LeadingUserMessageUnchanged 覆盖本来就合规的请求：
// 首条是 user 或 system 时不得插入任何消息。
func TestResponsesToChat_LeadingUserMessageUnchanged(t *testing.T) {
	cases := map[string][]any{
		"user first": {
			map[string]any{"type": "message", "role": "user", "content": "hi"},
		},
		"system first": {
			map[string]any{"type": "message", "role": "system", "content": "be brief"},
			map[string]any{"type": "message", "role": "user", "content": "hi"},
		},
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			req := map[string]any{"model": "minimax-m4", "input": input}
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			body, _, err := responsesRequestToChatWithTools(raw)
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			messages, _ := body["messages"].([]any)
			if len(messages) != len(input) {
				t.Fatalf("must not insert messages: want %d got %d (%v)", len(input), len(messages), chatRoles(t, messages))
			}
		})
	}
}

// TestResponsesToChat_InstructionsKeepSystemFirst 覆盖带 instructions 的请求：
// system 仍要在最前，前置 user 消息只能插在 system 之后。
func TestResponsesToChat_InstructionsKeepSystemFirst(t *testing.T) {
	req := map[string]any{
		"model":        "minimax-m4",
		"instructions": "你是一个助手",
		"input": []any{
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "view_image", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	roles := chatRoles(t, messages)
	if len(roles) == 0 || roles[0] != "system" {
		t.Fatalf("instructions must stay first as system, got %v", roles)
	}
}

// TestEnsureLeadingUserMessage_Idempotent 确认重复调用不会叠加前置消息。
func TestEnsureLeadingUserMessage_Idempotent(t *testing.T) {
	messages := []any{
		map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"id": "c1"}}},
		map[string]any{"role": "tool", "tool_call_id": "c1", "content": "ok"},
	}
	once := ensureLeadingUserMessage(messages)
	twice := ensureLeadingUserMessage(once)
	if len(once) != 3 {
		t.Fatalf("want 3 messages after first pass, got %d", len(once))
	}
	if len(twice) != len(once) {
		t.Fatalf("second pass must be a no-op: %d vs %d", len(twice), len(once))
	}
}

// TestEnsureLeadingUserMessage_EmptyInput 确认空输入不会被凭空补消息。
func TestEnsureLeadingUserMessage_EmptyInput(t *testing.T) {
	if got := ensureLeadingUserMessage(nil); got != nil {
		t.Fatalf("nil in, nil out; got %#v", got)
	}
}

// TestResponsesToChat_LeadingToolCallSerializes 确认补出的消息能被正常序列化。
func TestResponsesToChat_LeadingToolCallSerializes(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "view_image", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if _, err := json.Marshal(body); err != nil {
		t.Fatalf("marshal: %v", err)
	}
}
