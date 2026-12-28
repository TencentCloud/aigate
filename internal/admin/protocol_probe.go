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

package admin

// 本文件实现「供应商协议端点探测」：管理面添加供应商前，用 Base URL 与凭据
// 对三种对话协议端点各探测一次，返回按优先级排序的明细，供 WebUI 预选协议。

import (
	"net/http"
	"strings"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/provider"
)

// probeProtocolsRequest 是探测请求：api_key 为尚未落库的临时明文，
// 否则用 credential_id 解析凭据首条 header 密钥（与 discover 同口径）。
type probeProtocolsRequest struct {
	URL          string `json:"url"`
	CredentialID uint   `json:"credential_id"`
	APIKey       string `json:"api_key"`
}

// probeProtocolsResponse 返回探测明细与确定支持的协议集合。
// Protocols 始终是数组（为空时下发 []），按 openai-responses、anthropic-messages、
// openai-completions 的优先级排序。
type probeProtocolsResponse struct {
	Protocols []string                 `json:"protocols"`
	Results   []provider.ProtocolProbe `json:"results"`
}

// handleProbeProtocols 实现 `POST /admin/provider-models/probe-protocols`：
// 输入校验错误返回 400，上游部分端点失败仍返回 200 并在对应结果里标记 error。
func handleProbeProtocols(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req probeProtocolsRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.TrimSpace(req.URL) == "" {
			httpx.WriteError(w, http.StatusBadRequest, "url is required")
			return
		}
		apiKey, ok := resolveUpstreamAPIKey(w, r, store, req.CredentialID, req.APIKey)
		if !ok {
			return
		}
		results := provider.ProbeChatProtocols(r.Context(), req.URL, apiKey)
		protocols := make([]string, 0, len(results))
		for _, result := range results {
			if result.Supported {
				protocols = append(protocols, result.Protocol)
			}
		}
		httpx.WriteJSON(w, http.StatusOK, probeProtocolsResponse{Protocols: protocols, Results: results})
	}
}
