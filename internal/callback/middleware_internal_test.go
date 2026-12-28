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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// captureSink 收集中间件提交的事件。
type captureSink struct {
	mu     sync.Mutex
	events []Event
}

func (s *captureSink) Submit(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *captureSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}

func (s *captureSink) last(t *testing.T) Event {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == 0 {
		t.Fatal("未收到事件")
	}
	return s.events[len(s.events)-1]
}

// TestRequestIDHeaderValue：头名是与 requestlog 共用的协议常量，改名会让两侧请求 ID 漂移。
func TestRequestIDHeaderValue(t *testing.T) {
	if RequestIDHeader != "X-AIGate-Request-Id" {
		t.Errorf("RequestIDHeader 应钉死为 X-AIGate-Request-Id，实得 %q", RequestIDHeader)
	}
}

func TestRerankPathNotCaptured(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{}`))
	if shouldCapture(req) {
		t.Fatal("/v1/rerank must not be captured by callbacks")
	}
}

func TestMiddlewareCapturesAndSubmits(t *testing.T) {
	sink := &captureSink{}
	var gotBody []byte
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		Observe(r.Context(), Facts{
			APIKeyID: 7, UserID: 3, GroupID: 1,
			ModelResolved: "ccr/gpt", Provider: "openai",
			Usage:      &Usage{PromptTokens: 3, CompletionTokens: 5, TotalTokens: 8},
			StatusCode: 200, LatencyMS: 42,
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()

	body := `{"model":"gpt","user":"u-1","messages":[{"role":"user","content":"hello"}]}`
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	if string(gotBody) != body {
		t.Errorf("handler 应读到完整 body，实得 %q", gotBody)
	}
	e := sink.last(t)
	if e.Path != "/v1/chat/completions" || e.ModelRequested != "gpt" || e.EndUser != "u-1" {
		t.Errorf("请求元信息不符：%+v", e)
	}
	if e.ModelResolved != "ccr/gpt" || e.Provider != "openai" || e.APIKeyID != 7 {
		t.Errorf("事实注入不符：%+v", e)
	}
	if e.Usage == nil || e.Usage.TotalTokens != 8 || e.Attempts != 1 {
		t.Errorf("usage/attempts 不符：%+v", e)
	}
	if !strings.Contains(string(e.Output), `"content":"hi"`) {
		t.Errorf("output 应取 choices[0].message，实得 %s", e.Output)
	}
	if len(e.ID) != 32 {
		t.Errorf("trace id 应为 32 hex，实得 %q", e.ID)
	}
	if e.RequestID != e.ID {
		t.Errorf("无客户端 trace 时 RequestID 应等于网关生成的 trace id，实得 %q vs %q", e.RequestID, e.ID)
	}
	if e.CompletionAt.IsZero() {
		t.Error("CompletionAt 应被记录")
	}
}

// TestMiddlewareRestoresOversizeRequestBody：采集只保留 1 MiB 前缀，但 handler 仍须读到完整 body，
// 这样数据面按自身上限判 413 的语义不受采集影响。
func TestMiddlewareRestoresOversizeRequestBody(t *testing.T) {
	sink := &captureSink{}
	body := strings.Repeat("x", MaxCapturedBodyBytes+256)
	var (
		gotLen  int
		readErr error
	)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		gotLen, readErr = len(b), err
		Observe(r.Context(), Facts{APIKeyID: 1})
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	if readErr != nil || gotLen != len(body) {
		t.Errorf("handler 应读到完整 body（%d 字节），实得 %d 字节 err=%v", len(body), gotLen, readErr)
	}
	e := sink.last(t)
	if !e.Truncated {
		t.Error("超限请求应标记 Truncated")
	}
	if len(e.Input) != MaxCapturedBodyBytes {
		t.Errorf("Input 应只保留 1 MiB 前缀，实得 %d", len(e.Input))
	}
}

func TestMiddlewareNoFactsNoEvent(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/messages", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	if sink.count() != 0 {
		t.Fatalf("未到记账点不应投递，实得 %d 条", sink.count())
	}
}

func TestMiddlewareNonCapturedPathPassthrough(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1})
		_, _ = w.Write([]byte("ok"))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	if sink.count() != 0 {
		t.Fatal("非推理入口不应采集")
	}
}

func TestMiddlewareReusesRequestIDAndTraceHeader(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1})
		_, _ = w.Write([]byte(`{}`))
	})
	// 外层模拟 requestlog 已设置请求 ID 响应头。
	outer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(RequestIDHeader, "preset-request-id")
		Middleware(inner, sink).ServeHTTP(w, r)
	})
	srv := httptest.NewServer(outer)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/responses", strings.NewReader(`{}`))
	req.Header.Set(TraceIDHeader, "client-trace-01")
	req.Header.Set(SessionIDHeader, "sess-9")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	if got := resp.Header.Get(RequestIDHeader); got != "preset-request-id" {
		t.Errorf("应复用已有请求 ID，实得 %q", got)
	}
	e := sink.last(t)
	if e.ID != "client-trace-01" || e.SessionID != "sess-9" {
		t.Errorf("trace/session 头未生效：%+v", e)
	}
	if e.RequestID != "preset-request-id" {
		t.Errorf("RequestID 应保持网关请求 id，不受客户端 trace 覆盖，实得 %q", e.RequestID)
	}
}

func TestMiddlewareInvalidTraceHeaderFallsBack(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1})
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(`{}`))
	req.Header.Set(TraceIDHeader, "bad trace id with spaces")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	e := sink.last(t)
	if len(e.ID) != 32 {
		t.Errorf("非法 trace id 应回退 32 hex，实得 %q", e.ID)
	}
}

func TestMiddlewareStreamFirstByteAndReconstruct(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{
			APIKeyID: 1, ModelResolved: "m",
			Usage: &Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3}, StatusCode: 200,
		})
		f := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"Hel\"}}]}\n\n"))
		f.Flush()
		time.Sleep(time.Millisecond)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\ndata: [DONE]\n\n"))
		f.Flush()
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()

	body := `{"model":"m","stream":true,"messages":[]}`
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	e := sink.last(t)
	if !e.Stream {
		t.Error("应标记 stream")
	}
	if !strings.Contains(string(e.Output), `"content":"Hello"`) {
		t.Errorf("流式 output 应重建为 Hello，实得 %s", e.Output)
	}
	if e.CompletionAt.IsZero() {
		t.Error("CompletionAt 应记录首字节时间")
	}
	if !e.CompletionAt.After(e.Start) || !e.CompletionAt.Before(e.End) {
		t.Errorf("CompletionAt 应严格位于 Start/End 之间：start=%v first=%v end=%v", e.Start, e.CompletionAt, e.End)
	}
}

func TestMiddlewareTruncatesOversizeResponse(t *testing.T) {
	sink := &captureSink{}
	big := strings.Repeat("a", MaxCapturedBodyBytes+128)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1})
		_, _ = w.Write([]byte(big))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	n, _ := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if n != int64(len(big)) {
		t.Errorf("客户端应收到完整响应 %d 字节，实得 %d", len(big), n)
	}
	e := sink.last(t)
	if !e.Truncated {
		t.Error("超限响应应标记 Truncated")
	}
	if len(e.Output) > MaxCapturedBodyBytes {
		t.Errorf("output 应受上限约束，实得 %d", len(e.Output))
	}
}

func TestMiddlewareErrorExtraction(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1, StatusCode: 429})
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	e := sink.last(t)
	if e.StatusCode != 429 || e.Error != "rate limited" {
		t.Errorf("状态/错误不符：%+v", e)
	}
}

// TestMiddlewareStreamDetectedFromContentType：超大且非法的请求体解析不出 stream，
// 但响应头是 text/event-stream 时仍须按流式重建 output。
func TestMiddlewareStreamDetectedFromContentType(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1, ModelResolved: "m"})
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: [DONE]\n\n"))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()

	body := strings.Repeat("x", MaxCapturedBodyBytes+256)
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	e := sink.last(t)
	if !e.Stream {
		t.Error("Content-Type 为 text/event-stream 时应标记 stream")
	}
	if !strings.Contains(string(e.Output), `"content":"Hi"`) {
		t.Errorf("流式 output 应重建成功，实得 %s", e.Output)
	}
}

// TestMiddlewareStatusCodeFallsBackToWriter：记账事实没有状态码时用客户端可见状态码。
func TestMiddlewareStatusCodeFallsBackToWriter(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1}) // StatusCode 为 0
		w.WriteHeader(http.StatusBadGateway)
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	e := sink.last(t)
	if e.StatusCode != http.StatusBadGateway {
		t.Errorf("facts 无状态码时应回退响应状态，实得 %d", e.StatusCode)
	}
	if e.Error != http.StatusText(http.StatusBadGateway) {
		t.Errorf("错误提取应使用同一状态码，实得 %q", e.Error)
	}
}

// TestMiddlewareClientStatusWinsOverFacts：客户端实际看到的状态码优先于记账事实。
// 若改回「facts 优先」，本用例的状态断言必须失败。
func TestMiddlewareClientStatusWinsOverFacts(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1, StatusCode: http.StatusInternalServerError})
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream connect failed"}}`))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	e := sink.last(t)
	if e.StatusCode != http.StatusBadGateway {
		t.Errorf("客户端可见状态码应优先，实得 %d", e.StatusCode)
	}
	if e.Error != "upstream connect failed" {
		t.Errorf("错误提取应基于客户端可见响应的正文，实得 %q", e.Error)
	}
}

