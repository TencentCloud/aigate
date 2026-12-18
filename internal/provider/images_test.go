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
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/protocol"
	"aigate/internal/provider"
)

// imageUpstreamRequest 记录 mock 上游收到的一次请求，供断言出站形状。
type imageUpstreamRequest struct {
	method      string
	path        string
	auth        string
	contentType string
	custom      string
	body        []byte
}

// startImageUpstream 起一个回固定状态码与响应体的 mock 上游，并记录收到的请求。
func startImageUpstream(t *testing.T, status int, respBody []byte) (*httptest.Server, *imageUpstreamRequest) {
	t.Helper()
	allowPrivateForTest(t)
	got := &imageUpstreamRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.Path
		got.auth = r.Header.Get("Authorization")
		got.contentType = r.Header.Get("Content-Type")
		got.custom = r.Header.Get("X-Image-Custom")
		got.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(respBody)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func TestImageGenerations_PathAndAuth(t *testing.T) {
	respBody := []byte(`{"created":1,"data":[{"b64_json":"aGk="}]}`)
	srv, got := startImageUpstream(t, http.StatusOK, respBody)
	p := provider.GetProvider(protocol.TypeOpenAIImages)
	reqBody := []byte(`{"prompt":"a cat","model":"downstream-alias","seed":9007199254740993,"n":1}`)

	res, status, err := p.ImageGenerations(context.Background(), "sk-test", srv.URL+"/v1",
		"upstream-image-1", reqBody, map[string]string{"X-Image-Custom": "yes"})
	if err != nil || status != http.StatusOK {
		t.Fatalf("ImageGenerations = (%v, %d, %v)", res, status, err)
	}
	if got.method != http.MethodPost || got.path != "/v1/images/generations" {
		t.Fatalf("upstream request = %s %q, want POST /v1/images/generations", got.method, got.path)
	}
	if got.auth != "Bearer sk-test" || got.contentType != "application/json" || got.custom != "yes" {
		t.Fatalf("headers: auth=%q content-type=%q custom=%q", got.auth, got.contentType, got.custom)
	}
	// 只替换顶层 model 的字符串值，其余字节（含大整数精度、字段顺序）逐字保留。
	want := []byte(`{"prompt":"a cat","model":"upstream-image-1","seed":9007199254740993,"n":1}`)
	if !bytes.Equal(got.body, want) {
		t.Fatalf("upstream body = %s, want %s", got.body, want)
	}
	if !bytes.Equal(res.Body, respBody) {
		t.Fatalf("response body = %s, want %s", res.Body, respBody)
	}
}

func TestImageGenerations_AddsModelWhenAbsent(t *testing.T) {
	cases := []struct {
		name     string
		reqBody  string
		wantBody string
	}{
		{name: "regular", reqBody: `{"prompt":"a cat"}`, wantBody: `{"prompt":"a cat","model":"upstream-image-1"}`},
		{name: "empty object", reqBody: `{}`, wantBody: `{"model":"upstream-image-1"}`},
		{name: "empty object with space", reqBody: `{ }`, wantBody: `{ "model":"upstream-image-1"}`},
		{name: "trailing whitespace", reqBody: "{\"prompt\":\"a cat\"}  ", wantBody: `{"prompt":"a cat","model":"upstream-image-1"}`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			srv, got := startImageUpstream(t, http.StatusOK, []byte(`{"data":[]}`))
			p := provider.GetProvider(protocol.TypeOpenAIImages)
			if _, _, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
				"upstream-image-1", []byte(tt.reqBody), nil); err != nil {
				t.Fatalf("err = %v", err)
			}
			if string(got.body) != tt.wantBody {
				t.Fatalf("upstream body = %s, want %s", got.body, tt.wantBody)
			}
		})
	}
}

func TestImageGenerations_RejectsNonStringModel(t *testing.T) {
	srv, got := startImageUpstream(t, http.StatusOK, []byte(`{"data":[]}`))
	p := provider.GetProvider(protocol.TypeOpenAIImages)
	for _, reqBody := range []string{`{"model":null,"prompt":"a cat"}`, `{"model":42}`, `{"model":{"id":"m"}}`} {
		t.Run(reqBody, func(t *testing.T) {
			_, _, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
				"upstream-image-1", []byte(reqBody), nil)
			if !errors.Is(err, provider.ErrInvalidImageBody) {
				t.Fatalf("err = %v, want ErrInvalidImageBody", err)
			}
			if got.body != nil {
				t.Fatalf("upstream received %s, want no request", got.body)
			}
		})
	}
}

