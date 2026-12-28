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

// 上游连接的白盒测试：用同一 SDK 起真的 MCP 上游（httptest），验证连接与凭据注入。
package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// allowLoopbackUpstreams 打开私网/回环放行（httptest mock 必需），测试结束还原进程级开关。
// provider.SetAllowPrivateUpstreams 是全局开关，因此本包测试不 t.Parallel。
func allowLoopbackUpstreams(t *testing.T) {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
}

// newUpstreamTestStore 创建隔离的临时 SQLite 库（已建表），测试结束关闭。
func newUpstreamTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "upstream.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// mustEnsureTestOwner 保证固定 ID 的测试密钥属主用户存在且启用。
func mustEnsureTestOwner(t *testing.T, store *model.Store, id uint) {
	t.Helper()
	if _, err := store.GetUserByID(context.Background(), id); err == nil {
		return
	} else if !model.IsNotFound(err) {
		t.Fatalf("GetUserByID(%d): %v", id, err)
	}
	u := &model.User{ID: id, Username: "owner-" + strconv.Itoa(int(id))}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser(%d): %v", id, err)
	}
}

// mustCreateUpstreamCredential 入库一条凭据并返回其 ID。
func mustCreateUpstreamCredential(t *testing.T, store *model.Store, enabled bool, items ...model.SecretItem) uint {
	t.Helper()
	cred := &model.Credential{Name: "upstream", Enabled: enabled}
	if err := cred.SetSecrets(items); err != nil {
		t.Fatalf("set secrets: %v", err)
	}
	if err := store.CreateCredential(context.Background(), cred); err != nil {
		t.Fatalf("create credential: %v", err)
	}
	if !enabled {
		// Enabled 带 default:true 标签，false 无法直接经 Create 落库，需定向更新。
		if _, err := store.UpdateCredential(context.Background(), cred.ID, map[string]any{"enabled": false}); err != nil {
			t.Fatalf("disable credential: %v", err)
		}
	}
	return cred.ID
}

// captureHeaders 包装上游 handler，记录每个请求上指定头的值。
func captureHeaders(handler http.Handler, key string) (http.Handler, func() []string) {
	var mu sync.Mutex
	var seen []string
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen = append(seen, r.Header.Get(key))
			mu.Unlock()
			handler.ServeHTTP(w, r)
		}), func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(seen)
		}
}

// newSDKUpstream 构造一个注册了 echo 工具的真实 MCP 上游服务端。
func newSDKUpstream() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "upstream", Version: "v0.1.0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "echo"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil, nil
		})
	return s
}

// newCredentialServer 构造一台指向 url 的 credential 模式服务器。
func newCredentialServer(transport, url string, credID uint) *Server {
	return &Server{
		ID: 7, Name: "upstream", Prefix: "upstream",
		Transport: transport, URL: url,
		AuthMode: "credential", CredentialID: credID,
		TimeoutSeconds: 60,
	}
}

// assertAllRequestsCarrySecret 断言上游的每个请求都带上了实时解析的凭据。
func assertAllRequestsCarrySecret(t *testing.T, seen func() []string) {
	t.Helper()
	values := seen()
	if len(values) == 0 {
		t.Fatal("upstream received no requests")
	}
	for i, v := range values {
		if v != "secret" {
			t.Errorf("upstream request %d X-Api-Key = %q, want secret", i, v)
		}
	}
}

// TestConnectUpstreamHTTPWithCredential 用 Streamable HTTP 上游验证 connectUpstream 真的完成握手，
// 且 initialize 与后续 RPC 都经 authTransport 注入凭据。
func TestConnectUpstreamHTTPWithCredential(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader})

	sdkServer := newSDKUpstream()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return sdkServer }, nil)
	wrapped, seen := captureHeaders(handler, "X-Api-Key")
	up := httptest.NewServer(wrapped)
	t.Cleanup(up.Close)

	client, session, err := connectUpstream(context.Background(), newCredentialServer("http", up.URL, credID), store)
	if err != nil {
		t.Fatalf("connectUpstream(http): %v", err)
	}
	if client == nil || session == nil {
		t.Fatal("connectUpstream returned a nil client or session")
	}
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	assertAllRequestsCarrySecret(t, seen)
}

// TestSSETransportUsesWrappedClient 校验 sse 传输也走包装后的 client（SSE transport 没有 OAuthHandler）。
func TestSSETransportUsesWrappedClient(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader})

	sdkServer := newSDKUpstream()
	handler := mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return sdkServer }, nil)
	wrapped, seen := captureHeaders(handler, "X-Api-Key")
	up := httptest.NewServer(wrapped)
	t.Cleanup(up.Close)

	client, session, err := connectUpstream(context.Background(), newCredentialServer("sse", up.URL, credID), store)
	if err != nil {
		t.Fatalf("connectUpstream(sse): %v", err)
	}
	if client == nil || session == nil {
		t.Fatal("connectUpstream returned a nil client or session")
	}
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.ListTools(context.Background(), nil); err != nil {
		t.Fatalf("ListTools over SSE: %v", err)
	}
	assertAllRequestsCarrySecret(t, seen)
}

