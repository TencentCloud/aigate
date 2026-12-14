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

package callback

// 本文件实现 Langfuse v4 的 OTLP 回调：把 Event 映射成 OTLP/HTTP JSON 的
// generation span，POST /api/public/otel/v1/traces（Basic auth + 版本头）。
// 语义与 langfuse 实现一致：每请求一个根 span，失败标 ERROR 级；
// 投递失败只记日志，不重试。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// langfuseIngestionVersionHeader 是 Langfuse v4 OTLP 摄取协议要求的版本头。
const langfuseIngestionVersionHeader = "x-langfuse-ingestion-version"

func init() {
	Register("langfuse_otel", func() Plugin { return &langfuseOtelPlugin{} })
}

type langfuseOtelPlugin struct {
	endpoint    string
	publicKey   string
	secretKey   string
	environment string
	logContent  bool
	client      *http.Client
}

func (*langfuseOtelPlugin) Name() string { return "langfuse_otel" }

// Init 解析并校验配置；任何非法配置都在启动阶段拒绝。
func (p *langfuseOtelPlugin) Init(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseLangfuseConfig(raw)
	if err != nil {
		return err
	}
	p.endpoint = cfg.host + "/api/public/otel/v1/traces"
	p.publicKey = cfg.publicKey
	p.secretKey = cfg.secretKey
	p.environment = cfg.environment
	p.logContent = cfg.logContent
	p.client = &http.Client{Timeout: cfg.timeout}
	return nil
}

// Close 关闭空闲连接；可与飞行中的 Deliver 并发。
func (p *langfuseOtelPlugin) Close() error {
	if p.client != nil {
		p.client.CloseIdleConnections()
	}
	return nil
}

// otelAnyValue 是 OTLP JSON 的 AnyValue（仅用 string/int/bool 三种）。
type otelAnyValue struct {
	StringValue string `json:"stringValue,omitempty"`
	IntValue    string `json:"intValue,omitempty"`
	BoolValue   *bool  `json:"boolValue,omitempty"`
}

type otelAttribute struct {
	Key   string       `json:"key"`
	Value otelAnyValue `json:"value"`
}

type otelStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type otelSpan struct {
	TraceID           string          `json:"traceId"`
	SpanID            string          `json:"spanId"`
	Name              string          `json:"name"`
	Kind              int             `json:"kind"`
	StartTimeUnixNano string          `json:"startTimeUnixNano"`
	EndTimeUnixNano   string          `json:"endTimeUnixNano"`
	Status            *otelStatus     `json:"status,omitempty"`
	Attributes        []otelAttribute `json:"attributes,omitempty"`
}

type otelResource struct {
	Attributes []otelAttribute `json:"attributes"`
}

type otelScope struct {
	Name string `json:"name"`
}

type otelScopeSpans struct {
	Scope otelScope  `json:"scope"`
	Spans []otelSpan `json:"spans"`
}

type otelResourceSpans struct {
	Resource   otelResource     `json:"resource"`
	ScopeSpans []otelScopeSpans `json:"scopeSpans"`
}

type otelExportRequest struct {
	ResourceSpans []otelResourceSpans `json:"resourceSpans"`
}

func stringAttr(s string) otelAnyValue { return otelAnyValue{StringValue: s} }
func intAttr(n int) otelAnyValue       { return otelAnyValue{IntValue: strconv.Itoa(n)} }

func jsonString(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v), true
	}
	return string(b), true
}

// isHex32 判断 s 是否为 32 位十六进制串。
func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// otelTraceID 把 Event.ID 归一成 OTLP 的 32 hex traceId；非 hex 的客户端自定义 id 用 sha256 派生。
func otelTraceID(id string) string {
	// OTLP 规定 traceId 不能全零；isHex32 只做纯格式判定，全零在此单独排除后走派生。
	if isHex32(id) && id != "00000000000000000000000000000000" {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:16])
}

// unixNano 输出 OTLP JSON 要求的十进制纳秒字符串。
func unixNano(t time.Time) string {
	return strconv.FormatInt(t.UTC().UnixNano(), 10)
}

// otelContent 把已解码正文转成属性值；脱敏时统一替换为裸标记串（不加 JSON 引号）。
func otelContent(v any, logContent bool) (string, bool) {
	if !logContent {
		return redactedContent, true
	}
	return jsonString(v)
}