func TestImageGenerations_UsageInputTokens(t *testing.T) {
	respBody := []byte(`{"created":1,"data":[{"b64_json":"aGk="}],"usage":{"input_tokens":17,"output_tokens":5,"total_tokens":22}}`)
	srv, _ := startImageUpstream(t, http.StatusOK, respBody)
	p := provider.GetProvider(protocol.TypeOpenAIImages)

	res, status, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
		"upstream-image-1", []byte(`{"prompt":"a cat","model":"upstream-image-1"}`), nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("ImageGenerations = (%v, %d, %v)", res, status, err)
	}
	if res.Usage == nil {
		t.Fatal("usage = nil, want input_tokens mapped to PromptTokens")
	}
	// output/total 丢弃；total 由入口按「仅 200 时 total=prompt」重算。
	if res.Usage.PromptTokens != 17 || res.Usage.CompletionTokens != 0 || res.Usage.TotalTokens != 0 {
		t.Fatalf("usage = %+v, want {PromptTokens:17 CompletionTokens:0 TotalTokens:0}", res.Usage)
	}
	// 图片响应体不得经 sanitizeUsage 或任何改写（会触碰 data[].b64_json）。
	if !bytes.Equal(res.Body, respBody) {
		t.Fatalf("response body = %s, want %s", res.Body, respBody)
	}
}

func TestImageGenerations_UsageFallback(t *testing.T) {
	cases := []struct {
		name     string
		respBody string
	}{
		{name: "no usage", respBody: `{"data":[{"url":"https://example.com/a.png"}]}`},
		{name: "usage without token fields", respBody: `{"data":[{"url":"https://example.com/a.png"}],"usage":{"total_tokens":22}}`},
		{name: "zero input tokens", respBody: `{"data":[],"usage":{"input_tokens":0,"total_tokens":0}}`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := startImageUpstream(t, http.StatusOK, []byte(tt.respBody))
			p := provider.GetProvider(protocol.TypeOpenAIImages)
			// 3 个 UTF-8 字符 / 4 向上取整 = 1（按字符数而不是字节数估算）。
			res, _, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
				"upstream-image-1", []byte(`{"prompt":"一只猫","model":"upstream-image-1"}`), nil)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if res.Usage == nil || res.Usage.PromptTokens < 1 || res.Usage.TotalTokens != res.Usage.PromptTokens {
				t.Fatalf("fallback usage = %+v, want prompt>=1 and total=prompt", res.Usage)
			}
			if res.Usage.PromptTokens != 1 {
				t.Fatalf("fallback prompt = %d, want 1 (3 runes / 4, rounded up)", res.Usage.PromptTokens)
			}
			if !bytes.Equal(res.Body, []byte(tt.respBody)) {
				t.Fatalf("response body = %s, want %s", res.Body, tt.respBody)
			}
		})
	}
}

func TestImageGenerations_ReportedCost(t *testing.T) {
	srv, _ := startImageUpstream(t, http.StatusOK,
		[]byte(`{"data":[],"usage":{"input_tokens":9,"cost":0.0123}}`))
	p := provider.GetProvider(protocol.TypeOpenAIImages)
	res, _, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
		"upstream-image-1", []byte(`{"prompt":"a cat","model":"upstream-image-1"}`), nil)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Usage == nil || res.Usage.ReportedCost == nil || *res.Usage.ReportedCost != 0.0123 {
		t.Fatalf("usage = %+v, want ReportedCost=0.0123", res.Usage)
	}
	if res.Usage.PromptTokens != 9 {
		t.Fatalf("prompt = %d, want 9", res.Usage.PromptTokens)
	}
}

