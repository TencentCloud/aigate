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

// 本文件实现 Langfuse 回调：把 Event 映射成 Langfuse 的 trace + generation，
// 经批量摄取 API POST /api/public/ingestion 投递（Basic auth，事件 body 用 camelCase）。
// 语义：每请求一条 trace + 一条 generation，
// 失败请求标 ERROR 级；投递失败只记日志，不重试。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// defaultLangfuseHost 是 Langfuse Cloud EU 的默认地址。
const defaultLangfuseHost = "https://cloud.langfuse.com"

func init() {
	Register("langfuse", func() Plugin { return &langfusePlugin{} })
}

// langfusePlugin 实现 Plugin。
type langfusePlugin struct {
	endpoint    string
	publicKey   string
	secretKey   string
	environment string
	logContent  bool
	client      *http.Client
}

func (*langfusePlugin) Name() string { return "langfuse" }

// Init 解析并校验配置；任何非法配置都在启动阶段拒绝。
func (p *langfusePlugin) Init(_ context.Context, raw json.RawMessage) error {
	var cfg struct {
		Host        string `json:"host"`
		PublicKey   string `json:"public_key"`
		SecretKey   string `json:"secret_key"`
		Environment string `json:"environment"`
		LogContent  *bool  `json:"log_content"`
		Timeout     string `json:"timeout"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return fmt.Errorf("parse langfuse config: %w", err)
	}
	host := strings.TrimRight(strings.TrimSpace(cfg.Host), "/")
	if host == "" {
		host = defaultLangfuseHost
	}
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid langfuse host %q", cfg.Host)
	}
	// 保留 u.Path 以支持反代前缀，但 query/fragment/opaque 会让端点拼接产生歧义；
	// ForceQuery 与 String()!=host 覆盖 "https://x?" 与 "https://x#" 这类空 query/fragment。
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.String() != host {
		return fmt.Errorf("invalid langfuse host %q", cfg.Host)
	}
	if u.User != nil {
		return errors.New("langfuse host must not contain credentials")
	}
	p.publicKey = strings.TrimSpace(cfg.PublicKey)
	p.secretKey = strings.TrimSpace(cfg.SecretKey)
	if p.publicKey == "" || p.secretKey == "" {
		return errors.New("langfuse public_key and secret_key are required")
	}
	p.endpoint = host + "/api/public/ingestion"
	p.environment = strings.TrimSpace(cfg.Environment)
	p.logContent = true
	if cfg.LogContent != nil {
		p.logContent = *cfg.LogContent
	}
	timeout := 5 * time.Second
	if cfg.Timeout != "" {
		d, err := time.ParseDuration(cfg.Timeout)
		if err != nil || d <= 0 {
			return fmt.Errorf("invalid langfuse timeout %q", cfg.Timeout)
		}
		timeout = d
	}
	p.client = &http.Client{Timeout: timeout}
	return nil
}

// ingestEvent 是摄取 API 的事件信封。
type ingestEvent struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Body      any    `json:"body"`
}

// traceBody 是 trace-create 的 body（camelCase 对齐摄取 API）。
type traceBody struct {
	ID          string         `json:"id"`
	Timestamp   string         `json:"timestamp"`
	Name        string         `json:"name"`
	Input       any            `json:"input,omitempty"`
	Output      any            `json:"output,omitempty"`
	UserID      string         `json:"userId,omitempty"`
	SessionID   string         `json:"sessionId,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Environment string         `json:"environment,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// generationBody 是 generation-create 的 body。
type generationBody struct {
	ID                  string         `json:"id"`
	TraceID             string         `json:"traceId"`
	Name                string         `json:"name"`
	StartTime           string         `json:"startTime"`
	EndTime             string         `json:"endTime"`
	CompletionStartTime string         `json:"completionStartTime,omitempty"`
	Model               string         `json:"model,omitempty"`
	ModelParameters     map[string]any `json:"modelParameters,omitempty"`
	Input               any            `json:"input,omitempty"`
	Output              any            `json:"output,omitempty"`
	Metadata            map[string]any `json:"metadata,omitempty"`
	Level               string         `json:"level,omitempty"`
	StatusMessage       string         `json:"statusMessage,omitempty"`
	UsageDetails        map[string]int `json:"usageDetails,omitempty"`
}

// Deliver 把整批事件拼成一个摄取请求投递；失败返回错误（由 Dispatcher 告警并丢弃）。
func (p *langfusePlugin) Deliver(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	batch := make([]ingestEvent, 0, len(events)*2)
	for _, e := range events {
		batch = append(batch, p.ingest(e)...)
	}
	payload, err := json.Marshal(map[string]any{"batch": batch})
	if err != nil {
		return fmt.Errorf("marshal langfuse batch: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build langfuse request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(p.publicKey, p.secretKey)
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("post langfuse ingestion: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("langfuse ingestion status %d: %s", resp.StatusCode, clip(string(body), 512))
	}
	var out struct {
		Errors []struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &out) == nil && len(out.Errors) > 0 {
		slog.Warn("langfuse ingestion partial failure",
			"failed_events", len(out.Errors), "first_status", out.Errors[0].Status,
			"first_message", out.Errors[0].Message)
	}
	return nil
}

// Close 关闭空闲连接；可能与飞行中的 Deliver 并发，CloseIdleConnections 是并发安全的。
func (p *langfusePlugin) Close() error {
	if p.client != nil {
		p.client.CloseIdleConnections()
	}
	return nil
}

// ingest 把一个 Event 映射成 trace-create + generation-create 两个摄取事件。
func (p *langfusePlugin) ingest(e Event) []ingestEvent {
	name := traceName(e.Path)
	meta := eventMetadata(e)
	level, status := "", ""
	// 首字节之后的流式失败客户端仍看到 200，但记账点已是 4xx/5xx；
	// 此时 middleware 会把错误写进 e.Error，故用「状态码或错误文案」判失败。
	if e.StatusCode >= http.StatusBadRequest || e.Error != "" {
		level, status = "ERROR", e.Error
		if status == "" {
			status = http.StatusText(e.StatusCode)
			if status == "" {
				status = "request failed"
			}
		}
		// log_content=false 时错误文案同样脱敏，避免响应体里的 error.message 外发。
		if !p.logContent {
			status = "redacted-by-aigate"
		}
	}
	// 正文只解码一次；脱敏只作用于上报内容，modelParameters 仍从原始结构提取。
	rawInput := decodeContent(e.Input)
	input := p.redact(rawInput)
	output := p.redact(decodeContent(e.Output))
	// 摄取 API 的 timestamp/startTime 是必填项：时间零值时用当前时刻兜底，body 与信封共用。
	ts := formatTime(e.Start)
	if ts == "" {
		ts = formatTime(time.Now())
	}
	endTime := formatTime(e.End)
	if endTime == "" {
		endTime = ts
	}

	trace := traceBody{
		ID:          e.ID,
		Timestamp:   ts,
		Name:        name,
		Input:       input,
		Output:      output,
		UserID:      e.EndUser,
		SessionID:   e.SessionID,
		Tags:        []string{"aigate"},
		Environment: p.environment,
		Metadata:    meta,
	}
	gen := generationBody{
		ID:              newID(),
		TraceID:         e.ID,
		Name:            name,
		StartTime:       ts,
		EndTime:         endTime,
		Model:           firstNonEmpty(e.ModelResolved, e.ModelRequested),
		ModelParameters: pickModelParameters(rawInput),
		Input:           input,
		Output:          output,
		Metadata:        meta,
		Level:           level,
		StatusMessage:   status,
		UsageDetails:    usageDetails(e.Usage),
	}
	if !e.CompletionAt.IsZero() {
		gen.CompletionStartTime = formatTime(e.CompletionAt)
	}
	return []ingestEvent{
		{ID: newID(), Type: "trace-create", Timestamp: ts, Body: trace},
		{ID: newID(), Type: "generation-create", Timestamp: ts, Body: gen},
	}
}

// decodeContent 把原始正文解码成摄取值；空正文返回 nil，非 JSON 正文返回原字符串。
func decodeContent(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) == nil {
		return v
	}
	return string(raw)
}

// redact 按 log_content 配置对已解码内容脱敏；关闭内容上报时统一替换为标记串。
func (p *langfusePlugin) redact(v any) any {
	if !p.logContent {
		return "redacted-by-aigate"
	}
	return v
}

// traceName 把入口路径映射成 trace/generation 名。
func traceName(path string) string {
	switch path {
	case "/v1/chat/completions":
		return "aigate-chat"
	case "/v1/messages":
		return "aigate-messages"
	case "/v1/responses":
		return "aigate-responses"
	default:
		return "aigate"
	}
}

// eventMetadata 构造随 trace/generation 上报的网关侧元数据。
func eventMetadata(e Event) map[string]any {
	m := map[string]any{
		"path":        e.Path,
		"status_code": e.StatusCode,
		"latency_ms":  e.LatencyMS,
		"stream":      e.Stream,
		"attempts":    e.Attempts,
		"truncated":   e.Truncated,
	}
	if e.BillingStatusCode != 0 {
		m["billing_status_code"] = e.BillingStatusCode
	}
	if e.RequestID != "" {
		m["request_id"] = e.RequestID
	}
	if e.APIKeyID != 0 {
		m["api_key_id"] = e.APIKeyID
	}
	if e.UserID != 0 {
		m["user_id"] = e.UserID
	}
	if e.GroupID != 0 {
		m["group_id"] = e.GroupID
	}
	if e.ModelRequested != "" {
		m["model_requested"] = e.ModelRequested
	}
	if e.Provider != "" {
		m["provider"] = e.Provider
	}
	return m
}

// usageDetails 把 usage 转成 Langfuse 的 usageDetails 键。
// input 扣除缓存命中（cache_read_input_tokens）避免重复计费，
// 计费口径仍是 total；不扣 cache_creation。
func usageDetails(u *Usage) map[string]int {
	if u == nil {
		return nil
	}
	input := u.PromptTokens - u.PromptCacheReadTokens
	if input < 0 {
		input = 0
	}
	m := map[string]int{
		"input":  input,
		"output": u.CompletionTokens,
		"total":  u.TotalTokens,
	}
	if u.PromptCacheReadTokens > 0 {
		m["cache_read_input_tokens"] = u.PromptCacheReadTokens
	}
	if u.PromptCacheWriteTokens > 0 {
		m["cache_creation_input_tokens"] = u.PromptCacheWriteTokens
	}
	return m
}

// modelParamKeys 是透传到 Langfuse modelParameters 的请求参数白名单。
var modelParamKeys = []string{
	"temperature", "top_p", "top_k", "max_tokens", "max_completion_tokens",
	"frequency_penalty", "presence_penalty", "seed", "stop", "stop_sequences", "stream",
}

// pickModelParameters 从已解码的请求体中挑出标量参数（及字符串数组）原样透传；
// 非对象正文（如纯字符串、空正文）返回 nil。
func pickModelParameters(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]any{}
	for _, k := range modelParamKeys {
		val, ok := m[k]
		if !ok {
			continue
		}
		switch tv := val.(type) {
		case string, float64, bool:
			out[k] = tv
		case []any:
			allStrings := true
			for _, item := range tv {
				if _, isStr := item.(string); !isStr {
					allStrings = false
					break
				}
			}
			if allStrings {
				out[k] = tv
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// formatTime 输出摄取 API 接受的 RFC3339Nano（UTC）。
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// firstNonEmpty 返回第一个非空串。
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
