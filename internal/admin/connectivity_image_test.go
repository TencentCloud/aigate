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

package admin_test

// 本文件钉住生图模型（openai-images）的连通性探测：只是一次 /v1/models 可达性检查，
// 不发真实生图请求、不产生计费，结果文案明确标注「可达性检查，不代表可成功出图」。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelConnectivity_ImageReachability(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	srv, _, adminToken := newAdminServer(t)

	var gotPaths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		if r.URL.Path != "/v1/models" {
			t.Errorf("image connectivity must only hit /v1/models, got %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"img-1"}]}`))
	}))
	defer upstream.Close()

	id := createProbeModel(t, srv, adminToken, "m-image", "openai-images", upstream.URL+"/v1")
	status, resp := probeModel(t, srv, adminToken, id)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (probe result in body)", status)
	}
	if !resp.OK {
		t.Fatalf("ok = false, message = %q", resp.Message)
	}
	if resp.LatencyMS <= 0 {
		t.Fatalf("latency_ms = %d, want > 0", resp.LatencyMS)
	}
	if !strings.Contains(resp.Reply, "reachability check") {
		t.Fatalf("reply = %q, want reachability check wording", resp.Reply)
	}
	if !strings.Contains(resp.Reply, "does not guarantee") {
		t.Fatalf("reply = %q, want the not-a-guarantee disclaimer", resp.Reply)
	}

	// 零生图请求：只允许 /v1/models 这一种路径，且至少打了一次。
	if len(gotPaths) == 0 {
		t.Fatal("upstream /v1/models was never called")
	}
	for _, p := range gotPaths {
		if p == "/v1/images/generations" {
			t.Fatal("image connectivity must not send a real image generation request")
		}
	}
}

// TestModelConnectivity_ImageReachabilityFailure：可达性检查失败时按既有探测口径返回
// ok=false 与 error_kind（探测失败仍以 HTTP 200 返回，不当作接口错误）。
func TestModelConnectivity_ImageReachabilityFailure(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	srv, _, adminToken := newAdminServer(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer upstream.Close()

	id := createProbeModel(t, srv, adminToken, "m-image-unauth", "openai-images", upstream.URL+"/v1")
	status, resp := probeModel(t, srv, adminToken, id)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (probe result in body)", status)
	}
	if resp.OK || resp.ErrorKind != "invalid_api_key" {
		t.Fatalf("resp = %+v, want ok=false kind=invalid_api_key", resp)
	}
	if resp.Message == "" {
		t.Fatal("failure response should carry message")
	}
}
