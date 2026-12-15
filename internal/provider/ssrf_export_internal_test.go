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

package provider

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSSRFSafeClientForMCP 校验 MCP 上游所需的 client 形态：不设 client 级超时
// （SSE 长连接由 per-RPC context 控制），且 Transport 与 CheckRedirect 均已装配。
func TestSSRFSafeClientForMCP(t *testing.T) {
	c := SSRFSafeHTTPClient()
	if c == nil {
		t.Fatal("SSRFSafeHTTPClient() = nil")
	}
	if c.Timeout != 0 {
		t.Fatalf("Timeout = %v, want 0", c.Timeout)
	}
	if c.Transport == nil {
		t.Fatal("Transport should not be nil")
	}
	if c.CheckRedirect == nil {
		t.Fatal("CheckRedirect should not be nil")
	}
}

// TestSSRFSafeTransportDialGuard 校验单独导出的 RoundTripper 在拨号层拦截
// 云元数据地址（永久拒绝集，任何配置下都不可达）。
func TestSSRFSafeTransportDialGuard(t *testing.T) {
	SetAllowPrivateUpstreams(false)
	t.Cleanup(func() { SetAllowPrivateUpstreams(false) })

	c := &http.Client{Transport: SSRFSafeTransport()}
	req, err := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := c.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected dial-layer SSRF block, got nil")
	}
	if !errors.Is(err, errSSRFBlocked) {
		t.Fatalf("Do() error = %v, want errSSRFBlocked", err)
	}
}

// TestSSRFSafeClientRedirectStrip 端到端校验导出 client 的跨主机重定向剥头：
// 上游 Authorization 不得随 30x 带往另一台主机。
func TestSSRFSafeClientRedirectStrip(t *testing.T) {
	withAllowPrivateUpstreams(t)

	var crossHostAuth string
	cross := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossHostAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer cross.Close()

	crossURL := strings.Replace(cross.URL, "127.0.0.1", "localhost", 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, crossURL+"/next", http.StatusFound)
	}))
	defer origin.Close()

	req, err := http.NewRequest(http.MethodGet, origin.URL, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer sk-upstream")
	resp, err := SSRFSafeHTTPClient().Do(req)
	if err != nil {
		t.Fatalf("do redirect: %v", err)
	}
	resp.Body.Close()
	if crossHostAuth != "" {
		t.Fatalf("cross-host redirect leaked Authorization: %q", crossHostAuth)
	}
}
