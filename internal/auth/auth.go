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

// Package auth 提供管理面与用户面的鉴权中间件与认证基础件：
// 校验 Bearer token（只存哈希）或登录会话 Cookie，按角色放行，并把当前用户（会话认证时
// 还有会话信息）注入请求 context 供 handler 读取；同时提供密码哈希、邮箱规范化与 Cookie 辅助。
//
// 鉴权语义：
//   - token 缺失/非法/用户不存在/用户被禁用 → 401；
//   - 角色不在允许集合内 → 403；
//   - admin、group_admin、project_admin 与 user 角色的用户面访问均放行（RequireUser）；
//   - 管理面全局路由仅 admin（RequireAdmin），部门作用域路由允许 admin 与 group_admin
//     （RequireAdminOrGroupAdmin，由 handler 入口再校验部门作用域）。
//   - 请求带 Authorization 头时仅按 Bearer 校验，不回落 Cookie；否则读取会话 Cookie；
//   - 会话认证的 POST/PUT/PATCH/DELETE 要求 X-CSRF-Token 与会话 CSRF token 匹配，否则 403。
package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// userContextKey 是 context 中当前登录用户的私有键类型（仅本包可构造）。
type userContextKey struct{}

const bearerScheme = "Bearer "

// errUnauthenticated 表示凭据缺失/非法/用户不存在（→ 401）；
// 其它错误（如数据库不可用）按后端故障处理（→ 503），避免与「凭据无效」混淆。
var errUnauthenticated = errors.New("unauthenticated")

// RequireAdmin 校验管理面访问：token 缺失/非法/用户不存在/用户被禁用 → 401，角色非 admin → 403。
func RequireAdmin(store *model.Store, next http.Handler) http.Handler {
	return requireRole(store, next, model.RoleAdmin)
}

// RequireAdminOrGroupAdmin 校验部门作用域管理接口的访问：鉴权失败 → 401，角色非 admin/group_admin → 403。
func RequireAdminOrGroupAdmin(store *model.Store, next http.Handler) http.Handler {
	return requireRole(store, next, model.RoleAdmin, model.RoleGroupAdmin)
}

// RequireUser 校验用户面访问：token 缺失/非法/用户不存在/用户被禁用 → 401；
// admin、group_admin、project_admin 与 user 角色均可通过。
func RequireUser(store *model.Store, next http.Handler) http.Handler {
	return requireRole(store, next, model.RoleAdmin, model.RoleGroupAdmin, model.RoleProjectAdmin, model.RoleUser)
}

// UserFromContext 取出经鉴权中间件注入的当前用户。
func UserFromContext(ctx context.Context) (*model.User, bool) {
	u, ok := ctx.Value(userContextKey{}).(*model.User)
	return u, ok
}

// authenticateResult 是一次鉴权的结果：当前用户，以及 Cookie 会话认证时的会话信息（Bearer 路径为 nil）。
type authenticateResult struct {
	user    *model.User
	session *SessionInfo
}

// requireRole 是两中间件的公共实现：鉴权通过后将用户注入 context 再交给 next。
func requireRole(store *model.Store, next http.Handler, roles ...string) http.Handler {
	allowed := make(map[string]struct{}, len(roles))
	for _, r := range roles {
		allowed[r] = struct{}{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := authenticate(store, r)
		if err != nil {
			if errors.Is(err, errUnauthenticated) {
				httpx.WriteError(w, http.StatusUnauthorized, "missing or invalid bearer token")
				return
			}
			// 后端点不可用：以 503 明示（日志留细节），避免被误读为「凭据无效」。
			slog.Error("auth backend error", "error", err)
			httpx.WriteError(w, http.StatusServiceUnavailable, "authentication backend unavailable")
			return
		}
		u := res.user
		if !u.Enabled {
			httpx.WriteError(w, http.StatusUnauthorized, "user is disabled")
			return
		}
		if res.session != nil && requiresCSRF(r.Method) && !CSRFValid(r, *res.session) {
			httpx.WriteError(w, http.StatusForbidden, "invalid csrf token")
			return
		}
		if _, ok := allowed[u.Role]; !ok {
			httpx.WriteError(w, http.StatusForbidden, "insufficient role")
			return
		}
		ctx := context.WithValue(r.Context(), userContextKey{}, u)
		if res.session != nil {
			ctx = context.WithValue(ctx, sessionContextKey{}, *res.session)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requiresCSRF 判断该 HTTP 方法是否需要 CSRF 校验（仅会话认证路径）。
func requiresCSRF(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// authenticate 按优先级鉴权：存在 Authorization 头时只走 Bearer，否则读取会话 Cookie。
// 凭据缺失/非法/用户不存在/会话过期 → errUnauthenticated；查询故障 → 原样返回（调用方按 503 处理）。
func authenticate(store *model.Store, r *http.Request) (*authenticateResult, error) {
	if r.Header.Get("Authorization") != "" {
		token, ok := BearerToken(r)
		if !ok {
			return nil, errUnauthenticated
		}
		u, err := store.GetUserByTokenHash(r.Context(), model.HashToken(token))
		if err != nil {
			if model.IsNotFound(err) {
				return nil, errUnauthenticated
			}
			return nil, err
		}
		return &authenticateResult{user: u}, nil
	}
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, errUnauthenticated
	}
	session, err := store.GetUserSessionByTokenHash(r.Context(), HashSessionToken(cookie.Value))
	if err != nil {
		if model.IsNotFound(err) {
			return nil, errUnauthenticated
		}
		return nil, err
	}
	if !session.ExpiresAt.After(time.Now()) {
		return nil, errUnauthenticated
	}
	u, err := store.GetUserByID(r.Context(), session.UserID)
	if err != nil {
		if model.IsNotFound(err) {
			return nil, errUnauthenticated
		}
		return nil, err
	}
	if !u.Enabled {
		return nil, errUnauthenticated
	}
	return &authenticateResult{
		user:    u,
		session: &SessionInfo{ID: session.ID, CSRF: session.CSRF},
	}, nil
}

// BearerToken 提取 `Authorization: Bearer <token>` 中的 token。
func BearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) <= len(bearerScheme) || !strings.EqualFold(h[:len(bearerScheme)], bearerScheme) {
		return "", false
	}
	token := strings.TrimSpace(h[len(bearerScheme):])
	if token == "" {
		return "", false
	}
	return token, true
}
