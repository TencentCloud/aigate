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

package userapi_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aigate/internal/auth"
	"aigate/internal/model"
	"aigate/internal/ratelimit"
)

// task4LoginResp 是登录响应中本文件用到的字段。
type task4LoginResp struct {
	User struct {
		ID          uint   `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		Role        string `json:"role"`
	} `json:"user"`
	CSRFToken string `json:"csrf_token"`
}

// task4StubLimiter 是登录限流测试用的固定结果限流器。
type task4StubLimiter struct {
	decision   ratelimit.Decision
	err        error
	lastScopes []ratelimit.Scope
}

func (s *task4StubLimiter) Reserve(
	_ context.Context, scopes []ratelimit.Scope, _ int, _ time.Time,
) (ratelimit.Decision, error) {
	s.lastScopes = scopes
	return s.decision, s.err
}

func (s *task4StubLimiter) Settle(_ context.Context, _ []ratelimit.Scope, _ int64) error {
	return nil
}

func (s *task4StubLimiter) Snapshot(
	_ context.Context, _ []ratelimit.Scope, _ time.Time,
) (map[string]int64, error) {
	return map[string]int64{}, nil
}

func (s *task4StubLimiter) AcquireParallel(
	_ context.Context, _ []ratelimit.ParallelScope, _ string, _ time.Time,
) (ratelimit.ParallelDecision, error) {
	return ratelimit.ParallelDecision{Allowed: true}, nil
}

func (s *task4StubLimiter) RefreshParallel(
	_ context.Context, _ []ratelimit.ParallelScope, _ string, _ time.Time,
) error {
	return nil
}

func (s *task4StubLimiter) ReleaseParallel(
	_ context.Context, _ []ratelimit.ParallelScope, _ string,
) error {
	return nil
}

func (s *task4StubLimiter) Close() error { return nil }

// sessionCookieOf 从响应中取出会话 Cookie；缺失则测试失败。
func sessionCookieOf(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	t.Fatalf("response has no %s cookie: %v", auth.SessionCookieName, resp.Header.Values("Set-Cookie"))
	return nil
}

// loginAndGetSession 以邮箱密码登录并返回会话 Cookie 与 CSRF token。
func loginAndGetSession(t *testing.T, srv *httptest.Server, email, password string) (*http.Cookie, string) {
	t.Helper()
	resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "", map[string]string{
		"email":    email,
		"password": password,
	})
	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	got := mustDecode[task4LoginResp](t, body)
	return sessionCookieOf(t, resp), got.CSRFToken
}

// TestLogin_SetsSessionAndReturnsCSRF 校验登录成功时的 Cookie 属性、响应体与 session 持久化。
func TestLogin_SetsSessionAndReturnsCSRF(t *testing.T) {
	srv, store := newTestServer(t)
	id, bearer := seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "secret123", true)

	resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "",
		map[string]string{"email": " Alice@Example.COM ", "password": "secret123"})
	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	cookie := sessionCookieOf(t, resp)
	if cookie.Value == "" {
		t.Fatal("session cookie is empty")
	}
	if !cookie.HttpOnly {
		t.Error("session cookie must be HttpOnly")
	}
	if cookie.Path != "/" {
		t.Errorf("session cookie path = %q, want /", cookie.Path)
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie SameSite = %v, want Lax", cookie.SameSite)
	}
	if cookie.MaxAge != int(auth.SessionTTL/time.Second) {
		t.Errorf("session cookie MaxAge = %d, want %d", cookie.MaxAge, int(auth.SessionTTL/time.Second))
	}

	got := mustDecode[task4LoginResp](t, body)
	if got.User.ID != id || got.User.Username != "alice" || got.User.Email != "alice@example.com" {
		t.Errorf("login user = %+v, want id=%d username=alice email=alice@example.com", got.User, id)
	}
	if got.User.Role != model.RoleUser {
		t.Errorf("login role = %q, want %q", got.User.Role, model.RoleUser)
	}
	if got.CSRFToken == "" || got.CSRFToken == cookie.Value {
		t.Errorf("csrf_token = %q, want non-empty and distinct from session token", got.CSRFToken)
	}

	user, err := store.GetUserByID(context.Background(), id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if user.PasswordHash == "" {
		t.Fatal("seeded password hash is empty")
	}
	for _, secret := range []string{user.PasswordHash, "secret123", bearer, cookie.Value} {
		if bytes.Contains(body, []byte(secret)) {
			t.Errorf("login response leaks secret %q: %s", secret, body)
		}
	}

	sess, err := store.GetUserSessionByTokenHash(context.Background(), auth.HashSessionToken(cookie.Value))
	if err != nil {
		t.Fatalf("login did not persist a session: %v", err)
	}
	if sess.UserID != id {
		t.Errorf("session user_id = %d, want %d", sess.UserID, id)
	}
	if sess.CSRF != got.CSRFToken {
		t.Errorf("persisted csrf = %q, want %q", sess.CSRF, got.CSRFToken)
	}
}

// TestLogin_ByUsername 校验用户名登录（含首尾空白与大小写规范化），并保留 email 字段兼容。
func TestLogin_ByUsername(t *testing.T) {
	srv, store := newTestServer(t)
	id, _ := seedLoginUser(t, store, "Alice", model.RoleUser, "alice@example.com", "secret123", true)
	if _, err := store.UpdateUser(context.Background(), id, map[string]any{"display_name": "Alice Wang"}); err != nil {
		t.Fatalf("set display name: %v", err)
	}

	for _, payload := range []map[string]string{
		{"identifier": " Alice ", "password": "secret123"},
		{"username": "alice", "password": "secret123"},
		{"email": "alice@example.com", "password": "secret123"},
	} {
		resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "", payload)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		got := mustDecode[task4LoginResp](t, body)
		if got.User.ID != id || got.User.Username != "Alice" || got.User.DisplayName != "Alice Wang" {
			t.Errorf("login via %v user = %v, want id=%d username=Alice display_name=Alice Wang", payload, got.User, id)
		}
	}

	// 未知用户名与缺失标识统一按 401 处理。
	for _, payload := range []map[string]string{
		{"identifier": "ghost", "password": "secret123"},
		{"password": "secret123"},
	} {
		resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "", payload)
		assertStatus(t, resp.StatusCode, http.StatusUnauthorized, body)
	}
}

// TestLogin_GenericFailure 校验未知邮箱、未设密码、密码错误、禁用账号统一返回 401 同一错误且不建 session。
func TestLogin_GenericFailure(t *testing.T) {
	srv, store := newTestServer(t)
	seedLoginUser(t, store, "nopass", model.RoleUser, "nopass@example.com", "", true)
	seedLoginUser(t, store, "disabled", model.RoleUser, "disabled@example.com", "secret123", false)
	seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "secret123", true)

	cases := []struct {
		name       string
		identifier string
		password   string
	}{
		{name: "unknown email", identifier: "ghost@example.com", password: "secret123"},
		{name: "unknown username", identifier: "ghost", password: "secret123"},
		{name: "no password", identifier: "nopass@example.com", password: "secret123"},
		{name: "no password by username", identifier: "nopass", password: "secret123"},
		{name: "wrong password", identifier: "alice@example.com", password: "wrong123"},
		{name: "wrong password by username", identifier: "alice", password: "wrong123"},
		{name: "disabled account", identifier: "disabled@example.com", password: "secret123"},
		{name: "disabled account by username", identifier: "disabled", password: "secret123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "",
				map[string]string{"identifier": tc.identifier, "password": tc.password})
			assertStatus(t, resp.StatusCode, http.StatusUnauthorized, body)
			got := mustDecode[errBodyResp](t, body)
			if got.Error.Message != "invalid username or password" {
				t.Errorf("error message = %q, want invalid username or password", got.Error.Message)
			}
			if len(resp.Cookies()) != 0 {
				t.Errorf("failed login must not set cookies, got %v", resp.Cookies())
			}
		})
	}
}

// TestLogin_RateLimited 校验限流拒绝返回 429 + Retry-After、阈值配置，以及 nil limiter / limiter 故障时放行。
func TestLogin_RateLimited(t *testing.T) {
	limiter := &task4StubLimiter{decision: ratelimit.Decision{Allowed: false, RetryAfter: 2 * time.Second}}
	srv, store := newTestServerWithLimiter(t, limiter)
	seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "secret123", true)

	resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "",
		map[string]string{"email": "alice@example.com", "password": "secret123"})
	assertStatus(t, resp.StatusCode, http.StatusTooManyRequests, body)
	if got := resp.Header.Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want 2", got)
	}
	if got := mustDecode[errBodyResp](t, body); got.Error.Message != "too many login attempts" {
		t.Errorf("error message = %q, want too many login attempts", got.Error.Message)
	}
	if len(resp.Cookies()) != 0 {
		t.Errorf("rate-limited login must not set cookies, got %v", resp.Cookies())
	}
	if len(limiter.lastScopes) != 2 {
		t.Fatalf("limiter scopes = %d, want 2", len(limiter.lastScopes))
	}
	limits := map[int]bool{}
	for _, scope := range limiter.lastScopes {
		if scope.Kind != ratelimit.RPM {
			t.Errorf("scope kind = %q, want rpm", scope.Kind)
		}
		limits[scope.Limit] = true
	}
	if !limits[60] || !limits[10] {
		t.Errorf("scope limits = %v, want 60 and 10", limits)
	}

	t.Run("nil limiter allows login", func(t *testing.T) {
		srv, store := newTestServer(t)
		seedLoginUser(t, store, "bob", model.RoleUser, "bob@example.com", "secret123", true)
		loginAndGetSession(t, srv, "bob@example.com", "secret123")
	})

	t.Run("limiter error fails open", func(t *testing.T) {
		limiter := &task4StubLimiter{decision: ratelimit.Decision{Allowed: false}, err: errors.New("limiter unavailable")}
		srv, store := newTestServerWithLimiter(t, limiter)
		seedLoginUser(t, store, "carol", model.RoleUser, "carol@example.com", "secret123", true)
		loginAndGetSession(t, srv, "carol@example.com", "secret123")
	})
}

// TestLogout_RequiresCSRFAndDeletesSession 校验退出幂等清 Cookie、合法会话缺 CSRF 403、带正确 CSRF 删除数据库会话。
func TestLogout_RequiresCSRFAndDeletesSession(t *testing.T) {
	srv, store := newTestServer(t)
	seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "secret123", true)

	t.Run("no cookie returns 200 and clears cookie", func(t *testing.T) {
		resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/logout", nil, "", nil)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		if got := mustDecode[okBodyResp](t, body); !got.OK {
			t.Errorf("logout ok = false, response: %s", body)
		}
		cleared := sessionCookieOf(t, resp)
		if cleared.Value != "" || cleared.MaxAge > 0 {
			t.Errorf("logout cookie = %+v, want cleared", cleared)
		}
	})

	t.Run("invalid cookie returns 200 and clears cookie", func(t *testing.T) {
		resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/logout",
			&http.Cookie{Name: auth.SessionCookieName, Value: "no-such-token"}, "", nil)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		cleared := sessionCookieOf(t, resp)
		if cleared.Value != "" || cleared.MaxAge > 0 {
			t.Errorf("logout cookie = %+v, want cleared", cleared)
		}
	})

	cookie, csrf := loginAndGetSession(t, srv, "alice@example.com", "secret123")

	t.Run("valid session without csrf is forbidden", func(t *testing.T) {
		resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/logout", cookie, "", nil)
		assertStatus(t, resp.StatusCode, http.StatusForbidden, body)
		if got := mustDecode[errBodyResp](t, body); got.Error.Message != "invalid csrf token" {
			t.Errorf("error message = %q, want invalid csrf token", got.Error.Message)
		}
		if _, err := store.GetUserSessionByTokenHash(context.Background(), auth.HashSessionToken(cookie.Value)); err != nil {
			t.Fatalf("forbidden logout must not delete session: %v", err)
		}
	})

	t.Run("valid session with csrf deletes session", func(t *testing.T) {
		resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/auth/logout", cookie, csrf, nil)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		if got := mustDecode[okBodyResp](t, body); !got.OK {
			t.Errorf("logout ok = false, response: %s", body)
		}
		if cleared := sessionCookieOf(t, resp); cleared.Value != "" || cleared.MaxAge > 0 {
			t.Errorf("logout cookie = %+v, want cleared", cleared)
		}
		if _, err := store.GetUserSessionByTokenHash(context.Background(), auth.HashSessionToken(cookie.Value)); !model.IsNotFound(err) {
			t.Fatalf("session still present after logout: err=%v", err)
		}
	})
}

// TestLogout_BearerHeaderSkipsCookieCSRF 校验带 Authorization 头的退出走 Bearer 流程，
// 不要求 Cookie 会话的 CSRF 头，只清 Cookie 返回成功。
func TestLogout_BearerHeaderSkipsCookieCSRF(t *testing.T) {
	srv, store := newTestServer(t)
	_, bearer := seedLoginUser(t, store, "admin", model.RoleAdmin, "admin@example.com", "secret123", true)
	cookie, _ := loginAndGetSession(t, srv, "admin@example.com", "secret123")

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/logout", nil)
	if err != nil {
		t.Fatalf("build logout request: %v", err)
	}
	req.AddCookie(cookie)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("logout request: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read logout response: %v", err)
	}

	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	if got := mustDecode[okBodyResp](t, body); !got.OK {
		t.Errorf("logout ok = false, response: %s", body)
	}
	if cleared := sessionCookieOf(t, resp); cleared.Value != "" || cleared.MaxAge > 0 {
		t.Errorf("logout cookie = %+v, want cleared", cleared)
	}
	if _, err := store.GetUserSessionByTokenHash(context.Background(), auth.HashSessionToken(cookie.Value)); !model.IsNotFound(err) {
		t.Fatalf("session still present after Bearer logout: err=%v", err)
	}
}

// TestLogout_InvalidAuthorizationDoesNotDeleteSession 校验无效 Authorization 头返回 401，
// 且不会吊销仍有效的 Cookie 会话。
func TestLogout_InvalidAuthorizationDoesNotDeleteSession(t *testing.T) {
	srv, store := newTestServer(t)
	seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "secret123", true)
	cookie, _ := loginAndGetSession(t, srv, "alice@example.com", "secret123")

	cases := []struct {
		name   string
		header string
	}{
		{name: "non-bearer scheme", header: "Basic dXNlcjpwYXNz"},
		{name: "unknown bearer token", header: "Bearer no-such-token"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/logout", nil)
			if err != nil {
				t.Fatalf("build logout request: %v", err)
			}
			req.AddCookie(cookie)
			req.Header.Set("Authorization", tc.header)
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("logout request: %v", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read logout response: %v", err)
			}

			assertStatus(t, resp.StatusCode, http.StatusUnauthorized, body)
			if _, err := store.GetUserSessionByTokenHash(
				context.Background(), auth.HashSessionToken(cookie.Value),
			); err != nil {
				t.Fatalf("invalid Authorization must not delete live session: %v", err)
			}
		})
	}
}

// TestMe_SessionReturnsEmailAndCSRF 校验会话认证的 /me 返回 email 与 csrf_token，Bearer 调用不返回 csrf_token。
func TestMe_SessionReturnsEmailAndCSRF(t *testing.T) {
	srv, store := newTestServer(t)
	id, bearer := seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "secret123", true)

	cookie, csrf := loginAndGetSession(t, srv, "alice@example.com", "secret123")
	resp, body := doSessionRequest(t, srv, http.MethodGet, "/api/user/me", cookie, "", nil)
	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	got := mustDecode[meResp](t, body)
	if got.ID != id || got.Email != "alice@example.com" || got.CSRFToken != csrf {
		t.Errorf("me with session = %+v, want id=%d email=alice@example.com csrf=%q", got, id, csrf)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", bearer, nil)
	assertStatus(t, status, http.StatusOK, body)
	bearerMe := mustDecode[meResp](t, body)
	if bearerMe.Email != "alice@example.com" {
		t.Errorf("bearer me email = %q, want alice@example.com", bearerMe.Email)
	}
	if bearerMe.CSRFToken != "" {
		t.Errorf("bearer me must omit csrf_token, got %q", bearerMe.CSRFToken)
	}
	if bytes.Contains(body, []byte("csrf_token")) {
		t.Errorf("bearer me response contains csrf_token: %s", body)
	}
}

// TestChangePassword_RevokesOtherSessionsKeepsCurrent 校验改密校验失败分支、改密后旧密码失效/新密码可用与会话吊销范围。
func TestChangePassword_RevokesOtherSessionsKeepsCurrent(t *testing.T) {
	srv, store := newTestServer(t)
	_, _ = seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "old-password", true)

	cookieA, csrfA := loginAndGetSession(t, srv, "alice@example.com", "old-password")
	cookieB, _ := loginAndGetSession(t, srv, "alice@example.com", "old-password")

	change := func(current, next string) (int, []byte) {
		resp, body := doSessionRequest(t, srv, http.MethodPut, "/api/user/password", cookieA, csrfA,
			map[string]string{"current_password": current, "new_password": next})
		return resp.StatusCode, body
	}

	t.Run("wrong current password", func(t *testing.T) {
		status, body := change("not-the-password", "new-password")
		assertStatus(t, status, http.StatusBadRequest, body)
		if got := mustDecode[errBodyResp](t, body); got.Error.Message != "invalid current password" {
			t.Errorf("error message = %q, want invalid current password", got.Error.Message)
		}
	})
	t.Run("too short new password", func(t *testing.T) {
		status, body := change("old-password", "short")
		assertStatus(t, status, http.StatusBadRequest, body)
	})
	t.Run("same as current password", func(t *testing.T) {
		status, body := change("old-password", "old-password")
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	// 校验失败不得吊销现有会话。
	for name, cookie := range map[string]*http.Cookie{"A": cookieA, "B": cookieB} {
		resp, body := doSessionRequest(t, srv, http.MethodGet, "/api/user/me", cookie, "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("session %s should remain valid after failed changes: status=%d body=%s", name, resp.StatusCode, body)
		}
	}

	status, body := change("old-password", "new-password")
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[okBodyResp](t, body); !got.OK {
		t.Errorf("change password ok = false, response: %s", body)
	}

	// 旧密码失效、新密码可登录。
	respOld, bodyOld := doSessionRequest(t, srv, http.MethodPost, "/api/auth/login", nil, "",
		map[string]string{"email": "alice@example.com", "password": "old-password"})
	assertStatus(t, respOld.StatusCode, http.StatusUnauthorized, bodyOld)
	loginAndGetSession(t, srv, "alice@example.com", "new-password")

	// 当前会话 A 保留，其他会话 B 失效。
	respA, bodyA := doSessionRequest(t, srv, http.MethodGet, "/api/user/me", cookieA, "", nil)
	if respA.StatusCode != http.StatusOK {
		t.Errorf("current session A should survive password change: status=%d body=%s", respA.StatusCode, bodyA)
	}
	respB, bodyB := doSessionRequest(t, srv, http.MethodGet, "/api/user/me", cookieB, "", nil)
	if respB.StatusCode != http.StatusUnauthorized {
		t.Errorf("other session B should be revoked: status=%d body=%s", respB.StatusCode, bodyB)
	}
}

// TestChangePassword_BearerRevokesAllSessions 校验 Bearer 身份改密时全部会话被吊销。
func TestChangePassword_BearerRevokesAllSessions(t *testing.T) {
	srv, store := newTestServer(t)
	_, bearer := seedLoginUser(t, store, "alice", model.RoleUser, "alice@example.com", "old-password", true)

	cookie, _ := loginAndGetSession(t, srv, "alice@example.com", "old-password")
	status, body := doRequest(t, srv, http.MethodPut, "/api/user/password", bearer,
		map[string]string{"current_password": "old-password", "new_password": "new-password"})
	assertStatus(t, status, http.StatusOK, body)

	resp, body := doSessionRequest(t, srv, http.MethodGet, "/api/user/me", cookie, "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bearer password change should revoke all cookie sessions: status=%d body=%s", resp.StatusCode, body)
	}
}
