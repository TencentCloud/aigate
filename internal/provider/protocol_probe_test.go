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

package provider_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aigate/internal/provider"
)

// probeOrder 是对话协议端点探测的固定返回顺序。
var probeOrder = []string{"openai-responses", "anthropic-messages", "openai-completions"}

// recordedProbeRequest 是 mock 上游收到的单次探测请求快照。
type recordedProbeRequest struct {
	method           string
	path             string
	body             string
	contentType      string
	authorization    string
	apiKey           string
	anthropicVersion string
}

// startProbeUpstream 起一个按路径返回指定状态码的 mock 上游，并记录请求；
// 响应体带一个标记串，用于断言错误信息不回显上游响应体。
func startProbeUpstream(t *testing.T, statusByPath map[string]int) (*httptest.Server, func() []recordedProbeRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []recordedProbeRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, recordedProbeRequest{
			method:           r.Method,
			path:             r.URL.Path,
			body:             string(body),
			contentType:      r.Header.Get("Content-Type"),
			authorization:    r.Header.Get("Authorization"),
			apiKey:           r.Header.Get("x-api-key"),
			anthropicVersion: r.Header.Get("anthropic-version"),
		})
		mu.Unlock()
		code, ok := statusByPath[r.URL.Path]
		if !ok {
			code = http.StatusOK
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte("upstream-body-should-not-leak"))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []recordedProbeRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]recordedProbeRequest, len(got))
		copy(out, got)
		return out
	}
}

// TestProbeChatProtocols 覆盖三种状态码判定（400/401/429 视为支持，404/501 视为不支持，
// 5xx 视为该端点探测失败），并断言请求方法、空对象 body、Content-Type 与各协议请求头。
func TestProbeChatProtocols(t *testing.T) {
	allowPrivateForTest(t)

	cases := []struct {
		status    int
		supported bool
		wantError bool
	}{
		{http.StatusBadRequest, true, false},
		{http.StatusUnauthorized, true, false},
		{http.StatusTooManyRequests, true, false},
		{http.StatusNotFound, false, false},
		{http.StatusMethodNotAllowed, false, false},
		{http.StatusNotImplemented, false, false},
		{http.StatusInternalServerError, false, true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("status_%d", tc.status), func(t *testing.T) {
			upstream, requests := startProbeUpstream(t, map[string]int{
				"/v1/responses":        tc.status,
				"/v1/messages":         tc.status,
				"/v1/chat/completions": tc.status,
			})

			results := provider.ProbeChatProtocols(context.Background(), upstream.URL+"/v1/", "sk-probe")
			if len(results) != len(probeOrder) {
				t.Fatalf("len(results) = %d, want %d", len(results), len(probeOrder))
			}
			for i, wantProtocol := range probeOrder {
				got := results[i]
				if got.Protocol != wantProtocol {
					t.Errorf("results[%d].Protocol = %q, want %q", i, got.Protocol, wantProtocol)
				}
				if got.Status != tc.status {
					t.Errorf("%s: Status = %d, want %d", wantProtocol, got.Status, tc.status)
				}
				if got.Supported != tc.supported {
					t.Errorf("%s: Supported = %v, want %v", wantProtocol, got.Supported, tc.supported)
				}
				if tc.wantError && got.Error == "" {
					t.Errorf("%s: Error is empty, want non-empty for 5xx", wantProtocol)
				}
				if !tc.wantError && got.Error != "" {
					t.Errorf("%s: Error = %q, want empty", wantProtocol, got.Error)
				}
				if strings.Contains(got.Error, "upstream-body-should-not-leak") {
					t.Errorf("%s: Error leaks upstream body: %q", wantProtocol, got.Error)
				}
			}

			captured := requests()
			if len(captured) != len(probeOrder) {
				t.Fatalf("upstream received %d requests, want %d", len(captured), len(probeOrder))
			}
			byPath := make(map[string]recordedProbeRequest, len(captured))
			for _, req := range captured {
				if req.method != http.MethodPost {
					t.Errorf("%s: method = %q, want POST", req.path, req.method)
				}
				if strings.TrimSpace(req.body) != "{}" {
					t.Errorf("%s: body = %q, want {}", req.path, req.body)
				}
				if req.contentType != "application/json" {
					t.Errorf("%s: Content-Type = %q, want application/json", req.path, req.contentType)
				}
				byPath[req.path] = req
			}
			for _, path := range []string{"/v1/responses", "/v1/chat/completions"} {
				req, ok := byPath[path]
				if !ok {
					t.Errorf("upstream never received %s", path)
					continue
				}
				if req.authorization != "Bearer sk-probe" {
					t.Errorf("%s: Authorization = %q, want Bearer sk-probe", path, req.authorization)
				}
				if req.apiKey != "" {
					t.Errorf("%s: x-api-key = %q, want empty", path, req.apiKey)
				}
			}
			req, ok := byPath["/v1/messages"]
			if !ok {
				t.Fatal("upstream never received /v1/messages")
			}
			if req.apiKey != "sk-probe" {
				t.Errorf("/v1/messages: x-api-key = %q, want sk-probe", req.apiKey)
			}
			if req.anthropicVersion != "2023-06-01" {
				t.Errorf("/v1/messages: anthropic-version = %q, want 2023-06-01", req.anthropicVersion)
			}
			if req.authorization != "" {
				t.Errorf("/v1/messages: Authorization = %q, want empty", req.authorization)
			}
		})
	}
}

// TestProbeChatProtocolsMalformedBaseURL 断言无法解析或非 http(s) 的 base 不会 panic，
// 且三个协议结果都标记为不支持并带错误（不会发起网络请求）。
func TestProbeChatProtocolsMalformedBaseURL(t *testing.T) {
	for _, base := range []string{
		"://bad",
		"ftp://example.com",
		"http://",
		"not-a-url",
		"",
	} {
		t.Run(fmt.Sprintf("base_%q", base), func(t *testing.T) {
			results := provider.ProbeChatProtocols(context.Background(), base, "sk-probe")
			if len(results) != len(probeOrder) {
				t.Fatalf("len(results) = %d, want %d", len(results), len(probeOrder))
			}
			for i, wantProtocol := range probeOrder {
				got := results[i]
				if got.Protocol != wantProtocol {
					t.Errorf("results[%d].Protocol = %q, want %q", i, got.Protocol, wantProtocol)
				}
				if got.Supported {
					t.Errorf("%s: Supported = true, want false", wantProtocol)
				}
				if got.Error == "" {
					t.Errorf("%s: Error is empty, want non-empty", wantProtocol)
				}
			}
		})
	}
}
