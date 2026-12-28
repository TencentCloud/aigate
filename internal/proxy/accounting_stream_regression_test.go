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

// 本文件覆盖流式终止与记账的两类回归：
//   - 上游在终态事件后保持连接不关闭时，各流式路线仍能及时向客户端交付终态并落 non-zero usage；
//   - chat 流已写出内容后上游出错仍必须记账，不因 defer 兜底把成功终态无记账释放。

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// respondSSEHold 写出 chunks 后保持连接，直到请求 ctx 结束或 release 关闭。
func respondSSEHold(chunks []string, release <-chan struct{}) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}
}

// TestStreamRoutesDeliverTerminalWhenUpstreamHoldsOpen 覆盖所有行内流式路线：
// 上游写终态后不关连接，客户端仍收到终态且 usage ledger 非零，不超时/不死锁。
func TestStreamRoutesDeliverTerminalWhenUpstreamHoldsOpen(t *testing.T) {
	routes := []struct {
		name     string
		endpoint string // chat / messages / responses
		chunks   []string
		model    func(*env) *model.AIModel
		modelID  string
		body     func(string) string
		terminal string
	}{
		{
			name:     "anthropic_provider_to_chat_conversion",
			endpoint: "chat",
			chunks:   anthropicSSEChunks,
			model:    func(e *env) *model.AIModel { return newAnthropicProviderModel("mock-a", e.upstream.URL) },
			modelID:  "mock-a",
			body: func(id string) string {
				return `{"model":"` + id + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
			},
			terminal: "data: [DONE]",
		},
		{
			name:     "anthropic_provider_to_responses_conversion",
			endpoint: "responses",
			chunks:   anthropicSSEChunks,
			model:    func(e *env) *model.AIModel { return newAnthropicProviderModel("mock-a", e.upstream.URL) },
			modelID:  "mock-a",
			body:     func(id string) string { return `{"model":"` + id + `","stream":true,"input":"hi"}` },
			terminal: "response.completed",
		},
		{
			name:     "messages_passthrough",
			endpoint: "messages",
			chunks:   anthropicSSEChunks,
			model:    func(e *env) *model.AIModel { return newAnthropicProviderModel("mock-a", e.upstream.URL) },
			modelID:  "mock-a",
			body: func(id string) string {
				return `{"model":"` + id + `","stream":true,"max_tokens":64,` +
					`"messages":[{"role":"user","content":"hi"}]}`
			},
			terminal: "message_stop",
		},
		{
			name:     "responses_passthrough",
			endpoint: "responses",
			chunks:   []string{responsesSSEStream},
			model: func(e *env) *model.AIModel {
				return newResponsesProviderModel("mock-responses", e.upstream.URL)
			},
			modelID:  "mock-responses",
			body:     func(id string) string { return `{"model":"` + id + `","stream":true,"input":"hi"}` },
			terminal: "response.completed",
		},
		{
			name:     "responses_to_messages_route",
			endpoint: "responses",
			chunks:   claudeTextStream,
			model:    func(e *env) *model.AIModel { return newMessagesRouteModel("mock-msg", e.upstream.URL) },
			modelID:  "mock-msg",
			body:     func(id string) string { return `{"model":"` + id + `","stream":true,"input":"hi"}` },
			terminal: "response.completed",
		},
	}

	for _, route := range routes {
		route := route
		t.Run(route.name, func(t *testing.T) {
			release := make(chan struct{})
			e := newEnv(t, respondSSEHold(route.chunks, release))
			t.Cleanup(func() { close(release) })
			e.client.Timeout = 5 * time.Second

			m := mustCreateProviderModel(t, e.store, route.model(e))
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
			var resp *http.Response
			switch route.endpoint {
			case "chat":
				resp = e.postChat(t, token, route.body(route.modelID), nil)
			case "messages":
				resp = e.postMessagesAPIKey(t, token, route.body(route.modelID))
			default:
				resp = e.postResponses(t, token, route.body(route.modelID))
			}
			assertStatus(t, resp, http.StatusOK)
			body := readBody(t, resp)
			if !strings.Contains(body, route.terminal) {
				t.Fatalf("client stream missing terminal %q while upstream holds open:\n%s", route.terminal, body)
			}
			row := responsesLatestUsage(t, e)
			if row.PromptTokens+row.CompletionTokens == 0 {
				t.Fatalf("usage row = %+v, want non-zero tokens", row)
			}
		})
	}
}

// TestChatStreamPostOutputErrorStillAccounts 覆盖 chat 流已写出内容后上游读错误：
// 必须按失败状态记账（usage 非零），且不会泄漏未记账的成功终态。
func TestChatStreamPostOutputErrorStillAccounts(t *testing.T) {
	const (
		chunk1 = `data: {"id":"chatcmpl-x","object":"chat.completion.chunk","choices":[` +
			`{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}` + "\n\n"
		chunk2 = `data: {"id":"chatcmpl-x","object":"chat.completion.chunk","choices":[],` +
			`"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}` + "\n\n"
	)
	total := len(chunk1) + len(chunk2)
	e := newEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Content-Length 大于实际写出：写完内容后连接断开触发 unexpected EOF。
		w.Header().Set("Content-Length", strconv.Itoa(total+1024))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, chunk1)
		_, _ = io.WriteString(w, chunk2)
	})
	e.client.Timeout = 5 * time.Second
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postChat(t, token,
		`{"model":"mock-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`, nil)
	assertStatus(t, resp, http.StatusOK)
	body := readBody(t, resp)
	if strings.Contains(body, "[DONE]") {
		t.Fatalf("post-output error must not leak [DONE]:\n%s", body)
	}
	if !strings.Contains(body, "partial") {
		t.Fatalf("content written before error must reach client:\n%s", body)
	}
	row := responsesLatestUsage(t, e)
	if row.StatusCode != http.StatusBadGateway {
		t.Fatalf("usage status = %d, want 502", row.StatusCode)
	}
	if row.PromptTokens != 4 || row.CompletionTokens != 2 || row.TotalTokens != 6 {
		t.Fatalf("usage tokens = %+v, want 4/2/6", row)
	}
}
