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

package admin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/model"
)

// agentResp 是 Agent 管理接口响应的黑盒契约（不依赖 dto 的 Go 类型）。
type agentResp struct {
	ID              uint            `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	CardURL         string          `json:"card_url"`
	JSONRPCURL      string          `json:"jsonrpc_url"`
	ProtocolVersion string          `json:"protocol_version"`
	Card            json.RawMessage `json:"card"`
	CardFetchedAt   string          `json:"card_fetched_at"`
	AuthMode        string          `json:"auth_mode"`
	CredentialID    uint            `json:"credential_id"`
	TimeoutSeconds  int             `json:"timeout_seconds"`
	Enabled         bool            `json:"enabled"`
	CreatedAt       string          `json:"created_at"`
	UpdatedAt       string          `json:"updated_at"`
}

type agentListResp struct {
	Agents []agentResp `json:"agents"`
}

// agentSummaryResp 是 Agent Summary 接口响应的黑盒契约（不依赖 dto 的 Go 类型）。
type agentProbeHealthResp struct {
	ProbedAt   string `json:"probed_at"`
	OK         bool   `json:"ok"`
	LatencyMS  int64  `json:"latency_ms"`
	SkillCount int    `json:"skill_count"`
	ErrorKind  string `json:"error_kind"`
}

type agentMethodStatResp struct {
	Method       string `json:"method"`
	Calls        int64  `json:"calls"`
	Errors       int64  `json:"errors"`
	AvgLatencyMS int64  `json:"avg_latency_ms"`
}

type agentErrorKindStatResp struct {
	ErrorKind string `json:"error_kind"`
	Calls     int64  `json:"calls"`
}

type agentRecentFailureResp struct {
	CreatedAt  string `json:"created_at"`
	Method     string `json:"method"`
	ErrorKind  string `json:"error_kind"`
	StatusCode int    `json:"status_code"`
	APIKeyID   uint   `json:"api_key_id"`
	APIKeyName string `json:"api_key_name"`
	UserID     uint   `json:"user_id"`
	UserName   string `json:"user_name"`
	UserType   string `json:"user_type"`
	LatencyMS  int    `json:"latency_ms"`
	RequestID  string `json:"request_id"`
}

type agentCallSummaryResp struct {
	TotalCalls     int64                    `json:"total_calls"`
	ErrorCalls     int64                    `json:"error_calls"`
	AvgLatencyMS   int64                    `json:"avg_latency_ms"`
	ByMethod       []agentMethodStatResp    `json:"by_method"`
	ByErrorKind    []agentErrorKindStatResp `json:"by_error_kind"`
	RecentFailures []agentRecentFailureResp `json:"recent_failures"`
}

type agentKeyAuthorizationResp struct {
	APIKeyID      uint   `json:"api_key_id"`
	APIKeyName    string `json:"api_key_name"`
	APIKeyPrefix  string `json:"api_key_prefix"`
	APIKeyEnabled bool   `json:"api_key_enabled"`
	UserID        uint   `json:"user_id"`
	UserName      string `json:"user_name"`
	UserType      string `json:"user_type"`
}

type agentSummaryResp struct {
	Health         *agentProbeHealthResp       `json:"health"`
	Calls          agentCallSummaryResp        `json:"calls"`
	Authorizations []agentKeyAuthorizationResp `json:"authorizations"`
}

// newAgentCardUpstream 起一个返回 v0.3 形状卡片的上游；接口地址与卡片同源。
func newAgentCardUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/agent-card.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w,
			`{"name":"weather","description":"upstream weather agent","url":"http://%s/rpc","protocolVersion":"0.3.0","skills":[{"id":"s1","name":"forecast"}]}`,
			r.Host)
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// assertNoProbeFields 断言 Agent 响应体未新增探测健康字段（既有响应结构不变）。
func assertNoProbeFields(t *testing.T, body []byte) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("decode agent response: %v, body: %s", err, body)
	}
	for _, key := range []string{"last_probe_at", "last_probe_ok", "last_probe_latency_ms", "last_probe_skill_count", "last_probe_error_kind", "health"} {
		if _, ok := doc[key]; ok {
			t.Fatalf("agent response must not expose probe field %q: %s", key, body)
		}
	}
}

// decodeJSONObject 把响应体解析为通用 JSON 对象，保留字段存在性与 null 的差异。
func decodeJSONObject(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("decode json object: %v, body: %s", err, body)
	}
	return doc
}

// requireJSONObject 断言字段存在且为 JSON 对象（不是 null），返回该对象。
func requireJSONObject(t *testing.T, parent map[string]any, key string) map[string]any {
	t.Helper()
	value, ok := parent[key]
	if !ok {
		t.Fatalf("missing json field %q", key)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("json field %q = %#v, want object", key, value)
	}
	return obj
}

// requireJSONArray 断言字段存在且为 JSON 数组（不是 null），返回该数组。
func requireJSONArray(t *testing.T, parent map[string]any, key string) []any {
	t.Helper()
	value, ok := parent[key]
	if !ok {
		t.Fatalf("missing json field %q", key)
	}
	arr, ok := value.([]any)
	if !ok {
		t.Fatalf("json field %q = %#v, want array", key, value)
	}
	return arr
}

// assertJSONFields 断言对象字段集合恰好等于 required，且不含 forbidden。
func assertJSONFields(t *testing.T, label string, doc map[string]any, required []string, forbidden ...string) {
	t.Helper()
	for _, key := range required {
		if _, ok := doc[key]; !ok {
			t.Errorf("%s missing field %q", label, key)
		}
	}
	for _, key := range forbidden {
		if _, ok := doc[key]; ok {
			t.Errorf("%s must not contain field %q", label, key)
		}
	}
	if len(doc) != len(required) {
		t.Errorf("%s has %d fields, want exactly %d: %v", label, len(doc), len(required), doc)
	}
}

// assertNoProbeFieldsInList 断言 Agent 列表中的每一项都未新增探测健康字段。
func assertNoProbeFieldsInList(t *testing.T, body []byte) {
	t.Helper()
	agents := requireJSONArray(t, decodeJSONObject(t, body), "agents")
	for i, item := range agents {
		agent, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("agents[%d] = %#v, want object", i, item)
		}
		for _, key := range []string{"last_probe_at", "last_probe_ok", "last_probe_latency_ms", "last_probe_skill_count", "last_probe_error_kind", "health"} {
			if _, exists := agent[key]; exists {
				t.Errorf("agents[%d] must not expose probe field %q", i, key)
			}
		}
	}
}

// switchableAgentCardUpstream 是可切换行为的卡片上游：ok 返回 1 个 skill 的 v0.3 卡片，
// fail 返回 500，block 阻塞到请求 ctx 结束并通过 reached/exited 通道告知测试。
type switchableAgentCardUpstream struct {
	srv     *httptest.Server
	mu      sync.Mutex
	mode    string
	desc    string
	reached chan struct{}
	exited  chan struct{}
}

// newSwitchableAgentCardUpstream 起一个默认为 ok 模式的可控上游。
func newSwitchableAgentCardUpstream(t *testing.T) *switchableAgentCardUpstream {
	t.Helper()
	u := &switchableAgentCardUpstream{mode: "ok", desc: "upstream weather agent"}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/agent-card.json" {
			http.NotFound(w, r)
			return
		}
		u.mu.Lock()
		mode, desc, reached, exited := u.mode, u.desc, u.reached, u.exited
		u.mu.Unlock()
		switch mode {
		case "fail":
			http.Error(w, "upstream down", http.StatusInternalServerError)
		case "block":
			select {
			case reached <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			select {
			case exited <- struct{}{}:
			default:
			}
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w,
				`{"name":"weather","description":%q,"url":"http://%s/rpc","protocolVersion":"0.3.0","skills":[{"id":"s1","name":"forecast"}]}`,
				desc, r.Host)
		}
	}))
	t.Cleanup(u.srv.Close)
	return u
}

// setMode 切换上游模式；进入 block 模式时重建 reached/exited 通道供单次用例等待。
func (u *switchableAgentCardUpstream) setMode(mode string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mode = mode
	if mode == "block" {
		u.reached = make(chan struct{}, 1)
		u.exited = make(chan struct{}, 1)
	}
}

// setDescription 修改 ok 模式返回卡片的 description。
func (u *switchableAgentCardUpstream) setDescription(desc string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.desc = desc
}

// TestAdminAgentsCRUD 覆盖 Agent 的创建/详情/列表/局部更新/删除与各类错误分支。
func TestAdminAgentsCRUD(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newAgentCardUpstream(t)
	srv, _, adminToken := newAgentAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":            "weather",
		"description":     "my weather agent",
		"card_url":        upstream.URL,
		"timeout_seconds": 45,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentResp](t, body)
	if created.ID == 0 || created.Name != "weather" || created.Description != "my weather agent" ||
		created.CardURL != upstream.URL || created.JSONRPCURL != upstream.URL+"/rpc" ||
		created.ProtocolVersion != "0.3" || created.AuthMode != model.AgentAuthModeNone ||
		created.CredentialID != 0 || created.TimeoutSeconds != 45 || !created.Enabled ||
		created.CardFetchedAt == "" {
		t.Fatalf("create response = %+v", created)
	}
	if !strings.Contains(string(created.Card), `"name":"weather"`) {
		t.Fatalf("card snapshot = %s", created.Card)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[agentResp](t, body)
	if got.ID != created.ID || got.Description != "my weather agent" {
		t.Fatalf("get response = %+v", got)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[agentListResp](t, body)
	if len(list.Agents) != 1 || list.Agents[0].ID != created.ID {
		t.Fatalf("list = %+v", list.Agents)
	}

	// 局部更新描述与启停，不触发重新拉取卡片。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"description": "updated",
		"enabled":     false,
	})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[agentResp](t, body)
	if updated.Description != "updated" || updated.Enabled {
		t.Fatalf("update response = %+v", updated)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if mustDecode[agentResp](t, body).Enabled {
		t.Fatalf("enabled=false 未落库")
	}

	// name 不可修改。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"name": "renamed",
	})
	assertStatus(t, status, http.StatusBadRequest, body)

	// 上游不可达时重新发现失败，且不得改写已落库配置。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"card_url": "http://127.0.0.1:1/card",
	})
	assertStatus(t, status, http.StatusBadGateway, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[agentResp](t, body); got.CardURL != upstream.URL {
		t.Fatalf("card_url 被失败请求改写为 %q", got.CardURL)
	}

	// 同名冲突。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "weather",
		"card_url": upstream.URL,
	})
	assertStatus(t, status, http.StatusConflict, body)
	if msg := decodeError(t, body).Error.Message; msg != "agent name already exists" {
		t.Fatalf("conflict message = %q", msg)
	}

	// 显式 enabled=false 在创建时必须落库为 false（default:true 列不得覆盖它）。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "disabled-agent",
		"card_url": upstream.URL,
		"enabled":  false,
	})
	assertStatus(t, status, http.StatusCreated, body)
	disabled := mustDecode[agentResp](t, body)
	if disabled.Enabled {
		t.Fatalf("create enabled=false 返回了 enabled=true")
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(disabled.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if mustDecode[agentResp](t, body).Enabled {
		t.Fatalf("create enabled=false 未落库")
	}

	// 描述留空时回落到卡片描述。
	if disabled.Description != "upstream weather agent" {
		t.Fatalf("description fallback = %q", disabled.Description)
	}

	// 删除后不可再查。
	status, body = doRequest(t, srv, http.MethodDelete, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if ok := mustDecode[struct {
		OK bool `json:"ok"`
	}](t, body); !ok.OK {
		t.Fatalf("delete response = %s", body)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/999999", adminToken, map[string]any{"description": "x"})
	assertStatus(t, status, http.StatusNotFound, body)
	status, body = doRequest(t, srv, http.MethodDelete, "/admin/agents/999999", adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestAdminAgentsDiscoverPreview 覆盖保存前探测：不落库，预览地址指向网关 /a2a/<name>。
func TestAdminAgentsDiscoverPreview(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newAgentCardUpstream(t)
	srv, _, adminToken := newAgentAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents/discover", adminToken, map[string]any{
		"name":      "weather-bot",
		"card_url":  upstream.URL,
		"auth_mode": "none",
	})
	assertStatus(t, status, http.StatusOK, body)
	preview := mustDecode[struct {
		Card            json.RawMessage `json:"card"`
		PublicCard      json.RawMessage `json:"public_card"`
		JSONRPCURL      string          `json:"jsonrpc_url"`
		ProtocolVersion string          `json:"protocol_version"`
	}](t, body)
	if preview.JSONRPCURL != upstream.URL+"/rpc" || preview.ProtocolVersion != "0.3" {
		t.Fatalf("preview = %+v", preview)
	}
	var publicCard struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(preview.PublicCard, &publicCard); err != nil {
		t.Fatalf("unmarshal public_card: %v", err)
	}
	if want := srv.URL + "/a2a/weather-bot"; publicCard.URL != want {
		t.Fatalf("public_card.url = %q, want %q", publicCard.URL, want)
	}
	// 预览不落库。
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[agentListResp](t, body); len(got.Agents) != 0 {
		t.Fatalf("discover 预览不应落库，list = %+v", got.Agents)
	}
}

// TestAdminAgentsAuthRequired 覆盖管理面鉴权：匿名 401、非管理员 403、管理员 200。
func TestAdminAgentsAuthRequired(t *testing.T) {
	srv, store, adminToken := newAgentAdminServer(t)
	_, userToken := seedUser(t, store, "bob", model.RoleUser, true)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/agents", "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents", userToken, nil)
	assertStatus(t, status, http.StatusForbidden, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/1/summary", "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/1/summary", userToken, nil)
	assertStatus(t, status, http.StatusForbidden, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
}

// TestAdminCredentialAgentRefConflict 覆盖被 Agent 引用的凭据：agent_refs 计数与删除 409。
func TestAdminCredentialAgentRefConflict(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newAgentCardUpstream(t)
	srv, _, adminToken := newAgentAdminServer(t)

	cred := createCredential(t, srv, adminToken, "agent-cred", []map[string]any{
		headerSecret("Authorization", "sk-agent-ref"),
	}, nil)
	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":          "weather",
		"card_url":      upstream.URL,
		"auth_mode":     "credential",
		"credential_id": cred.ID,
	})
	assertStatus(t, status, http.StatusCreated, body)
	agent := mustDecode[agentResp](t, body)
	if agent.AuthMode != "credential" || agent.CredentialID != cred.ID {
		t.Fatalf("create agent = %+v", agent)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/credentials", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[credentialListResp](t, body)
	if len(list.Credentials) != 1 || list.Credentials[0].AgentRefs != 1 {
		t.Fatalf("credentials list = %+v", list.Credentials)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/credentials/"+itoa(cred.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[credentialResp](t, body); got.AgentRefs != 1 {
		t.Fatalf("credential agent_refs = %d, want 1", got.AgentRefs)
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/credentials/"+itoa(cred.ID), adminToken, nil)
	assertStatus(t, status, http.StatusConflict, body)
	if want := "credential is referenced by 1 agent(s); detach them before deleting"; decodeError(t, body).Error.Message != want {
		t.Fatalf("conflict message = %q", decodeError(t, body).Error.Message)
	}

	// 解除授权后可以删除。
	status, body = doRequest(t, srv, http.MethodDelete, "/admin/agents/"+itoa(agent.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	status, body = doRequest(t, srv, http.MethodDelete, "/admin/credentials/"+itoa(cred.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
}

// TestAdminAgentsRefresh 覆盖 POST /admin/agents/{id}/refresh 成功与失败保留旧快照。
func TestAdminAgentsRefresh(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	var (
		card atomic.Value
		fail atomic.Bool
	)
	card.Store(`{"name":"weather","description":"upstream weather agent","url":"","protocolVersion":"0.3.0"}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "upstream down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(card.Load().(string)))
	}))
	t.Cleanup(upstream.Close)
	card.Store(`{"name":"weather","description":"upstream weather agent","url":"` + upstream.URL + `/rpc","protocolVersion":"0.3.0"}`)

	srv, _, adminToken := newAgentAdminServer(t)
	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "weather",
		"card_url": upstream.URL,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentResp](t, body)
	if created.JSONRPCURL != upstream.URL+"/rpc" {
		t.Fatalf("create jsonrpc_url = %q", created.JSONRPCURL)
	}

	// 上游卡片变更后刷新应更新快照与运行时视图。
	card.Store(`{"name":"weather","description":"upstream weather agent","url":"` + upstream.URL + `/rpc-v2","protocolVersion":"1.2.0"}`)
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents/"+itoa(created.ID)+"/refresh", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	refreshed := mustDecode[agentResp](t, body)
	if refreshed.JSONRPCURL != upstream.URL+"/rpc-v2" || refreshed.ProtocolVersion != "1.2" ||
		!strings.Contains(string(refreshed.Card), "rpc-v2") || refreshed.Description != "upstream weather agent" {
		t.Fatalf("refresh response = %+v card=%s", refreshed, refreshed.Card)
	}

	// 刷新失败返回 502 并保留旧快照。
	fail.Store(true)
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents/"+itoa(created.ID)+"/refresh", adminToken, nil)
	assertStatus(t, status, http.StatusBadGateway, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[agentResp](t, body)
	if got.JSONRPCURL != upstream.URL+"/rpc-v2" || got.ProtocolVersion != "1.2" ||
		!strings.Contains(string(got.Card), "rpc-v2") {
		t.Fatalf("failed refresh changed snapshot: %+v card=%s", got, got.Card)
	}

	// 不存在的 Agent 返回 404。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents/999999/refresh", adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestAdminAgentCreateAndUpdateProbeHealth 覆盖创建与更新连接字段时探测健康缓存的写入，
// 以及仅改非连接字段、重拉失败时健康与配置的保持。
func TestAdminAgentCreateAndUpdateProbeHealth(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newAgentCardUpstream(t)
	upstream2 := newAgentCardUpstream(t)
	srv, store, adminToken := newAgentAdminServer(t)
	ctx := context.Background()

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "weather",
		"card_url": upstream.URL,
	})
	assertStatus(t, status, http.StatusCreated, body)
	assertNoProbeFields(t, body)
	created := mustDecode[agentResp](t, body)
	stored, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get created agent: %v", err)
	}
	if stored.LastProbeAt == nil || !stored.LastProbeOK || stored.LastProbeSkillCount != 1 ||
		stored.LastProbeErrorKind != "" || stored.LastProbeLatencyMS < 0 ||
		!stored.CardFetchedAt.Equal(*stored.LastProbeAt) {
		t.Fatalf("create probe health = %+v (card_fetched_at=%v)", stored, stored.CardFetchedAt)
	}

	// 仅改 description / enabled 不触碰健康。
	probeAt := *stored.LastProbeAt
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"description": "x",
	})
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFields(t, body)
	stored, err = store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after description update: %v", err)
	}
	if stored.LastProbeAt == nil || !stored.LastProbeAt.Equal(probeAt) || !stored.LastProbeOK {
		t.Fatalf("description update changed probe health = %+v", stored)
	}
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"enabled": false,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFields(t, body)
	stored, err = store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after enabled update: %v", err)
	}
	if stored.LastProbeAt == nil || !stored.LastProbeAt.Equal(probeAt) || !stored.LastProbeOK {
		t.Fatalf("enabled update changed probe health = %+v", stored)
	}

	// 改 timeout_seconds（连接字段）重新探测成功。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"timeout_seconds": 30,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFields(t, body)
	stored, err = store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after timeout update: %v", err)
	}
	if stored.LastProbeAt == nil || !stored.LastProbeOK || stored.LastProbeErrorKind != "" ||
		stored.LastProbeSkillCount != 1 || stored.LastProbeLatencyMS < 0 ||
		!stored.CardFetchedAt.Equal(*stored.LastProbeAt) {
		t.Fatalf("timeout update probe health = %+v (card_fetched_at=%v)", stored, stored.CardFetchedAt)
	}

	// 改 card_url 到第二台上游（同卡片），健康随新连接更新。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"card_url": upstream2.URL,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFields(t, body)
	stored, err = store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after card_url update: %v", err)
	}
	if stored.CardURL != upstream2.URL || stored.LastProbeAt == nil || !stored.LastProbeOK ||
		stored.LastProbeErrorKind != "" || stored.LastProbeSkillCount != 1 ||
		stored.LastProbeLatencyMS < 0 || !stored.CardFetchedAt.Equal(*stored.LastProbeAt) {
		t.Fatalf("card_url update probe health = %+v (card_fetched_at=%v)", stored, stored.CardFetchedAt)
	}

	// 把 card_url PUT 到失败模式上游：502 且配置/快照/健康与修改前完全一致。
	failing := newSwitchableAgentCardUpstream(t)
	failing.setMode("fail")
	before, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent before failed update: %v", err)
	}
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agents/"+itoa(created.ID), adminToken, map[string]any{
		"card_url": failing.srv.URL,
	})
	assertStatus(t, status, http.StatusBadGateway, body)
	after, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after failed update: %v", err)
	}
	if after.CardURL != before.CardURL || after.CardJSON != before.CardJSON ||
		!after.CardFetchedAt.Equal(before.CardFetchedAt) || after.JSONRPCURL != before.JSONRPCURL ||
		after.ProtocolVersion != before.ProtocolVersion || after.Description != before.Description ||
		after.Enabled != before.Enabled || !after.UpdatedAt.Equal(before.UpdatedAt) ||
		(after.LastProbeAt == nil) != (before.LastProbeAt == nil) ||
		(after.LastProbeAt != nil && !after.LastProbeAt.Equal(*before.LastProbeAt)) ||
		after.LastProbeOK != before.LastProbeOK ||
		after.LastProbeLatencyMS != before.LastProbeLatencyMS ||
		after.LastProbeSkillCount != before.LastProbeSkillCount ||
		after.LastProbeErrorKind != before.LastProbeErrorKind {
		t.Fatalf("failed update changed stored agent: before=%+v after=%+v", before, after)
	}
}

