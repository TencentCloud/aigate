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

package proxy

// 本文件是 Responses 错误信封白盒用例：校验路由判定、状态码→类型兜底、
// 护栏/配额/限流共享写出口的分流，以及 chat 路由旧信封不被影响。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// TestIsResponsesIngressRoute 覆盖创建入口、三个生命周期端点（路径回退与 ServeMux 模式）
// 以及非 Responses 路由与相似前缀。
func TestIsResponsesIngressRoute(t *testing.T) {
	patternReq := func(method, pattern string) *http.Request {
		r := httptest.NewRequest(method, "/ignored", nil)
		r.Pattern = pattern
		return r
	}
	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{name: "create path", req: httptest.NewRequest(http.MethodPost, "/v1/responses", nil), want: true},
		{name: "get path", req: httptest.NewRequest(http.MethodGet, "/v1/responses/resp_1", nil), want: true},
		{name: "delete path", req: httptest.NewRequest(http.MethodDelete, "/v1/responses/resp_1", nil), want: true},
		{name: "cancel path", req: httptest.NewRequest(http.MethodPost, "/v1/responses/resp_1/cancel", nil), want: true},
		{name: "create pattern", req: patternReq(http.MethodPost, "POST /v1/responses"), want: true},
		{name: "cancel pattern", req: patternReq(http.MethodPost, "POST /v1/responses/{id}/cancel"), want: true},
		{name: "chat", req: httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil), want: false},
		{name: "messages", req: httptest.NewRequest(http.MethodPost, "/v1/messages", nil), want: false},
		{name: "similar prefix", req: httptest.NewRequest(http.MethodGet, "/v1/responsesfoo", nil), want: false},
		{name: "nil request", req: nil, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isResponsesIngressRoute(tc.req); got != tc.want {
				t.Fatalf("isResponsesIngressRoute = %v, want %v", got, tc.want)
			}
		})
	}
}

// decodeErrorObject 解码响应体里的 error 对象。
func decodeErrorObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var payload struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if payload.Error == nil {
		t.Fatalf("missing error object: %q", rec.Body.String())
	}
	return payload.Error
}

func assertResponsesShaped(t *testing.T, errObj map[string]any) {
	t.Helper()
	if typ, _ := errObj["type"].(string); typ == "" {
		t.Fatalf("error.type = %v, want non-empty string", errObj["type"])
	}
	if msg, _ := errObj["message"].(string); msg == "" {
		t.Fatalf("error.message = %v, want non-empty string", errObj["message"])
	}
	for _, field := range []string{"param", "code"} {
		v, ok := errObj[field]
		if !ok {
			t.Fatalf("error.%s missing: %v", field, errObj)
		}
		if v == nil {
			continue
		}
		if _, ok := v.(string); !ok {
			t.Fatalf("error.%s = %v (%T), want string or null", field, v, v)
		}
	}
}

// TestWriteResponsesErrorStatusType：未给类型时按状态码兜底，param/code 保持 null。
func TestWriteResponsesErrorStatusType(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{status: http.StatusBadRequest, want: "invalid_request_error"},
		{status: http.StatusNotFound, want: "invalid_request_error"},
		{status: http.StatusRequestEntityTooLarge, want: "invalid_request_error"},
		{status: http.StatusUnauthorized, want: "authentication_error"},
		{status: http.StatusForbidden, want: "permission_error"},
		{status: http.StatusTooManyRequests, want: "rate_limit_error"},
		{status: http.StatusInternalServerError, want: "server_error"},
		{status: http.StatusBadGateway, want: "server_error"},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeResponsesError(rec, tc.status, "boom")
		if rec.Code != tc.status {
			t.Fatalf("status = %d, want %d", rec.Code, tc.status)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}
		errObj := decodeErrorObject(t, rec)
		assertResponsesShaped(t, errObj)
		if errObj["type"] != tc.want {
			t.Fatalf("type = %v, want %q", errObj["type"], tc.want)
		}
		if errObj["message"] != "boom" {
			t.Fatalf("message = %v, want boom", errObj["message"])
		}
		if errObj["param"] != nil || errObj["code"] != nil {
			t.Fatalf("param/code = %v/%v, want nil/nil", errObj["param"], errObj["code"])
		}
	}
}

