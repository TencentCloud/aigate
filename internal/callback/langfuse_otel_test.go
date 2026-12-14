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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/callback"
)

type otelCapture struct {
	path    string
	method  string
	auth    string
	version string
	ctype   string
	body    []byte
}

func newOTelServer(t *testing.T, status int) (*httptest.Server, <-chan otelCapture) {
	t.Helper()
	ch := make(chan otelCapture, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- otelCapture{
			path: r.URL.Path, method: r.Method, auth: r.Header.Get("Authorization"),
			version: r.Header.Get("x-langfuse-ingestion-version"),
			ctype:   r.Header.Get("Content-Type"), body: body,
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"name":"otel-ingestion-job"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

type otelPayload struct {
	ResourceSpans []struct {
		Resource struct {
			Attributes []struct {
				Key   string `json:"key"`
				Value struct {
					StringValue string `json:"stringValue"`
					IntValue    string `json:"intValue"`
					BoolValue   *bool  `json:"boolValue"`
				} `json:"value"`
			} `json:"attributes"`
		} `json:"resource"`
		ScopeSpans []struct {
			Scope struct {
				Name string `json:"name"`
			} `json:"scope"`
			Spans []struct {
				TraceID           string `json:"traceId"`
				SpanID            string `json:"spanId"`
				Name              string `json:"name"`
				Kind              int    `json:"kind"`
				StartTimeUnixNano string `json:"startTimeUnixNano"`
				EndTimeUnixNano   string `json:"endTimeUnixNano"`
				Status            *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"status"`
				Attributes []struct {
					Key   string `json:"key"`
					Value struct {
						StringValue string `json:"stringValue"`
						IntValue    string `json:"intValue"`
						BoolValue   *bool  `json:"boolValue"`
					} `json:"value"`
				} `json:"attributes"`
			} `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"resourceSpans"`
}

func decodeOTel(t *testing.T, c otelCapture) otelPayload {
	t.Helper()
	var p otelPayload
	if err := json.Unmarshal(c.body, &p); err != nil {
		t.Fatalf("OTLP payload 解码失败：%v (%s)", err, c.body)
	}
	return p
}

func attrMap(t *testing.T, p otelPayload, i int) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, a := range p.ResourceSpans[0].ScopeSpans[0].Spans[i].Attributes {
		switch {
		case a.Value.StringValue != "":
			m[a.Key] = a.Value.StringValue
		case a.Value.IntValue != "":
			m[a.Key] = a.Value.IntValue
		case a.Value.BoolValue != nil:
			m[a.Key] = strconv.FormatBool(*a.Value.BoolValue)
		}
	}
	return m
}

func attrKeys(t *testing.T, p otelPayload, i int) []string {
	t.Helper()
	var keys []string
	for _, a := range p.ResourceSpans[0].ScopeSpans[0].Spans[i].Attributes {
		keys = append(keys, a.Key)
	}
	sort.Strings(keys)
	return keys
}

// attrValue 返回属性实际使用的 AnyValue 类型标签名及值。
func attrValue(t *testing.T, p otelPayload, i int, key string) (string, string) {
	t.Helper()
	for _, a := range p.ResourceSpans[0].ScopeSpans[0].Spans[i].Attributes {
		if a.Key != key {
			continue
		}
		switch {
		case a.Value.StringValue != "":
			return "stringValue", a.Value.StringValue
		case a.Value.IntValue != "":
			return "intValue", a.Value.IntValue
		case a.Value.BoolValue != nil:
			return "boolValue", strconv.FormatBool(*a.Value.BoolValue)
		}
	}
	t.Fatalf("属性 %s 不存在", key)
	return "", ""
}

// recvOTel 带 2s 超时取一次捕获请求，避免投递退化时测试挂死。
func recvOTel(t *testing.T, ch <-chan otelCapture) otelCapture {
	t.Helper()
	select {
	case c := <-ch:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("2s 内未收到 OTLP 请求")
		return otelCapture{}
	}
}

func openOTel(t *testing.T, cfg string) callback.Plugin {
	t.Helper()
	p, err := callback.Open(context.Background(), "langfuse_otel", json.RawMessage(cfg))
	if err != nil {
		t.Fatalf("Open(langfuse_otel) 失败：%v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func sampleEvent() callback.Event {
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	return callback.Event{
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
}

func TestOTelDeliverShapeAndAuth(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk","environment":"local"}`)
	if err := p.Deliver(context.Background(), []callback.Event{sampleEvent()}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	c := recvOTel(t, ch)
	if c.path != "/api/public/otel/v1/traces" {
		t.Errorf("path = %q", c.path)
	}
	if c.method != http.MethodPost {
		t.Errorf("method = %q，want POST", c.method)
	}
	if c.version != "4" || c.ctype != "application/json" {
		t.Errorf("头不符：version=%q ctype=%q", c.version, c.ctype)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(c.auth, "Basic "))
	if err != nil || string(raw) != "pk:sk" {
		t.Errorf("Basic auth 不符：%q err=%v", c.auth, err)
	}
	got := decodeOTel(t, c)
	if len(got.ResourceSpans) != 1 || len(got.ResourceSpans[0].ScopeSpans) != 1 {
		t.Fatalf("resourceSpans/scopeSpans 结构不符：%+v", got)
	}
	spans := got.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 1 {
		t.Fatalf("span 数 = %d，want 1", len(spans))
	}
	s := spans[0]
	if len(s.TraceID) != 32 || len(s.SpanID) != 16 {
		t.Errorf("id 长度不符：trace=%q span=%q", s.TraceID, s.SpanID)
	}
	if _, err := hex.DecodeString(s.TraceID); err != nil {
		t.Errorf("traceId 非 hex：%v", err)
	}
	if _, err := hex.DecodeString(s.SpanID); err != nil {
		t.Errorf("spanId 非 hex：%v", err)
	}
	if s.Kind != 1 || s.Name != "aigate-chat" {
		t.Errorf("kind/name 不符：%+v", s)
	}
	if _, err := strconv.ParseUint(s.StartTimeUnixNano, 10, 64); err != nil {
		t.Errorf("startTimeUnixNano 不可解析：%q", s.StartTimeUnixNano)
	}
	if _, err := strconv.ParseUint(s.EndTimeUnixNano, 10, 64); err != nil {
		t.Errorf("endTimeUnixNano 不可解析：%q", s.EndTimeUnixNano)
	}
	want := sampleEvent()
	if s.StartTimeUnixNano != strconv.FormatInt(want.Start.UnixNano(), 10) {
		t.Errorf("startTimeUnixNano = %q，want %d", s.StartTimeUnixNano, want.Start.UnixNano())
	}
	if s.EndTimeUnixNano != strconv.FormatInt(want.End.UnixNano(), 10) {
		t.Errorf("endTimeUnixNano = %q，want %d", s.EndTimeUnixNano, want.End.UnixNano())
	}
	a := attrMap(t, got, 0)
	for k, want := range map[string]string{
		"langfuse.observation.type":                  "generation",
		"langfuse.trace.name":                        "aigate-chat",
		"langfuse.trace.tags":                        `["aigate"]`,
		"langfuse.environment":                       "local",
		"user.id":                                    "u-1",
		"session.id":                                 "s-1",
		"langfuse.observation.model.name":            "ccr/gpt",
		"gen_ai.usage.input_tokens":                  "1",
		"gen_ai.usage.output_tokens":                 "5",
		"langfuse.observation.completion_start_time": "2026-12-14T10:00:00.3Z",
	} {
		if a[k] != want {
			t.Errorf("属性 %s = %q，want %q", k, a[k], want)
		}
	}
	for _, k := range []string{
		"langfuse.observation.input", "langfuse.observation.output",
		"langfuse.observation.model.parameters", "langfuse.observation.usage_details",
		"langfuse.observation.metadata",
	} {
		if !json.Valid([]byte(a[k])) {
			t.Errorf("属性 %s 应为 JSON 字符串，实得 %q", k, a[k])
		}
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(a["langfuse.observation.metadata"]), &meta); err != nil || meta["request_id"] != "req-1" {
		t.Errorf("metadata.request_id 不符：%v err=%v", meta, err)
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(a["langfuse.observation.model.parameters"]), &params); err != nil {
		t.Fatalf("model.parameters 解码失败：%v", err)
	}
	if params["temperature"] != 0.2 {
		t.Errorf("model.parameters.temperature = %v，want 0.2", params["temperature"])
	}
	if _, ok := params["messages"]; ok {
		t.Error("model.parameters 不应含 messages")
	}
}

func TestOTelHexTraceIDPreserved(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	const id = "0123456789abcdef0123456789abcdef"
	e := sampleEvent()
	e.ID = id
	if err := p.Deliver(context.Background(), []callback.Event{e}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	got := decodeOTel(t, recvOTel(t, ch))
	s := got.ResourceSpans[0].ScopeSpans[0].Spans[0]
	if s.TraceID != id {
		t.Errorf("32 hex traceId 应原样保留，实得 %q", s.TraceID)
	}
	if len(s.SpanID) != 16 {
		t.Errorf("spanId 长度 = %d，want 16：%q", len(s.SpanID), s.SpanID)
	}
	if _, err := hex.DecodeString(s.SpanID); err != nil {
		t.Errorf("spanId 非 hex：%v", err)
	}
}

func TestOTelAllZeroTraceIDDerived(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	e := sampleEvent()
	e.ID = "00000000000000000000000000000000"
	_, got := deliverOTel(t, p, ch, e)
	s := got.ResourceSpans[0].ScopeSpans[0].Spans[0]
	if len(s.TraceID) != 32 {
		t.Fatalf("traceId 长度 = %d，want 32：%q", len(s.TraceID), s.TraceID)
	}
	if _, err := hex.DecodeString(s.TraceID); err != nil {
		t.Errorf("traceId 非 hex：%v", err)
	}
	if s.TraceID == e.ID {
		t.Errorf("全零 traceId 不应原样保留：%q", s.TraceID)
	}
	sum := sha256.Sum256([]byte(e.ID))
	if want := hex.EncodeToString(sum[:16]); s.TraceID != want {
		t.Errorf("全零 ID 应 sha256 派生：%q，want %q", s.TraceID, want)
	}
}

// countTypeTags 统计 AnyValue 中非空的类型标签数量。
func countTypeTags(stringValue, intValue string, boolValue *bool) int {
	n := 0
	if stringValue != "" {
		n++
	}
	if intValue != "" {
		n++
	}
	if boolValue != nil {
		n++
	}
	return n
}

func TestOTelAnyValueSingleTypeTag(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{sampleEvent()}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	got := decodeOTel(t, recvOTel(t, ch))
	rs := got.ResourceSpans[0]
	if name := rs.ScopeSpans[0].Scope.Name; name != "aigate.callback" {
		t.Errorf("scope.name = %q，want aigate.callback", name)
	}
	serviceName := ""
	for _, a := range rs.Resource.Attributes {
		if n := countTypeTags(a.Value.StringValue, a.Value.IntValue, a.Value.BoolValue); n != 1 {
			t.Errorf("resource 属性 %s 的类型标签数 = %d，want 1", a.Key, n)
		}
		if a.Key == "service.name" {
			serviceName = a.Value.StringValue
		}
	}
	if serviceName != "aigate" {
		t.Errorf("service.name = %q，want aigate", serviceName)
	}
	for _, s := range rs.ScopeSpans[0].Spans {
		for _, a := range s.Attributes {
			if n := countTypeTags(a.Value.StringValue, a.Value.IntValue, a.Value.BoolValue); n != 1 {
				t.Errorf("span 属性 %s 的类型标签数 = %d，want 1", a.Key, n)
			}
		}
	}
	for _, a := range rs.ScopeSpans[0].Spans[0].Attributes {
		tag, _ := attrValue(t, got, 0, a.Key)
		want := "stringValue"
		if a.Key == "gen_ai.usage.input_tokens" || a.Key == "gen_ai.usage.output_tokens" {
			want = "intValue"
		}
		if tag != want {
			t.Errorf("属性 %s 的类型标签 = %q，want %q", a.Key, tag, want)
		}
	}
	for _, tc := range []struct{ key, want string }{
		{"gen_ai.usage.input_tokens", "1"},
		{"gen_ai.usage.output_tokens", "5"},
	} {
		tag, value := attrValue(t, got, 0, tc.key)
		if tag != "intValue" || value != tc.want {
			t.Errorf("属性 %s = (%q, %q)，want (intValue, %q)", tc.key, tag, value, tc.want)
		}
	}
}

func TestOTelNoUsageOmitsTokenAttributes(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	e := sampleEvent()
	e.Usage = nil
	if err := p.Deliver(context.Background(), []callback.Event{e}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	got := decodeOTel(t, recvOTel(t, ch))
	present := map[string]bool{}
	for _, k := range attrKeys(t, got, 0) {
		present[k] = true
	}
	for _, k := range []string{
		"gen_ai.usage.input_tokens", "gen_ai.usage.output_tokens",
		"langfuse.observation.usage_details",
	} {
		if present[k] {
			t.Errorf("无 usage 时不应发送属性 %s", k)
		}
	}
}

// deliverOTel 投递一批事件并返回捕获的请求与解码后的 OTLP 载荷。
func deliverOTel(t *testing.T, p callback.Plugin, ch <-chan otelCapture, events ...callback.Event) (otelCapture, otelPayload) {
	t.Helper()
	if err := p.Deliver(context.Background(), events); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	c := recvOTel(t, ch)
	return c, decodeOTel(t, c)
}

func TestOTelMultipleSpansAndUniqueIDs(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	a, b := sampleEvent(), sampleEvent()
	a.ID, b.ID = "0123456789abcdef0123456789abcdef", "client-trace-02"
	_, got := deliverOTel(t, p, ch, a, b)
	spans := got.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 2 {
		t.Fatalf("span 数 = %d，want 2", len(spans))
	}
	if spans[0].TraceID != a.ID {
		t.Errorf("生产态 32 hex ID 应原样保留：%q，want %q", spans[0].TraceID, a.ID)
	}
	sum := sha256.Sum256([]byte(b.ID))
	if want := hex.EncodeToString(sum[:16]); spans[1].TraceID != want {
		t.Errorf("自定义 ID 应派生 traceId：%q，want %q", spans[1].TraceID, want)
	}
	for _, s := range spans {
		if _, err := hex.DecodeString(s.TraceID); err != nil || len(s.TraceID) != 32 {
			t.Errorf("traceId 应为 32 hex：%q err=%v", s.TraceID, err)
		}
		if _, err := hex.DecodeString(s.SpanID); err != nil || len(s.SpanID) != 16 {
			t.Errorf("spanId 应为 16 hex：%q err=%v", s.SpanID, err)
		}
	}
	if spans[0].SpanID == spans[1].SpanID {
		t.Errorf("spanId 应互不相同：%q", spans[0].SpanID)
	}
	if spans[0].TraceID == spans[1].TraceID {
		t.Errorf("不同 Event.ID 应产生不同 traceId：%q", spans[0].TraceID)
	}
}

func TestOTelRedaction(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk","log_content":false}`)
	e := sampleEvent()
	e.StatusCode, e.Error = http.StatusTooManyRequests, "rate limited"
	_, got := deliverOTel(t, p, ch, e)
	a := attrMap(t, got, 0)
	for _, k := range []string{
		"langfuse.observation.input", "langfuse.observation.output",
		"langfuse.observation.status_message",
	} {
		if a[k] != "redacted-by-aigate" {
			t.Errorf("属性 %s = %q，want redacted-by-aigate", k, a[k])
		}
	}
	if params := a["langfuse.observation.model.parameters"]; params == "" || !json.Valid([]byte(params)) {
		t.Errorf("脱敏不应抹掉 model.parameters：%q", params)
	}
	if a["langfuse.observation.level"] != "ERROR" {
		t.Errorf("level = %q，want ERROR", a["langfuse.observation.level"])
	}
	if s := got.ResourceSpans[0].ScopeSpans[0].Spans[0].Status; s == nil || s.Code != 2 {
		t.Errorf("span.Status.Code = %+v，want 2", s)
	} else if s.Message != "redacted-by-aigate" {
		t.Errorf("span.Status.Message = %q，want redacted-by-aigate", s.Message)
	}
}

func TestOTelCustomTraceIDDerived(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	e := sampleEvent()
	e.ID = "client-trace-01"
	_, got := deliverOTel(t, p, ch, e)
	s := got.ResourceSpans[0].ScopeSpans[0].Spans[0]
	if len(s.TraceID) != 32 {
		t.Errorf("traceId 长度 = %d，want 32：%q", len(s.TraceID), s.TraceID)
	}
	if _, err := hex.DecodeString(s.TraceID); err != nil {
		t.Errorf("traceId 非 hex：%v", err)
	}
	if s.TraceID == e.ID {
		t.Errorf("客户端自定义 id 不应原样作为 traceId：%q", s.TraceID)
	}
	sum := sha256.Sum256([]byte(e.ID))
	if want := hex.EncodeToString(sum[:16]); s.TraceID != want {
		t.Errorf("traceId = %q，want sha256 派生 %q", s.TraceID, want)
	}
	_, again := deliverOTel(t, p, ch, e)
	if id := again.ResourceSpans[0].ScopeSpans[0].Spans[0].TraceID; id != s.TraceID {
		t.Errorf("同一自定义 ID 两次投递的 traceId 应相同：%q vs %q", id, s.TraceID)
	}
	var meta map[string]any
	a := attrMap(t, got, 0)
	if err := json.Unmarshal([]byte(a["langfuse.observation.metadata"]), &meta); err != nil || meta["request_id"] != "req-1" {
		t.Errorf("metadata.request_id 不符：%v err=%v", meta, err)
	}
}

func TestOTelConfigValidation(t *testing.T) {
	cases := []struct{ name, cfg, want string }{
		{"缺 secret_key", `{"host":"http://x","public_key":"pk"}`, "public_key"},
		{"缺全部 key", `{"host":"http://x"}`, "public_key"},
		{"未知字段", `{"public_key":"p","secret_key":"s","nope":1}`, "unknown field"},
		{"坏 host", `{"host":"ftp://x","public_key":"p","secret_key":"s"}`, "host"},
		{"host 空 query", `{"host":"https://x?","public_key":"p","secret_key":"s"}`, "host"},
		{"坏 timeout", `{"public_key":"p","secret_key":"s","timeout":"3"}`, "timeout"},
		{"零 timeout", `{"public_key":"p","secret_key":"s","timeout":"0s"}`, "timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := callback.Open(context.Background(), "langfuse_otel", json.RawMessage(tc.cfg))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v，want 含 %q", err, tc.want)
			}
		})
	}
}

func TestOTelHTTPErrorAndEmptyBatch(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusUnauthorized)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	if err := p.Deliver(context.Background(), []callback.Event{sampleEvent()}); err == nil {
		t.Fatal("401 端点应让 Deliver 返回错误")
	} else if !strings.Contains(err.Error(), "401") {
		t.Errorf("错误应含状态码：%v", err)
	}
	recvOTel(t, ch) // 消费失败请求的捕获，确保后续非阻塞检查只观察空批次
	if err := p.Deliver(context.Background(), nil); err != nil {
		t.Fatalf("空批次不应报错：%v", err)
	}
	if err := p.Deliver(context.Background(), []callback.Event{}); err != nil {
		t.Fatalf("空切片不应报错：%v", err)
	}
	select {
	case <-ch:
		t.Error("空批次不应发起请求")
	default:
	}
}

func TestOTelZeroAndReversedTimes(t *testing.T) {
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		start, end time.Time
	}{
		{"start zero", time.Time{}, base.Add(time.Second)},
		{"end zero", base, time.Time{}},
		{"end before start", base, base.Add(-time.Second)},
		{"both zero", time.Time{}, time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ch := newOTelServer(t, http.StatusOK)
			p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
			e := sampleEvent()
			e.Start, e.End = tc.start, tc.end
			_, got := deliverOTel(t, p, ch, e)
			s := got.ResourceSpans[0].ScopeSpans[0].Spans[0]
			start, err := strconv.ParseUint(s.StartTimeUnixNano, 10, 64)
			if err != nil {
				t.Fatalf("startTimeUnixNano 不可解析：%q err=%v", s.StartTimeUnixNano, err)
			}
			end, err := strconv.ParseUint(s.EndTimeUnixNano, 10, 64)
			if err != nil {
				t.Fatalf("endTimeUnixNano 不可解析：%q err=%v", s.EndTimeUnixNano, err)
			}
			if start > end {
				t.Errorf("start > end：%d > %d", start, end)
			}
		})
	}
}

func TestOTelErrorFallbackChain(t *testing.T) {
	cases := []struct {
		name              string
		statusCode        int
		errText           string
		billingStatusCode int
		wantMsg           string
	}{
		{"unknown status without error", 599, "", 0, "request failed"},
		{"partial stream failure", 200, "Bad Gateway", 502, "Bad Gateway"},
		{"known status without error", 429, "", 0, "Too Many Requests"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ch := newOTelServer(t, http.StatusOK)
			p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
			e := sampleEvent()
			e.StatusCode, e.Error = tc.statusCode, tc.errText
			e.BillingStatusCode = tc.billingStatusCode
			_, got := deliverOTel(t, p, ch, e)
			a := attrMap(t, got, 0)
			if a["langfuse.observation.level"] != "ERROR" {
				t.Errorf("level = %q，want ERROR", a["langfuse.observation.level"])
			}
			if a["langfuse.observation.status_message"] != tc.wantMsg {
				t.Errorf("status_message = %q，want %q", a["langfuse.observation.status_message"], tc.wantMsg)
			}
			s := got.ResourceSpans[0].ScopeSpans[0].Spans[0]
			if s.Status == nil || s.Status.Code != 2 {
				t.Errorf("status.code = %+v，want 2", s.Status)
			} else if s.Status.Message != tc.wantMsg {
				t.Errorf("status.message = %q，want %q", s.Status.Message, tc.wantMsg)
			}
			if tc.billingStatusCode != 0 {
				var meta map[string]any
				if err := json.Unmarshal([]byte(a["langfuse.observation.metadata"]), &meta); err != nil {
					t.Fatalf("metadata 解码失败：%v", err)
				}
				if meta["billing_status_code"] != float64(tc.billingStatusCode) {
					t.Errorf("metadata.billing_status_code = %v，want %d", meta["billing_status_code"], tc.billingStatusCode)
				}
			}
		})
	}
}

func TestOTelOptionalAttributesOmitted(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	start := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	_, got := deliverOTel(t, p, ch, callback.Event{
		ID: "t", Start: start, End: start.Add(time.Second), StatusCode: 200,
	})
	want := []string{
		"langfuse.observation.metadata",
		"langfuse.observation.type",
		"langfuse.trace.name",
		"langfuse.trace.tags",
	}
	if keys := strings.Join(attrKeys(t, got, 0), ","); keys != strings.Join(want, ",") {
		t.Errorf("属性全集 = %q，want %q", keys, strings.Join(want, ","))
	}
	if s := got.ResourceSpans[0].ScopeSpans[0].Spans[0]; s.Status != nil {
		t.Errorf("成功请求不应带 status 字段：%+v", s.Status)
	}
}

func TestOTelNonJSONInputIsQuotedJSONString(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	e := sampleEvent()
	e.Input = []byte("plain text")
	_, got := deliverOTel(t, p, ch, e)
	raw := attrMap(t, got, 0)["langfuse.observation.input"]
	if !json.Valid([]byte(raw)) {
		t.Fatalf("input 应为合法 JSON：%q", raw)
	}
	var s string
	if err := json.Unmarshal([]byte(raw), &s); err != nil || s != "plain text" {
		t.Errorf("input 解码为 %q err=%v，want plain text", s, err)
	}
}

// TestOTelRedactionEmptyBodyPinsBareMarker：log_content=false 时正文为空仍发裸标记串（非 JSON 字符串），
// 与 langfuse legacy 实现的 redactContent 行为一致；此处钉住现状，不改实现。
func TestOTelRedactionEmptyBodyPinsBareMarker(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk","log_content":false}`)
	_, got := deliverOTel(t, p, ch, callback.Event{ID: "t", Start: time.Now(), StatusCode: 200})
	a := attrMap(t, got, 0)
	for _, k := range []string{"langfuse.observation.input", "langfuse.observation.output"} {
		if a[k] != "redacted-by-aigate" {
			t.Errorf("属性 %s = %q，want 裸标记串 redacted-by-aigate", k, a[k])
		}
	}
}

func TestOTelHostPathPrefix(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK) // handler 处理任意路径
	p := openOTel(t, `{"host":"`+srv.URL+`/aigate","public_key":"pk","secret_key":"sk"}`)
	c, _ := deliverOTel(t, p, ch, sampleEvent())
	if c.path != "/aigate/api/public/otel/v1/traces" {
		t.Errorf("path = %q，want /aigate/api/public/otel/v1/traces", c.path)
	}
}

func TestOTelErrorBodyClipped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, strings.Repeat("x", 70<<10))
	}))
	t.Cleanup(srv.Close)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk-secret-value","secret_key":"sk-secret-value"}`)
	err := p.Deliver(context.Background(), []callback.Event{sampleEvent()})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v，want 含 500", err)
	}
	// 错误 = 固定前缀 + clip(body, 512)，给前缀留余量后仍应远小于 64 KiB 响应体。
	if len(err.Error()) > 512+64 {
		t.Errorf("错误片段未裁剪到 512 字节：len=%d", len(err.Error()))
	}
	// 错误文本只带裁剪后的响应体，不得带出配置里的凭据。
	for _, secret := range []string{"pk-secret-value", "sk-secret-value"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("错误文本泄露凭据 %q：%v", secret, err)
		}
	}
}
