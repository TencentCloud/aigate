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
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

// TestSSRFSafeDialContextExport 覆盖导出的安全拨号器：严格模式拒绝回环目标，
// 放行私网后可连到 loopback 监听，永久拒绝集（云元数据）在任何配置下都拒绝。
func TestSSRFSafeDialContextExport(t *testing.T) {
	SetAllowPrivateUpstreams(false)
	t.Cleanup(func() { SetAllowPrivateUpstreams(false) })

	// 严格模式：回环目标在拨号层被拒绝。
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, err := SSRFSafeDialContext(ctx, "tcp", "127.0.0.1:1")
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || !errors.Is(err, errSSRFBlocked) {
		t.Fatalf("strict dial error = %v, want errSSRFBlocked", err)
	}

	// 永久拒绝集：即使放行私网也必须拦截（云元数据地址）。
	SetAllowPrivateUpstreams(true)
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	conn, err = SSRFSafeDialContext(ctx2, "tcp", "169.254.169.254:25")
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || !errors.Is(err, errSSRFBlocked) {
		t.Fatalf("metadata dial error = %v, want errSSRFBlocked", err)
	}

	// 放行私网：loopback 监听应可连通。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	ctx3, cancel3 := context.WithTimeout(context.Background(), time.Second)
	defer cancel3()
	conn, err = SSRFSafeDialContext(ctx3, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("allow-private dial: %v", err)
	}
	defer conn.Close()
	select {
	case c := <-accepted:
		if c == nil {
			t.Fatal("listener accept returned nil connection")
		}
		_ = c.Close()
	case <-time.After(time.Second):
		t.Fatal("listener did not accept dialed connection")
	}
}
