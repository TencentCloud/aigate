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

package auth_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/auth"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// echoAuth 把 context 中的用户与（可选的）会话信息回显为 JSON。
func echoAuth(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusInternalServerError, "user missing from context")
		return
	}
	resp := map[string]any{"id": u.ID, "role": u.Role}
	if info, ok := auth.SessionFromContext(r.Context()); ok {
		resp["session_id"] = info.ID
		resp["csrf"] = info.CSRF
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// newSessionServer 用指定中间件包住 echoAuth 起一个测试服务。
func newSessionServer(
	t *testing.T,
	store *model.Store,
	middleware func(*model.Store, http.Handler) http.Handler,
) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(middleware(store, http.HandlerFunc(echoAuth)))
	t.Cleanup(func() { srv.Close() })
	return srv
}

// authResponse 是 echoAuth 的响应结构。
type authResponse struct {
	ID        uint   `json:"id"`
	Role      string `json:"role"`
	SessionID *uint  `json:"session_id"`
	CSRF      string `json:"csrf"`
}

// TestSessionCookieAuthentication 覆盖无凭证 401、合法 Cookie 放行并注入用户与会话信息。
func TestSessionCookieAuthentication(t *testing.T) {
	store := newTestStore(t)
	userID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	sessionID, token, csrf := seedSession(t, store, userID, time.Now().Add(time.Hour))
	srv := newSessionServer(t, store, auth.RequireUser)

	status, body := doCookieRequest(t, srv, http.MethodGet, "/api/user/me", "", "")
	assertStatus(t, status, http.StatusUnauthorized, body)

	status, body = doCookieRequest(t, srv, http.MethodGet, "/api/user/me", "no-such-token", "")
	assertStatus(t, status, http.StatusUnauthorized, body)

	status, body = doCookieRequest(t, srv, http.MethodGet, "/api/user/me", token, "")
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[authResponse](t, body)
	if got.ID != userID {
		t.Errorf("context user id: want %d, got %d", userID, got.ID)
	}
	if got.SessionID == nil || *got.SessionID != sessionID {
		t.Errorf("context session id: want %d, got %v", sessionID, got.SessionID)
	}
	if got.CSRF != csrf {
		t.Errorf("context csrf: want %q, got %q", csrf, got.CSRF)
	}

	// Bearer 认证路径不注入会话信息。
	_, bearerToken := seedUser(t, store, "bob", model.RoleUser, true)
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+bearerToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	bearerGot := mustDecode[authResponse](t, body)
	if bearerGot.SessionID != nil || bearerGot.CSRF != "" {
		t.Errorf("bearer auth must not inject session info: %+v", bearerGot)
	}
}

// TestSessionCSRFProtection 覆盖安全方法不校验 CSRF，写方法缺/错 token 403、匹配放行。
func TestSessionCSRFProtection(t *testing.T) {
	store := newTestStore(t)
	userID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	_, token, csrf := seedSession(t, store, userID, time.Now().Add(time.Hour))
	srv := newSessionServer(t, store, auth.RequireUser)

	status, body := doCookieRequest(t, srv, http.MethodGet, "/api/user/me", token, "")
	assertStatus(t, status, http.StatusOK, body)

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		status, body = doCookieRequest(t, srv, method, "/api/user/me", token, "")
		assertStatus(t, status, http.StatusForbidden, body)
		if eb := decodeError(t, body); eb.Error.Code != http.StatusForbidden {
			t.Errorf("%s missing csrf: error code want %d, got %d", method, http.StatusForbidden, eb.Error.Code)
		}

		status, body = doCookieRequest(t, srv, method, "/api/user/me", token, "wrong")
		assertStatus(t, status, http.StatusForbidden, body)

		status, body = doCookieRequest(t, srv, method, "/api/user/me", token, csrf)
		assertStatus(t, status, http.StatusOK, body)
	}
}

