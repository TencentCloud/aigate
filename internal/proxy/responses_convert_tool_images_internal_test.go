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
	"strings"
	"testing"
)

// chatToolImageURLs 取一条消息里所有 image_url part 的 URL。
func chatToolImageURLs(t *testing.T, msg map[string]any) []string {
	t.Helper()
	parts, ok := msg["content"].([]any)
	if !ok {
		return nil
	}
	var urls []string
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		if part["type"] != "image_url" {
			continue
		}
		obj, _ := part["image_url"].(map[string]any)
		url, _ := obj["url"].(string)
		if url != "" {
			urls = append(urls, url)
		}
	}
	return urls
}

// TestResponsesToChat_ToolImageBecomesImagePart 覆盖 view_image 这类工具返回内联图片的历史：
// 图片必须作为真正的 image_url part 发送，而不是被 JSON 序列化成 tool 消息里的 base64 文本
// （那样一张截图就能把整段历史顶出上游的上下文窗口）。
func TestResponsesToChat_ToolImageBecomesImagePart(t *testing.T) {
	dataURL := "data:image/png;base64,iVBORw0KGgo="
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "看图"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "view_image", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": []any{
				map[string]any{"type": "input_image", "image_url": dataURL},
			}},
		},
	}
	raw, _ := json.Marshal(req)
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	tool, _ := messages[2].(map[string]any)
	if tool["role"] != "tool" {
		t.Fatalf("messages[2] role = %v, want tool", tool["role"])
	}
	text, _ := tool["content"].(string)
	if strings.Contains(text, "base64") {
		t.Fatalf("tool message still carries base64 text: %.120q", text)
	}
	if !strings.Contains(text, chatToolImageMarker) {
		t.Fatalf("tool message = %.120q, want the image marker", text)
	}
	image, _ := messages[3].(map[string]any)
	if image["role"] != "user" {
		t.Fatalf("messages[3] role = %v, want user", image["role"])
	}
	if urls := chatToolImageURLs(t, image); len(urls) != 1 || urls[0] != dataURL {
		t.Fatalf("image urls = %v, want [%s]", urls, dataURL)
	}
}

// TestResponsesToChat_ToolImageKeepsTextParts 确认图片被抽走的同时文本 part 没有丢。
func TestResponsesToChat_ToolImageKeepsTextParts(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "看图"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "view_image", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": []any{
				map[string]any{"type": "input_text", "text": "尺寸 1200x800"},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
			}},
		},
	}
	raw, _ := json.Marshal(req)
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	tool, _ := messages[2].(map[string]any)
	text, _ := tool["content"].(string)
	if !strings.Contains(text, "尺寸 1200x800") {
		t.Fatalf("tool text = %.160q, want the text part kept", text)
	}
	if strings.Contains(text, "base64") {
		t.Fatalf("tool text still carries base64: %.160q", text)
	}
}

// TestResponsesToChat_ToolImageAfterParallelCalls 确认并行 tool_calls 的结果仍然连续：
// 图片消息不能插在 assistant.tool_calls 与其余 tool 结果之间，否则严格上游判 400。
func TestResponsesToChat_ToolImageAfterParallelCalls(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "go"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "view_image", "arguments": "{}"},
			map[string]any{"type": "function_call", "call_id": "c2", "name": "exec_command", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": []any{
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
			}},
			map[string]any{"type": "function_call_output", "call_id": "c2", "output": "文本结果"},
		},
	}
	raw, _ := json.Marshal(req)
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	if len(messages) != 5 {
		t.Fatalf("messages = %d, want 5", len(messages))
	}
	// [2] [3] 必须是应答 c1/c2 的 tool 消息，图片消息只能排在它们之后。
	for i, want := range map[int]string{2: "c1", 3: "c2"} {
		msg, _ := messages[i].(map[string]any)
		if msg["role"] != "tool" || msg["tool_call_id"] != want {
			t.Fatalf("messages[%d] = %#v, want tool answering %s", i, msg, want)
		}
	}
	image, _ := messages[4].(map[string]any)
	if image["role"] != "user" || len(chatToolImageURLs(t, image)) != 1 {
		t.Fatalf("messages[4] = %#v, want a user message carrying the image", image)
	}
}

// TestResponsesToChat_ToolImageAtTail 确认历史末尾就是带图工具结果时图片不会被丢掉。
func TestResponsesToChat_ToolImageAtTail(t *testing.T) {
	req := map[string]any{
		"model": "minimax-m4",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "go"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "view_image", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": []any{
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
			}},
		},
	}
	raw, _ := json.Marshal(req)
	body, _, err := responsesRequestToChatWithTools(raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	messages, _ := body["messages"].([]any)
	last, _ := messages[len(messages)-1].(map[string]any)
	if last["role"] != "user" || len(chatToolImageURLs(t, last)) != 1 {
		t.Fatalf("last message = %#v, want the image message", last)
	}
}

// TestResponsesToChat_PlainToolOutputUnchanged 确认普通文本工具结果不受影响。
func TestResponsesToChat_PlainToolOutputUnchanged(t *testing.T) {
	for name, output := range map[string]any{
		"string": "普通输出",
		"parts":  []any{map[string]any{"type": "input_text", "text": "普通输出"}},
	} {
		req := map[string]any{
			"model": "minimax-m4",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "go"},
				map[string]any{"type": "function_call", "call_id": "c1", "name": "exec_command", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "c1", "output": output},
			},
		}
		raw, _ := json.Marshal(req)
		body, _, err := responsesRequestToChatWithTools(raw)
		if err != nil {
			t.Fatalf("%s: convert: %v", name, err)
		}
		messages, _ := body["messages"].([]any)
		if len(messages) != 3 {
			t.Fatalf("%s: messages = %d, want 3 (no image message appended)", name, len(messages))
		}
		tool, _ := messages[2].(map[string]any)
		if tool["content"] != "普通输出" {
			t.Fatalf("%s: tool content = %#v, want the plain output", name, tool["content"])
		}
	}
}
