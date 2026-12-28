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

package agentgw_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/agentgw"
	"aigate/internal/model"
)

const (
	proxyTestToken   = "sk-proxy-test"
	proxyTestMaxBody = 8 << 20
)

// flushRecorder 是可并发观察 Flush 次数与响应体的最小 ResponseWriter。
type flushRecorder struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	body    strings.Builder
	flushes int
	flushed chan struct{}
}

// newFlushRecorder 创建一个记录 Flush 的 writer，并预置首条 Flush 通知通道。
func newFlushRecorder() *flushRecorder {
	return &flushRecorder{
		header:  make(http.Header),
		flushed: make(chan struct{}, 1),
	}
}

func (r *flushRecorder) Header() http.Header { return r.header }

func (r *flushRecorder) WriteHeader(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = code
	}
}

func (r *flushRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(p)
}

func (r *flushRecorder) Flush() {
	r.mu.Lock()
	r.flushes++
	r.mu.Unlock()
	select {
	case r.flushed <- struct{}{}:
	default:
	}
}

func (r *flushRecorder) flushCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.flushes
}

func (r *flushRecorder) statusCode() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *flushRecorder) bodyString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

// newProxyTestEnv 起一套隔离夹具：临时 SQLite、指向 handler 的 Agent、已授权密钥与注册了路由的 mux。
func newProxyTestEnv(t *testing.T, handler http.Handler) (*agentgw.Gateway, *model.Store, *model.Agent, *model.APIKey, *http.ServeMux) {
	t.Helper()
	allowCardTestLoopback(t)
	store := newCardTestStore(t)
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	agent := &model.Agent{
		Name:            "weather",
		Description:     "proxy test agent",
		CardURL:         upstream.URL,
		CardJSON:        gatewayTestCard,
		CardFetchedAt:   time.Now().UTC().Truncate(time.Millisecond),
		JSONRPCURL:      upstream.URL + "/rpc",
		ProtocolVersion: "1.0",
		AuthMode:        model.AgentAuthModeNone,
		TimeoutSeconds:  60,
		Enabled:         true,
	}
	if err := store.CreateAgent(context.Background(), agent); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	key := mustCreateGatewayTestKey(t, store, "proxy-key", proxyTestToken, nil)
	mustGrantGatewayTestAgent(t, store, key.ID, agent.ID)
	gw := agentgw.NewGateway(store)
	if err := gw.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := gw.Stop(ctx); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	mux := http.NewServeMux()
	gw.Register(mux)
	return gw, store, agent, key, mux
}

// proxyRPCRequest 构造一次带网关密钥的 POST /a2a/{name} 请求。
func proxyRPCRequest(body string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "http://gateway.example.test/a2a/weather", strings.NewReader(body))
	r.Header.Set("x-api-key", proxyTestToken)
	// 夹具卡片声明 1.0，A2A 1.0 §3.6.1 要求客户端每次请求都带 A2A-Version。
	r.Header.Set("A2A-Version", "1.0")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// serveProxyRPC 同步执行一次 RPC 请求并返回 recorder。
func serveProxyRPC(mux http.Handler, body string, headers map[string]string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, proxyRPCRequest(body, headers))
	return rec
}

// testRPCError 是网关 JSON-RPC 错误响应体。
type testRPCError struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// decodeTestRPCError 解析 JSON-RPC 错误响应。
func decodeTestRPCError(t *testing.T, body []byte) testRPCError {
	t.Helper()
	var out testRPCError
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode JSON-RPC error %q: %v", body, err)
	}
	return out
}

