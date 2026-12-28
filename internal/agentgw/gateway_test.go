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

package agentgw_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/agentgw"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/requestlog"
)

// gatewayTestCard 是上游卡片原文：接口地址与签名信息都指向/标识上游，改写后必须消失。
const gatewayTestCard = `{
	"name": "upstream-weather",
	"description": "upstream description",
	"version": "1.0.0",
	"protocolVersion": "1.0",
	"url": "https://upstream.example.test/rpc",
	"preferredTransport": "JSONRPC",
	"supportedInterfaces": [
		{"url": "https://upstream.example.test/rpc", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}
	],
	"signatures": [{"protected": "sig", "signature": "sig"}]
}`

// newGatewayTestEnv 起一套隔离夹具：临时 SQLite、一台启用 Agent、一台停用 Agent 与已重载注册表。
func newGatewayTestEnv(t *testing.T) (*agentgw.Gateway, *model.Store, *model.Agent, *model.Agent) {
	t.Helper()
	store := newCardTestStore(t)
	enabled := mustCreateGatewayTestAgent(t, store, "weather", true)
	disabled := mustCreateGatewayTestAgent(t, store, "disabled", false)
	g := agentgw.NewGateway(store)
	if err := g.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}
	return g, store, enabled, disabled
}

// mustCreateGatewayTestAgent 入库一个字段齐全的 Agent 并返回实体（含回填的 ID）。
func mustCreateGatewayTestAgent(t *testing.T, store *model.Store, name string, enabled bool) *model.Agent {
	t.Helper()
	a := &model.Agent{
		Name:            name,
		Description:     "gateway description",
		CardURL:         "https://upstream.example.test",
		CardJSON:        gatewayTestCard,
		CardFetchedAt:   time.Now().UTC().Truncate(time.Millisecond),
		JSONRPCURL:      "https://upstream.example.test/rpc",
		ProtocolVersion: "1.0",
		AuthMode:        model.AgentAuthModeNone,
		TimeoutSeconds:  60,
		Enabled:         true,
	}
	if err := store.CreateAgent(context.Background(), a); err != nil {
		t.Fatalf("CreateAgent(%q): %v", name, err)
	}
	if !enabled {
		// CreateAgent 对 bool 零值会落到列默认值 true，停用必须走 UpdateAgent 显式落库。
		if _, err := store.UpdateAgent(context.Background(), a.ID, map[string]any{"enabled": false}); err != nil {
			t.Fatalf("disable agent %q: %v", name, err)
		}
	}
	return a
}

// mustCreateGatewayTestKey 入库一把带明文 token 哈希的密钥并返回实体。
func mustCreateGatewayTestKey(t *testing.T, store *model.Store, name, token string, expiresAt *time.Time) *model.APIKey {
	t.Helper()
	mustEnsureGatewayTestOwner(t, store, 7)
	key := &model.APIKey{
		Name:             name,
		UserID:           7,
		GroupID:          3,
		ProxyTokenHash:   model.HashToken(token),
		ProxyTokenPrefix: token[:min(6, len(token))],
		Enabled:          true,
		ExpiresAt:        expiresAt,
	}
	if err := store.CreateAPIKeyWithServiceModels(context.Background(), key, nil); err != nil {
		t.Fatalf("CreateAPIKey(%q): %v", name, err)
	}
	return key
}

// mustEnsureGatewayTestOwner 保证固定 ID 的测试密钥属主用户存在且启用。
func mustEnsureGatewayTestOwner(t *testing.T, store *model.Store, id uint) {
	t.Helper()
	if _, err := store.GetUserByID(context.Background(), id); err == nil {
		return
	} else if !model.IsNotFound(err) {
		t.Fatalf("GetUserByID(%d): %v", id, err)
	}
	u := &model.User{ID: id, Username: "owner-" + strconv.Itoa(int(id))}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser(%d): %v", id, err)
	}
}

// mustGrantGatewayTestAgent 给密钥授一个 Agent。
func mustGrantGatewayTestAgent(t *testing.T, store *model.Store, keyID, agentID uint) {
	t.Helper()
	grants := []model.APIKeyAgent{{AgentID: agentID}}
	if err := store.ReplaceKeyAgents(context.Background(), keyID, grants); err != nil {
		t.Fatalf("ReplaceKeyAgents(%d): %v", keyID, err)
	}
}

