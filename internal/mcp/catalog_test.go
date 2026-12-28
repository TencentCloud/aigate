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

// 工具目录的白盒测试：用同一 SDK 起真的 MCP 上游，验证 cursor 翻页、缓存键与并发上限。
package mcp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/model"
)

// catalogUpstream 是带 tools/list 计数与并发观测的 httptest 上游。
type catalogUpstream struct {
	url         string
	listCalls   atomic.Int64
	initCalls   atomic.Int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64
}

// startCatalogUpstream 起一台真实的 Streamable HTTP MCP 上游；delay 用于放大并发窗口。
func startCatalogUpstream(t *testing.T, sdkServer *mcp.Server, delay time.Duration) *catalogUpstream {
	t.Helper()
	up := &catalogUpstream{}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return sdkServer }, nil)
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream request: %v", err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		isList := bytes.Contains(body, []byte(`"method":"tools/list"`))
		isInit := bytes.Contains(body, []byte(`"method":"initialize"`))
		if isList {
			up.listCalls.Add(1)
		}
		if isInit {
			up.initCalls.Add(1)
		}
		// initialize 与 tools/list 都占用上游 fan-out 槽位，两者一起计入并发观测。
		if isList || isInit {
			cur := up.inFlight.Add(1)
			for {
				old := up.maxInFlight.Load()
				if cur <= old || up.maxInFlight.CompareAndSwap(old, cur) {
					break
				}
			}
			if delay > 0 {
				time.Sleep(delay)
			}
			defer up.inFlight.Add(-1)
		}
		handler.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(wrapped)
	t.Cleanup(srv.Close)
	up.url = srv.URL
	return up
}

// newPagedSDKUpstream 构造注册了若干工具、按 pageSize 分页、可声明 ttlMs 的上游服务端。
func newPagedSDKUpstream(names []string, pageSize, ttlMS int) *mcp.Server {
	opts := &mcp.ServerOptions{PageSize: pageSize}
	if ttlMS > 0 {
		opts.SetCacheable = func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.TTLMs = ttlMS }
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "catalog-upstream", Version: "v0.1.0"}, opts)
	for _, name := range names {
		mcp.AddTool(s, &mcp.Tool{Name: name},
			func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{}, nil, nil
			})
	}
	return s
}

// newCatalogServer 构造一台 none/credential 模式的服务器视图。
func newCatalogServer(id uint, name, url string, credID uint) *Server {
	srv := &Server{
		ID: id, Name: name, Prefix: name, Transport: "http", URL: url,
		AuthMode: "none", CustomHeaders: map[string]string{}, TimeoutSeconds: 60,
	}
	if credID > 0 {
		srv.AuthMode = "credential"
		srv.CredentialID = credID
	}
	return srv
}

func newCatalogScope(servers ...*Server) *Scope {
	return &Scope{KeyID: 42, UserID: 7, GroupID: 3, RequestID: "req-1", Servers: servers}
}

func catalogToolNames(tools []*mcp.Tool) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Name)
	}
	return out
}

// TestFetchCatalogFollowsUpstreamCursor 断言上游 cursor 分页被翻完，且缓存只存完整目录。
func TestFetchCatalogFollowsUpstreamCursor(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha", "beta", "gamma"}, 1, 0), 0)
	g := NewGateway(store)
	srv := newCatalogServer(7, "git", up.url, 0)
	scope := newCatalogScope(srv)

	entry, err := g.fetchCatalog(context.Background(), srv, scope)
	if err != nil {
		t.Fatalf("fetchCatalog: %v", err)
	}
	if got, want := catalogToolNames(entry.tools), []string{"alpha", "beta", "gamma"}; !slices.Equal(got, want) {
		t.Errorf("catalog tools = %v, want %v (all cursor pages)", got, want)
	}
	if got := up.listCalls.Load(); got != 3 {
		t.Errorf("upstream tools/list calls = %d, want 3 pages", got)
	}
	// 第二次命中网关缓存：不再发 tools/list，返回的仍是完整目录。
	entry2, err := g.fetchCatalog(context.Background(), srv, scope)
	if err != nil {
		t.Fatalf("fetchCatalog (cached): %v", err)
	}
	if got := catalogToolNames(entry2.tools); len(got) != 3 {
		t.Errorf("cached catalog tools = %v, want the full 3-tool catalog", got)
	}
	if got := up.listCalls.Load(); got != 3 {
		t.Errorf("upstream tools/list calls after cache hit = %d, want 3", got)
	}
}