// TestUpstreamHTTPClientShape 校验规定组合：Timeout 0、保留 CheckRedirect、只包一层 authTransport。
func TestUpstreamHTTPClientShape(t *testing.T) {
	store := newUpstreamTestStore(t)
	srv := newCredentialServer("http", "https://upstream.example.test/mcp", 1)
	client := newUpstreamHTTPClient(srv, store)
	if client.Timeout != 0 {
		t.Errorf("client.Timeout = %v, want 0 (SSE 长连接由 per-RPC context 控制)", client.Timeout)
	}
	if client.CheckRedirect == nil {
		t.Error("CheckRedirect must not be nil")
	}
	tr, ok := client.Transport.(*authTransport)
	if !ok {
		t.Fatalf("client.Transport = %T, want *authTransport", client.Transport)
	}
	if tr.base == nil || tr.srv != srv || tr.store != store {
		t.Errorf("authTransport fields not wired: base=%v srv=%p store=%p", tr.base != nil, tr.srv, tr.store)
	}
}

// TestUpstreamTransportOptions 校验两种 transport 共用同一个 client，且 SDK 重连/独立 SSE 已关闭。
func TestUpstreamTransportOptions(t *testing.T) {
	store := newUpstreamTestStore(t)
	srv := newCredentialServer("http", "https://upstream.example.test/mcp", 1)
	client := newUpstreamHTTPClient(srv, store)

	stream, err := upstreamTransport(srv, client)
	if err != nil {
		t.Fatalf("upstreamTransport(http): %v", err)
	}
	httpTransport, ok := stream.(*mcp.StreamableClientTransport)
	if !ok {
		t.Fatalf("http transport = %T, want *mcp.StreamableClientTransport", stream)
	}
	if httpTransport.Endpoint != srv.URL || httpTransport.HTTPClient != client {
		t.Error("streamable transport did not reuse the wrapped client and endpoint")
	}
	if httpTransport.MaxRetries != -1 || !httpTransport.DisableStandaloneSSE {
		t.Errorf("MaxRetries=%d DisableStandaloneSSE=%v, want -1/true",
			httpTransport.MaxRetries, httpTransport.DisableStandaloneSSE)
	}

	srv.Transport = "sse"
	sse, err := upstreamTransport(srv, client)
	if err != nil {
		t.Fatalf("upstreamTransport(sse): %v", err)
	}
	sseTransport, ok := sse.(*mcp.SSEClientTransport)
	if !ok {
		t.Fatalf("sse transport = %T, want *mcp.SSEClientTransport", sse)
	}
	if sseTransport.Endpoint != srv.URL || sseTransport.HTTPClient != client {
		t.Error("sse transport did not reuse the same wrapped client and endpoint")
	}

	srv.Transport = "stdio"
	if _, err := upstreamTransport(srv, client); err == nil || !strings.Contains(err.Error(), "stdio") {
		t.Errorf("unsupported transport err = %v, want an error naming stdio", err)
	}
}

// TestMetadataAddressRejected 校验云元数据地址在任何 allow-private-upstreams 取值下都被拒（永久拒绝集）。
func TestMetadataAddressRejected(t *testing.T) {
	for _, allow := range []bool{false, true} {
		provider.SetAllowPrivateUpstreams(allow)
		for _, transport := range []string{"http", "sse"} {
			t.Run(map[bool]string{false: "strict", true: "allow-private"}[allow]+"/"+transport, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				// none 模式无凭据解析，确保失败来自拨号层的永久拒绝集而非凭据哨兵。
				srv := &Server{
					ID: 8, Name: "metadata", Transport: transport,
					URL: "http://169.254.169.254/latest/meta-data/", AuthMode: "none",
				}
				client, session, err := connectUpstream(ctx, srv, nil)
				if err == nil {
					if session != nil {
						_ = session.Close()
					}
					t.Fatalf("connectUpstream to metadata address succeeded (client=%v)", client != nil)
				}
				if session != nil || client != nil {
					t.Errorf("failed connect returned client=%v session=%v, want nil", client != nil, session != nil)
				}
				if !strings.Contains(err.Error(), "target address not allowed") {
					t.Errorf("err = %q, want the SSRF permanent-deny error", err.Error())
				}
			})
		}
	}
	provider.SetAllowPrivateUpstreams(false)
}
