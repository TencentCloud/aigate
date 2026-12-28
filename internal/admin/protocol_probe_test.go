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

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type probeProtocolsResp struct {
	Protocols []string                   `json:"protocols"`
	Results   []probeProtocolEndpointRes `json:"results"`
}

type probeProtocolEndpointRes struct {
	Protocol  string `json:"protocol"`
	Supported bool   `json:"supported"`
	Status    int    `json:"status"`
	Error     string `json:"error"`
}

type recordedProtocolProbe struct {
	method           string
	path             string
	authorization    string
	apiKey           string
	anthropicVersion string
}

// startProtocolProbeUpstream 起一个按路径返回状态码的 mock 上游并记录收到的请求头。
func startProtocolProbeUpstream(t *testing.T, statusByPath map[string]int) (*httptest.Server, func() []recordedProtocolProbe) {
	t.Helper()
	var mu sync.Mutex
	var got []recordedProtocolProbe
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, recordedProtocolProbe{
			method:           r.Method,
			path:             r.URL.Path,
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
	}))
	t.Cleanup(srv.Close)
	return srv, func() []recordedProtocolProbe {
		mu.Lock()
		defer mu.Unlock()
		out := make([]recordedProtocolProbe, len(got))
		copy(out, got)
		return out
	}
}

// TestProbeProtocolsEndpoint 覆盖用请求里的 api_key 调用探测接口：
// 响应 200，results 按固定优先级排序，protocols 只包含探测为支持的协议。
func TestProbeProtocolsEndpoint(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream, requests := startProtocolProbeUpstream(t, map[string]int{
		"/v1/responses":        http.StatusNotFound,
		"/v1/messages":         http.StatusOK,
		"/v1/chat/completions": http.StatusTooManyRequests,
	})

	srv, _, adminToken := newAdminServer(t)
	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models/probe-protocols", adminToken, map[string]any{
		"url":     upstream.URL + "/v1",
		"api_key": "sk-inline",
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[probeProtocolsResp](t, body)

	if len(got.Results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(got.Results))
	}
	wantOrder := []string{"openai-responses", "anthropic-messages", "openai-completions"}
	wantStatus := []int{http.StatusNotFound, http.StatusOK, http.StatusTooManyRequests}
	wantSupported := []bool{false, true, true}
	for i := range wantOrder {
		r := got.Results[i]
		if r.Protocol != wantOrder[i] || r.Status != wantStatus[i] || r.Supported != wantSupported[i] {
			t.Errorf("results[%d] = %+v, want protocol=%s status=%d supported=%v",
				i, r, wantOrder[i], wantStatus[i], wantSupported[i])
		}
		if r.Error != "" {
			t.Errorf("results[%d].Error = %q, want empty", i, r.Error)
		}
	}
	wantProtocols := []string{"anthropic-messages", "openai-completions"}
	if len(got.Protocols) != len(wantProtocols) {
		t.Fatalf("protocols = %v, want %v", got.Protocols, wantProtocols)
	}
	for i := range wantProtocols {
		if got.Protocols[i] != wantProtocols[i] {
			t.Errorf("protocols[%d] = %q, want %q", i, got.Protocols[i], wantProtocols[i])
		}
	}

	seen := requests()
	if len(seen) != 3 {
		t.Fatalf("upstream received %d requests, want 3", len(seen))
	}
	for _, req := range seen {
		if req.method != http.MethodPost {
			t.Errorf("%s: method = %q, want POST", req.path, req.method)
		}
		switch req.path {
		case "/v1/chat/completions", "/v1/responses":
			if req.authorization != "Bearer sk-inline" {
				t.Errorf("%s: Authorization = %q, want Bearer sk-inline", req.path, req.authorization)
			}
		case "/v1/messages":
			if req.apiKey != "sk-inline" || req.anthropicVersion != "2023-06-01" {
				t.Errorf("/v1/messages: x-api-key=%q anthropic-version=%q", req.apiKey, req.anthropicVersion)
			}
		default:
			t.Errorf("unexpected upstream path %q", req.path)
		}
	}
}