// TestCatalogCacheKeyByCredential 断言同一 serverID 下不同凭据指纹各拉一次且目录不串。
func TestCatalogCacheKeyByCredential(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credA := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret-a", Location: model.SecretLocationHeader})
	credB := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret-b", Location: model.SecretLocationHeader})

	// 上游按注入的凭据头返回不同工具名；没有凭据指纹维度时第二次会命中第一次的目录。
	sdkServer := mcp.NewServer(&mcp.Implementation{Name: "credential-upstream", Version: "v0.1.0"}, nil)
	sdkServer.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/list" {
				return next(ctx, method, req)
			}
			value := "missing"
			if extra := req.GetExtra(); extra != nil {
				value = extra.Header.Get("X-Api-Key")
			}
			return &mcp.ListToolsResult{Tools: []*mcp.Tool{{Name: "tool-" + value}}}, nil
		}
	})
	up := startCatalogUpstream(t, sdkServer, 0)
	g := NewGateway(store)
	scope := newCatalogScope(newCatalogServer(7, "git", up.url, credA))

	srvA := newCatalogServer(7, "git", up.url, credA)
	entryA, err := g.fetchCatalog(context.Background(), srvA, scope)
	if err != nil {
		t.Fatalf("fetchCatalog (credential A): %v", err)
	}
	srvB := newCatalogServer(7, "git", up.url, credB)
	entryB, err := g.fetchCatalog(context.Background(), srvB, scope)
	if err != nil {
		t.Fatalf("fetchCatalog (credential B): %v", err)
	}
	if got, want := catalogToolNames(entryA.tools), []string{"tool-secret-a"}; !slices.Equal(got, want) {
		t.Errorf("credential A catalog = %v, want %v", got, want)
	}
	if got, want := catalogToolNames(entryB.tools), []string{"tool-secret-b"}; !slices.Equal(got, want) {
		t.Errorf("credential B catalog = %v, want %v", got, want)
	}
	if got := up.listCalls.Load(); got != 2 {
		t.Errorf("upstream tools/list calls = %d, want 2 (one per credential fingerprint)", got)
	}
}

// TestCatalogCacheKeyByBearerCredential 断言 bearer 模式的凭据状态也进入缓存键：
// 凭据停用后目录必须重新解析凭据并失败，不得命中旧目录。
func TestCatalogCacheKeyByBearerCredential(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "api_key", Value: "ghp_token", Location: model.SecretLocationHeader})
	up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 0), 0)
	g := NewGateway(store)
	srv := newCatalogServer(18, "git", up.url, credID)
	srv.AuthMode = "bearer"
	scope := newCatalogScope(srv)

	if _, err := g.fetchCatalog(context.Background(), srv, scope); err != nil {
		t.Fatalf("fetchCatalog (bearer credential): %v", err)
	}
	if got := up.listCalls.Load(); got != 1 {
		t.Fatalf("upstream tools/list calls = %d, want 1", got)
	}
	if _, err := store.UpdateCredential(context.Background(), credID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable credential: %v", err)
	}
	entry, err := g.fetchCatalog(context.Background(), srv, scope)
	if err == nil {
		t.Fatal("fetchCatalog succeeded with a disabled bearer credential")
	}
	if got := entry.outcomes[srv.Name]; got != "unauthorized" {
		t.Errorf("outcome = %q, want unauthorized", got)
	}
	if got := up.listCalls.Load(); got != 1 {
		t.Errorf("upstream tools/list calls = %d, want 1 (cache must miss after credential change)", got)
	}
}