// TestAdminAgentRefreshProbeHealth 覆盖刷新成功写成功健康、刷新失败写失败健康且不改 updated_at。
func TestAdminAgentRefreshProbeHealth(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newSwitchableAgentCardUpstream(t)
	srv, store, adminToken := newAgentAdminServer(t)
	ctx := context.Background()

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "weather",
		"card_url": upstream.srv.URL,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentResp](t, body)
	before, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get created agent: %v", err)
	}
	if before.LastProbeAt == nil || !before.LastProbeOK || before.LastProbeSkillCount != 1 {
		t.Fatalf("create probe health = %+v", before)
	}

	// 上游改为 500：刷新 502，写失败健康，快照与 updated_at 不变。
	upstream.setMode("fail")
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents/"+itoa(created.ID)+"/refresh", adminToken, nil)
	assertStatus(t, status, http.StatusBadGateway, body)
	if decodeError(t, body).Error.Message == "" {
		t.Fatalf("failed refresh error body = %s", body)
	}
	failed, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after failed refresh: %v", err)
	}
	if failed.LastProbeAt == nil || failed.LastProbeOK ||
		failed.LastProbeErrorKind != "unreachable" || failed.LastProbeSkillCount != 0 ||
		failed.LastProbeLatencyMS < 0 || !failed.CardFetchedAt.Equal(before.CardFetchedAt) ||
		!failed.UpdatedAt.Equal(before.UpdatedAt) || failed.CardJSON != before.CardJSON {
		t.Fatalf("failed refresh probe health = %+v (before=%+v)", failed, before)
	}

	// 上游恢复并返回新卡片：刷新 200，写成功健康，探测时间与 card_fetched_at 一致。
	upstream.setDescription("upstream weather agent 2")
	upstream.setMode("ok")
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agents/"+itoa(created.ID)+"/refresh", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFields(t, body)
	refreshed, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after refresh: %v", err)
	}
	if refreshed.LastProbeAt == nil || !refreshed.LastProbeOK ||
		refreshed.LastProbeErrorKind != "" || refreshed.LastProbeSkillCount != 1 ||
		refreshed.LastProbeLatencyMS < 0 || !refreshed.CardFetchedAt.Equal(*refreshed.LastProbeAt) {
		t.Fatalf("refresh probe health = %+v (card_fetched_at=%v)", refreshed, refreshed.CardFetchedAt)
	}
}

