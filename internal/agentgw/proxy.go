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

// Agent JSON-RPC 转发：信封校验、上游代理、SSE 流式刷新与调用审计。
package agentgw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"aigate/internal/model"
	"aigate/internal/requestlog"
)

const (
	// maxRPCBodyBytes 是下游 JSON-RPC 请求体的上限（8 MiB）。
	maxRPCBodyBytes = 8 << 20
	// defaultRPCTimeout 是 timeout_seconds 缺失时的兜底等待时长。
	defaultRPCTimeout = 60 * time.Second
	// methodAuditLimit 是审计行 method 字段的最大字节数。
	methodAuditLimit = 64

	jsonRPCVersion = "2.0"

	// JSON-RPC 2.0 标准错误码。
	rpcErrParse          = -32700
	rpcErrInvalidRequest = -32600
	rpcErrInternal       = -32603
	// rpcErrGatewayRejected 是网关在转发前拒绝请求时使用的自定义码。
	// A2A 0.3 §8.2 / 1.0 §9.5 把 -32000~-32099 留给实现自定义并要求文档化；
	// 1.0 §5.4 已占用到 -32009，故取 -32010，含义见 docs/API*.md 的 A2A 章节。
	rpcErrGatewayRejected = -32010
	// rpcErrVersionNotSupported 对应 A2A 1.0 §5.4 的 VersionNotSupportedError。
	rpcErrVersionNotSupported = -32009
)

// rpcErrorResponse 是网关自行生成的 JSON-RPC 错误响应。
type rpcErrorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   rpcErrorDetail  `json:"error"`
}