// TestCatalogConcurrencyAndTTL 断言 maxCatalogConcurrency 生效、ttl_ms 小于 60s 时提前过期。
func TestCatalogConcurrencyAndTTL(t *testing.T) {
	t.Run("concurrency", func(t *testing.T) {
		allowLoopbackUpstreams(t)
		store := newUpstreamTestStore(t)
		up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 0), 80*time.Millisecond)
		g := NewGateway(store)
		servers := make([]*Server, 0, maxCatalogConcurrency+8)
		for i := 0; i < maxCatalogConcurrency+8; i++ {
			servers = append(servers, newCatalogServer(uint(i+1), "srv", up.url, 0))
		}
		scope := newCatalogScope(servers...)

		var wg sync.WaitGroup
		errs := make(chan error, len(servers))
		for _, srv := range servers {
			wg.Add(1)
			go func(srv *Server) {
				defer wg.Done()
				entry, err := g.fetchCatalog(context.Background(), srv, scope)
				if err != nil {
					errs <- err
					return
				}
				if len(entry.tools) != 1 {
					errs <- fmt.Errorf("server %d returned %d tools, want 1", srv.ID, len(entry.tools))
				}
			}(srv)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Errorf("concurrent fetchCatalog: %v", err)
		}
		if got := up.initCalls.Load(); got != int64(len(servers)) {
			t.Errorf("upstream initialize calls = %d, want %d (握手确实被观测)", got, len(servers))
		}
		if got, want := up.maxInFlight.Load(), int64(maxCatalogConcurrency); got > want {
			t.Errorf("max concurrent initialize + tools/list = %d, want <= %d", got, want)
		}
		if got := up.maxInFlight.Load(); got < 2 {
			t.Errorf("max concurrent initialize + tools/list = %d, want real fan-out (>= 2)", got)
		}
	})

	t.Run("ttl", func(t *testing.T) {
		allowLoopbackUpstreams(t)
		store := newUpstreamTestStore(t)
		up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 150), 0)
		g := NewGateway(store)
		srv := newCatalogServer(9, "git", up.url, 0)
		scope := newCatalogScope(srv)

		entry, err := g.fetchCatalog(context.Background(), srv, scope)
		if err != nil {
			t.Fatalf("fetchCatalog: %v", err)
		}
		if entry.ttlMS != 150 {
			t.Errorf("entry.ttlMS = %d, want 150", entry.ttlMS)
		}
		if _, err := g.fetchCatalog(context.Background(), srv, scope); err != nil {
			t.Fatalf("fetchCatalog (fresh cache): %v", err)
		}
		if got := up.listCalls.Load(); got != 1 {
			t.Errorf("tools/list calls within ttl = %d, want 1", got)
		}
		time.Sleep(220 * time.Millisecond)
		if _, err := g.fetchCatalog(context.Background(), srv, scope); err != nil {
			t.Fatalf("fetchCatalog (expired cache): %v", err)
		}
		if got := up.listCalls.Load(); got != 2 {
			t.Errorf("tools/list calls after ttl_ms expired = %d, want 2", got)
		}
	})
}

// TestInvalidateCatalog 断言显式失效后下一次重新拉上游目录。
func TestInvalidateCatalog(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 0), 0)
	g := NewGateway(store)
	srv := newCatalogServer(11, "git", up.url, 0)
	scope := newCatalogScope(srv)

	if _, err := g.fetchCatalog(context.Background(), srv, scope); err != nil {
		t.Fatalf("fetchCatalog: %v", err)
	}
	g.invalidateCatalog()
	if _, err := g.fetchCatalog(context.Background(), srv, scope); err != nil {
		t.Fatalf("fetchCatalog after invalidate: %v", err)
	}
	if got := up.listCalls.Load(); got != 2 {
		t.Errorf("tools/list calls after invalidate = %d, want 2", got)
	}
}

// TestFetchCatalogOutcomeKinds 断言 §8.9 的 timeout 与 unauthorized 归类。
func TestFetchCatalogOutcomeKinds(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		allowLoopbackUpstreams(t)
		store := newUpstreamTestStore(t)
		up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 0), 1200*time.Millisecond)
		g := NewGateway(store)
		srv := newCatalogServer(13, "git", up.url, 0)
		srv.TimeoutSeconds = 1
		entry, err := g.fetchCatalog(context.Background(), srv, newCatalogScope(srv))
		if err == nil {
			t.Fatal("fetchCatalog succeeded past timeout_seconds")
		}
		if got := entry.outcomes[srv.Name]; got != "timeout" {
			t.Errorf("outcome = %q, want timeout", got)
		}
	})

	t.Run("unauthorized", func(t *testing.T) {
		allowLoopbackUpstreams(t)
		store := newUpstreamTestStore(t)
		credID := mustCreateUpstreamCredential(t, store, false,
			model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader})
		up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 0), 0)
		g := NewGateway(store)
		srv := newCatalogServer(14, "git", up.url, credID)
		entry, err := g.fetchCatalog(context.Background(), srv, newCatalogScope(srv))
		if err == nil {
			t.Fatal("fetchCatalog succeeded with a disabled credential")
		}
		if got := entry.outcomes[srv.Name]; got != "unauthorized" {
			t.Errorf("outcome = %q, want unauthorized", got)
		}
	})

	t.Run("upstream rejects credentials", func(t *testing.T) {
		allowLoopbackUpstreams(t)
		store := newUpstreamTestStore(t)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer up.Close()
		g := NewGateway(store)
		srv := newCatalogServer(17, "git", up.URL, 0)
		entry, err := g.fetchCatalog(context.Background(), srv, newCatalogScope(srv))
		if err == nil {
			t.Fatal("fetchCatalog succeeded against a 401 upstream")
		}
		if got := entry.outcomes[srv.Name]; got != "unauthorized" {
			t.Errorf("outcome = %q, want unauthorized", got)
		}
	})
}

