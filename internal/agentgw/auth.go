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

// 下游 sk-ag- 鉴权：密钥解析、启用/过期判定与 Agent 授权校验。
package agentgw

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"aigate/internal/event"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/requestlog"
)

// 对外 API 错误文案统一用英文。
const (
	msgMissingAPIKey  = "missing API key"
	msgInvalidAPIKey  = "invalid API key"
	msgAgentNotFound  = "agent not found"
	msgAgentForbidden = "agent is not available to this key"
	msgInternalError  = "internal server error"
)

// authorize 校验 sk-ag- 凭据与 Agent 授权。失败时已写出错误响应，
// 第三个返回值为 false 时调用方必须立即返回。
// 判定顺序：token 缺失 401 → 密钥不存在/停用/过期 401 → Agent 不在启用注册表 404 → 无授权 403。
// rpc 为 true 时错误体按 JSON-RPC 2.0 输出（A2A 0.3 §8 / 1.0 §9.5），
// 卡片发现端点仍走统一 HTTP 错误结构，两者在 401 都带 WWW-Authenticate 挑战。
func (g *Gateway) authorize(w http.ResponseWriter, r *http.Request, name string, rpc bool) (*model.Agent, *model.APIKey, bool) {
	// 与 requestlog.Middleware 同为 generate-if-empty，外层已写则沿用，保证客户端与审计行对账。
	if w.Header().Get(requestlog.RequestIDHeader) == "" {
		w.Header().Set(requestlog.RequestIDHeader, requestlog.NewRequestID())
	}

	token := extractToken(r)
	if token == "" {
		writeAuthError(w, http.StatusUnauthorized, msgMissingAPIKey, rpc)
		return nil, nil, false
	}
	key, err := g.store.GetAPIKeyByTokenHash(r.Context(), model.HashToken(token))
	if err != nil || !key.Enabled {
		writeAuthError(w, http.StatusUnauthorized, msgInvalidAPIKey, rpc)
		return nil, nil, false
	}
	if rejectExpiredKey(r.Context(), g.store, key, time.Now()) {
		writeAuthError(w, http.StatusUnauthorized, msgInvalidAPIKey, rpc)
		return nil, nil, false
	}

	agent := g.registry.ByName(name)
	if agent == nil {
		writeAuthError(w, http.StatusNotFound, msgAgentNotFound, rpc)
		return nil, nil, false
	}
	granted, err := g.store.HasKeyAgent(r.Context(), key.ID, agent.ID)
	if err != nil {
		slog.Error("读取 Agent 密钥授权失败", "key_id", key.ID, "agent", name, "error", err)
		writeAuthError(w, http.StatusInternalServerError, msgInternalError, rpc)
		return nil, nil, false
	}
	if !granted {
		writeAuthError(w, http.StatusForbidden, msgAgentForbidden, rpc)
		return nil, nil, false
	}
	return agent, key, true
}

// writeAuthError 写出网关在转发前产生的错误：401 附 Bearer 认证挑战，
// RPC 端点用 JSON-RPC 错误对象，卡片端点用统一 HTTP 错误结构。
func writeAuthError(w http.ResponseWriter, status int, message string, rpc bool) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if rpc {
		writeRPCError(w, status, nil, rpcErrGatewayRejected, message)
		return
	}
	httpx.WriteError(w, status, message)
}

// extractToken 取 x-api-key 优先、回落 Authorization: Bearer，与 MCP 面一致。
func extractToken(r *http.Request) string {
	if token := strings.TrimSpace(r.Header.Get("x-api-key")); token != "" {
		return token
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
}

// rejectExpiredKey 与 internal/mcp/auth_key.go 的密钥过期判定等价：过期即拒绝，
// 并记录首次过期观测时间，仅在首次观测时发出一次 key.expired 事件。
func rejectExpiredKey(ctx context.Context, store *model.Store, key *model.APIKey, now time.Time) bool {
	if key.ExpiresAt == nil || !now.After(*key.ExpiresAt) {
		return false
	}
	first, err := store.MarkKeyExpiredIfFirst(ctx, key.ID, now.UTC())
	if err != nil {
		slog.Warn("Agent 网关记录密钥首次过期失败", "key_id", key.ID, "error", err)
		return true
	}
	if first {
		event.Emit(event.TypeKeyExpired, map[string]any{
			"key_id":  key.ID,
			"name":    key.Name,
			"user_id": key.UserID,
		})
	}
	return true
}