// TestAdminAgentRefreshCanceledSkipsProbe 覆盖管理端请求取消时探测未完成、不写失败健康。
func TestAdminAgentRefreshCanceledSkipsProbe(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newSwitchableAgentCardUpstream(t)
	srv, store, adminToken := newAgentAdminServer(t)
	ctx := context.Background()

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "weather",
		"card_url": upstream.srv.URL,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentResp](t, body)
	before, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get created agent: %v", err)
	}
	if before.LastProbeAt == nil || !before.LastProbeOK {
		t.Fatalf("create probe health = %+v", before)
	}

	upstream.setMode("block")
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost,
		srv.URL+"/admin/agents/"+itoa(created.ID)+"/refresh", nil)
	if err != nil {
		t.Fatalf("build refresh request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+adminToken)
	done := make(chan error, 1)
	go func() {
		resp, doErr := srv.Client().Do(req)
		if doErr == nil {
			_ = resp.Body.Close()
		}
		done <- doErr
	}()

	select {
	case <-upstream.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("上游未收到刷新探测请求")
	}
	cancel()
	select {
	case <-upstream.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("上游阻塞的探测请求未退出")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("刷新请求未返回")
	}
	// 给 handler 收尾留出时间，再断言健康仍是创建时的成功值。
	time.Sleep(100 * time.Millisecond)

	after, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("get agent after canceled refresh: %v", err)
	}
	if after.LastProbeAt == nil || !after.LastProbeAt.Equal(*before.LastProbeAt) ||
		!after.LastProbeOK || after.LastProbeErrorKind != "" ||
		after.LastProbeSkillCount != before.LastProbeSkillCount ||
		!after.CardFetchedAt.Equal(before.CardFetchedAt) {
		t.Fatalf("canceled refresh changed probe health = %+v (before=%+v)", after, before)
	}
}

