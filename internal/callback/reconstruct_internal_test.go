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

func TestReconstructResponsesStreamRecognizesTerminalEvents(t *testing.T) {
	for _, terminal := range []string{"response.incomplete", "response.failed"} {
		t.Run(terminal, func(t *testing.T) {
			body := []byte(strings.Join([]string{
				`event: response.output_text.delta`,
				`data: {"type":"response.output_text.delta","delta":"truncated"}`,
				``,
				`event: ` + terminal,
				`data: {"type":"` + terminal + `","response":{"id":"resp_term","status":"incomplete",` +
					`"output":[{"type":"function_call","call_id":"call_1","name":"alpha","arguments":"{\"a\":1}"}],` +
					`"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}}`,
				``,
			}, "\n"))
			out := buildOutput("/v1/responses", true, body)
			var resp struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Output []struct {
					Type      string `json:"type"`
					CallID    string `json:"call_id"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"output"`
				Usage struct {
					TotalTokens int `json:"total_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(out, &resp); err != nil {
				t.Fatalf("output 不是 JSON：%v (%s)", err, out)
			}
			if resp.ID != "resp_term" || resp.Status != "incomplete" {
				t.Fatalf("应取 %s 的完整终态对象，实得 %s", terminal, out)
			}
			if len(resp.Output) != 1 || resp.Output[0].Type != "function_call" ||
				resp.Output[0].CallID != "call_1" || resp.Output[0].Arguments != `{"a":1}` {
				t.Errorf("%s 重建后丢失工具调用：%s", terminal, out)
			}
			if resp.Usage.TotalTokens != 10 {
				t.Errorf("%s 重建后丢失 usage：%s", terminal, out)
			}
		})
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

func TestNonStreamChatNullMessageFallsBack(t *testing.T) {
	body := []byte(`{"choices":[{"message":null}]}`)
	if out := buildOutput("/v1/chat/completions", false, body); string(out) != string(body) {
		t.Errorf("message 为 null 时应回退整个响应体，实得 %s", out)
	}
}

func TestStreamedJSONErrorBodyKeptAsOutput(t *testing.T) {
	body := []byte(`{"error":{"message":"boom"}}`)
	for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"} {
		if out := buildOutput(path, true, body); string(out) != string(body) {
			t.Errorf("%s 流式错误体应原样作为 output，实得 %s", path, out)
		}
	}
}

func TestReconstructStreamWithoutFramesReturnsNil(t *testing.T) {
	body := []byte("data: not-json\n\n")
	if out := buildOutput("/v1/chat/completions", true, body); out != nil {
		t.Errorf("chat 无可解析帧应返回 nil，实得 %s", out)
	}
	if out := buildOutput("/v1/messages", true, body); out != nil {
		t.Errorf("messages 无可识别事件应返回 nil，实得 %s", out)
	}
}

func TestReconstructChatStreamCRLFAndIgnoresOtherLines(t *testing.T) {
	body := []byte(strings.Join([]string{
		`event: message`,
		`: keep-alive`,
		`data: {"choices":[{"index":0,"delta":{"content":"He"}}]}`,
		`data: {"choices":[{"index":0,"delta":{"content":"llo"}}]}`,
		`data: [DONE]`,
	}, "\r\n") + "\r\n")
	out := buildOutput("/v1/chat/completions", true, body)
	var msg struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if msg.Content != "Hello" {
		t.Errorf("content = %q，want Hello", msg.Content)
	}
}

func TestReconstructChatStreamWithoutDone(t *testing.T) {
	body := []byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hi\"}}]}\n\n")
	out := buildOutput("/v1/chat/completions", true, body)
	if !strings.Contains(string(out), `"content":"Hi"`) {
		t.Errorf("无 [DONE] 的流应仍能拼出内容，实得 %s", out)
	}
}

func TestReconstructChatStreamInterleavedToolCalls(t *testing.T) {
	body := []byte(strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"beta","arguments":"{\"b\":"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"alpha","arguments":"{\"a\":"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"2}"}}]}}]}`,
		``,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n"))
	out := buildOutput("/v1/chat/completions", true, body)
	var msg struct {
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
	if len(msg.ToolCalls) != 2 {
		t.Fatalf("应输出两条 tool_call，实得 %s", out)
	}
	if msg.ToolCalls[0].ID != "call_b" || msg.ToolCalls[0].Function.Name != "beta" ||
		msg.ToolCalls[0].Function.Arguments != `{"b":2}` {
		t.Errorf("首条应为先出现的 call_b，实得 %+v", msg.ToolCalls[0])
	}
	if msg.ToolCalls[1].ID != "call_a" || msg.ToolCalls[1].Function.Name != "alpha" ||
		msg.ToolCalls[1].Function.Arguments != `{"a":1}` {
		t.Errorf("次条应为 call_a，实得 %+v", msg.ToolCalls[1])
	}
}

func TestReconstructChatStreamDataWithoutSpace(t *testing.T) {
	body := []byte("data:{\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hi\"}}]}\n\n")
	out := buildOutput("/v1/chat/completions", true, body)
	if !strings.Contains(string(out), `"content":"Hi"`) {
		t.Errorf("data: 后无空格也应解析，实得 %s", out)
	}
}

func TestReconstructAnthropicStreamInvalidToolInputKeptRaw(t *testing.T) {
	body := []byte(strings.Join([]string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tu_1","name":"calc"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":"}}`,
		``,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n"))
	out := buildOutput("/v1/messages", true, body)
	var msg struct {
		Content []struct {
			Input any `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if len(msg.Content) != 1 {
		t.Fatalf("应有一个 tool_use block，实得 %s", out)
	}
	if msg.Content[0].Input != `{"x":` {
		t.Errorf("非法 partial_json 应保留原始字符串，实得 %#v", msg.Content[0].Input)
	}
}

func TestReconstructChatStreamIgnoresNonZeroChoiceIndex(t *testing.T) {
	body := []byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"A\"}},{\"index\":1,\"delta\":{\"content\":\"B\"}}]}\n\n")
	out := buildOutput("/v1/chat/completions", true, body)
	var msg struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if msg.Content != "A" {
		t.Errorf("应只处理 index 0 的分片，content = %q，want A", msg.Content)
	}
}

func TestReconstructAnthropicStreamOutOfOrderDeltas(t *testing.T) {
	body := []byte(strings.Join([]string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		``,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"one"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"zero"}}`,
		``,
	}, "\n"))
	out := buildOutput("/v1/messages", true, body)
	var msg struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if len(msg.Content) != 2 {
		t.Fatalf("应有两个 text block，实得 %s", out)
	}
	if msg.Content[0].Text != "zero" || msg.Content[1].Text != "one" {
		t.Errorf("delta 应按 index 归属，输出顺序按 start，实得 %+v", msg.Content)
	}
}

func TestReconstructAnthropicStreamSeedText(t *testing.T) {
	body := []byte(strings.Join([]string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"seed"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"X"}}`,
		``,
	}, "\n"))
	out := buildOutput("/v1/messages", true, body)
	var msg struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(out, &msg); err != nil {
		t.Fatalf("output 不是 JSON：%v (%s)", err, out)
	}
	if len(msg.Content) != 1 || msg.Content[0].Text != "seedX" {
		t.Errorf("start 的初始文本应保留并拼接 delta，实得 %s", out)
	}
}