// TestMiddlewareLatencyFallsBackToEdgeElapsed：记账事实没有耗时时用边缘耗时补齐。
func TestMiddlewareLatencyFallsBackToEdgeElapsed(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1}) // LatencyMS 为 0
		time.Sleep(2 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	e := sink.last(t)
	if e.LatencyMS <= 0 {
		t.Errorf("facts 无耗时时应回退边缘耗时，实得 %d", e.LatencyMS)
	}
}

// TestMiddlewareEndUserFallsBackToGatewayUser：请求体无 user 时用网关用户 ID。
func TestMiddlewareEndUserFallsBackToGatewayUser(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Observe(r.Context(), Facts{APIKeyID: 1, UserID: 3})
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m"}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()
	e := sink.last(t)
	if e.EndUser != "3" {
		t.Errorf("EndUser 应回退网关用户 ID，实得 %q", e.EndUser)
	}
}

// TestMiddlewareLateStreamFailureKeepsClientStatus：已输出部分 SSE 后上游中断时客户端看到 200，
// 记账点是 502；Event 必须同时保留客户端状态、记账点状态和非空错误文案。
func TestMiddlewareLateStreamFailureKeepsClientStatus(t *testing.T) {
	sink := &captureSink{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n"))
		Observe(r.Context(), Facts{APIKeyID: 1, StatusCode: http.StatusBadGateway, LatencyMS: 30})
	})
	srv := httptest.NewServer(Middleware(inner, sink))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	e := sink.last(t)
	if e.StatusCode != http.StatusOK {
		t.Errorf("客户端可见状态码应保持 200，实得 %d", e.StatusCode)
	}
	if e.BillingStatusCode != http.StatusBadGateway {
		t.Errorf("BillingStatusCode 应取记账点 502，实得 %d", e.BillingStatusCode)
	}
	if e.Error == "" {
		t.Error("记账点失败时应补错误文案，便于 Langfuse 标 ERROR")
	}
}

