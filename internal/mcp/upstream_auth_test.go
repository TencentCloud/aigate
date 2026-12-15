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
