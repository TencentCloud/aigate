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

package callback

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNonStreamChatOutput(t *testing.T) {
	body := []byte(`{"id":"x","choices":[{"message":{"role":"assistant","content":"hi"}}]}`)
	out := buildOutput("/v1/chat/completions", false, body)
	var msg map[string]any
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if msg["content"] != "hi" || msg["role"] != "assistant" {
		t.Errorf("应取 choices[0].message，实得 %s", out)
	}
}

func TestNonStreamChatFallsBackToWholeBody(t *testing.T) {
	body := []byte(`{"error":{"message":"boom"}}`)
	out := buildOutput("/v1/chat/completions", false, body)
	if string(out) != string(body) {
		t.Errorf("无 choices 时应回退整个响应体，实得 %s", out)
	}
}

func TestNonStreamMessagesAndResponsesKeepBody(t *testing.T) {
	body := []byte(`{"id":"msg","role":"assistant","content":[{"type":"text","text":"hi"}]}`)
	if out := buildOutput("/v1/messages", false, body); string(out) != string(body) {
		t.Errorf("/v1/messages 非流式应保留完整 message，实得 %s", out)
	}
	if out := buildOutput("/v1/responses", false, body); string(out) != string(body) {
		t.Errorf("/v1/responses 非流式应保留完整响应，实得 %s", out)
	}
}

func TestReconstructChatStreamWithTools(t *testing.T) {
	body := []byte(strings.Join([]string{
		`data: {"choices":[{"delta":{"role":"assistant","content":"He"}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":"llo"}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"get","arguments":"{\"a\":"}}]}}]}`,
		``,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n"))
	out := buildOutput("/v1/chat/completions", true, body)
	var msg struct {
		Content   string `json:"content"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if msg.Content != "Hello" {
		t.Errorf("content = %q，want Hello", msg.Content)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_1" ||
		msg.ToolCalls[0].Function.Name != "get" || msg.ToolCalls[0].Function.Arguments != `{"a":1}` {
		t.Errorf("tool_calls 重建不符：%s", out)
	}
}

func TestReconstructChatStreamReasoning(t *testing.T) {
	body := []byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think\"}}]}\n\n")
	out := buildOutput("/v1/chat/completions", true, body)
	if !strings.Contains(string(out), `"reasoning_content":"think"`) {
		t.Errorf("应保留 reasoning_content，实得 %s", out)
	}
}

func TestReconstructAnthropicStream(t *testing.T) {
	body := []byte(strings.Join([]string{
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"calc"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"x\":2}"}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n"))
	out := buildOutput("/v1/messages", true, body)
	var msg struct {
		Role    string `json:"role"`
		Content []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			ID    string         `json:"id"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if msg.Role != "assistant" || len(msg.Content) != 2 {
		t.Fatalf("重建结构不符：%s", out)
	}
	if msg.Content[0].Type != "text" || msg.Content[0].Text != "Hi" {
		t.Errorf("text block 不符：%+v", msg.Content[0])
	}
	if msg.Content[1].Type != "tool_use" || msg.Content[1].ID != "tu_1" ||
		msg.Content[1].Name != "calc" || msg.Content[1].Input["x"] != float64(2) {
		t.Errorf("tool_use block 不符：%+v", msg.Content[1])
	}
}

func TestReconstructResponsesStreamPrefersCompleted(t *testing.T) {
	body := []byte(strings.Join([]string{
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"ignored"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_1","output":[{"type":"message"}]}}`,
		``,
	}, "\n"))
	out := buildOutput("/v1/responses", true, body)
	var resp map[string]any
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if resp["id"] != "resp_1" {
		t.Errorf("应取 response.completed 的完整对象，实得 %s", out)
	}
}

func TestReconstructResponsesStreamFallbackDeltas(t *testing.T) {
	body := []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello\"}\n\n")
	out := buildOutput("/v1/responses", true, body)
	if !strings.Contains(string(out), `"text":"Hello"`) {
		t.Errorf("无 completed 时应拼 output_text.delta，实得 %s", out)
	}
}

func TestBuildOutputEmpty(t *testing.T) {
	if out := buildOutput("/v1/chat/completions", true, nil); out != nil {
		t.Errorf("空正文应返回 nil，实得 %s", out)
	}
}