func TestRPCProxyForwardsBodyAndHeaders(t *testing.T) {
	const reqBody = `{ "jsonrpc" : "2.0", "id": "abc", "method": "message/send", "params": {"text":"hi"} }`
	const respBody = `{"jsonrpc":"2.0","id":"abc","result":{"ok":true}}`
	var gotBody string
	var gotHeader http.Header
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			t.Errorf("upstream path = %q, want /rpc", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		gotHeader = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, respBody)
	})
	gw, store, agent, _, mux := newProxyTestEnv(t, upstream)
	credID := mustCreateCardTestCredential(t, store, true,
		model.SecretItem{Key: "X-Upstream-Token", Value: "upstream-secret", Location: model.SecretLocationHeader})
	if _, err := store.UpdateAgent(context.Background(), agent.ID, map[string]any{
		"auth_mode":     model.AgentAuthModeCredential,
		"credential_id": credID,
	}); err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if err := gw.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}

	rec := serveProxyRPC(mux, reqBody, map[string]string{
		"Authorization": "Bearer caller-secret",
		"Accept":        "application/json",
		"A2A-Version":   "1.0",
		"Cookie":        "session=secret",
		"Content-Type":  "application/json",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != respBody {
		t.Errorf("响应体 = %q, want 原样 %q", rec.Body.String(), respBody)
	}
	if gotBody != reqBody {
		t.Errorf("上游收到的 body = %q, want 原样 %q", gotBody, reqBody)
	}
	for header, want := range map[string]string{
		"Content-Type":     "application/json",
		"Accept":           "application/json",
		"A2A-Version":      "1.0",
		"X-Upstream-Token": "upstream-secret",
	} {
		if got := gotHeader.Get(header); got != want {
			t.Errorf("上游收到的 %s = %q, want %q", header, got, want)
		}
	}
	for _, header := range []string{"Authorization", "Cookie", "X-Api-Key"} {
		if got := gotHeader.Get(header); got != "" {
			t.Errorf("上游不应收到调用方头 %s，实得 %q", header, got)
		}
	}
}

func TestRPCProxyStreamsSSE(t *testing.T) {
	release := make(chan struct{})
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: first\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-release
		_, _ = io.WriteString(w, "data: second\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)
	rec := newFlushRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, proxyRPCRequest(`{"jsonrpc":"2.0","id":1,"method":"stream"}`, nil))
	}()
	select {
	case <-rec.flushed:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("首条 SSE 事件未在上游结束前 Flush")
	}
	if body := rec.bodyString(); !strings.Contains(body, "data: first") || strings.Contains(body, "data: second") {
		close(release)
		t.Fatalf("Flush 时响应体 = %q, 应只含首条事件", body)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("请求未结束")
	}
	if rec.statusCode() != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.statusCode())
	}
	if got := rec.flushCount(); got < 2 {
		t.Errorf("Flush 次数 = %d, want >= 2", got)
	}
	if body := rec.bodyString(); !strings.Contains(body, "data: first") || !strings.Contains(body, "data: second") {
		t.Errorf("完整响应体 = %q, 缺少事件", body)
	}
	for header, want := range map[string]string{
		"Content-Type":      "text/event-stream",
		"Cache-Control":     "no-cache",
		"X-Accel-Buffering": "no",
	} {
		if got := rec.header.Get(header); got != want {
			t.Errorf("响应头 %s = %q, want %q", header, got, want)
		}
	}
}

func TestRPCProxyClientDisconnectCancelsUpstream(t *testing.T) {
	started := make(chan struct{})
	upstreamDone := make(chan struct{})
	stopUpstream := make(chan struct{})
	defer close(stopUpstream)
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(upstreamDone)
		case <-stopUpstream:
		}
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := proxyRPCRequest(`{"jsonrpc":"2.0","id":1,"method":"slow"}`, nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(httptest.NewRecorder(), req)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("上游未收到请求")
	}
	cancel()
	select {
	case <-upstreamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("客户端断开未取消上游请求")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("网关请求未结束")
	}
}

