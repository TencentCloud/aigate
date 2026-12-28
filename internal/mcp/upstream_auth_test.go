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

// 上游凭据注入的白盒测试：直接调用 authTransport.RoundTrip 与规定路径的 client 组合。
package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// TestCredentialModeInjectsHeaders 校验 credential 模式逐请求注入 header 位置的密钥项
// 与自定义头，且非 header 位置的密钥项不注入；原始请求不被污染。
func TestCredentialModeInjectsHeaders(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Empty-Location", Value: "also-secret"},
		model.SecretItem{Key: "X-Query", Value: "not-injected", Location: "query"},
	)

	var got http.Header
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	srv := &Server{
		ID:            1,
		Transport:     "http",
		URL:           up.URL,
		AuthMode:      "credential",
		CredentialID:  credID,
		CustomHeaders: map[string]string{"X-Custom": "v"},
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv, store: store}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got == nil {
		t.Fatal("upstream did not receive the request")
	}
	for key, want := range map[string]string{
		"X-Api-Key":        "secret",
		"X-Empty-Location": "also-secret",
		"X-Custom":         "v",
	} {
		if v := got.Get(key); v != want {
			t.Errorf("upstream %s = %q, want %q", key, v, want)
		}
	}
	if v := got.Get("X-Query"); v != "" {
		t.Errorf("non-header secret leaked as X-Query = %q", v)
	}
	// 克隆请求注入，绝不污染调用方持有的请求。
	if v := req.Header.Get("X-Api-Key"); v != "" {
		t.Errorf("original request polluted: X-Api-Key = %q", v)
	}
	if v := req.Header.Get("X-Custom"); v != "" {
		t.Errorf("original request polluted: X-Custom = %q", v)
	}
}

// TestNoneModeOnlyCustomHeaders 校验 none 模式不查凭据，只加自定义头。
func TestNoneModeOnlyCustomHeaders(t *testing.T) {
	allowLoopbackUpstreams(t)
	var got http.Header
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	srv := &Server{
		ID:            2,
		Transport:     "http",
		URL:           up.URL,
		AuthMode:      "none",
		CustomHeaders: map[string]string{"X-Custom": "v"},
	}
	// 传 nil store：none 模式一旦查库就会 panic，以此证明不解析凭据。
	tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv, store: nil}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	_ = resp.Body.Close()
	if got.Get("X-Custom") != "v" {
		t.Errorf("upstream X-Custom = %q, want v", got.Get("X-Custom"))
	}
	for _, key := range []string{"X-Api-Key", "Authorization"} {
		if v := got.Get(key); v != "" {
			t.Errorf("none mode injected %s = %q", key, v)
		}
	}
}

// TestBearerModeInjectsAuthorization 校验 bearer 模式取首条 header 密钥值作为
// Authorization: Bearer，不按凭据项的 key 名注入其它头。
func TestBearerModeInjectsAuthorization(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "api_key", Value: "ghp_token", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Extra", Value: "not-injected", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Query", Value: "not-injected", Location: "query"},
	)

	var got http.Header
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	srv := &Server{
		ID:            21,
		Transport:     "http",
		URL:           up.URL,
		AuthMode:      "bearer",
		CredentialID:  credID,
		CustomHeaders: map[string]string{"X-Custom": "v"},
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv, store: store}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	_ = resp.Body.Close()
	if got.Get("Authorization") != "Bearer ghp_token" {
		t.Errorf("Authorization = %q, want Bearer ghp_token", got.Get("Authorization"))
	}
	if got.Get("X-Custom") != "v" {
		t.Errorf("X-Custom = %q, want v", got.Get("X-Custom"))
	}
	for _, key := range []string{"api_key", "X-Extra", "X-Query"} {
		if v := got.Get(key); v != "" {
			t.Errorf("bearer mode injected %s = %q", key, v)
		}
	}
	if v := req.Header.Get("Authorization"); v != "" {
		t.Errorf("original request polluted: Authorization = %q", v)
	}
}

