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

// 本文件回归 Responses 流式收尾的三条约束：
//  1. messages 路线在上游产出内容前反复断流时，重试次数必须受 max_retries 约束；
//  2. 终态事件写出后客户端立即取消请求，对话状态仍须落库（conversion / passthrough / messages）；
//  3. 上游读错误原文（可能含上游地址）不得进入 response.failed，只允许留在服务端日志。

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/model"
)

// TestResponsesMessagesRoute_EmptyStreamRetryIsBounded 覆盖消息路线在产出前反复空流：
// 上游调用次数有界，且耗尽重试后返回 response.failed 终态。
func TestResponsesMessagesRoute_EmptyStreamRetryIsBounded(t *testing.T) {
	var calls atomic.Int32
	e := newEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	})
	m := mustCreateProviderModel(t, e.store, withCompat(
		newAnthropicProviderModel("claude-empty", e.upstream.URL),
		compatJSON(t, model.CompatOptions{
			ResponsesRoute: model.ResponsesRouteMessages,
			MaxRetries:     1,
		})))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-empty","stream":true,"input":"empty stream"}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readStreamBody(t, resp)
	if got := calls.Load(); got != 2 {
		t.Fatalf("上游调用次数 = %d，期望 2（首次 + max_retries=1 次重试）", got)
	}
	types := sseEventTypes(t, stream)
	if len(types) == 0 || types[len(types)-1] != "response.failed" {
		t.Fatalf("事件序列 = %v，期望以 response.failed 收尾: %s", types, stream)
	}
}

// cancelOnTerminalWriter 在终态事件写出时立即取消请求 ctx，模拟客户端收到终态后断开。
type cancelOnTerminalWriter struct {
	http.ResponseWriter
	cancel context.CancelFunc
}

func (w *cancelOnTerminalWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if bytes.Contains(p, []byte(`"type":"response.completed"`)) ||
		bytes.Contains(p, []byte(`"type":"response.failed"`)) ||
		bytes.Contains(p, []byte(`"type":"response.incomplete"`)) {
		w.cancel()
	}
	return n, err
}

func (w *cancelOnTerminalWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// cancelAfterTerminal 在终端事件写到客户端后取消请求 ctx，验证落库不依赖请求上下文。
func cancelAfterTerminal() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			next.ServeHTTP(&cancelOnTerminalWriter{ResponseWriter: w, cancel: cancel}, r.WithContext(ctx))
		})
	}
}

// TestResponseState_TerminalPersistsAfterClientCancel 覆盖三条流式路线：
// 终态写出后请求 ctx 被取消，响应状态行仍须成功写入。
func TestResponseState_TerminalPersistsAfterClientCancel(t *testing.T) {
	routes := []struct {
		name    string
		respond func(http.ResponseWriter, *http.Request)
		model   func(*env) *model.AIModel
		body    string
	}{
		{
			name:    "chat_conversion",
			respond: respondChatSSE(),
			model: func(e *env) *model.AIModel {
				return newProviderModel("mock-a", e.upstream.URL)
			},
			body: `{"model":"mock-a","stream":true,"input":"persist after cancel"}`,
		},
		{
			name:    "responses_passthrough",
			respond: respondSSE([]string{responsesSSEStream}),
			model: func(e *env) *model.AIModel {
				return newResponsesProviderModel("mock-responses", e.upstream.URL)
			},
			body: `{"model":"mock-responses","stream":true,"input":"persist after cancel"}`,
		},
		{
			name:    "messages_route",
			respond: respondSSE(claudeTextStream),
			model: func(e *env) *model.AIModel {
				return newMessagesRouteModel("claude-x", e.upstream.URL)
			},
			body: `{"model":"claude-x","stream":true,"input":"persist after cancel"}`,
		},
	}
	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, tc.respond, cancelAfterTerminal())
			m := mustCreateProviderModel(t, e.store, tc.model(e))
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token, tc.body)
			assertStatus(t, resp, http.StatusOK)
			_ = readStreamBody(t, resp)

			rows := waitStoredResponses(t, e, 1)
			if len(rows) != 1 {
				t.Fatalf("response_states 行数 = %d，期望 1", len(rows))
			}
			if rows[0].Status != model.ResponseStateStatusCompleted {
				t.Fatalf("status = %q，期望 %q", rows[0].Status, model.ResponseStateStatusCompleted)
			}
		})
	}
}