func TestRPCProxyRejectsInvalidEnvelope(t *testing.T) {
	var calls atomic.Int32
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)
	cases := []struct {
		name     string
		body     string
		wantCode int
		wantID   string
	}{
		{name: "非法 JSON", body: `{"jsonrpc":"2.0","id":`, wantCode: -32700, wantID: "null"},
		{name: "空 method", body: `{"jsonrpc":"2.0","id":"req-1","method":""}`, wantCode: -32600, wantID: `"req-1"`},
		{name: "jsonrpc 版本错误", body: `{"jsonrpc":"1.0","id":7,"method":"m"}`, wantCode: -32600, wantID: "7"},
		{name: "缺少 method", body: `{"jsonrpc":"2.0","id":2}`, wantCode: -32600, wantID: "2"},
		{name: "非对象", body: `[1,2]`, wantCode: -32600, wantID: "null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveProxyRPC(mux, tc.body, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
			got := decodeTestRPCError(t, rec.Body.Bytes())
			if got.Error.Code != tc.wantCode {
				t.Errorf("error.code = %d, want %d", got.Error.Code, tc.wantCode)
			}
			if got.JSONRPC != "2.0" {
				t.Errorf("jsonrpc = %q, want 2.0", got.JSONRPC)
			}
			if string(got.ID) != tc.wantID {
				t.Errorf("id = %s, want %s", got.ID, tc.wantID)
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("上游被调用 %d 次，want 0", got)
	}
}

func TestRPCProxyBodyTooLarge(t *testing.T) {
	var calls atomic.Int32
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)
	body := `{"jsonrpc":"2.0","id":1,"method":"big","params":"` + strings.Repeat("a", proxyTestMaxBody) + `"}`
	rec := serveProxyRPC(mux, body, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("上游被调用 %d 次，want 0", got)
	}
}

func TestRPCProxyUpstreamTimeout(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	})
	gw, store, agent, _, mux := newProxyTestEnv(t, upstream)
	if _, err := store.UpdateAgent(context.Background(), agent.ID, map[string]any{"timeout_seconds": 1}); err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if err := gw.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}
	start := time.Now()
	rec := serveProxyRPC(mux, `{"jsonrpc":"2.0","id":7,"method":"slow"}`, nil)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504 (body=%s)", rec.Code, rec.Body.String())
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Errorf("耗时 %v，未体现 timeout_seconds=1 的等待", elapsed)
	}
	got := decodeTestRPCError(t, rec.Body.Bytes())
	if got.Error.Code != -32603 {
		t.Errorf("error.code = %d, want -32603", got.Error.Code)
	}
	if string(got.ID) != "7" {
		t.Errorf("id = %s, want 7", got.ID)
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gw.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	var rows []model.AgentCall
	if err := store.UnscopedDB().Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query agent_calls: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("审计行数 = %d, want 1", len(rows))
	}
	if rows[0].ErrorKind != "upstream_timeout" || rows[0].StatusCode != http.StatusGatewayTimeout || !rows[0].IsError {
		t.Errorf("审计行 = %+v, want upstream_timeout/504", rows[0])
	}
	if rows[0].Method != "slow" {
		t.Errorf("审计 method = %q, want slow", rows[0].Method)
	}
}

// cancelOnDoneBody 首次 Read 时通知测试，随后阻塞到请求 ctx 取消并返回其错误。
type cancelOnDoneBody struct {
	ctx     context.Context
	started chan struct{}
	once    sync.Once
}

func (b *cancelOnDoneBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func TestRPCProxyBodyReadClientCanceled(t *testing.T) {
	gw, store, _, _, mux := newProxyTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("上游不应在请求体读取失败时被调用")
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &cancelOnDoneBody{ctx: ctx, started: make(chan struct{})}
	req := httptest.NewRequest(http.MethodPost, "http://gateway.example.test/a2a/weather", body).WithContext(ctx)
	req.Header.Set("x-api-key", proxyTestToken)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, req)
	}()
	select {
	case <-body.started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler 未开始读取请求体")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler 未在客户端取消后返回")
	}
	if rec.Body.Len() != 0 {
		t.Errorf("客户端已断开时不应写响应体，实际 = %q", rec.Body.String())
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := gw.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	var rows []model.AgentCall
	if err := store.UnscopedDB().Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query agent_calls: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("审计行数 = %d, want 1", len(rows))
	}
	if rows[0].ErrorKind != "client_canceled" || rows[0].StatusCode != 0 || !rows[0].IsError {
		t.Errorf("审计行 = %+v, want client_canceled/status_code=0", rows[0])
	}
}