// gatewayTestRequest 构造一次卡片端点请求。
func gatewayTestRequest(method, target string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// assertGatewayError 断言统一错误体 {"error":{"message","type","code"}} 与状态码。
func assertGatewayError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantMessage string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, wantStatus, rec.Body.String())
	}
	var body httpx.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body: %v (body=%s)", err, rec.Body.String())
	}
	if body.Error.Message != wantMessage || body.Error.Type != "error" || body.Error.Code != wantStatus {
		t.Fatalf("错误体字段不符: %+v", body)
	}
}

func TestAgentCardRequiresKey(t *testing.T) {
	g, store, enabled, _ := newGatewayTestEnv(t)

	good := mustCreateGatewayTestKey(t, store, "good", "sk-good", nil)
	mustGrantGatewayTestAgent(t, store, good.ID, enabled.ID)
	disabled := mustCreateGatewayTestKey(t, store, "disabled", "sk-disabled", nil)
	mustGrantGatewayTestAgent(t, store, disabled.ID, enabled.ID)
	if _, err := store.UpdateAPIKey(context.Background(), disabled.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable key: %v", err)
	}
	expiredAt := time.Now().Add(-time.Hour).UTC()
	expired := mustCreateGatewayTestKey(t, store, "expired", "sk-expired", &expiredAt)
	mustGrantGatewayTestAgent(t, store, expired.ID, enabled.ID)

	mux := http.NewServeMux()
	g.Register(mux)
	const target = "http://gateway.example.test/a2a/weather/.well-known/agent-card.json"

	cases := []struct {
		name       string
		headers    map[string]string
		wantStatus int
		wantMsg    string
	}{
		{name: "无 token", headers: nil, wantStatus: http.StatusUnauthorized, wantMsg: "missing API key"},
		{name: "未知密钥", headers: map[string]string{"x-api-key": "sk-unknown"}, wantStatus: http.StatusUnauthorized, wantMsg: "invalid API key"},
		{name: "停用密钥", headers: map[string]string{"x-api-key": "sk-disabled"}, wantStatus: http.StatusUnauthorized, wantMsg: "invalid API key"},
		{name: "过期密钥", headers: map[string]string{"x-api-key": "sk-expired"}, wantStatus: http.StatusUnauthorized, wantMsg: "invalid API key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet, target, tc.headers))
			assertGatewayError(t, rec, tc.wantStatus, tc.wantMsg)
			if got := rec.Header().Get(requestlog.RequestIDHeader); got == "" {
				t.Errorf("响应缺少 %s", requestlog.RequestIDHeader)
			}
		})
	}

	stored, err := store.GetAPIKeyByID(context.Background(), expired.ID)
	if err != nil {
		t.Fatalf("GetAPIKeyByID: %v", err)
	}
	if stored.ExpiredAt == nil {
		t.Error("过期密钥应记录 ExpiredAt 首次观测时间")
	}
}