// TestCatalogFailureLogDoesNotLeakUpstreamDetails 断言失败日志只有结构化字段，
// 不落上游 URL/query token/响应体；原始错误仍留给内部 %w 传播。
func TestCatalogFailureLogDoesNotLeakUpstreamDetails(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	g := NewGateway(store)
	const secret = "supersecret-token"
	srv := newCatalogServer(15, "git", "http://127.0.0.1:1/mcp?token="+secret, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	_, err := g.fetchCatalog(ctx, srv, newCatalogScope(srv))
	if err == nil {
		t.Fatal("fetchCatalog succeeded against an unreachable upstream")
	}
	if !strings.Contains(err.Error(), secret) {
		t.Fatalf("internal error chain lost the raw detail: %v", err)
	}
	logged := buf.String()
	if strings.Contains(logged, secret) || strings.Contains(logged, "127.0.0.1:1") {
		t.Errorf("failure log leaked upstream URL/token: %s", logged)
	}
	if !strings.Contains(logged, "outcome=unreachable") {
		t.Errorf("failure log = %q, want a structured outcome field", logged)
	}
}

// TestFetchCatalogFailureOutcome 断言单台失败登记 outcome 且不缓存空目录。
func TestFetchCatalogFailureOutcome(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	g := NewGateway(store)
	// 端口未监听：拨号立即失败，不依赖真实网络。
	srv := newCatalogServer(12, "git", "http://127.0.0.1:1/mcp", 0)
	scope := newCatalogScope(srv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	entry, err := g.fetchCatalog(ctx, srv, scope)
	if err == nil {
		t.Fatal("fetchCatalog succeeded against an unreachable upstream")
	}
	if got, want := entry.outcomes[srv.Name], "unreachable"; got != want {
		t.Errorf("outcome = %q, want %q", got, want)
	}
	if len(entry.tools) != 0 {
		t.Errorf("failed catalog has %d tools, want 0", len(entry.tools))
	}
	if !strings.Contains(err.Error(), "git") {
		t.Errorf("err = %q, want it to name the server", err.Error())
	}
}

// TestFetchCatalogCacheHitWithoutConcurrencySlot 断言纯缓存命中不占用 16 槽全局并发上限，
// 16 个卡住的 initialize 不会阻塞后续 tools/list（§8.5 / final review I2）。
func TestFetchCatalogCacheHitWithoutConcurrencySlot(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	up := startCatalogUpstream(t, newPagedSDKUpstream([]string{"alpha"}, 1000, 0), 0)
	g := NewGateway(store)
	srv := newCatalogServer(91, "git", up.url, 0)
	scope := newCatalogScope(srv)
	entry, err := g.fetchCatalog(context.Background(), srv, scope)
	if err != nil {
		t.Fatalf("fetchCatalog: %v", err)
	}
	if got, want := catalogToolNames(entry.tools), []string{"alpha"}; !slices.Equal(got, want) {
		t.Fatalf("catalog tools = %v, want %v", got, want)
	}

	// 占满全局槽位：模拟 16 个卡住的 initialize；纯缓存命中必须立即返回。
	for i := 0; i < maxCatalogConcurrency; i++ {
		catalogFetchSem <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < maxCatalogConcurrency; i++ {
			<-catalogFetchSem
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cached, err := g.fetchCatalog(ctx, srv, scope)
	if err != nil {
		t.Fatalf("缓存命中被并发槽阻塞: %v", err)
	}
	if got, want := catalogToolNames(cached.tools), []string{"alpha"}; !slices.Equal(got, want) {
		t.Fatalf("cached catalog tools = %v, want %v", got, want)
	}
	if got := up.listCalls.Load(); got != 1 {
		t.Errorf("upstream tools/list calls = %d, want 1（缓存命中不再拉上游）", got)
	}
}

// TestFetchCatalogHTTPHandshakeTimeout 断言 timeout_seconds 作用于 http 传输的 initialize 握手。
func TestFetchCatalogHTTPHandshakeTimeout(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return newPagedSDKUpstream([]string{"alpha"}, 1000, 0) }, nil)
	// initialize 卡住 2.5 秒后放行；客户端按 timeout_seconds 取消握手时立即退出。
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream request: %v", err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte(`"method":"initialize"`)) {
			select {
			case <-time.After(2500 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		handler.ServeHTTP(w, r)
	})
	up := httptest.NewServer(wrapped)
	t.Cleanup(up.Close)

	g := NewGateway(store)
	srv := newCatalogServer(92, "git", up.URL, 0)
	srv.TimeoutSeconds = 1
	entry, err := g.fetchCatalog(context.Background(), srv, newCatalogScope(srv))
	if err == nil {
		t.Fatal("timeout_seconds=1 的 http 握手未被限时，fetchCatalog 仍然成功")
	}
	if got := entry.outcomes[srv.Name]; got != "timeout" {
		t.Errorf("outcome = %q, want timeout", got)
	}
}