// TestClipKeepsUTF8Valid：n 落在多字节 rune 内部时须回退到该 rune 起点，
// 旧实现 s[:n] 会切出半个字符（既非精确结果也非合法 UTF-8）。
func TestClipKeepsUTF8Valid(t *testing.T) {
	// 70 个「中」（每 3 字节）共 210 字节 + 5 字节 ASCII：200 落在第 67 个「中」内部。
	s := strings.Repeat("中", 70) + "xxxxx"
	got := clip(s, 200)
	want := strings.Repeat("中", 66) // 198 字节
	if got != want {
		t.Errorf("clip(s,200) = %q（%d 字节），want %q（%d 字节）", got, len(got), want, len(want))
	}
	if !utf8.ValidString(got) {
		t.Errorf("clip 结果应为合法 UTF-8，实得 %q", got)
	}
	if clip("short", 200) != "short" {
		t.Error("未超限字符串应原样返回")
	}
}

// TestCaptureWriterInterfaceContract：包装器必须保留 Flusher/Unwrap 契约，Unwrap 返回原 writer。
func TestCaptureWriterInterfaceContract(t *testing.T) {
	under := httptest.NewRecorder()
	cw := &captureWriter{w: under, statusCode: http.StatusOK}

	var _ http.Flusher = cw
	var _ interface{ Unwrap() http.ResponseWriter } = cw

	if _, ok := any(cw).(http.Flusher); !ok {
		t.Fatal("captureWriter 应实现 http.Flusher")
	}
	u, ok := any(cw).(interface{ Unwrap() http.ResponseWriter })
	if !ok {
		t.Fatal("captureWriter 应实现 Unwrap")
	}
	if u.Unwrap() != under {
		t.Error("Unwrap 应返回底层 ResponseWriter")
	}
}

// TestCaptureWriterFlushImpliesStatusOK：未写头就 Flush 时，按 net/http 语义视为已发送 200。
func TestCaptureWriterFlushImpliesStatusOK(t *testing.T) {
	under := httptest.NewRecorder()
	cw := &captureWriter{w: under, statusCode: http.StatusOK}

	cw.Flush()

	if !cw.wroteHeader || cw.statusCode != http.StatusOK {
		t.Fatalf("Flush 应隐式完成 200 头，实得 wroteHeader=%v status=%d", cw.wroteHeader, cw.statusCode)
	}
	if under.Code != http.StatusOK {
		t.Errorf("底层应收到 200 头，实得 %d", under.Code)
	}
}