// span 把 Event 映射成一个 OTLP span 及属性。
func (p *langfuseOtelPlugin) span(e Event) otelSpan {
	name := traceName(e.Path)
	start := e.Start
	if start.IsZero() {
		start = time.Now().UTC()
	}
	end := e.End
	if end.IsZero() || end.Before(start) {
		end = start
	}

	attrs := map[string]otelAnyValue{
		"langfuse.observation.type": stringAttr("generation"),
		"langfuse.trace.name":       stringAttr(name),
		"langfuse.trace.tags":       stringAttr(`["aigate"]`),
	}
	if p.environment != "" {
		attrs["langfuse.environment"] = stringAttr(p.environment)
	}
	if e.EndUser != "" {
		attrs["user.id"] = stringAttr(e.EndUser)
	}
	if e.SessionID != "" {
		attrs["session.id"] = stringAttr(e.SessionID)
	}
	if model := firstNonEmpty(e.ModelResolved, e.ModelRequested); model != "" {
		attrs["langfuse.observation.model.name"] = stringAttr(model)
	}

	// 正文只解码一次；脱敏只作用于上报内容，modelParameters 仍从原始结构提取。
	rawInput := decodeContent(e.Input)
	if s, ok := otelContent(rawInput, p.logContent); ok && s != "" {
		attrs["langfuse.observation.input"] = stringAttr(s)
	}
	if s, ok := otelContent(decodeContent(e.Output), p.logContent); ok && s != "" {
		attrs["langfuse.observation.output"] = stringAttr(s)
	}
	if params := pickModelParameters(rawInput); params != nil {
		if s, ok := jsonString(params); ok {
			attrs["langfuse.observation.model.parameters"] = stringAttr(s)
		}
	}
	// 处理器优先读 langfuse.observation.usage_details，gen_ai.* 仅兜底；
	// 无 usage 时三个属性都不发，否则处理器会合成 usageDetails {input:0,output:0}。
	if u := usageDetails(e.Usage); u != nil {
		if s, ok := jsonString(u); ok {
			attrs["langfuse.observation.usage_details"] = stringAttr(s)
		}
		attrs["gen_ai.usage.input_tokens"] = intAttr(u["input"])
		attrs["gen_ai.usage.output_tokens"] = intAttr(u["output"])
	}
	if s, ok := jsonString(eventMetadata(e)); ok {
		attrs["langfuse.observation.metadata"] = stringAttr(s)
	}
	if !e.CompletionAt.IsZero() {
		attrs["langfuse.observation.completion_start_time"] = stringAttr(formatTime(e.CompletionAt))
	}

	sp := otelSpan{
		TraceID:           otelTraceID(e.ID),
		SpanID:            newID()[:16],
		Name:              name,
		Kind:              1, // SPAN_KIND_INTERNAL
		StartTimeUnixNano: unixNano(start),
		EndTimeUnixNano:   unixNano(end),
	}

	if e.StatusCode >= http.StatusBadRequest || e.Error != "" {
		msg := e.Error
		if msg == "" {
			msg = http.StatusText(e.StatusCode)
			if msg == "" {
				msg = "request failed"
			}
		}
		if !p.logContent {
			msg = redactedContent
		}
		attrs["langfuse.observation.level"] = stringAttr("ERROR")
		attrs["langfuse.observation.status_message"] = stringAttr(msg)
		sp.Status = &otelStatus{Code: 2, Message: msg} // STATUS_CODE_ERROR
	}

	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sp.Attributes = make([]otelAttribute, 0, len(keys))
	for _, k := range keys {
		sp.Attributes = append(sp.Attributes, otelAttribute{Key: k, Value: attrs[k]})
	}
	return sp
}

// Deliver 把整批事件拼成一个 OTLP 请求投递；失败返回错误（Dispatcher 告警丢弃，不重试）。
func (p *langfuseOtelPlugin) Deliver(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	spans := make([]otelSpan, 0, len(events))
	for _, e := range events {
		spans = append(spans, p.span(e))
	}
	payload, err := json.Marshal(otelExportRequest{
		ResourceSpans: []otelResourceSpans{{
			Resource: otelResource{Attributes: []otelAttribute{
				{Key: "service.name", Value: stringAttr("aigate")},
			}},
			ScopeSpans: []otelScopeSpans{{
				Scope: otelScope{Name: "aigate.callback"},
				Spans: spans,
			}},
		}},
	})
	if err != nil {
		return fmt.Errorf("marshal langfuse otlp payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build langfuse otlp request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(langfuseIngestionVersionHeader, "4")
	req.SetBasicAuth(p.publicKey, p.secretKey)
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("post langfuse otlp traces: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("langfuse otlp status %d: %s", resp.StatusCode, clip(string(body), 512))
	}
	return nil
}