func TestRPCProxyRejectsCrossOriginRedirect(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer target.Close()
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/next", http.StatusFound)
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)

	rec := serveProxyRPC(mux, `{"jsonrpc":"2.0","id":1,"method":"message/send"}`, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeTestRPCError(t, rec.Body.Bytes())
	if got.Error.Code != -32603 {
		t.Errorf("error.code = %d, want -32603", got.Error.Code)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("cross-origin redirect target hit %d times, want 0", n)
	}
}

func TestRPCProxyRejectsSSRFUpstream(t *testing.T) {
	gw, store, agent, _, mux := newProxyTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("SSRF upstream must not be contacted")
	}))
	if _, err := store.UpdateAgent(context.Background(), agent.ID, map[string]any{
		"jsonrpc_url": "http://169.254.169.254/latest/meta-data/",
	}); err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if err := gw.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}

	rec := serveProxyRPC(mux, `{"jsonrpc":"2.0","id":9,"method":"message/send"}`, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeTestRPCError(t, rec.Body.Bytes())
	if got.Error.Code != -32603 {
		t.Errorf("error.code = %d, want -32603", got.Error.Code)
	}
	if string(got.ID) != "9" {
		t.Errorf("id = %s, want 9", got.ID)
	}
}

func TestRPCProxyUpstreamUnreachable(t *testing.T) {
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()

	gw, store, agent, _, mux := newProxyTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unreachable upstream handler should not run")
	}))
	if _, err := store.UpdateAgent(context.Background(), agent.ID, map[string]any{
		"jsonrpc_url": closedURL + "/rpc",
	}); err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if err := gw.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}

	rec := serveProxyRPC(mux, `{"jsonrpc":"2.0","id":11,"method":"message/send"}`, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeTestRPCError(t, rec.Body.Bytes())
	if got.Error.Code != -32603 {
		t.Errorf("error.code = %d, want -32603", got.Error.Code)
	}
	if string(got.ID) != "11" {
		t.Errorf("id = %s, want 11", got.ID)
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gw.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	var rows []model.AgentCall
	if err := store.UnscopedDB().Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query agent_calls: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("审计行数 = %d, want 1", len(rows))
	}
	if rows[0].ErrorKind != "upstream_unreachable" || rows[0].StatusCode != http.StatusBadGateway || !rows[0].IsError {
		t.Errorf("审计行 = %+v, want upstream_unreachable/502", rows[0])
	}
}

// TestRPCProxyVersionNegotiation 覆盖 A2A 1.0 §3.6.2 的服务端版本协商：
// 空值按 0.3 解释，不匹配接口声明时返回 VersionNotSupportedError(-32009)，
// patch 段不参与协商。
func TestRPCProxyVersionNegotiation(t *testing.T) {
	var calls atomic.Int64
	var gotVersion string
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotVersion = r.Header.Get("A2A-Version")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)
	const body = `{"jsonrpc":"2.0","id":1,"method":"message/send"}`

	cases := []struct {
		name        string
		version     string
		wantStatus  int
		wantErrCode int
	}{
		{name: "空头按 0.3 解释并拒绝 1.0 接口", version: "", wantStatus: http.StatusBadRequest, wantErrCode: -32009},
		{name: "显式 0.3 被拒绝", version: "0.3", wantStatus: http.StatusBadRequest, wantErrCode: -32009},
		{name: "其它次版本被拒绝", version: "1.4", wantStatus: http.StatusBadRequest, wantErrCode: -32009},
		{name: "patch 段忽略后放行", version: "1.0.7", wantStatus: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			gotVersion = ""
			r := proxyRPCRequest(body, nil)
			if tc.version == "" {
				r.Header.Del("A2A-Version")
			} else {
				r.Header.Set("A2A-Version", tc.version)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantErrCode != 0 {
				got := decodeTestRPCError(t, rec.Body.Bytes())
				if got.JSONRPC != "2.0" || got.Error.Code != tc.wantErrCode {
					t.Errorf("错误体 = %+v, want jsonrpc 2.0 / code %d", got, tc.wantErrCode)
				}
				if calls.Load() != 0 {
					t.Error("版本不匹配时不应转发到上游")
				}
				return
			}
			if calls.Load() != 1 {
				t.Fatalf("上游调用次数 = %d, want 1", calls.Load())
			}
			if gotVersion != "1.0" {
				t.Errorf("上游收到 A2A-Version = %q, want 规范化后的 1.0", gotVersion)
			}
		})
	}
}

