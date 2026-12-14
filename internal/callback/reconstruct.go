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

// 本文件把客户端实际收到的响应重建为 Langfuse 的 output：
//   - 非流式 chat 取 choices[0].message，其它入口保留完整 JSON；
//   - 流式按 path 解析 SSE 原始帧，重建 assistant 消息（文本 + 工具调用）；
//   - 解析失败返回 nil，事件仍按 usage/metadata 投递。

import (
	"bytes"
	"encoding/json"
	"strings"
)

// buildOutput 按入口与流式标记重建响应正文。
func buildOutput(path string, stream bool, body []byte) []byte {
	if len(body) == 0 {
		return nil
	}
	if !stream {
		return nonStreamOutput(path, body)
	}
	switch path {
	case "/v1/chat/completions":
		return reconstructChatStream(body)
	case "/v1/messages":
		return reconstructAnthropicStream(body)
	case "/v1/responses":
		return reconstructResponsesStream(body)
	default:
		return nonStreamOutput(path, body)
	}
}

// nonStreamOutput 处理非流式响应：chat 取首条 message，其余入口保留完整 JSON。
func nonStreamOutput(path string, body []byte) []byte {
	if path != "/v1/chat/completions" {
		if json.Valid(body) {
			return body
		}
		return nil
	}
	var v struct {
		Choices []struct {
			Message json.RawMessage `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &v) != nil || len(v.Choices) == 0 || len(v.Choices[0].Message) == 0 {
		if json.Valid(body) {
			return body
		}
		return nil
	}
	return v.Choices[0].Message
}

// sseDataLines 提取 SSE 中的 data 负载（兼容 \r\n 行尾）。
func sseDataLines(body []byte) [][]byte {
	var out [][]byte
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		if bytes.HasPrefix(line, []byte("data: ")) {
			out = append(out, bytes.TrimSpace(line[len("data: "):]))
		}
	}
	return out
}

// chatToolCall 累积单个工具调用的分片。
type chatToolCall struct {
	id, name string
	args     strings.Builder
}

// reconstructChatStream 把 OpenAI chat 分片重建为 assistant 消息。
func reconstructChatStream(body []byte) []byte {
	var content, reasoning strings.Builder
	calls := map[int]*chatToolCall{}
	var order []int

	for _, data := range sseDataLines(body) {
		if string(data) == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal(data, &chunk) != nil {
			continue
		}
		for _, ch := range chunk.Choices {
			content.WriteString(ch.Delta.Content)
			reasoning.WriteString(ch.Delta.ReasoningContent)
			for _, tc := range ch.Delta.ToolCalls {
				t := calls[tc.Index]
				if t == nil {
					t = &chatToolCall{}
					calls[tc.Index] = t
					order = append(order, tc.Index)
				}
				if tc.ID != "" {
					t.id = tc.ID
				}
				if tc.Function.Name != "" {
					t.name = tc.Function.Name
				}
				t.args.WriteString(tc.Function.Arguments)
			}
		}
	}

	msg := map[string]any{"role": "assistant", "content": content.String()}
	if reasoning.Len() > 0 {
		msg["reasoning_content"] = reasoning.String()
	}
	if len(order) > 0 {
		toolCalls := make([]any, 0, len(order))
		for _, i := range order {
			t := calls[i]
			toolCalls = append(toolCalls, map[string]any{
				"id":   t.id,
				"type": "function",
				"function": map[string]any{
					"name":      t.name,
					"arguments": t.args.String(),
				},
			})
		}
		msg["tool_calls"] = toolCalls
	}
	out, err := json.Marshal(msg)
	if err != nil {
		return nil
	}
	return out
}

// anthropicBlock 累积 Anthropic 内容块（text 或 tool_use）。
type anthropicBlock struct {
	kind, id, name string
	text           strings.Builder
	partialJSON    strings.Builder
}

// reconstructAnthropicStream 把 Anthropic SSE 事件重建为 assistant 消息。
func reconstructAnthropicStream(body []byte) []byte {
	var blocks []*anthropicBlock
	for _, data := range sseDataLines(body) {
		var ev struct {
			Type         string `json:"type"`
			ContentBlock struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
		}
		if json.Unmarshal(data, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "content_block_start":
			blocks = append(blocks, &anthropicBlock{
				kind: ev.ContentBlock.Type,
				id:   ev.ContentBlock.ID,
				name: ev.ContentBlock.Name,
			})
		case "content_block_delta":
			if len(blocks) == 0 {
				continue
			}
			cur := blocks[len(blocks)-1]
			switch ev.Delta.Type {
			case "text_delta":
				cur.text.WriteString(ev.Delta.Text)
			case "input_json_delta":
				cur.partialJSON.WriteString(ev.Delta.PartialJSON)
			}
		}
	}

	content := make([]any, 0, len(blocks))
	for _, b := range blocks {
		switch b.kind {
		case "text":
			if b.text.Len() == 0 {
				continue
			}
			content = append(content, map[string]any{"type": "text", "text": b.text.String()})
		case "tool_use":
			var input any = map[string]any{}
			if b.partialJSON.Len() > 0 {
				if json.Unmarshal([]byte(b.partialJSON.String()), &input) != nil {
					input = b.partialJSON.String()
				}
			}
			content = append(content, map[string]any{
				"type": "tool_use", "id": b.id, "name": b.name, "input": input,
			})
		}
	}
	out, err := json.Marshal(map[string]any{"role": "assistant", "content": content})
	if err != nil {
		return nil
	}
	return out
}

// reconstructResponsesStream 优先取 response.completed 的完整对象；缺失时拼文本增量。
func reconstructResponsesStream(body []byte) []byte {
	var deltas strings.Builder
	for _, data := range sseDataLines(body) {
		var ev struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal(data, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "response.completed":
			if len(ev.Response) > 0 && json.Valid(ev.Response) {
				return ev.Response
			}
		case "response.output_text.delta":
			deltas.WriteString(ev.Delta)
		}
	}
	if deltas.Len() == 0 {
		return nil
	}
	out, err := json.Marshal(map[string]any{
		"output": []any{map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "output_text", "text": deltas.String()},
			},
		}},
	})
	if err != nil {
		return nil
	}
	return out
}