func TestImageGenerations_Errors(t *testing.T) {
	// 401/429/500 分别对应 classifyHTTPStatus 的 ErrInvalidAPIKey / ErrRateLimited /
	// ErrUpstreamServer；生成链路不把分类结果当 error 返回，而是透传状态码与错误体，
	// 由入口的 attemptHealthOutcome / 熔断判定消费（与 Embedding / ChatCompletion 同口径）。
	cases := []struct {
		name     string
		status   int
		respBody string
	}{
		{name: "401", status: http.StatusUnauthorized, respBody: `{"error":{"message":"bad key"}}`},
		{name: "429", status: http.StatusTooManyRequests, respBody: `{"error":{"message":"slow down"}}`},
		{name: "500", status: http.StatusInternalServerError, respBody: `{"error":{"message":"oops"}}`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := startImageUpstream(t, tt.status, []byte(tt.respBody))
			p := provider.GetProvider(protocol.TypeOpenAIImages)
			res, status, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
				"upstream-image-1", []byte(`{"prompt":"a cat","model":"upstream-image-1"}`), nil)
			if err != nil {
				t.Fatalf("err = %v, want nil (status passthrough)", err)
			}
			if status != tt.status {
				t.Fatalf("status = %d, want %d", status, tt.status)
			}
			if res == nil || !bytes.Equal(res.Body, []byte(tt.respBody)) {
				t.Fatalf("response body = %v, want %q unchanged", res, tt.respBody)
			}
			if res.Usage != nil {
				t.Fatalf("usage = %+v, want nil on non-200", res.Usage)
			}
		})
	}

	for _, body := range []string{`[1,2,3]`, `null`, ``} {
		t.Run("non object body "+body, func(t *testing.T) {
			p := provider.GetProvider(protocol.TypeOpenAIImages)
			_, _, err := p.ImageGenerations(context.Background(), "", "http://127.0.0.1:1/v1",
				"upstream-image-1", []byte(body), nil)
			if !errors.Is(err, provider.ErrInvalidImageBody) {
				t.Fatalf("err = %v, want ErrInvalidImageBody", err)
			}
		})
	}
}

// TestImageGenerations_ErrorBodyUsageIgnored 钉住 status 门控：非 200 的错误响应体
// 即使恰好带 usage.input_tokens 也不得产出 Usage（否则入口会记出 prompt>0、total=0 的
// 不一致行），错误体仍逐字节透传。
func TestImageGenerations_ErrorBodyUsageIgnored(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			respBody := []byte(`{"error":{"message":"bad key"},"usage":{"input_tokens":17,"cost":0.9}}`)
			srv, _ := startImageUpstream(t, status, respBody)
			p := provider.GetProvider(protocol.TypeOpenAIImages)

			res, gotStatus, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
				"upstream-image-1", []byte(`{"prompt":"a cat","model":"upstream-image-1"}`), nil)
			if err != nil {
				t.Fatalf("err = %v, want nil (status passthrough)", err)
			}
			if gotStatus != status {
				t.Fatalf("status = %d, want %d", gotStatus, status)
			}
			if res == nil || !bytes.Equal(res.Body, respBody) {
				t.Fatalf("response body = %v, want %q unchanged", res, respBody)
			}
			if res.Usage != nil {
				t.Fatalf("usage = %+v, want nil on non-200 even when error body carries usage", res.Usage)
			}
		})
	}
}

func TestImageGenerations_UpstreamBodyTooLarge(t *testing.T) {
	allowPrivateForTest(t)
	// 上游响应超过 64 MiB：ReadUpstreamBody 必须报错，不能静默截断成半张图片。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := bytes.Repeat([]byte("x"), 64<<10)
		w.WriteHeader(http.StatusOK)
		for written := 0; written <= 64<<20; {
			n, err := w.Write(chunk)
			if err != nil {
				return
			}
			written += n
		}
	}))
	defer srv.Close()
	p := provider.GetProvider(protocol.TypeOpenAIImages)
	res, status, err := p.ImageGenerations(context.Background(), "", srv.URL+"/v1",
		"upstream-image-1", []byte(`{"prompt":"a cat","model":"upstream-image-1"}`), nil)
	if err == nil || !strings.Contains(err.Error(), "upstream response too large") {
		t.Fatalf("err = %v, want upstream response too large", err)
	}
	if res != nil || status != 0 {
		t.Fatalf("result = (%v, %d), want (nil, 0)", res, status)
	}
}

func TestImageGenerations_Unsupported(t *testing.T) {
	for _, mt := range []string{
		protocol.TypeAnthropicMessages,
		protocol.TypeGeminiGenerateContent,
		protocol.TypeOpenAIResponses,
	} {
		t.Run(mt, func(t *testing.T) {
			res, status, err := provider.GetProvider(mt).ImageGenerations(context.Background(),
				"k", "http://127.0.0.1:1", "m", []byte(`{}`), nil)
			if !errors.Is(err, provider.ErrImageGenerationNotSupported) {
				t.Fatalf("GetProvider(%q).ImageGenerations err = %v, want ErrImageGenerationNotSupported", mt, err)
			}
			if res != nil || status != 0 {
				t.Fatalf("result = (%v, %d), want (nil, 0)", res, status)
			}
		})
	}
}