// TestAdminAgentSummary 覆盖 GET /admin/agents/{id}/summary：health=null 与非 null、
// 调用汇总/失败口径/排序、授权字段（无 allowed_tools）、空结果数组非 null、
// 日期过滤与错误文案、校验顺序，以及既有 Agent 响应不新增探测字段。
func TestAdminAgentSummary(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	upstream := newAgentCardUpstream(t)
	srv, store, adminToken := newAgentAdminServer(t)
	ctx := context.Background()

	// 直接经 model 建一台未探测的 Agent、一把已授权密钥与三条调用。
	agent := model.Agent{
		Name:           "alpha",
		CardJSON:       "{}",
		CardFetchedAt:  time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC),
		AuthMode:       model.AgentAuthModeNone,
		TimeoutSeconds: 60,
		Enabled:        true,
	}
	if err := store.CreateAgent(ctx, &agent); err != nil {
		t.Fatalf("CreateAgent(alpha): %v", err)
	}
	ownerID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	key := &model.APIKey{
		Name: "ci", UserID: ownerID, ProxyTokenHash: "hash-agent-summary", ProxyTokenPrefix: "sk-a1",
	}
	if err := store.CreateAPIKeyWithServiceModels(ctx, key, nil); err != nil {
		t.Fatalf("CreateAPIKeyWithServiceModels: %v", err)
	}
	if err := store.ReplaceKeyAgents(ctx, key.ID, []model.APIKeyAgent{{AgentID: agent.ID}}); err != nil {
		t.Fatalf("ReplaceKeyAgents: %v", err)
	}
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, call := range []*model.AgentCall{
		{AgentID: agent.ID, APIKeyID: key.ID, UserID: ownerID, Method: "message/send",
			StatusCode: 200, LatencyMS: 100, RequestID: "req-ok", CreatedAt: base.Add(time.Hour)},
		{AgentID: agent.ID, APIKeyID: key.ID, UserID: ownerID, Method: "message/send",
			IsError: true, ErrorKind: "", StatusCode: 502, LatencyMS: 50,
			RequestID: "req-empty-err", CreatedAt: base.Add(2 * time.Hour)},
		{AgentID: agent.ID, APIKeyID: key.ID, UserID: ownerID, Method: "tasks/get",
			IsError: false, ErrorKind: "upstream_error", StatusCode: 500, LatencyMS: 300,
			RequestID: "req-gateway-err", CreatedAt: base.Add(26 * time.Hour)},
	} {
		if err := store.InsertAgentCall(ctx, call); err != nil {
			t.Fatalf("InsertAgentCall(%s): %v", call.RequestID, err)
		}
	}

	basePath := "/admin/agents/" + itoa(agent.ID) + "/summary"
	status, raw := doRequest(t, srv, http.MethodGet, basePath, adminToken, nil)
	assertStatus(t, status, http.StatusOK, raw)
	summary := mustDecode[agentSummaryResp](t, raw)
	if summary.Health != nil {
		t.Errorf("health = %+v, want JSON null before any probe", summary.Health)
	}
	if summary.Calls.TotalCalls != 3 || summary.Calls.ErrorCalls != 2 || summary.Calls.AvgLatencyMS != 150 {
		t.Errorf("calls totals = %+v, want total=3 error=2 avg=150", summary.Calls)
	}
	wantByMethod := []agentMethodStatResp{
		{Method: "message/send", Calls: 2, Errors: 1, AvgLatencyMS: 75},
		{Method: "tasks/get", Calls: 1, Errors: 1, AvgLatencyMS: 300},
	}
	if !reflect.DeepEqual(summary.Calls.ByMethod, wantByMethod) {
		t.Errorf("by_method = %+v, want %+v", summary.Calls.ByMethod, wantByMethod)
	}
	wantByErrorKind := []agentErrorKindStatResp{
		{ErrorKind: "", Calls: 1},
		{ErrorKind: "upstream_error", Calls: 1},
	}
	if !reflect.DeepEqual(summary.Calls.ByErrorKind, wantByErrorKind) {
		t.Errorf("by_error_kind = %+v, want %+v", summary.Calls.ByErrorKind, wantByErrorKind)
	}
	if len(summary.Calls.RecentFailures) != 2 {
		t.Fatalf("recent_failures = %+v, want 2", summary.Calls.RecentFailures)
	}
	failure := summary.Calls.RecentFailures[0]
	if failure.CreatedAt == "" || failure.Method != "tasks/get" || failure.ErrorKind != "upstream_error" ||
		failure.StatusCode != 500 || failure.APIKeyID != key.ID || failure.APIKeyName != "ci" ||
		failure.UserID != ownerID || failure.UserName != "alice" || failure.UserType != "user" ||
		failure.LatencyMS != 300 || failure.RequestID != "req-gateway-err" {
		t.Errorf("recent failure = %+v", failure)
	}
	if second := summary.Calls.RecentFailures[1]; second.Method != "message/send" ||
		second.ErrorKind != "" || second.StatusCode != 502 || second.LatencyMS != 50 ||
		second.RequestID != "req-empty-err" {
		t.Errorf("recent failure[1] = %+v, want tool error with empty error_kind", second)
	}
	if len(summary.Authorizations) != 1 {
		t.Fatalf("authorizations = %+v, want 1", summary.Authorizations)
	}
	auth := summary.Authorizations[0]
	if auth.APIKeyID != key.ID || auth.APIKeyName != "ci" || auth.APIKeyPrefix != "sk-a1" ||
		!auth.APIKeyEnabled || auth.UserID != ownerID || auth.UserName != "alice" || auth.UserType != "user" {
		t.Errorf("authorization = %+v", auth)
	}

	// 原始 JSON：health 键存在且为 null，各对象字段集合严格，授权不含 allowed_tools。
	doc := decodeJSONObject(t, raw)
	assertJSONFields(t, "summary", doc, []string{"health", "calls", "authorizations"})
	if value, ok := doc["health"]; !ok || value != nil {
		t.Errorf("raw health = %#v (present=%v), want null", value, ok)
	}
	callsRaw := requireJSONObject(t, doc, "calls")
	assertJSONFields(t, "calls", callsRaw,
		[]string{"total_calls", "error_calls", "avg_latency_ms", "by_method", "by_error_kind", "recent_failures"})
	byMethodRaw := requireJSONArray(t, callsRaw, "by_method")
	if len(byMethodRaw) != 2 {
		t.Fatalf("raw by_method = %#v, want 2", byMethodRaw)
	}
	for i, item := range byMethodRaw {
		stat, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("raw by_method[%d] = %#v, want object", i, item)
		}
		assertJSONFields(t, "by_method item", stat, []string{"method", "calls", "errors", "avg_latency_ms"})
	}
	byErrorKindRaw := requireJSONArray(t, callsRaw, "by_error_kind")
	if len(byErrorKindRaw) != 2 {
		t.Fatalf("raw by_error_kind = %#v, want 2", byErrorKindRaw)
	}
	for i, item := range byErrorKindRaw {
		stat, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("raw by_error_kind[%d] = %#v, want object", i, item)
		}
		assertJSONFields(t, "by_error_kind item", stat, []string{"error_kind", "calls"})
	}
	failuresRaw := requireJSONArray(t, callsRaw, "recent_failures")
	if len(failuresRaw) != 2 {
		t.Fatalf("raw recent_failures = %#v, want 2", failuresRaw)
	}
	for i, item := range failuresRaw {
		f, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("raw recent_failures[%d] = %#v, want object", i, item)
		}
		assertJSONFields(t, "recent_failures item", f, []string{
			"created_at", "method", "error_kind", "status_code", "api_key_id", "api_key_name",
			"user_id", "user_name", "user_type", "latency_ms", "request_id",
		})
	}
	if got := failuresRaw[0].(map[string]any)["status_code"]; got != float64(500) {
		t.Errorf("recent_failures[0].status_code = %#v, want 500", got)
	}
	authsRaw := requireJSONArray(t, doc, "authorizations")
	if len(authsRaw) != 1 {
		t.Fatalf("raw authorizations = %#v, want 1", authsRaw)
	}
	authRaw, ok := authsRaw[0].(map[string]any)
	if !ok {
		t.Fatalf("raw authorization = %#v, want object", authsRaw[0])
	}
	assertJSONFields(t, "authorization", authRaw, []string{
		"api_key_id", "api_key_name", "api_key_prefix", "api_key_enabled",
		"user_id", "user_name", "user_type",
	}, "allowed_tools")

	// 无调用无授权的 Agent：零值 + 全部数组为 []（原始 JSON 不出现 null）。
	empty := model.Agent{
		Name:           "empty",
		CardJSON:       "{}",
		CardFetchedAt:  time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC),
		AuthMode:       model.AgentAuthModeNone,
		TimeoutSeconds: 60,
		Enabled:        true,
	}
	if err := store.CreateAgent(ctx, &empty); err != nil {
		t.Fatalf("CreateAgent(empty): %v", err)
	}
	status, raw = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(empty.ID)+"/summary", adminToken, nil)
	assertStatus(t, status, http.StatusOK, raw)
	emptySummary := mustDecode[agentSummaryResp](t, raw)
	if emptySummary.Health != nil {
		t.Errorf("empty agent health = %+v, want null", emptySummary.Health)
	}
	if emptySummary.Calls.TotalCalls != 0 || emptySummary.Calls.ErrorCalls != 0 || emptySummary.Calls.AvgLatencyMS != 0 {
		t.Errorf("empty calls totals = %+v, want zeros", emptySummary.Calls)
	}
	if emptySummary.Calls.ByMethod == nil || emptySummary.Calls.ByErrorKind == nil ||
		emptySummary.Calls.RecentFailures == nil || emptySummary.Authorizations == nil {
		t.Errorf("empty summary arrays = %+v / %#v, want non-nil slices", emptySummary.Calls, emptySummary.Authorizations)
	}
	if len(emptySummary.Calls.ByMethod) != 0 || len(emptySummary.Calls.ByErrorKind) != 0 ||
		len(emptySummary.Calls.RecentFailures) != 0 || len(emptySummary.Authorizations) != 0 {
		t.Errorf("empty summary = %+v, want empty arrays", emptySummary)
	}
	emptyDoc := decodeJSONObject(t, raw)
	assertJSONFields(t, "empty summary", emptyDoc, []string{"health", "calls", "authorizations"})
	if value, ok := emptyDoc["health"]; !ok || value != nil {
		t.Errorf("raw empty health = %#v (present=%v), want null", value, ok)
	}
	emptyCalls := requireJSONObject(t, emptyDoc, "calls")
	assertJSONFields(t, "empty calls", emptyCalls,
		[]string{"total_calls", "error_calls", "avg_latency_ms", "by_method", "by_error_kind", "recent_failures"})
	for _, key := range []string{"by_method", "by_error_kind", "recent_failures"} {
		if arr := requireJSONArray(t, emptyCalls, key); len(arr) != 0 {
			t.Errorf("raw empty calls.%s = %#v, want []", key, arr)
		}
	}
	if arr := requireJSONArray(t, emptyDoc, "authorizations"); len(arr) != 0 {
		t.Errorf("raw empty authorizations = %#v, want []", arr)
	}

	// 日期：确定性 UTC RFC3339 区间只统计区间内调用；日期形式倒置 400。
	status, raw = doRequest(t, srv, http.MethodGet,
		basePath+"?start=2026-12-01T00:00:00Z&end=2026-12-02T00:00:00Z", adminToken, nil)
	assertStatus(t, status, http.StatusOK, raw)
	filtered := mustDecode[agentSummaryResp](t, raw)
	if filtered.Calls.TotalCalls != 2 || filtered.Calls.ErrorCalls != 1 || filtered.Calls.AvgLatencyMS != 75 {
		t.Errorf("filtered totals = %+v, want total=2 error=1 avg=75", filtered.Calls)
	}
	if len(filtered.Calls.ByMethod) != 1 ||
		filtered.Calls.ByMethod[0] != (agentMethodStatResp{Method: "message/send", Calls: 2, Errors: 1, AvgLatencyMS: 75}) {
		t.Errorf("filtered by_method = %+v, want message/send 2/1/75", filtered.Calls.ByMethod)
	}
	if len(filtered.Calls.ByErrorKind) != 1 ||
		filtered.Calls.ByErrorKind[0] != (agentErrorKindStatResp{ErrorKind: "", Calls: 1}) {
		t.Errorf("filtered by_error_kind = %+v, want empty-kind 1", filtered.Calls.ByErrorKind)
	}
	if len(filtered.Calls.RecentFailures) != 1 || filtered.Calls.RecentFailures[0].RequestID != "req-empty-err" {
		t.Errorf("filtered recent_failures = %+v, want only req-empty-err", filtered.Calls.RecentFailures)
	}

	for _, tc := range []struct{ query, want string }{
		{"?start=bad", "invalid start"},
		{"?end=bad", "invalid end"},
		{"?start=2026-12-02&end=2026-12-01", "invalid time range"},
	} {
		status, raw = doRequest(t, srv, http.MethodGet, basePath+tc.query, adminToken, nil)
		assertStatus(t, status, http.StatusBadRequest, raw)
		if got := decodeError(t, raw).Error.Message; got != tc.want {
			t.Errorf("%s message = %q, want %q", tc.query, got, tc.want)
		}
	}

	// 校验顺序：非法 id 先于日期，日期先于查库（不存在 id + 非法日期回日期错误）。
	status, raw = doRequest(t, srv, http.MethodGet, "/admin/agents/nope/summary?start=bad", adminToken, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
	if got := decodeError(t, raw).Error.Message; got != "invalid agent id" {
		t.Errorf("invalid id message = %q", got)
	}
	status, raw = doRequest(t, srv, http.MethodGet, "/admin/agents/999999/summary?start=bad", adminToken, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
	if got := decodeError(t, raw).Error.Message; got != "invalid start" {
		t.Errorf("bad date before lookup message = %q", got)
	}
	status, raw = doRequest(t, srv, http.MethodGet, "/admin/agents/999999/summary", adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, raw)
	if got := decodeError(t, raw).Error.Message; got != "agent not found" {
		t.Errorf("not found message = %q", got)
	}

	// 经创建路径探测成功的 Agent：health 五字段来自创建时的探测结果。
	status, body := doRequest(t, srv, http.MethodPost, "/admin/agents", adminToken, map[string]any{
		"name":     "weather",
		"card_url": upstream.URL,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentResp](t, body)
	status, raw = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID)+"/summary", adminToken, nil)
	assertStatus(t, status, http.StatusOK, raw)
	probed := mustDecode[agentSummaryResp](t, raw)
	if probed.Health == nil || !probed.Health.OK || probed.Health.SkillCount != 1 ||
		probed.Health.ErrorKind != "" || probed.Health.ProbedAt != created.CardFetchedAt ||
		probed.Health.LatencyMS < 0 {
		t.Fatalf("probed health = %+v, want ok=true skill_count=1 probed_at=%s", probed.Health, created.CardFetchedAt)
	}
	if probed.Calls.ByMethod == nil || probed.Calls.ByErrorKind == nil ||
		probed.Calls.RecentFailures == nil || probed.Authorizations == nil {
		t.Errorf("probed summary arrays = %+v / %#v, want non-nil slices", probed.Calls, probed.Authorizations)
	}
	probedDoc := decodeJSONObject(t, raw)
	healthRaw := requireJSONObject(t, probedDoc, "health")
	assertJSONFields(t, "health", healthRaw,
		[]string{"probed_at", "ok", "latency_ms", "skill_count", "error_kind"})
	if healthRaw["ok"] != true || healthRaw["skill_count"] != float64(1) ||
		healthRaw["probed_at"] != created.CardFetchedAt {
		t.Errorf("raw health = %#v, want ok=true skill_count=1 probed_at=%s", healthRaw, created.CardFetchedAt)
	}

	// 既有响应结构不变：详情与列表都不含探测健康字段。
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFields(t, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agents", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertNoProbeFieldsInList(t, body)
}