// TestBearerModeKeepsExistingPrefix 校验凭据值已带 Bearer 前缀（大小写不敏感）时不重复添加。
func TestBearerModeKeepsExistingPrefix(t *testing.T) {
	allowLoopbackUpstreams(t)
	for _, tc := range []struct {
		name, raw, want string
	}{
		{name: "uppercase prefix", raw: "Bearer ghp_token", want: "Bearer ghp_token"},
		{name: "lowercase prefix", raw: "bearer ghp_token", want: "bearer ghp_token"},
		{name: "padded prefix", raw: "  Bearer ghp_token  ", want: "Bearer ghp_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newUpstreamTestStore(t)
			credID := mustCreateUpstreamCredential(t, store, true,
				model.SecretItem{Key: "api_key", Value: tc.raw, Location: model.SecretLocationHeader},
			)
			var got http.Header
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Clone()
				w.WriteHeader(http.StatusOK)
			}))
			defer up.Close()
			srv := &Server{ID: 22, Transport: "http", URL: up.URL, AuthMode: "bearer", CredentialID: credID}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv, store: store}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				t.Fatalf("RoundTrip: %v", err)
			}
			_ = resp.Body.Close()
			if got.Get("Authorization") != tc.want {
				t.Errorf("Authorization = %q, want %q", got.Get("Authorization"), tc.want)
			}
		})
	}
}

// TestBearerModeWithoutHeaderSecret 校验凭据没有可用 header 密钥值时失败且不发请求。
func TestBearerModeWithoutHeaderSecret(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "Authorization", Value: "  ", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Query", Value: "not-a-header", Location: "query"},
	)
	var hits atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()
	srv := &Server{ID: 23, Transport: "http", URL: up.URL, AuthMode: "bearer", CredentialID: credID}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv, store: store}
	resp, err := tr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, errUpstreamCredential) {
		t.Fatalf("RoundTrip err = %v, want errUpstreamCredential", err)
	}
	if hits.Load() != 0 {
		t.Error("bearer mode sent a request without a header secret")
	}
}

// TestUpstreamAuthRejectionReturnsUnauthorized 校验上游返回 401/403 时不会误归为 unreachable。
func TestUpstreamAuthRejectionReturnsUnauthorized(t *testing.T) {
	allowLoopbackUpstreams(t)
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			defer up.Close()
			srv := &Server{ID: 24, Transport: "http", URL: up.URL, AuthMode: "none"}
			tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := tr.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, errUpstreamUnauthorized) {
				t.Fatalf("RoundTrip err = %v, want errUpstreamUnauthorized", err)
			}
			if resp != nil {
				t.Error("RoundTrip returned a response together with the sentinel error")
			}
		})
	}
}

// TestCredentialResolutionFailure 校验凭据不存在、停用、密文不可解时返回哨兵错误且不回落。
func TestCredentialResolutionFailure(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	disabled := mustCreateUpstreamCredential(t, store, false,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader})
	broken := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader})
	if _, err := store.UpdateCredential(context.Background(), broken, map[string]any{
		"secrets_json": "enc:v1:!!not-base64!!",
	}); err != nil {
		t.Fatalf("corrupt credential: %v", err)
	}

	var hits atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	for _, tc := range []struct {
		name       string
		credential uint
	}{
		{name: "disabled credential", credential: disabled},
		{name: "undecryptable credential", credential: broken},
		{name: "missing credential", credential: 999999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := &Server{
				ID: 3, Transport: "http", URL: up.URL,
				AuthMode: "credential", CredentialID: tc.credential,
			}
			tr := &authTransport{base: provider.SSRFSafeHTTPClient().Transport, srv: srv, store: store}
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, up.URL, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			before := hits.Load()
			resp, err := tr.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, errUpstreamCredential) {
				t.Fatalf("RoundTrip err = %v, want errUpstreamCredential", err)
			}
			if resp != nil {
				t.Error("RoundTrip returned a response together with the sentinel error")
			}
			if hits.Load() != before {
				t.Error("credential failure fell back to an unauthenticated upstream request")
			}
			if !strings.Contains(err.Error(), "upstream credential unavailable") {
				t.Errorf("err = %q, want the JSON-RPC mapping message", err.Error())
			}
		})
	}
}

// TestCrossOriginRedirectNoReinject 校验重定向到不同 host+port 时 authTransport 不重新注入，
// 且目标 host 收不到凭据头（规定路径下重定向被跟随、provider 剥标准鉴权头）。
func TestCrossOriginRedirectNoReinject(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Token", Value: "arbitrary-secret", Location: model.SecretLocationHeader},
	)

	var originHeader, targetHeader http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHeader = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHeader = r.Header.Clone()
		http.Redirect(w, r, target.URL+"/landed", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	srv := &Server{
		ID: 4, Transport: "http", URL: origin.URL,
		AuthMode: "credential", CredentialID: credID,
		CustomHeaders: map[string]string{"X-Custom": "v"},
	}
	client := newUpstreamHTTPClient(srv, store)
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("follow cross-origin redirect: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (redirect should be followed)", resp.StatusCode)
	}
	if originHeader.Get("X-Api-Key") != "secret" || originHeader.Get("X-Token") != "arbitrary-secret" {
		t.Fatalf("origin did not receive credentials: %v", originHeader)
	}
	if targetHeader == nil {
		t.Fatal("redirect target did not receive the request")
	}
	for _, key := range []string{"X-Api-Key", "X-Token", "X-Custom"} {
		if v := targetHeader.Get(key); v != "" {
			t.Errorf("redirect target received leaked %s = %q", key, v)
		}
	}
}

