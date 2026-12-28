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

package userapi

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aigate/internal/auth"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/ratelimit"
)

// 登录限流阈值：同一 IP 与同一 IP+登录标识（用户名或邮箱）的每分钟尝试次数。
const (
	loginIPLimit      = 60
	loginIPEmailLimit = 10
)

// 登录/改密对外错误文案（英文，避免暴露账号是否存在或密码细节）。
const (
	msgInvalidCredentials     = "invalid username or password"
	msgTooManyLoginAttempts   = "too many login attempts"
	msgInvalidCurrentPassword = "invalid current password"
	msgPasswordLength         = "password must be 8-128 bytes"
	msgPasswordReused         = "new password must differ from current password"
)

// dummyPasswordHash 是固定假哈希：用户不存在或未设置密码时仍执行一次等价耗时的 PBKDF2 校验，
// 降低登录接口的时序差异，避免暴露账号是否存在。内容不用于任何真实账号。
const dummyPasswordHash = "pbkdf2-sha256$600000$AAECAwQFBgcICQoLDA0ODw$L2waUS7iwt3OmeAprfURUCTbZNfJ+DzvlCJw0PaKNDI"

type loginRequest struct {
	Identifier string `json:"identifier"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	Password   string `json:"password"`
}

// loginIdentifier 返回本次登录使用的标识（用户名或邮箱）；identifier 为推荐字段，
// username/email 为兼容旧客户端保留的别名。
func (r loginRequest) loginIdentifier() string {
	for _, raw := range []string{r.Identifier, r.Username, r.Email} {
		if v := strings.TrimSpace(raw); v != "" {
			return v
		}
	}
	return ""
}

// loginUserResponse 是登录响应中的用户信息：绝不包含密码哈希等敏感字段。
type loginUserResponse struct {
	ID          uint   `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
}

type loginResponse struct {
	User      loginUserResponse `json:"user"`
	CSRFToken string            `json:"csrf_token"`
}

// handleLogin 实现 POST /api/auth/login：用户名或邮箱密码登录并下发会话 Cookie。
func handleLogin(store *model.Store, limiter ratelimit.Limiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req loginRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		identifier := req.loginIdentifier()
		if identifier == "" {
			httpx.WriteError(w, http.StatusUnauthorized, msgInvalidCredentials)
			return
		}
		if allowed, retryAfter := allowLogin(r.Context(), limiter, clientIP(r), strings.ToLower(identifier)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			httpx.WriteError(w, http.StatusTooManyRequests, msgTooManyLoginAttempts)
			return
		}

		user, err := lookupLoginUser(r.Context(), store, identifier)
		if err != nil {
			if model.IsNotFound(err) {
				// 未知账号也执行一次假哈希校验，避免通过响应时间枚举账号。
				_ = auth.VerifyPassword(dummyPasswordHash, req.Password)
				httpx.WriteError(w, http.StatusUnauthorized, msgInvalidCredentials)
				return
			}
			writeInternalError(w, err)
			return
		}
		if user.PasswordHash == "" {
			_ = auth.VerifyPassword(dummyPasswordHash, req.Password)
			httpx.WriteError(w, http.StatusUnauthorized, msgInvalidCredentials)
			return
		}
		if !auth.VerifyPassword(user.PasswordHash, req.Password) || !user.Enabled {
			httpx.WriteError(w, http.StatusUnauthorized, msgInvalidCredentials)
			return
		}

		now := time.Now()
		if err := store.DeleteExpiredUserSessions(r.Context(), now); err != nil {
			// 过期会话清理是尽力而为，失败不阻塞登录。
			slog.Warn("delete expired user sessions failed", "error", err)
		}
		token, tokenHash, csrf, err := auth.NewSessionCredentials()
		if err != nil {
			writeInternalError(w, err)
			return
		}
		session := &model.UserSession{
			UserID:    user.ID,
			TokenHash: tokenHash,
			CSRF:      csrf,
			ExpiresAt: now.Add(auth.SessionTTL),
			CreatedAt: now,
		}
		if err := store.CreateUserSession(r.Context(), session); err != nil {
			writeInternalError(w, err)
			return
		}

		emailValue := ""
		if user.Email != nil {
			emailValue = *user.Email
		}
		auth.SetSessionCookie(w, r, token)
		httpx.WriteJSON(w, http.StatusOK, loginResponse{
			User: loginUserResponse{
				ID:          user.ID,
				Username:    user.Username,
				DisplayName: user.DisplayName,
				Email:       emailValue,
				Role:        user.Role,
			},
			CSRFToken: csrf,
		})
	}
}

// lookupLoginUser 按登录标识查找用户：合法邮箱先按规范化邮箱匹配，未命中再按用户名匹配。
func lookupLoginUser(ctx context.Context, store *model.Store, identifier string) (*model.User, error) {
	if email, err := auth.NormalizeEmail(identifier); err == nil {
		user, err := store.GetUserByEmail(ctx, email)
		if err == nil || !model.IsNotFound(err) {
			return user, err
		}
	}
	return store.GetUserByUsername(ctx, identifier)
}