// rpcErrorDetail 是 JSON-RPC 错误对象。
type rpcErrorDetail struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// handleAgentRPC 处理 POST /a2a/{name}：鉴权后原样转发 JSON-RPC 请求到上游。
func (g *Gateway) handleAgentRPC(w http.ResponseWriter, r *http.Request) {
	agent, key, ok := g.authorize(w, r, r.PathValue("name"), true)
	if !ok {
		return
	}
	// 与其余入口一致：generate-if-empty，审计行与响应头使用同一个请求 ID。
	requestID := w.Header().Get(requestlog.RequestIDHeader)
	if requestID == "" {
		requestID = requestlog.NewRequestID()
		w.Header().Set(requestlog.RequestIDHeader, requestID)
	}

	startedAt := time.Now()
	audit := model.AgentCall{
		RequestID: requestID,
		APIKeyID:  key.ID,
		UserID:    key.UserID,
		GroupID:   key.GroupID,
		AgentID:   agent.ID,
		AgentName: agent.Name,
	}
	defer func() {
		audit.IsError = audit.ErrorKind != ""
		audit.LatencyMS = int(time.Since(startedAt).Milliseconds())
		audit.CreatedAt = time.Now().UTC()
		if g.writer != nil {
			g.writer.Submit(audit)
		}
	}()

	r.Body = http.MaxBytesReader(w, r.Body, maxRPCBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		if r.Context().Err() != nil {
			audit.StatusCode = 0
			audit.ErrorKind = ErrorKindClientCanceled
			return
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			audit.StatusCode = http.StatusRequestEntityTooLarge
			audit.ErrorKind = ErrorKindInvalidRequest
			writeRPCError(w, http.StatusRequestEntityTooLarge, nil, rpcErrInvalidRequest, "request body too large")
			return
		}
		audit.StatusCode = http.StatusBadRequest
		audit.ErrorKind = ErrorKindInvalidRequest
		writeRPCError(w, http.StatusBadRequest, nil, rpcErrParse, "failed to read request body")
		return
	}

	id, method, code, message := parseRPCEnvelope(body)
	audit.Method = truncateMethod(method)
	if code != 0 {
		audit.StatusCode = http.StatusBadRequest
		audit.ErrorKind = ErrorKindInvalidRequest
		writeRPCError(w, http.StatusBadRequest, id, code, message)
		return
	}

	// A2A 1.0 §3.6.2：空 A2A-Version 按 0.3 解释；接口不支持的版本
	// MUST 返回 VersionNotSupportedError（§5.4 映射为 HTTP 400 / -32009）。
	declaredVersion := majorMinor(agent.ProtocolVersion)
	if declaredVersion == "" {
		declaredVersion = defaultProtocolVersion
	}
	requestedVersion := r.Header.Get("A2A-Version")
	if requestedVersion == "" {
		requestedVersion = defaultProtocolVersion
	}
	if majorMinor(requestedVersion) != declaredVersion {
		audit.StatusCode = http.StatusBadRequest
		audit.ErrorKind = ErrorKindInvalidRequest
		writeRPCError(w, http.StatusBadRequest, id, rpcErrVersionNotSupported, "version not supported")
		return
	}

	timeout := time.Duration(agent.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultRPCTimeout
	}
	upstreamCtx, cancelUpstream := context.WithCancel(r.Context())
	defer cancelUpstream()
	var timedOut atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		timedOut.Store(true)
		cancelUpstream()
	})
	defer timer.Stop()

	client, err := g.rpcHTTPClient(agent)
	if err != nil {
		slog.Error("Agent RPC 客户端准备失败", "agent", agent.Name, "error", err)
		audit.StatusCode = http.StatusBadGateway
		audit.ErrorKind = ErrorKindUpstreamUnreachable
		writeRPCError(w, http.StatusBadGateway, id, rpcErrInternal, "upstream unavailable")
		return
	}
	upReq, err := http.NewRequestWithContext(upstreamCtx, http.MethodPost, agent.JSONRPCURL, bytes.NewReader(body))
	if err != nil {
		slog.Error("Agent RPC 请求构造失败", "agent", agent.Name, "error", err)
		audit.StatusCode = http.StatusBadGateway
		audit.ErrorKind = ErrorKindUpstreamUnreachable
		writeRPCError(w, http.StatusBadGateway, id, rpcErrInternal, "upstream unavailable")
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	if accept := r.Header.Get("Accept"); accept != "" {
		upReq.Header.Set("Accept", accept)
	}
	// A2A 1.0 §9.2：service parameters MUST 以 HTTP 头传输，整组透传而不只透传版本。
	for key, values := range r.Header {
		if !strings.HasPrefix(strings.ToLower(key), "a2a-") {
			continue
		}
		for _, value := range values {
			upReq.Header.Add(key, value)
		}
	}
	// 规范化为 Major.Minor 后显式转发，空头按 0.3 补齐，patch 段不参与协商。
	upReq.Header.Set("A2A-Version", declaredVersion)
	if err := g.applyAgentCredential(upReq, agent); err != nil {
		slog.Error("Agent 上游凭据注入失败", "agent", agent.Name, "error", err)
		audit.StatusCode = http.StatusBadGateway
		audit.ErrorKind = ErrorKindUpstreamUnreachable
		writeRPCError(w, http.StatusBadGateway, id, rpcErrInternal, "upstream unavailable")
		return
	}

	resp, err := client.Do(upReq)
	if err != nil {
		switch {
		case r.Context().Err() != nil:
			audit.StatusCode = 0
			audit.ErrorKind = ErrorKindClientCanceled
		case timedOut.Load():
			audit.StatusCode = http.StatusGatewayTimeout
			audit.ErrorKind = ErrorKindUpstreamTimeout
			writeRPCError(w, http.StatusGatewayTimeout, id, rpcErrInternal, "upstream timeout")
		default:
			slog.Warn("Agent RPC 上游不可达", "agent", agent.Name, "error", err)
			audit.StatusCode = http.StatusBadGateway
			audit.ErrorKind = ErrorKindUpstreamUnreachable
			writeRPCError(w, http.StatusBadGateway, id, rpcErrInternal, "upstream unavailable")
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()

	contentType := resp.Header.Get("Content-Type")
	isSSE := isEventStream(contentType)
	if isSSE {
		// SSE 收到响应头即停表，之后只受客户端断开约束。
		timer.Stop()
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	copyErr := copyFlush(w, flusher, resp.Body)
	timer.Stop()

	audit.StatusCode = resp.StatusCode
	switch {
	case r.Context().Err() != nil:
		audit.StatusCode = 0
		audit.ErrorKind = ErrorKindClientCanceled
	case copyErr != nil && timedOut.Load():
		audit.ErrorKind = ErrorKindUpstreamTimeout
	case copyErr != nil:
		audit.ErrorKind = ErrorKindUpstreamError
	case resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices:
		audit.ErrorKind = ErrorKindUpstreamError
	}
}

// rpcHTTPClient 返回 SSRF 安全的 RPC 客户端；所有模式都限制重定向同源，
// 凭据模式还要求 JSON-RPC 接口与 card_url 同源。
func (g *Gateway) rpcHTTPClient(agent *model.Agent) (*http.Client, error) {
	client := *g.client
	cardURL, err := url.Parse(agent.CardURL)
	if err != nil {
		return nil, err
	}
	rpcURL, err := url.Parse(agent.JSONRPCURL)
	if err != nil {
		return nil, err
	}
	if agent.AuthMode == model.AgentAuthModeCredential && !sameOrigin(cardURL, rpcURL) {
		return nil, errors.New("agent JSON-RPC interface has different origin than card_url")
	}
	baseCheck := g.client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if baseCheck != nil {
			if err := baseCheck(req, via); err != nil {
				return err
			}
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		origin := cardURL
		if len(via) > 0 {
			origin = via[0].URL
		}
		if !sameOrigin(origin, req.URL) {
			return errors.New("cross-origin redirect is not allowed")
		}
		return nil
	}
	return &client, nil
}

// applyAgentCredential 按 AuthMode 把凭据头注入上游请求；none 不注入。
func (g *Gateway) applyAgentCredential(upReq *http.Request, agent *model.Agent) error {
	switch agent.AuthMode {
	case "", model.AgentAuthModeNone:
		return nil
	case model.AgentAuthModeCredential:
		headers, err := credentialHeaders(upReq.Context(), g.store, agent.CredentialID)
		if err != nil {
			return err
		}
		for key, value := range headers {
			upReq.Header.Set(key, value)
		}
		return nil
	default:
		return errors.New("unsupported auth mode")
	}
}

// parseRPCEnvelope 解析 JSON-RPC 信封，不拒绝未知字段。
// 返回可回显的 id、method 原文与错误码；合法时错误码为 0。
func parseRPCEnvelope(body []byte) (json.RawMessage, string, int, string) {
	var generic any
	if err := json.Unmarshal(body, &generic); err != nil {
		return nil, "", rpcErrParse, "parse error"
	}
	if _, ok := generic.(map[string]any); !ok {
		return nil, "", rpcErrInvalidRequest, "invalid request"
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, "", rpcErrParse, "parse error"
	}
	var id json.RawMessage
	if raw, ok := obj["id"]; ok {
		id = raw
	}
	var method string
	if raw, ok := obj["method"]; ok {
		_ = json.Unmarshal(raw, &method)
	}
	var version string
	if raw, ok := obj["jsonrpc"]; !ok || json.Unmarshal(raw, &version) != nil || version != jsonRPCVersion {
		return id, method, rpcErrInvalidRequest, "invalid request"
	}
	if method == "" {
		return id, method, rpcErrInvalidRequest, "invalid request"
	}
	return id, method, 0, ""
}

// truncateMethod 把 method 按字节截断到 64 并回退到完整 UTF-8 边界。
func truncateMethod(method string) string {
	if len(method) <= methodAuditLimit {
		return method
	}
	cut := methodAuditLimit
	for cut > 0 && !utf8.RuneStart(method[cut]) {
		cut--
	}
	return method[:cut]
}

// isEventStream 判断上游响应是否为 SSE。
func isEventStream(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
}

// writeRPCError 写出网关 JSON-RPC 错误体；id 可取到时原样回显。
func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(rpcErrorResponse{
		JSONRPC: jsonRPCVersion,
		ID:      id,
		Error:   rpcErrorDetail{Code: code, Message: message},
	})
}

// copyFlush 逐块拷贝响应体并在每块后 Flush。
func copyFlush(w http.ResponseWriter, flusher http.Flusher, src io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}