// TestBearerCrossOriginRedirectStripsAuthorization 校验 bearer 注入的 Authorization
// 同样不会被带到跨源重定向目标。
func TestBearerCrossOriginRedirectStripsAuthorization(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "api_key", Value: "ghp_token", Location: model.SecretLocationHeader},
	)

	targetRec := &headerRecorder{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRec.record(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	originRec := &headerRecorder{}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originRec.record(r)
		http.Redirect(w, r, target.URL+"/landed", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	srv := &Server{ID: 25, Transport: "http", URL: origin.URL, AuthMode: "bearer", CredentialID: credID}
	client := newUpstreamHTTPClient(srv, store)
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("follow cross-origin redirect: %v", err)
	}
	_ = resp.Body.Close()
	originHeader, _ := originRec.snapshot()
	if got := originHeader.Get("Authorization"); got != "Bearer ghp_token" {
		t.Fatalf("origin Authorization = %q, want Bearer ghp_token", got)
	}
	targetHeader, hits := targetRec.snapshot()
	if hits != 1 {
		t.Fatalf("redirect target hits = %d, want 1", hits)
	}
	if got := targetHeader.Get("Authorization"); got != "" {
		t.Errorf("redirect target received leaked Authorization = %q", got)
	}
}

// headerRecorder 以互斥量记录上游收到的请求头与命中次数，避免 handler 与测试 goroutine 竞态。
type headerRecorder struct {
	mu     sync.Mutex
	header http.Header
	hits   int
}

func (rec *headerRecorder) record(r *http.Request) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.header = r.Header.Clone()
	rec.hits++
}

func (rec *headerRecorder) snapshot() (http.Header, int) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.header.Clone(), rec.hits
}

// assertNoLeakedHeaders 断言跨源目标没有收到任何凭据头或自定义头。
func assertNoLeakedHeaders(t *testing.T, got http.Header, keys ...string) {
	t.Helper()
	if got == nil {
		t.Fatal("redirect target did not receive the request")
	}
	for _, key := range keys {
		if v := got.Get(key); v != "" {
			t.Errorf("redirect target received leaked %s = %q", key, v)
		}
	}
}

// TestCrossOriginRedirectAfterCredentialDisabled 是评审 Important 的回归用例：
// origin handler 在重定向前停用凭据，跨源分支不得因二次读凭据失败而 fail-open。
func TestCrossOriginRedirectAfterCredentialDisabled(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Api-Key", Value: "secret", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Token", Value: "arbitrary-secret", Location: model.SecretLocationHeader},
	)

	targetRec := &headerRecorder{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRec.record(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	originRec := &headerRecorder{}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originRec.record(r)
		// 首跳已注入凭据、重定向前停用：模拟停用/删除/密文损坏/DB 瞬时错误。
		if _, err := store.UpdateCredential(context.Background(), credID, map[string]any{"enabled": false}); err != nil {
			t.Errorf("disable credential in origin handler: %v", err)
		}
		http.Redirect(w, r, target.URL+"/landed", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	srv := &Server{
		ID: 9, Transport: "http", URL: origin.URL,
		AuthMode: "credential", CredentialID: credID,
		CustomHeaders: map[string]string{"X-Custom": "v"},
	}
	client := newUpstreamHTTPClient(srv, store)
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("follow cross-origin redirect: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (redirect should be followed)", resp.StatusCode)
	}
	originHeader, _ := originRec.snapshot()
	if originHeader.Get("X-Token") != "arbitrary-secret" {
		t.Fatalf("first hop did not inject credentials, test premise broken: %v", originHeader)
	}
	targetHeader, hits := targetRec.snapshot()
	if hits != 1 {
		t.Fatalf("target hits = %d, want 1 (redirect should be followed)", hits)
	}
	assertNoLeakedHeaders(t, targetHeader, "X-Api-Key", "X-Token", "X-Custom")

	// 同源分支仍 fail-closed：停用后新的同源请求返回哨兵错误，且不再向上游发请求。
	tr := client.Transport.(*authTransport)
	_, before := originRec.snapshot()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, origin.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	got, err := tr.RoundTrip(req)
	if got != nil {
		_ = got.Body.Close()
	}
	if !errors.Is(err, errUpstreamCredential) {
		t.Fatalf("RoundTrip after disable err = %v, want errUpstreamCredential", err)
	}
	_, after := originRec.snapshot()
	if after != before {
		t.Error("disabled credential still produced an upstream request")
	}

	// 直接驱动跨源分支：模拟首跳投放的头被带到跨源 hop，且此时凭据已停用。
	// 旧实现二次读凭据失败会直接放行 clone，X-Token 会泄漏；新实现按缓存头名无条件剥除。
	cross, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target.URL+"/after-disable", nil)
	if err != nil {
		t.Fatalf("new cross-origin request: %v", err)
	}
	cross.Header.Set("X-Token", "arbitrary-secret")
	cross.Header.Set("X-Custom", "v")
	stripped, err := tr.RoundTrip(cross)
	if err != nil {
		t.Fatalf("cross-origin RoundTrip: %v", err)
	}
	_ = stripped.Body.Close()
	lastHeader, lastHits := targetRec.snapshot()
	if lastHits != 2 {
		t.Fatalf("target hits = %d, want 2", lastHits)
	}
	assertNoLeakedHeaders(t, lastHeader, "X-Token", "X-Custom")
}