// TestSessionRejectedCases 覆盖会话过期、用户禁用、用户不存在与已删除等拒绝场景。
func TestSessionRejectedCases(t *testing.T) {
	store := newTestStore(t)
	srv := newSessionServer(t, store, auth.RequireUser)

	t.Run("expired session", func(t *testing.T) {
		userID, _ := seedUser(t, store, "expired", model.RoleUser, true)
		_, token, _ := seedSession(t, store, userID, time.Now().Add(-time.Minute))
		status, body := doCookieRequest(t, srv, http.MethodGet, "/api/user/me", token, "")
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("disabled user", func(t *testing.T) {
		userID, _ := seedUser(t, store, "disabled", model.RoleUser, false)
		_, token, _ := seedSession(t, store, userID, time.Now().Add(time.Hour))
		status, body := doCookieRequest(t, srv, http.MethodGet, "/api/user/me", token, "")
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("missing user", func(t *testing.T) {
		_, token, _ := seedSession(t, store, 999999, time.Now().Add(time.Hour))
		status, body := doCookieRequest(t, srv, http.MethodGet, "/api/user/me", token, "")
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("deleted user", func(t *testing.T) {
		userID, _ := seedUser(t, store, "deleted", model.RoleUser, true)
		_, token, _ := seedSession(t, store, userID, time.Now().Add(time.Hour))
		if err := store.DeleteUser(t.Context(), userID); err != nil {
			t.Fatalf("delete user: %v", err)
		}
		status, body := doCookieRequest(t, srv, http.MethodGet, "/api/user/me", token, "")
		assertStatus(t, status, http.StatusUnauthorized, body)
	})
}

// TestSessionBearerPrecedence 覆盖同时带无效 Bearer 与合法 Cookie 时不回落 Cookie。
func TestSessionBearerPrecedence(t *testing.T) {
	store := newTestStore(t)
	userID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	_, token, csrf := seedSession(t, store, userID, time.Now().Add(time.Hour))
	srv := newSessionServer(t, store, auth.RequireUser)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/user/me", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer bad")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	req.Header.Set("X-CSRF-Token", csrf)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("invalid bearer with valid cookie: status want %d, got %d", http.StatusUnauthorized, resp.StatusCode)
	}

	// 合法 Bearer 与合法 Cookie 并存时走 Bearer 路径，不注入会话。
	_, bearerToken := seedUser(t, store, "bob", model.RoleUser, true)
	status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+bearerToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[authResponse](t, body)
	if got.SessionID != nil {
		t.Errorf("bearer precedence: session must not be injected: %+v", got)
	}
}

// TestSessionAdminRole 覆盖普通用户会话访问 RequireAdmin 403、管理员会话 200。
func TestSessionAdminRole(t *testing.T) {
	store := newTestStore(t)
	userID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	_, userToken, _ := seedSession(t, store, userID, time.Now().Add(time.Hour))
	adminID, _ := seedAdmin(t, store)
	_, adminToken, _ := seedSession(t, store, adminID, time.Now().Add(time.Hour))
	srv := newSessionServer(t, store, auth.RequireAdmin)

	status, body := doCookieRequest(t, srv, http.MethodGet, "/admin/users", userToken, "")
	assertStatus(t, status, http.StatusForbidden, body)

	status, body = doCookieRequest(t, srv, http.MethodGet, "/admin/users", adminToken, "")
	assertStatus(t, status, http.StatusOK, body)
}

// TestSessionCookieAttributes 覆盖 Cookie 的安全属性、Secure 判定与清除。
func TestSessionCookieAttributes(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	auth.SetSessionCookie(rec, req, "tok")
	cookie := rec.Header().Get("Set-Cookie")
	for _, want := range []string{
		auth.SessionCookieName + "=tok",
		"Path=/",
		"HttpOnly",
		"SameSite=Lax",
		"Max-Age=86400",
	} {
		if !strings.Contains(cookie, want) {
			t.Errorf("Set-Cookie %q missing %q", cookie, want)
		}
	}
	if strings.Contains(cookie, "Secure") {
		t.Errorf("plain HTTP Set-Cookie must not be Secure: %q", cookie)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	auth.SetSessionCookie(rec, req, "tok")
	if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "Secure") {
		t.Errorf("X-Forwarded-Proto=https Set-Cookie must be Secure: %q", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.TLS = &tls.ConnectionState{}
	auth.SetSessionCookie(rec, req, "tok")
	if got := rec.Header().Get("Set-Cookie"); !strings.Contains(got, "Secure") {
		t.Errorf("TLS Set-Cookie must be Secure: %q", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	auth.ClearSessionCookie(rec, req)
	cleared := rec.Header().Get("Set-Cookie")
	if !strings.Contains(cleared, "Max-Age=0") {
		t.Errorf("cleared Set-Cookie must have Max-Age=0: %q", cleared)
	}
	if !strings.Contains(cleared, auth.SessionCookieName+"=;") {
		t.Errorf("cleared Set-Cookie must empty the cookie value: %q", cleared)
	}
}

// TestCSRFValid 覆盖 CSRF 校验的空值、错值与匹配。
func TestCSRFValid(t *testing.T) {
	info := auth.SessionInfo{ID: 7, CSRF: "csrf-secret"}
	cases := []struct {
		name string
		csrf string
		info auth.SessionInfo
		want bool
	}{
		{name: "match", csrf: "csrf-secret", info: info, want: true},
		{name: "mismatch", csrf: "other", info: info, want: false},
		{name: "missing header", csrf: "", info: info, want: false},
		{name: "empty session csrf", csrf: "", info: auth.SessionInfo{ID: 7}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			if tc.csrf != "" {
				req.Header.Set("X-CSRF-Token", tc.csrf)
			}
			if got := auth.CSRFValid(req, tc.info); got != tc.want {
				t.Errorf("CSRFValid = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestHashSessionToken 覆盖 token 哈希的确定性与格式。
func TestHashSessionToken(t *testing.T) {
	hash := auth.HashSessionToken("token-value")
	if len(hash) != 64 {
		t.Errorf("token hash length: want 64, got %d", len(hash))
	}
	if hash != auth.HashSessionToken("token-value") {
		t.Errorf("token hash must be deterministic")
	}
	if hash == auth.HashSessionToken("other-value") {
		t.Errorf("different tokens must hash differently")
	}
}

// TestNewSessionCredentials 覆盖会话 token 与 CSRF 的随机性与非空。
func TestNewSessionCredentials(t *testing.T) {
	token1, hash1, csrf1, err := auth.NewSessionCredentials()
	if err != nil {
		t.Fatalf("NewSessionCredentials: %v", err)
	}
	token2, hash2, csrf2, err := auth.NewSessionCredentials()
	if err != nil {
		t.Fatalf("NewSessionCredentials second: %v", err)
	}
	if token1 == "" || csrf1 == "" {
		t.Errorf("token and csrf must be non-empty")
	}
	if token1 == token2 || csrf1 == csrf2 {
		t.Errorf("credentials must be random")
	}
	if hash1 != auth.HashSessionToken(token1) || hash2 != auth.HashSessionToken(token2) {
		t.Errorf("token hash must match HashSessionToken")
	}
	if hash1 == token1 {
		t.Errorf("token hash must not equal plaintext token")
	}
}