// TestWriteResponsesGuardrailErrorPreservesExtras：护栏适配保留自定义 type 与扩展字段。
func TestWriteResponsesGuardrailErrorPreservesExtras(t *testing.T) {
	rec := httptest.NewRecorder()
	writeResponsesGuardrailError(rec, http.StatusBadRequest, guardrailErrorDetail{
		Type:          guardrailViolationType,
		Message:       "request blocked by guardrail: g1",
		GuardrailName: "g1",
		GuardrailKind: "keyword",
		Stage:         "post_call",
		Categories:    []string{"pii", "secret"},
	})
	errObj := decodeErrorObject(t, rec)
	assertResponsesShaped(t, errObj)
	if errObj["type"] != guardrailViolationType {
		t.Fatalf("type = %v, want %s", errObj["type"], guardrailViolationType)
	}
	for key, want := range map[string]any{
		"guardrail_name": "g1",
		"guardrail_kind": "keyword",
		"stage":          "post_call",
	} {
		if errObj[key] != want {
			t.Fatalf("error.%s = %v, want %v", key, errObj[key], want)
		}
	}
	cats, _ := errObj["categories"].([]any)
	if len(cats) != 2 || cats[0] != "pii" || cats[1] != "secret" {
		t.Fatalf("categories = %v, want [pii secret]", errObj["categories"])
	}
}

// TestWriteIngressQuotaAndRateLimitBranchByRoute：共享写出口在 Responses 路由走官方信封，
// 在 chat 路由保持旧信封（数字 code）。
func TestWriteIngressQuotaAndRateLimitBranchByRoute(t *testing.T) {
	h := &Handler{quotaExceededStatus: http.StatusTooManyRequests}
	key := &model.APIKey{ID: 1}
	resolved := &model.Resolved{}
	st := quota.Status{
		Exceeded:   true,
		Kind:       "key",
		Unit:       quota.UnitCost,
		Currency:   "USD",
		RetryAfter: 2 * time.Second,
	}
	responsesReq := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	chatReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	rec := httptest.NewRecorder()
	h.writeIngressQuotaExceeded(rec, responsesReq, key, resolved, st)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("responses quota status = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("responses quota missing Retry-After")
	}
	errObj := decodeErrorObject(t, rec)
	assertResponsesShaped(t, errObj)
	if errObj["type"] != "rate_limit_error" || errObj["unit"] != quota.UnitCost || errObj["currency"] != "USD" {
		t.Fatalf("responses quota error = %v", errObj)
	}

	rec = httptest.NewRecorder()
	h.writeIngressQuotaExceeded(rec, chatReq, key, resolved, st)
	var legacy struct {
		Error struct {
			Type string `json:"type"`
			Code int    `json:"code"`
			Unit string `json:"unit"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &legacy); err != nil {
		t.Fatalf("decode chat error body: %v", err)
	}
	if legacy.Error.Type != "error" || legacy.Error.Code != http.StatusTooManyRequests || legacy.Error.Unit != quota.UnitCost {
		t.Fatalf("chat quota envelope changed: %+v", legacy.Error)
	}

	rec = httptest.NewRecorder()
	h.writeRateLimitExceeded(rec, responsesReq, "Key rate limit exceeded (rpm)", time.Second)
	errObj = decodeErrorObject(t, rec)
	assertResponsesShaped(t, errObj)
	if errObj["type"] != "rate_limit_error" {
		t.Fatalf("responses rate limit type = %v", errObj["type"])
	}

	rec = httptest.NewRecorder()
	h.writeRateLimitExceeded(rec, chatReq, "Key rate limit exceeded (rpm)", time.Second)
	if err := json.Unmarshal(rec.Body.Bytes(), &legacy); err != nil {
		t.Fatalf("decode chat rate limit body: %v", err)
	}
	if legacy.Error.Type != "error" || legacy.Error.Code != http.StatusTooManyRequests {
		t.Fatalf("chat rate limit envelope changed: %+v", legacy.Error)
	}
}