// TestInjectedHeaderNamesSurviveCredentialRotation 覆盖「轮换改头名」竞态：
// 旧头名必须仍留在内存集合里被剥掉，新头名在同源注入后同样被剥掉。
func TestInjectedHeaderNamesSurviveCredentialRotation(t *testing.T) {
	allowLoopbackUpstreams(t)
	store := newUpstreamTestStore(t)
	credID := mustCreateUpstreamCredential(t, store, true,
		model.SecretItem{Key: "X-Token", Value: "old-secret", Location: model.SecretLocationHeader},
	)
	sealed, err := model.SealSecrets([]model.SecretItem{
		{Key: "X-Rotated", Value: "new-secret", Location: model.SecretLocationHeader},
	})
	if err != nil {
		t.Fatalf("seal rotated secrets: %v", err)
	}
	rotate := func() error {
		_, err := store.UpdateCredential(context.Background(), credID, map[string]any{"secrets_json": sealed})
		return err
	}

	targetRec := &headerRecorder{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRec.record(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	originRec := &headerRecorder{}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originRec.record(r)
		if err := rotate(); err != nil {
			t.Errorf("rotate credential in origin handler: %v", err)
		}
		http.Redirect(w, r, target.URL+"/landed", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	srv := &Server{
		ID: 10, Transport: "http", URL: origin.URL,
		AuthMode: "credential", CredentialID: credID,
		CustomHeaders: map[string]string{"X-Custom": "v"},
	}
	client := newUpstreamHTTPClient(srv, store)
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("follow cross-origin redirect: %v", err)
	}
	_ = resp.Body.Close()
	targetHeader, hits := targetRec.snapshot()
	if hits != 1 {
		t.Fatalf("target hits = %d, want 1", hits)
	}
	assertNoLeakedHeaders(t, targetHeader, "X-Token", "X-Rotated", "X-Custom")

	// 轮换后的同源请求注入新头名，集合应累积（旧头名不删除）。
	tr := client.Transport.(*authTransport)
	sameOrigin, err := http.NewRequestWithContext(context.Background(), http.MethodGet, origin.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	rotated, err := tr.RoundTrip(sameOrigin)
	if err != nil {
		t.Fatalf("RoundTrip after rotation: %v", err)
	}
	_ = rotated.Body.Close()
	// 手工构造一个同时带旧头名、新头名与自定义头的跨源请求，模拟重定向携带的头。
	cross, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target.URL+"/rotated", nil)
	if err != nil {
		t.Fatalf("new cross-origin request: %v", err)
	}
	cross.Header.Set("X-Token", "old-secret")
	cross.Header.Set("X-Rotated", "new-secret")
	cross.Header.Set("X-Custom", "v")
	stripped, err := tr.RoundTrip(cross)
	if err != nil {
		t.Fatalf("cross-origin RoundTrip: %v", err)
	}
	_ = stripped.Body.Close()
	lastHeader, lastHits := targetRec.snapshot()
	if lastHits != 2 {
		t.Fatalf("target hits = %d, want 2", lastHits)
	}
	assertNoLeakedHeaders(t, lastHeader, "X-Token", "X-Rotated", "X-Custom")
}