// TestRPCProxyForwardsA2AServiceParameters 覆盖 A2A 1.0 §9.2：
// 全部 A2A-* service parameters 必须以 HTTP 头透传给上游。
func TestRPCProxyForwardsA2AServiceParameters(t *testing.T) {
	var gotHeader http.Header
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})
	_, _, _, _, mux := newProxyTestEnv(t, upstream)
	rec := serveProxyRPC(mux, `{"jsonrpc":"2.0","id":1,"method":"message/send"}`, map[string]string{
		"A2A-Extensions": "https://example.test/ext/v1,https://example.test/ext/v2",
		"X-Custom":       "must-not-leak",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := gotHeader.Get("A2A-Extensions"); got != "https://example.test/ext/v1,https://example.test/ext/v2" {
		t.Errorf("上游收到 A2A-Extensions = %q", got)
	}
	if got := gotHeader.Get("A2A-Version"); got != "1.0" {
		t.Errorf("上游收到 A2A-Version = %q, want 1.0", got)
	}
	if got := gotHeader.Get("X-Custom"); got != "" {
		t.Errorf("非 A2A 头不应透传: %q", got)
	}
}

// TestRPCProxyAuthErrorsUseJSONRPC 覆盖 A2A 0.3 §8 / 1.0 §9.5 与 §7.4：
// RPC 端点的鉴权错误必须是 JSON-RPC 错误对象，401 附 Bearer 认证挑战。
func TestRPCProxyAuthErrorsUseJSONRPC(t *testing.T) {
	_, store, _, _, mux := newProxyTestEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("鉴权失败不应转发到上游")
	}))
	_ = mustCreateGatewayTestKey(t, store, "rpc-ungranted", "sk-rpc-ungranted", nil)

	const body = `{"jsonrpc":"2.0","id":42,"method":"message/send"}`
	cases := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		wantMsg    string
	}{
		{name: "缺少密钥", headers: map[string]string{"x-api-key": ""}, wantStatus: http.StatusUnauthorized, wantMsg: "missing API key"},
		{name: "密钥未授权", headers: map[string]string{"x-api-key": "sk-rpc-ungranted"}, wantStatus: http.StatusForbidden, wantMsg: "agent is not available to this key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := proxyRPCRequest(body, nil)
			for k, v := range tc.headers {
				if v == "" {
					r.Header.Del(k)
				} else {
					r.Header.Set(k, v)
				}
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			got := decodeTestRPCError(t, rec.Body.Bytes())
			if got.JSONRPC != "2.0" || string(got.ID) != "null" || got.Error.Code != -32010 {
				t.Errorf("错误体 = %+v, want JSON-RPC 2.0 / id null / code -32010", got)
			}
			if got.Error.Message != tc.wantMsg {
				t.Errorf("error.message = %q, want %q", got.Error.Message, tc.wantMsg)
			}
			if tc.wantStatus == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("401 缺少 Bearer 认证挑战: %q", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}
