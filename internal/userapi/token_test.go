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
	"context"
	"net/http"
	"strings"
	"testing"

	"aigate/internal/model"
)

type userTokenStatusResp struct {
	HasToken bool `json:"has_token"`
}

type userTokenResp struct {
	Token string `json:"token"`
}

// TestUserToken_RequiresAuth 断言用户面 Token 接口未认证返回 401。
func TestUserToken_RequiresAuth(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		status, body := doRequest(t, srv, method, "/api/user/token", "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	}
}

// TestUserToken_CookieSessionAndCSRF 断言通过 Cookie 会话查看状态、生成 Token，
// 且写请求缺/错 CSRF 失败、正确 CSRF 成功。
func TestUserToken_CookieSessionAndCSRF(t *testing.T) {
	srv, store := newTestServer(t)
	_, email, password := seedTokenlessLoginUser(t, store, "cookie-user")
	cookie, csrf := loginAndGetSession(t, srv, email, password)

	resp, body := doSessionRequest(t, srv, http.MethodGet, "/api/user/token", cookie, "", nil)
	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	if got := mustDecode[userTokenStatusResp](t, body); got.HasToken {
		t.Fatal("initial has_token = true, want false")
	}

	for _, tc := range []struct {
		name string
		csrf string
	}{
		{name: "missing csrf"},
		{name: "wrong csrf", csrf: "wrong-csrf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := doSessionRequest(t, srv, http.MethodPost, "/api/user/token", cookie, tc.csrf, nil)
			assertStatus(t, resp.StatusCode, http.StatusForbidden, body)
		})
	}

	resp, body = doSessionRequest(t, srv, http.MethodPost, "/api/user/token", cookie, csrf, nil)
	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	got := mustDecode[userTokenResp](t, body)
	if !strings.HasPrefix(got.Token, model.TokenPrefixAccess) {
		t.Fatalf("generated token = %q, want prefix %q", got.Token, model.TokenPrefixAccess)
	}

	resp, body = doSessionRequest(t, srv, http.MethodGet, "/api/user/token", cookie, "", nil)
	assertStatus(t, resp.StatusCode, http.StatusOK, body)
	if got := mustDecode[userTokenStatusResp](t, body); !got.HasToken {
		t.Fatal("has_token after generation = false, want true")
	}
}

// TestUserToken_BearerRotateAndIsolation 断言 Bearer 生成后旧 Token 立即失效、
// 新 Token 可鉴权、重复调用会轮换，且不影响其他用户。
func TestUserToken_BearerRotateAndIsolation(t *testing.T) {
	srv, store := newTestServer(t)
	aliceID, aliceOld := seedUser(t, store, "alice", model.RoleUser, 0, true)
	_, bobToken := seedUser(t, store, "bob", model.RoleUser, 0, true)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/token", aliceOld, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[userTokenStatusResp](t, body); !got.HasToken {
		t.Fatal("seeded user has_token = false, want true")
	}

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/token", aliceOld, nil)
	assertStatus(t, status, http.StatusOK, body)
	rotated := mustDecode[userTokenResp](t, body)
	if rotated.Token == "" || !strings.HasPrefix(rotated.Token, model.TokenPrefixAccess) {
		t.Fatalf("rotated token = %q, want gk- prefix", rotated.Token)
	}
	if rotated.Token == aliceOld {
		t.Fatal("rotated token equals old token")
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/me", aliceOld, nil)
	assertStatus(t, status, http.StatusUnauthorized, body)

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/me", rotated.Token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[meResp](t, body); got.ID != aliceID {
		t.Fatalf("new token resolved to user %d, want %d", got.ID, aliceID)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/me", bobToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/token", rotated.Token, nil)
	assertStatus(t, status, http.StatusOK, body)
	again := mustDecode[userTokenResp](t, body)
	if again.Token == "" || again.Token == rotated.Token {
		t.Fatal("repeated rotate should return a new token")
	}
	if _, err := store.GetUserByTokenHash(context.Background(), model.HashToken(again.Token)); err != nil {
		t.Fatalf("rotated token hash not stored: %v", err)
	}
	if _, err := store.GetUserByTokenHash(context.Background(), model.HashToken(rotated.Token)); !model.IsNotFound(err) {
		t.Fatalf("previous token should be invalid, got %v", err)
	}
}
