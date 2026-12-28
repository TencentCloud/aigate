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

package provider

// 本文件实现「对话协议端点探测」：对三种对话协议的固定端点各发一次空对象 POST，
// 只根据状态码判断端点是否存在，不消耗推理 token，也不回传上游响应体。

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"aigate/internal/protocol"
)

const (
	// protocolProbeTimeout 是单个协议端点探测的总超时（短超时，避免拖慢管理接口）。
	protocolProbeTimeout = 10 * time.Second
	// protocolProbeReadLimit 是探测响应体的读取上限：只为排空连接，内容一律丢弃。
	protocolProbeReadLimit = 1 << 20
)

// ProtocolProbe 是单个对话协议端点的探测结果。
// Status 仅在拿到上游响应时非零；Error 仅在探测失败（5xx、网络错误等）时非空。
type ProtocolProbe struct {
	Protocol  string `json:"protocol"`
	Supported bool   `json:"supported"`
	Status    int    `json:"status,omitempty"`
	Error     string `json:"error,omitempty"`
}

// chatProtocolProbeOrder 是探测结果的固定返回顺序。
var chatProtocolProbeOrder = []string{
	protocol.TypeOpenAIResponses,
	protocol.TypeAnthropicMessages,
	protocol.TypeOpenAICompletions,
}

// ProbeChatProtocols 并发探测三种对话协议端点，结果按固定顺序返回。
//
// 每个端点发送 POST {}（带协议对应的鉴权头）：
//   - 404/405/501：端点不存在，Supported=false 且不记错误；
//   - 5xx、网络错误或超时：该端点探测失败，Supported=false 且 Error 非空；
//   - 其余状态码：端点存在，Supported=true。
//
// 单个端点失败不影响其它端点的结果；上游响应体只读取有限字节后丢弃，不会返回给调用方。
func ProbeChatProtocols(ctx context.Context, baseURL, apiKey string) []ProtocolProbe {
	results := make([]ProtocolProbe, len(chatProtocolProbeOrder))
	var wg sync.WaitGroup
	for i, protocolType := range chatProtocolProbeOrder {
		wg.Add(1)
		go func(i int, protocolType string) {
			defer wg.Done()
			results[i] = probeChatProtocol(ctx, baseURL, apiKey, protocolType)
		}(i, protocolType)
	}
	wg.Wait()
	return results
}

// probeChatProtocol 探测单个对话协议端点。
func probeChatProtocol(ctx context.Context, baseURL, apiKey, protocolType string) ProtocolProbe {
	result := ProtocolProbe{Protocol: protocolType}
	endpoint := ChatEndpoint(baseURL, protocolType)
	probeCtx, cancel := context.WithTimeout(ctx, protocolProbeTimeout)
	defer cancel()

	if err := validateOutboundURL(probeCtx, endpoint); err != nil {
		result.Error = err.Error()
		return result
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, endpoint, strings.NewReader("{}"))
	if err != nil {
		result.Error = err.Error()
		return result
	}
	req.Header.Set("Content-Type", "application/json")
	setProtocolProbeAuth(req.Header, apiKey, protocolType)

	resp, err := httpClientForTimeout(protocolProbeTimeout).Do(req)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, protocolProbeReadLimit))

	result.Status = resp.StatusCode
	switch {
	case resp.StatusCode == http.StatusNotFound,
		resp.StatusCode == http.StatusMethodNotAllowed,
		resp.StatusCode == http.StatusNotImplemented:
		// 路由不存在：不支持，不算探测错误。
	case resp.StatusCode >= 500 && resp.StatusCode <= 599:
		result.Error = fmt.Sprintf("upstream returned status %d", resp.StatusCode)
	default:
		// 2xx/4xx（除 404/405/501）说明端点存在，是否鉴权通过不影响「协议被支持」的判定。
		result.Supported = true
	}
	return result
}

// setProtocolProbeAuth 按协议设置鉴权头：
// Chat/Responses 用 Authorization: Bearer；Messages 用 x-api-key 与 anthropic-version。
func setProtocolProbeAuth(h http.Header, apiKey, protocolType string) {
	if protocolType == protocol.TypeAnthropicMessages {
		if apiKey != "" {
			h.Set("x-api-key", apiKey)
		}
		h.Set("anthropic-version", anthropicVersion)
		return
	}
	if apiKey != "" {
		h.Set("Authorization", "Bearer "+apiKey)
	}
}
