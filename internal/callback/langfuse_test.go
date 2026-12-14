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
	"encoding/base64"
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

// openLangfuse 用给定配置打开插件并登记关闭。
func openLangfuse(t *testing.T, cfg string) callback.Plugin {
	t.Helper()
	p, err := callback.Open(context.Background(), "langfuse", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open(langfuse) 失败：%v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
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
	if usage["input"] != float64(1) || usage["output"] != float64(5) || usage["cache_read_input_tokens"] != float64(2) {
		t.Errorf("usageDetails 不符（input 应扣除 cache_read）：%v", usage)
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
	authCh := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCh <- r.Header.Get("Authorization")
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
	var gotAuth string
	select {
	case gotAuth = <-authCh:
	case <-time.After(2 * time.Second):
		t.Fatal("mock 服务未收到请求")
	}
	const prefix = "Basic "
	if !strings.HasPrefix(gotAuth, prefix) {
		t.Fatalf("应使用 Basic auth，实得 %q", gotAuth)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(gotAuth, prefix))
	if err != nil {
		t.Fatalf("Basic 凭据解码失败：%v", err)
	}
	user, pass, ok := strings.Cut(string(raw), ":")
	if !ok || user != "pk" || pass != "sk" {
		t.Errorf("Basic 凭据应为 public_key:secret_key，实得 %q", string(raw))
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

func TestLangfuseRedactionKeepsModelParameters(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk","log_content":false}`)
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 200,
		Input:  []byte(`{"temperature":0.2,"messages":[{"role":"user","content":"secret"}]}`),
		Output: []byte(`{"role":"assistant","content":"secret"}`),
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	batch := <-batches
	for _, ev := range batch {
		body := ev["body"].(map[string]any)
		if body["input"] != "redacted-by-aigate" || body["output"] != "redacted-by-aigate" {
			t.Errorf("log_content=false 时内容应脱敏：%v", body)
		}
	}
	gen := batch[1]["body"].(map[string]any)
	params, ok := gen["modelParameters"].(map[string]any)
	if !ok || params["temperature"] != 0.2 {
		t.Errorf("脱敏不应影响 modelParameters：%v", gen["modelParameters"])
	}
	if _, ok := params["messages"]; ok {
		t.Errorf("messages 不应进入 modelParameters：%v", params)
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

// TestLangfuseLateStreamFailureIsError：客户端 200 但记账点 502 的半截流也须标 ERROR，
// 并把记账状态写进 metadata.billing_status_code。
func TestLangfuseLateStreamFailureIsError(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 200, Error: "Bad Gateway", BillingStatusCode: 502,
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	batch := <-batches
	gen := batch[1]["body"].(map[string]any)
	if gen["level"] != "ERROR" || gen["statusMessage"] != "Bad Gateway" {
		t.Errorf("半截流失败应标 ERROR 且带错误文案：%v", gen)
	}
	for _, ev := range batch {
		meta := ev["body"].(map[string]any)["metadata"].(map[string]any)
		if meta["billing_status_code"] != float64(502) {
			t.Errorf("metadata 应含 billing_status_code=502：%v", meta)
		}
	}
}

// TestLangfuseUnknownStatusFallsBack：无错误文案且 StatusText 为空时兜底为 request failed。
func TestLangfuseUnknownStatusFallsBack(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 599,
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	gen := (<-batches)[1]["body"].(map[string]any)
	if gen["level"] != "ERROR" || gen["statusMessage"] != "request failed" {
		t.Errorf("未知状态码应兜底错误文案：%v", gen)
	}
}

// TestLangfuseRedactsStatusMessage：log_content=false 时错误文案不得随 statusMessage 外发。
func TestLangfuseRedactsStatusMessage(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk","log_content":false}`)
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 429, Error: "rate limited",
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	gen := (<-batches)[1]["body"].(map[string]any)
	if gen["level"] != "ERROR" || gen["statusMessage"] != "redacted-by-aigate" {
		t.Errorf("log_content=false 时 statusMessage 应脱敏：%v", gen)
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

func TestLangfuseMultiEventBatch(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := p.Deliver(context.Background(), []callback.Event{
		{ID: "trace-a", Start: start, StatusCode: 200},
		{ID: "trace-b", Start: start.Add(time.Second), StatusCode: 200},
	}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	batch := <-batches
	if len(batch) != 4 {
		t.Fatalf("2 个 Event 应产生 4 个摄取事件，实得 %d", len(batch))
	}
	seen := map[string]bool{}
	for i, ev := range batch {
		id, _ := ev["id"].(string)
		if id == "" {
			t.Fatalf("第 %d 个信封 id 为空：%v", i, ev)
		}
		if seen[id] {
			t.Fatalf("信封 id 重复：%q", id)
		}
		seen[id] = true
		wantType := "trace-create"
		if i%2 == 1 {
			wantType = "generation-create"
		}
		if ev["type"] != wantType {
			t.Fatalf("第 %d 个信封类型 = %v，want %s", i, ev["type"], wantType)
		}
	}
	for i, traceID := range []string{"trace-a", "trace-b"} {
		tb := batch[2*i]["body"].(map[string]any)
		gb := batch[2*i+1]["body"].(map[string]any)
		if tb["id"] != traceID || gb["traceId"] != traceID {
			t.Fatalf("第 %d 对事件未指向 %q：trace=%v generation=%v", i, traceID, tb, gb)
		}
	}
}

func TestLangfuseOmitsUsageWhenNil(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{ID: "t", Start: time.Now()}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	gen := (<-batches)[1]["body"].(map[string]any)
	if _, ok := gen["usageDetails"]; ok {
		t.Errorf("Usage 为 nil 时不应输出 usageDetails：%v", gen)
	}
}

func TestLangfuseUsageInputClamped(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), StatusCode: 200,
		Usage: &callback.Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3, PromptCacheReadTokens: 5},
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	usage := (<-batches)[1]["body"].(map[string]any)["usageDetails"].(map[string]any)
	if usage["input"] != float64(0) {
		t.Errorf("cache_read 超过 prompt 时 input 应钳位为 0：%v", usage)
	}
}

func TestLangfuseMetadataOmitsZeroFields(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{ID: "t", Start: time.Now(), StatusCode: 200}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	trace := (<-batches)[0]["body"].(map[string]any)
	meta := trace["metadata"].(map[string]any)
	for _, k := range []string{"request_id", "api_key_id", "user_id", "group_id"} {
		if _, ok := meta[k]; ok {
			t.Errorf("零值/空值不应出现在 metadata：%q = %v", k, meta[k])
		}
	}
	for _, k := range []string{"userId", "sessionId"} {
		if _, ok := trace[k]; ok {
			t.Errorf("空值不应出现在 trace body：%q = %v", k, trace[k])
		}
	}
}

func TestLangfuseContentEncoding(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), Input: []byte("plain text"),
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	batch := <-batches
	trace := batch[0]["body"].(map[string]any)
	if trace["input"] != "plain text" {
		t.Errorf("非 JSON 正文应原样作为字符串：%v", trace["input"])
	}
	if _, ok := trace["output"]; ok {
		t.Errorf("空正文应省略 output：%v", trace)
	}
	gen := batch[1]["body"].(map[string]any)
	if _, ok := gen["modelParameters"]; ok {
		t.Errorf("非对象正文不应产生 modelParameters：%v", gen)
	}
}

func TestLangfuseTraceNames(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	now := time.Now()
	if err := p.Deliver(context.Background(), []callback.Event{
		{ID: "m", Start: now, Path: "/v1/messages"},
		{ID: "r", Start: now, Path: "/v1/responses"},
	}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	batch := <-batches
	for i, want := range []string{"aigate-messages", "aigate-responses"} {
		for _, ev := range batch[2*i : 2*i+2] {
			body := ev["body"].(map[string]any)
			if body["name"] != want {
				t.Fatalf("path %q 的 name = %v，want %q", []string{"/v1/messages", "/v1/responses"}[i], body["name"], want)
			}
		}
	}
}

func TestLangfuseModelParameters(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	input := `{"messages":[{"role":"user","content":"hi"}],"temperature":0.1,` +
		`"stop":["a","b"],"stop_sequences":["x"],"seed":["mixed",1]}`
	if err := p.Deliver(context.Background(), []callback.Event{{
		ID: "t", Start: time.Now(), Input: []byte(input),
	}}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	gen := (<-batches)[1]["body"].(map[string]any)
	params := gen["modelParameters"].(map[string]any)
	if _, ok := params["messages"]; ok {
		t.Errorf("messages 不应进入 modelParameters：%v", params)
	}
	stop, ok := params["stop"].([]any)
	if !ok || len(stop) != 2 || stop[0] != "a" || stop[1] != "b" {
		t.Errorf("stop 字符串数组应原样透传：%v", params["stop"])
	}
	if _, ok := params["stop_sequences"]; !ok {
		t.Errorf("stop_sequences 应透传：%v", params)
	}
	if _, ok := params["seed"]; ok {
		t.Errorf("混类型数组应丢弃：%v", params["seed"])
	}
	if params["temperature"] != 0.1 {
		t.Errorf("temperature 应透传：%v", params)
	}
}

func TestLangfuseTimestampsParse(t *testing.T) {
	srv, batches := newLangfuseServer(t, http.StatusOK, `{}`)
	p := openLangfuse(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{
		{ID: "zero-start"},
		{ID: "with-start", Start: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)},
	}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	checkTS := func(i int, field string, v any) {
		ts, _ := v.(string)
		if ts == "" {
			t.Fatalf("第 %d 个事件 %s 为空", i, field)
		}
		if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
			t.Fatalf("第 %d 个事件 %s 不可解析：%q", i, field, ts)
		}
	}
	for i, ev := range <-batches {
		checkTS(i, "timestamp", ev["timestamp"])
		body := ev["body"].(map[string]any)
		if ev["type"] == "trace-create" {
			checkTS(i, "body.timestamp", body["timestamp"])
		} else {
			checkTS(i, "body.startTime", body["startTime"])
			checkTS(i, "body.endTime", body["endTime"])
		}
	}
}

func TestLangfuseNetworkErrorReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	srv.Close()
	p := openLangfuse(t, `{"host":"`+addr+`","public_key":"pk","secret_key":"sk","timeout":"500ms"}`)
	if err := p.Deliver(context.Background(), []callback.Event{{ID: "t", Start: time.Now()}}); err == nil {
		t.Error("网络错误应返回错误")
	}
}

func TestLangfuseConfigSharedParserRejectsBadHost(t *testing.T) {
	cases := []struct{ name, cfg, want string }{
		{"userinfo", `{"host":"https://pk:sk@x","public_key":"p","secret_key":"s"}`, "host"},
		{"query", `{"host":"https://x?foo=1","public_key":"p","secret_key":"s"}`, "host"},
		{"fragment", `{"host":"https://x#","public_key":"p","secret_key":"s"}`, "host"},
		{"zero timeout", `{"public_key":"p","secret_key":"s","timeout":"0s"}`, "timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := callback.Open(context.Background(), "langfuse", json.RawMessage(tc.cfg))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v，want 含 %q", err, tc.want)
			}
		})
	}
}

func TestLangfuseConfigValidation(t *testing.T) {
	cases := []struct{ name, cfg, wantSub string }{
		{"missing keys", `{"host":"http://x"}`, "public_key"},
		{"unknown field", `{"public_key":"p","secret_key":"s","nope":1}`, "unknown field"},
		{"bad host", `{"host":"ftp://x","public_key":"p","secret_key":"s"}`, "host"},
		{"host query", `{"host":"https://x?foo=bar","public_key":"p","secret_key":"s"}`, "host"},
		{"empty host query", `{"host":"https://x?","public_key":"p","secret_key":"s"}`, "host"},
		{"host fragment", `{"host":"https://x#frag","public_key":"p","secret_key":"s"}`, "host"},
		{"empty host fragment", `{"host":"https://x#","public_key":"p","secret_key":"s"}`, "host"},
		{"host userinfo", `{"host":"http://u:p@x","public_key":"p","secret_key":"s"}`, "credentials"},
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
