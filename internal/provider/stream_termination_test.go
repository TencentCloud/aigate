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

package provider_test

// 本文件覆盖 provider 流式读取的终止语义：上游写出终态事件后保持连接不关闭，
// provider 必须立即成功返回并保留累计 usage，而不是把记账/客户端终态绑在上游 EOF 上。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/provider"
)

// startHoldOpenSSEUpstream 启动一个写出 chunks 后保持连接不关闭的 SSE mock 上游。
// 测试清理时先放行 handler 再关闭 server，避免 httptest.Server.Close 卡住。
func startHoldOpenSSEUpstream(t *testing.T, chunks []string) *httptest.Server {
	t.Helper()
	allowPrivateForTest(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for _, chunk := range chunks {
			_, _ = w.Write([]byte(chunk))
			if flusher != nil {
				flusher.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv
}

// TestAnthropicProviderStreamStopsAtMessageStop 覆盖 Anthropic provider 转换流：
// 收到 message_stop 后立即成功返回并保留 usage，不等上游关闭连接。
func TestAnthropicProviderStreamStopsAtMessageStop(t *testing.T) {
	srv := startHoldOpenSSEUpstream(t, []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\"," +
			"\"usage\":{\"input_tokens\":3}}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\"," +
			"\"text\":\"hello\"}}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}," +
			"\"usage\":{\"output_tokens\":2}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	p := &provider.AnthropicProvider{}
	result, status, err := p.ChatCompletionStream(ctx, "sk", srv.URL, "claude",
		[]byte(`{"messages":[{"role":"user","content":"hi"}]}`), rec, rec, nil)
	if err != nil {
		t.Fatalf("ChatCompletionStream error = %v, want immediate success after message_stop", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if result == nil || result.Usage == nil {
		t.Fatalf("result = %#v, want usage preserved", result)
	}
	if result.Usage.PromptTokens != 3 || result.Usage.CompletionTokens != 2 {
		t.Fatalf("usage = %+v, want prompt 3 / completion 2", result.Usage)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"content":"hello"`) || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("stream missing content or [DONE]: %q", body)
	}
}

// TestResponsesProviderStreamStopsAtTerminal 覆盖 Responses provider 转换流：
// 收到 response.completed 后立即停止读取、补 [DONE] 并返回累计 usage。
func TestResponsesProviderStreamStopsAtTerminal(t *testing.T) {
	srv := startHoldOpenSSEUpstream(t, []string{
		"event: response.created\n" +
			`data: {"type":"response.created","response":{"id":"resp_abc","status":"in_progress"}}` + "\n\n",
		"event: response.output_text.delta\n" +
			`data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n",
		"event: response.completed\n" +
			`data: {"type":"response.completed","response":{"id":"resp_abc","status":"completed",` +
			`"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}` + "\n\n",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	p := &provider.OpenAIResponsesProvider{}
	result, status, err := p.ChatCompletionStream(ctx, "sk", srv.URL+"/v1", "gpt-5",
		[]byte(`{"messages":[{"role":"user","content":"hi"}]}`), rec, rec, nil)
	if err != nil {
		t.Fatalf("ChatCompletionStream error = %v, want immediate success after terminal event", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if result == nil || result.Usage == nil {
		t.Fatalf("result = %#v, want usage preserved", result)
	}
	if result.Usage.PromptTokens != 10 || result.Usage.CompletionTokens != 5 {
		t.Fatalf("usage = %+v, want prompt 10 / completion 5", result.Usage)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"content":"hi"`) || !strings.HasSuffix(strings.TrimSpace(body), "data: [DONE]") {
		t.Fatalf("stream missing content or terminal [DONE]: %q", body)
	}
}

// TestGeminiProviderStreamStopsAtFinishReason 覆盖 Gemini provider 流：
// 出现 finishReason 并写出 finish 分片后立即停止读取、补 [DONE] 并保留 usage。
func TestGeminiProviderStreamStopsAtFinishReason(t *testing.T) {
	srv := startHoldOpenSSEUpstream(t, []string{
		"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}}]," +
			"\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5,\"totalTokenCount\":15}}\n\n",
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"!\"}]},\"finishReason\":\"STOP\"}]," +
			"\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5,\"totalTokenCount\":15}}\n\n",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	p := &provider.GeminiProvider{}
	result, status, err := p.ChatCompletionStream(ctx, "sk", srv.URL+"/v1beta",
		"gemini-2.5-flash", []byte(`{"messages":[{"role":"user","content":"hi"}]}`), rec, rec, nil)
	if err != nil {
		t.Fatalf("ChatCompletionStream error = %v, want immediate success after finishReason", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if result == nil || result.Usage == nil {
		t.Fatalf("result = %#v, want usage preserved", result)
	}
	if result.Usage.PromptTokens != 10 || result.Usage.CompletionTokens != 5 {
		t.Fatalf("usage = %+v, want prompt 10 / completion 5", result.Usage)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"content":"hi"`) || !strings.Contains(body, `"finish_reason":"stop"`) ||
		!strings.HasSuffix(strings.TrimSpace(body), "data: [DONE]") {
		t.Fatalf("stream missing content/finish/[DONE]: %s", body)
	}
}
