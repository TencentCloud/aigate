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
	c := <-ch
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
	got := decodeOTel(t, <-ch)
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
	got := decodeOTel(t, <-ch)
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
}

func TestOTelNoUsageOmitsTokenAttributes(t *testing.T) {
	srv, ch := newOTelServer(t, http.StatusOK)
	p := openOTel(t, `{"host":"`+srv.URL+`","public_key":"pk","secret_key":"sk"}`)
	e := sampleEvent()
	e.Usage = nil
	if err := p.Deliver(context.Background(), []callback.Event{e}); err != nil {
		t.Fatalf("Deliver 失败：%v", err)
	}
	got := decodeOTel(t, <-ch)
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
