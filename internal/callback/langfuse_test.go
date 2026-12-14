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

package callback_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/callback"
)

// newLangfuseServer 起一个 mock 摄取接口；收到的 batch 经带缓冲 channel 交回测试
// （channel 建立 happens-before，避免 -race 误报）。
func newLangfuseServer(t *testing.T, status int, respBody string) (*httptest.Server, <-chan []map[string]any) {
	t.Helper()
	batches := make(chan []map[string]any, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/public/ingestion" {
			t.Errorf("path = %q，want /api/public/ingestion", r.URL.Path)
		}
		var payload struct {
			Batch []map[string]any `json:"batch"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("batch 解码失败：%v", err)
		}
		batches <- payload.Batch
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
	t.Cleanup(srv.Close)
	return srv, batches
}

func TestLangfuseDeliverBatchShape(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{"successes":[],"errors":[]}`)
	cfg := `{"host":"` + srv.URL + `","public_key":"pk-lf-1","secret_key":"sk-lf-1"}`
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open(langfuse) 失败：%v", err)
	}
	defer p.Close()

	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e := callback.Event{
		ID: "trace-1", RequestID: "req-1", Start: start, End: start.Add(2 * time.Second),
		CompletionAt: start.Add(300 * time.Millisecond),
		Path:         "/v1/chat/completions", Stream: true,
		ModelRequested: "gpt", ModelResolved: "ccr/gpt", Provider: "openai",
		APIKeyID: 7, UserID: 3, GroupID: 1, EndUser: "u-1", SessionID: "s-1",
		StatusCode: 200, LatencyMS: 2000, Attempts: 1,
		Input:  []byte(`{"model":"gpt","temperature":0.2,"messages":[{"role":"user","content":"hi"}]}`),
		Output: []byte(`{"role":"assistant","content":"hello"}`),
		Usage:  &callback.Usage{PromptTokens: 3, CompletionTokens: 5, TotalTokens: 8, PromptCacheReadTokens: 2},
	}
	if err := p.Deliver(context.Background(), []callback.Event{e}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	batch := <-batches
	if len(batch) != 2 {
		t.Fatalf("一个 Event 应产生 2 个摄取事件，实得 %d", len(batch))
	}
	types := map[string]bool{}
	for _, ev := range batch {
		types[ev["type"].(string)] = true
	}
	if !types["trace-create"] || !types["generation-create"] {
		t.Fatalf("事件类型不符：%v", batch)
	}

	trace := batch[0]["body"].(map[string]any)
	if trace["id"] != "trace-1" || trace["name"] != "aigate-chat" || trace["userId"] != "u-1" || trace["sessionId"] != "s-1" {
		t.Errorf("trace body 不符：%v", trace)
	}
	gen := batch[1]["body"].(map[string]any)
	if gen["traceId"] != "trace-1" || gen["model"] != "ccr/gpt" {
		t.Errorf("generation body 不符：%v", gen)
	}
	if gen["completionStartTime"] == nil || gen["startTime"] == nil || gen["endTime"] == nil {
		t.Errorf("时间字段缺失：%v", gen)
	}
	usage := gen["usageDetails"].(map[string]any)
	if usage["input"] != float64(3) || usage["output"] != float64(5) || usage["cache_read_input_tokens"] != float64(2) {
		t.Errorf("usageDetails 不符：%v", usage)
	}
	params := gen["modelParameters"].(map[string]any)
	if params["temperature"] != 0.2 {
		t.Errorf("modelParameters 应透传 temperature：%v", params)
	}
	meta := trace["metadata"].(map[string]any)
	if meta["request_id"] != "req-1" || meta["api_key_id"] != float64(7) {
		t.Errorf("metadata 缺 request_id/身份：%v", meta)
	}
}

func TestLangfuseDeliverBasicAuth(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	cfg := `{"host":"` + srv.URL + `","public_key":"pk","secret_key":"sk"}`
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer p.Close()
	if err := p.Deliver(context.Background(), []callback.Event{{ID: "t", Start: time.Now()}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Errorf("应使用 Basic auth，实得 %q", gotAuth)
	}
}

func TestLangfuseLogContentFalse(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	cfg := `{"host":"` + srv.URL + `","public_key":"pk","secret_key":"sk","log_content":false}`
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer p.Close()
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 200,
		Input: []byte(`{"a":1}`), Output: []byte(`{"b":2}`),
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	for _, ev := range <-batches {
		body := ev["body"].(map[string]any)
		if body["input"] != "redacted-by-aigate" || body["output"] != "redacted-by-aigate" {
			t.Errorf("log_content=false 时内容应脱敏：%v", body)
		}
	}
}

func TestLangfuseErrorLevel(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	cfg := `{"host":"` + srv.URL + `","public_key":"pk","secret_key":"sk"}`
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer p.Close()
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 429, Error: "rate limited",
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	gen := (<-batches)[1]["body"].(map[string]any)
	if gen["level"] != "ERROR" || gen["statusMessage"] != "rate limited" {
		t.Errorf("失败请求应标 ERROR：%v", gen)
	}
}

func TestLangfusePartialFailureIsNotFatal(t *testing.T) {
	body := `{"successes":[],"errors":[{"id":"e1","status":400,"message":"bad"}]}`
	srv, _ := newLangfuseServer(t, 207, body)
	cfg := `{"host":"` + srv.URL + `","public_key":"pk","secret_key":"sk"}`
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer p.Close()
	if err := p.Deliver(context.Background(), []callback.Event{{ID: "t", Start: time.Now()}}); err != nil {
		t.Errorf("207 部分失败不应返回错误：%v", err)
	}
}

func TestLangfuseHTTPErrorReturnsError(t *testing.T) {
	srv, _ := newLangfuseServer(t, http.StatusUnauthorized, `{"message":"unauthorized"}`)
	cfg := `{"host":"` + srv.URL + `","public_key":"pk","secret_key":"sk"}`
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer p.Close()
	if err := p.Deliver(context.Background(), []callback.Event{{ID: "t", Start: time.Now()}}); err == nil {
		t.Error("非 2xx 应返回错误")
	}
}

func TestLangfuseConfigValidation(t *testing.T) {
	cases := []struct{ name, cfg, wantSub string }{
		{"missing keys", `{"host":"http://x"}`, "public_key"},
		{"unknown field", `{"public_key":"p","secret_key":"s","nope":1}`, "unknown field"},
		{"bad host", `{"host":"ftp://x","public_key":"p","secret_key":"s"}`, "host"},
		{"bad timeout", `{"public_key":"p","secret_key":"s","timeout":"3"}`, "timeout"},
		{"zero timeout", `{"public_key":"p","secret_key":"s","timeout":"0s"}`, "timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := callback.Open(context.Background(), "langfuse", json.RawMessage(tc.cfg))
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v，want 含 %q", err, tc.wantSub)
			}
		})
	}
}
