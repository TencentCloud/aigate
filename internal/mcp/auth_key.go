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

// 下游 sk- 鉴权：凭据解析、启用/过期判定与密钥级服务器范围求值。
package mcp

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
	msgMissingMCPAPIKey    = "missing API key"
	msgInvalidMCPAPIKey    = "invalid API key"
	msgMCPServerForbidden  = "MCP server is not available to this key"
	msgMCPSessionForbidden = "session does not belong to this key"
	msgMCPInternalError    = "internal server error"
	mcpServersQueryParam   = "servers"
	mcpServersHeader       = "x-mcp-servers"
	mcpServerPathValue     = "name"
)

// authKeyMCP 校验 sk- 凭据、算出本次可访问的服务器集合，并复核已知会话绑定。
// 失败时已写出 JSON 错误响应；第三个返回值为 false 时调用方必须立即返回。
// Scope 逐请求现算；SDK 的 handler ctx 派生自建连那次请求，不能当作身份来源。
// Streamable 只把本次范围经内部头逐请求传给中间件，SSE 的例外见 server.go。
func (g *Gateway) authKeyMCP(w http.ResponseWriter, r *http.Request) (*model.APIKey, *Scope, bool) {
	// 与 requestlog.Middleware 同为 generate-if-empty，外层已写则沿用，保证客户端与审计行对账。
	requestID := w.Header().Get(requestlog.RequestIDHeader)
	if requestID == "" {
		requestID = requestlog.NewRequestID()
		w.Header().Set(requestlog.RequestIDHeader, requestID)
	}

	token := extractMCPToken(r)
	if token == "" {
		httpx.WriteError(w, http.StatusUnauthorized, msgMissingMCPAPIKey)
		return nil, nil, false
	}
	key, err := g.store.GetAPIKeyByTokenHash(r.Context(), model.HashToken(token))
	if err != nil || !key.Enabled {
		httpx.WriteError(w, http.StatusUnauthorized, msgInvalidMCPAPIKey)
		return nil, nil, false
	}
	if rejectExpiredMCPKey(r.Context(), g.store, key, time.Now()) {
		httpx.WriteError(w, http.StatusUnauthorized, msgInvalidMCPAPIKey)
		return nil, nil, false
	}

	scope, status, message := g.scopeForRequest(r, key, requestID)
	if status != 0 {
		httpx.WriteError(w, status, message)
		return nil, nil, false
	}
	// 会话复核兜底：已绑定会话的身份不符一律按 Streamable 口径拒绝。
	// SSE POST 的 401 由传输包装层在调用本函数之前给出（包装层明确知道自己属于哪种传输）。
	// 未绑定的会话 id 不在此处凭空判定，交由包装层在建连时 bindSession 后逐请求 checkSession。
	if id := sessionIDFromRequest(r); id != "" {
		if _, bound := g.sessions.Load(id); bound && !g.checkSession(id, scope) {
			httpx.WriteError(w, http.StatusForbidden, msgMCPSessionForbidden)
			return nil, nil, false
		}
	}
	return key, scope, true
}

// extractMCPToken 取 x-api-key 优先、回落 Authorization: Bearer，与 authKeyAnthropic 一致。
func extractMCPToken(r *http.Request) string {
	if token := strings.TrimSpace(r.Header.Get("x-api-key")); token != "" {
		return token
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
}

// rejectExpiredMCPKey 与 internal/proxy/rejectExpiredKey 等价；后者是私有且带事件副作用，
// 不改 internal/proxy，在包内重实现同等判定与 key.expired 事件语义。
func rejectExpiredMCPKey(ctx context.Context, store *model.Store, key *model.APIKey, now time.Time) bool {
	if key.ExpiresAt == nil || !now.After(*key.ExpiresAt) {
		return false
	}
	first, err := store.MarkKeyExpiredIfFirst(ctx, key.ID, now.UTC())
	if err != nil {
		slog.Warn("MCP 记录密钥首次过期失败", "key_id", key.ID, "error", err)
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

// scopeForRequest 用密钥授权与请求的收窄条件算出本次范围；出错时返回 HTTP 状态与错误文案。
// 聚合端点的 ?servers= / x-mcp-servers 只收窄不扩大；单服务器端点未授权得 403。
func (g *Gateway) scopeForRequest(r *http.Request, key *model.APIKey, requestID string) (*Scope, int, string) {
	grants, err := g.store.ListKeyMCPServers(r.Context(), key.ID)
	if err != nil {
		slog.Error("读取 MCP 密钥授权失败", "key_id", key.ID, "error", err)
		return nil, http.StatusInternalServerError, msgMCPInternalError
	}
	scope := &Scope{KeyID: key.ID, UserID: key.UserID, GroupID: key.GroupID, RequestID: requestID}

	// /mcp/{name} 由 Go 1.22 路由模式填充 PathValue；/mcp、/mcp/sse 等静态路由没有该值。
	if name := r.PathValue(mcpServerPathValue); name != "" {
		srv := g.registry.ByName(name)
		if srv == nil || !grantedServer(grants, srv.ID) {
			return nil, http.StatusForbidden, msgMCPServerForbidden
		}
		scope.Servers = []*Server{srv}
		return scope, 0, ""
	}
	filter, narrowed := requestedServers(r)
	for i := range grants {
		// 授权行可能指向已停用/已删除的服务器；注册表按 ID 查不到就跳过，绝不凭空造范围。
		srv := g.registry.ByID(grants[i].MCPServerID)
		if srv == nil {
			continue
		}
		if narrowed && !filter[srv.Name] && (srv.Alias == "" || !filter[srv.Alias]) {
			continue
		}
		scope.Servers = append(scope.Servers, srv)
	}
	return scope, 0, ""
}

// grantedServer 判断某台服务器是否在密钥授权行内。
func grantedServer(grants []model.APIKeyMCPServer, serverID uint) bool {
	for i := range grants {
		if grants[i].MCPServerID == serverID {
			return true
		}
	}
	return false
}

// requestedServers 解析 ?servers=a,b 或 x-mcp-servers: a,b（取其一，查询参数优先）。
// 非空集合表示客户端主动收窄；名字按 Name 或 Alias 匹配，未授权的名字只会被忽略。
func requestedServers(r *http.Request) (map[string]bool, bool) {
	raw := r.URL.Query().Get(mcpServersQueryParam)
	if raw == "" {
		raw = r.Header.Get(mcpServersHeader)
	}
	if raw == "" {
		return nil, false
	}
	set := map[string]bool{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.TrimSpace(name); name != "" {
			set[name] = true
		}
	}
	return set, len(set) > 0
}