// TestAgentCardRejectsDisabledUserKey 覆盖属主用户被禁用时密钥鉴权返回 401，重新启用后恢复。
func TestAgentCardRejectsDisabledUserKey(t *testing.T) {
	g, store, enabled, _ := newGatewayTestEnv(t)
	key := mustCreateGatewayTestKey(t, store, "disabled-owner", "sk-disabled-owner", nil)
	mustGrantGatewayTestAgent(t, store, key.ID, enabled.ID)
	if _, err := store.UpdateUser(context.Background(), key.UserID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable owner user: %v", err)
	}

	mux := http.NewServeMux()
	g.Register(mux)
	const target = "http://gateway.example.test/a2a/weather/.well-known/agent-card.json"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet, target,
		map[string]string{"x-api-key": "sk-disabled-owner"}))
	assertGatewayError(t, rec, http.StatusUnauthorized, "invalid API key")

	if _, err := store.UpdateUser(context.Background(), key.UserID, map[string]any{"enabled": true}); err != nil {
		t.Fatalf("enable owner user: %v", err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet, target,
		map[string]string{"x-api-key": "sk-disabled-owner"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("重新启用后应放行: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAgentCardGrantAndRewrite(t *testing.T) {
	g, store, enabled, _ := newGatewayTestEnv(t)
	good := mustCreateGatewayTestKey(t, store, "granted", "sk-granted", nil)
	mustGrantGatewayTestAgent(t, store, good.ID, enabled.ID)
	_ = mustCreateGatewayTestKey(t, store, "ungranted", "sk-ungranted", nil)

	mux := http.NewServeMux()
	g.Register(mux)

	for _, path := range []string{
		"/a2a/weather/.well-known/agent-card.json",
		"/a2a/weather/.well-known/agent.json",
	} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet, "http://gateway.example.test"+path,
				map[string]string{"x-api-key": "sk-granted"}))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			if got := rec.Header().Get(requestlog.RequestIDHeader); got == "" {
				t.Errorf("响应缺少 %s", requestlog.RequestIDHeader)
			}
			if body := rec.Body.String(); strings.Contains(body, "upstream.example.test") {
				t.Errorf("改写后的卡片泄漏上游地址: %s", body)
			}
			var card map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &card); err != nil {
				t.Fatalf("decode card: %v", err)
			}
			ifaces, ok := card["supportedInterfaces"].([]any)
			if !ok || len(ifaces) != 1 {
				t.Fatalf("supportedInterfaces = %#v, want exactly one interface", card["supportedInterfaces"])
			}
			iface, ok := ifaces[0].(map[string]any)
			if !ok || iface["url"] != "http://gateway.example.test/a2a/weather" {
				t.Errorf("interface = %#v, want gateway url", ifaces[0])
			}
			if card["description"] != "gateway description" {
				t.Errorf("description = %#v, want gateway override", card["description"])
			}
		})
	}

	t.Run("Authorization Bearer 回落", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet,
			"http://gateway.example.test/a2a/weather/.well-known/agent-card.json",
			map[string]string{"Authorization": "Bearer sk-granted"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("未授权密钥 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet,
			"http://gateway.example.test/a2a/weather/.well-known/agent-card.json",
			map[string]string{"x-api-key": "sk-ungranted"}))
		assertGatewayError(t, rec, http.StatusForbidden, "agent is not available to this key")
	})

	t.Run("不存在的 Agent 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet,
			"http://gateway.example.test/a2a/missing/.well-known/agent-card.json",
			map[string]string{"x-api-key": "sk-granted"}))
		assertGatewayError(t, rec, http.StatusNotFound, "agent not found")
	})

	t.Run("停用的 Agent 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet,
			"http://gateway.example.test/a2a/disabled/.well-known/agent-card.json",
			map[string]string{"x-api-key": "sk-granted"}))
		assertGatewayError(t, rec, http.StatusNotFound, "agent not found")
	})
}

// TestAgentCardCachingAndAuthChallenge 覆盖 A2A 1.0 §8.6.1 的缓存头与 §7.4 的认证挑战。
func TestAgentCardCachingAndAuthChallenge(t *testing.T) {
	g, store, enabled, _ := newGatewayTestEnv(t)
	good := mustCreateGatewayTestKey(t, store, "cache-granted", "sk-cache-granted", nil)
	mustGrantGatewayTestAgent(t, store, good.ID, enabled.ID)

	mux := http.NewServeMux()
	g.Register(mux)
	const target = "http://gateway.example.test/a2a/weather/.well-known/agent-card.json"
	headers := map[string]string{"x-api-key": "sk-cache-granted"}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, gatewayTestRequest(http.MethodGet, target, headers))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("ETag = %q, want quoted hash", etag)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=300" {
		t.Errorf("Cache-Control = %q", got)
	}

	conditional := httptest.NewRecorder()
	r := gatewayTestRequest(http.MethodGet, target, headers)
	r.Header.Set("If-None-Match", etag)
	mux.ServeHTTP(conditional, r)
	if conditional.Code != http.StatusNotModified {
		t.Errorf("条件请求 status = %d, want 304", conditional.Code)
	}
	if conditional.Body.Len() != 0 {
		t.Errorf("304 不应带响应体: %s", conditional.Body.String())
	}

	unauthorized := httptest.NewRecorder()
	mux.ServeHTTP(unauthorized, gatewayTestRequest(http.MethodGet, target, nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", unauthorized.Code)
	}
	if got := unauthorized.Header().Get("WWW-Authenticate"); got != "Bearer" {
		t.Errorf("401 缺少 Bearer 认证挑战: %q", got)
	}
}