// startResettingSSEUpstream 启动一个返回一段 SSE 后以 RST 中断连接的上游。
// 中断产生的读错误原文会带上游连接地址，用于验证不会透传到客户端。
func startResettingSSEUpstream(t *testing.T, chunk string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen resetting upstream: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				br := bufio.NewReader(c)
				contentLength := 0
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					if line == "\r\n" {
						break
					}
					if v, ok := strings.CutPrefix(strings.ToLower(line), "content-length:"); ok {
						contentLength, _ = strconv.Atoi(strings.TrimSpace(v))
					}
				}
				if contentLength > 0 {
					if _, err := io.CopyN(io.Discard, br, int64(contentLength)); err != nil {
						return
					}
				}
				_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
				_, _ = fmt.Fprintf(c, "%x\r\n%s\r\n", len(chunk), chunk)
				time.Sleep(50 * time.Millisecond)
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.SetLinger(0)
				}
				_ = c.Close()
			}(conn)
		}
	}()
	return "http://" + ln.Addr().String()
}

// assertSanitizedReadFailure 断言 SSE 以 response.failed 收尾且只带固定原因文案。
func assertSanitizedReadFailure(t *testing.T, stream string) {
	t.Helper()
	types := sseEventTypes(t, stream)
	if len(types) == 0 || types[len(types)-1] != "response.failed" {
		t.Fatalf("事件序列 = %v，期望以 response.failed 收尾: %s", types, stream)
	}
	if !strings.Contains(stream, `"message":"upstream stream read error"`) {
		t.Fatalf("response.failed 缺少固定英文原因: %s", stream)
	}
	for _, leak := range []string{"127.0.0.1", "read tcp", "token too long"} {
		if strings.Contains(stream, leak) {
			t.Fatalf("response.failed 泄露了 %q: %s", leak, stream)
		}
	}
}

// TestResponsesStreamReadErrorNotLeaked 覆盖 conversion 与 messages 两条路线：
// 上游读错误原文含连接地址时，SSE response.failed 只暴露固定文案。
func TestResponsesStreamReadErrorNotLeaked(t *testing.T) {
	chatChunk := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[` +
		`{"index":0,"delta":{"role":"assistant","content":"partial"},"finish_reason":null}]}` + "\n\n"
	anthropicChunk := strings.Join(anthropicSSE(
		`{"type":"message_start","message":{"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
	), "")

	t.Run("chat_conversion", func(t *testing.T) {
		url := startResettingSSEUpstream(t, chatChunk)
		e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-leak", url))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		resp := e.postResponses(t, token, `{"model":"mock-leak","stream":true,"input":"leak check"}`)
		assertStatus(t, resp, http.StatusOK)
		assertSanitizedReadFailure(t, readStreamBody(t, resp))
	})

	t.Run("messages_route", func(t *testing.T) {
		url := startResettingSSEUpstream(t, anthropicChunk)
		e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
		m := mustCreateProviderModel(t, e.store, withCompat(
			newAnthropicProviderModel("claude-leak", url),
			compatJSON(t, model.CompatOptions{ResponsesRoute: model.ResponsesRouteMessages})))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		req := `{"model":"claude-leak","stream":true,"input":"leak check"}`
		resp := e.postResponses(t, token, req)
		assertStatus(t, resp, http.StatusOK)
		assertSanitizedReadFailure(t, readStreamBody(t, resp))
	})
}