// allowLogin 检查登录限流；limiter 为 nil 或后端出错时放行（fail-open）。
// 返回是否放行，以及拒绝时建议的 Retry-After 秒数（至少 1 秒）。
func allowLogin(ctx context.Context, limiter ratelimit.Limiter, ip, account string) (bool, int) {
	if limiter == nil {
		return true, 0
	}
	scopes := []ratelimit.Scope{
		{Kind: ratelimit.RPM, Key: "login:ip:" + ip, Limit: loginIPLimit, Class: "login_ip"},
		{Kind: ratelimit.RPM, Key: "login:ip_account:" + ip + ":" + account, Limit: loginIPEmailLimit, Class: "login_account"},
	}
	decision, err := limiter.Reserve(ctx, scopes, 0, time.Now())
	if err != nil {
		slog.Warn("login rate limit check failed", "error", err)
		return true, 0
	}
	if decision.Allowed {
		return true, 0
	}
	return false, retryAfterSeconds(decision.RetryAfter)
}

// retryAfterSeconds 把剩余窗口换算为向上取整的秒数，返回至少 1。
func retryAfterSeconds(d time.Duration) int {
	secs := int(ratelimit.RetryAfter(d) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return secs
}

// clientIP 取 RemoteAddr 的 host 部分，不信任转发头。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// handleLogout 实现 POST /api/auth/logout：合法 Bearer 流程不校验 CSRF，仍吊销 Cookie 会话；
// 无效 Authorization 头直接 401 且不动 Cookie 会话；Cookie 流程校验 CSRF 后吊销会话。
// 两种成功路径均幂等清 Cookie。
func handleLogout(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			token, ok := auth.BearerToken(r)
			if !ok {
				httpx.WriteError(w, http.StatusUnauthorized, "missing or invalid bearer token")
				return
			}
			if _, err := store.GetUserByTokenHash(r.Context(), model.HashToken(token)); err != nil {
				if model.IsNotFound(err) {
					httpx.WriteError(w, http.StatusUnauthorized, "missing or invalid bearer token")
					return
				}
				writeInternalError(w, err)
				return
			}
			if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && cookie.Value != "" {
				session, err := store.GetUserSessionByTokenHash(r.Context(), auth.HashSessionToken(cookie.Value))
				if err != nil {
					if !model.IsNotFound(err) {
						writeInternalError(w, err)
						return
					}
				} else if err := store.DeleteUserSession(r.Context(), session.ID); err != nil {
					writeInternalError(w, err)
					return
				}
			}
			auth.ClearSessionCookie(w, r)
			httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		cookie, err := r.Cookie(auth.SessionCookieName)
		if err != nil || cookie.Value == "" {
			auth.ClearSessionCookie(w, r)
			httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		session, err := store.GetUserSessionByTokenHash(r.Context(), auth.HashSessionToken(cookie.Value))
		if err != nil {
			if model.IsNotFound(err) {
				auth.ClearSessionCookie(w, r)
				httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
				return
			}
			writeInternalError(w, err)
			return
		}
		if !session.ExpiresAt.After(time.Now()) {
			auth.ClearSessionCookie(w, r)
			httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		if !auth.CSRFValid(r, auth.SessionInfo{ID: session.ID, CSRF: session.CSRF}) {
			httpx.WriteError(w, http.StatusForbidden, "invalid csrf token")
			return
		}
		if err := store.DeleteUserSession(r.Context(), session.ID); err != nil {
			writeInternalError(w, err)
			return
		}
		auth.ClearSessionCookie(w, r)
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// handleChangePassword 实现 PUT /api/user/password：校验旧密码后更新哈希并吊销其他会话。
func handleChangePassword(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		var req changePasswordRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if user.PasswordHash == "" || !auth.VerifyPassword(user.PasswordHash, req.CurrentPassword) {
			httpx.WriteError(w, http.StatusBadRequest, msgInvalidCurrentPassword)
			return
		}
		if len(req.NewPassword) < auth.MinPasswordLen || len(req.NewPassword) > auth.MaxPasswordLen {
			httpx.WriteError(w, http.StatusBadRequest, msgPasswordLength)
			return
		}
		if req.NewPassword == req.CurrentPassword {
			httpx.WriteError(w, http.StatusBadRequest, msgPasswordReused)
			return
		}
		newHash, err := auth.HashPassword(req.NewPassword)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if _, err := store.UpdateUser(r.Context(), user.ID, map[string]any{"password_hash": newHash}); err != nil {
			writeInternalError(w, err)
			return
		}
		if session, ok := auth.SessionFromContext(r.Context()); ok {
			if err := store.DeleteUserSessionsExcept(r.Context(), user.ID, session.ID); err != nil {
				writeInternalError(w, err)
				return
			}
		} else if err := store.DeleteUserSessionsByUserID(r.Context(), user.ID); err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