// TestProbeProtocolsEndpoint_WithCredential 覆盖 credential_id 路径会解析凭据首条
// header 密钥并用它发送正确的鉴权头。
func TestProbeProtocolsEndpoint_WithCredential(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream, requests := startProtocolProbeUpstream(t, nil)

	srv, _, adminToken := newAdminServer(t)
	cred := createCredential(t, srv, adminToken, "probe-cred", []map[string]any{
		headerSecret("api_key", "sk-cred"),
	}, nil)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models/probe-protocols", adminToken, map[string]any{
		"url":           upstream.URL,
		"credential_id": cred.ID,
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[probeProtocolsResp](t, body)
	if len(got.Protocols) != 3 || len(got.Results) != 3 {
		t.Fatalf("unexpected response: %+v", got)
	}
	wantProtocols := []string{"openai-responses", "anthropic-messages", "openai-completions"}
	for i, want := range wantProtocols {
		if got.Protocols[i] != want {
			t.Errorf("protocols[%d] = %q, want %q", i, got.Protocols[i], want)
		}
	}

	seen := requests()
	if len(seen) != 3 {
		t.Fatalf("upstream received %d requests, want 3", len(seen))
	}
	for _, req := range seen {
		switch req.path {
		case "/v1/chat/completions", "/v1/responses":
			if req.authorization != "Bearer sk-cred" {
				t.Errorf("%s: Authorization = %q, want Bearer sk-cred", req.path, req.authorization)
			}
		case "/v1/messages":
			if req.apiKey != "sk-cred" {
				t.Errorf("/v1/messages: x-api-key = %q, want sk-cred", req.apiKey)
			}
		default:
			t.Errorf("unexpected upstream path %q", req.path)
		}
	}
}

// TestProbeProtocolsEndpoint_Validation 覆盖输入校验错误返回 400，以及凭据不存在时
// 返回与 discover 同口径的 404。
func TestProbeProtocolsEndpoint_Validation(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	t.Run("missing url", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models/probe-protocols", adminToken, map[string]any{
			"api_key": "sk-x",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "url is required" {
			t.Errorf("error message = %q, want url is required", msg)
		}
	})

	t.Run("blank url", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models/probe-protocols", adminToken, map[string]any{
			"url": "   ",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("missing credential", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models/probe-protocols", adminToken, map[string]any{
			"url":           "http://upstream.invalid",
			"credential_id": 999999,
		})
		assertStatus(t, status, http.StatusNotFound, body)
		if msg := decodeError(t, body).Error.Message; msg != "credential not found" {
			t.Errorf("error message = %q, want credential not found", msg)
		}
	})
}

// TestProbeProtocolsEndpoint_PartialFailure 覆盖某个端点 5xx 时整体仍返回 200：
// 失败端点带非空 error 且不支持，其余支持端点仍出现在 protocols 中。
func TestProbeProtocolsEndpoint_PartialFailure(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream, _ := startProtocolProbeUpstream(t, map[string]int{
		"/v1/responses":        http.StatusInternalServerError,
		"/v1/messages":         http.StatusOK,
		"/v1/chat/completions": http.StatusOK,
	})

	srv, _, adminToken := newAdminServer(t)
	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models/probe-protocols", adminToken, map[string]any{
		"url":     upstream.URL + "/v1",
		"api_key": "sk-inline",
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[probeProtocolsResp](t, body)
	if len(got.Results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(got.Results))
	}
	failed := got.Results[0]
	if failed.Protocol != "openai-responses" || failed.Supported || failed.Status != http.StatusInternalServerError || failed.Error == "" {
		t.Errorf("failed endpoint result = %+v", failed)
	}
	for _, i := range []int{1, 2} {
		if !got.Results[i].Supported {
			t.Errorf("results[%d] should be supported: %+v", i, got.Results[i])
		}
	}
	wantProtocols := []string{"anthropic-messages", "openai-completions"}
	if len(got.Protocols) != len(wantProtocols) {
		t.Fatalf("protocols = %v, want %v", got.Protocols, wantProtocols)
	}
	for i := range wantProtocols {
		if got.Protocols[i] != wantProtocols[i] {
			t.Errorf("protocols[%d] = %q, want %q", i, got.Protocols[i], wantProtocols[i])
		}
	}
}
