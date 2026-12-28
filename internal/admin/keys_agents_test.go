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
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// keyAgentGrantResp 是密钥响应里 agents 的黑盒契约（不依赖 dto 的 Go 类型）。
type keyAgentGrantResp struct {
	AgentID uint   `json:"agent_id"`
	Name    string `json:"name"`
}

type keyAgentsResp struct {
	ID     uint                `json:"id"`
	Name   string              `json:"name"`
	Agents []keyAgentGrantResp `json:"agents"`
}

func seedKeyAgent(t *testing.T, store *model.Store, name string) model.Agent {
	t.Helper()
	agent := model.Agent{
		Name:           name,
		CardJSON:       "{}",
		CardFetchedAt:  time.Now(),
		AuthMode:       model.AgentAuthModeNone,
		TimeoutSeconds: 60,
		Enabled:        true,
	}
	if err := store.CreateAgent(context.Background(), &agent); err != nil {
		t.Fatalf("CreateAgent(%q): %v", name, err)
	}
	return agent
}

func assertKeyAgentGrants(t *testing.T, got, want []keyAgentGrantResp) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("agents = %+v, want %+v", got, want)
	}
}

// TestAdminKeyAgentsReplaceAndValidation 覆盖管理面 Agent 授权的全量替换、回显、
// 零值/重复/未知 Agent 拒绝（不改落库）、空数组清空，以及已删 Agent 授权不回显。
func TestAdminKeyAgentsReplaceAndValidation(t *testing.T) {
	srv, store, token := newAdminServer(t)
	alpha := seedKeyAgent(t, store, "alpha")
	beta := seedKeyAgent(t, store, "beta")
	ownerID := seedOwner(t, store)
	key := createKey(t, srv, token, ownerID, nil)
	path := "/admin/keys/" + itoa(key.ID)

	want := []keyAgentGrantResp{
		{AgentID: alpha.ID, Name: "alpha"},
		{AgentID: beta.ID, Name: "beta"},
	}
	status, body := doRequest(t, srv, http.MethodPut, path, token, map[string]any{
		"agents": []map[string]any{{"agent_id": alpha.ID}, {"agent_id": beta.ID}},
	})
	assertStatus(t, status, http.StatusOK, body)
	assertKeyAgentGrants(t, mustDecode[keyAgentsResp](t, body).Agents, want)

	status, body = doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyAgentGrants(t, mustDecode[keyAgentsResp](t, body).Agents, want)

	// 列表路径同样带授权视图（ListKeyResponses 批量组装）。
	status, body = doRequest(t, srv, http.MethodGet, "/admin/keys", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[struct {
		Keys []keyAgentsResp `json:"keys"`
	}](t, body)
	if len(list.Keys) != 1 {
		t.Fatalf("key list = %+v, want 1 entry", list.Keys)
	}
	assertKeyAgentGrants(t, list.Keys[0].Agents, want)

	// 省略 agents 表示不改动（与 mcp_servers 同构）。
	status, body = doRequest(t, srv, http.MethodPut, path, token, map[string]any{"name": "renamed"})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[keyAgentsResp](t, body)
	if updated.Name != "renamed" {
		t.Fatalf("name = %q, want renamed", updated.Name)
	}
	assertKeyAgentGrants(t, updated.Agents, want)

	// 非法授权一律 400，且已落库授权保持不变。
	cases := []struct {
		name   string
		agents []map[string]any
		want   string
	}{
		{"unknown agent", []map[string]any{{"agent_id": uint(999999)}}, "agent not found"},
		{"zero agent id", []map[string]any{{"agent_id": uint(0)}}, "agent id must be > 0"},
		{"duplicate agent", []map[string]any{{"agent_id": alpha.ID}, {"agent_id": alpha.ID}}, "duplicate agent grant"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, path, token, map[string]any{
				"agents": tc.agents,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if got := decodeError(t, body).Error.Message; !strings.Contains(got, tc.want) {
				t.Fatalf("error = %q, want containing %q", got, tc.want)
			}
		})
	}
	status, body = doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyAgentGrants(t, mustDecode[keyAgentsResp](t, body).Agents, want)

	// 空数组清空授权。
	status, body = doRequest(t, srv, http.MethodPut, path, token, map[string]any{
		"agents": []any{},
	})
	assertStatus(t, status, http.StatusOK, body)
	assertKeyAgentGrants(t, mustDecode[keyAgentsResp](t, body).Agents, []keyAgentGrantResp{})
	status, body = doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyAgentGrants(t, mustDecode[keyAgentsResp](t, body).Agents, []keyAgentGrantResp{})

	rows, err := store.ListKeyAgents(context.Background(), key.ID)
	if err != nil {
		t.Fatalf("ListKeyAgents: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("grants after clear = %+v, want none", rows)
	}

	// 授权行指向已删除/不存在的 Agent 时不回显（与数据面一致跳过）。
	if err := store.ReplaceKeyAgents(context.Background(), key.ID, []model.APIKeyAgent{
		{AgentID: alpha.ID}, {AgentID: 999999},
	}); err != nil {
		t.Fatalf("ReplaceKeyAgents: %v", err)
	}
	status, body = doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyAgentGrants(t, mustDecode[keyAgentsResp](t, body).Agents, []keyAgentGrantResp{
		{AgentID: alpha.ID, Name: "alpha"},
	})
}

// TestAdminKeyCreateIgnoresAgents 覆盖 POST /admin/keys 结构体不含 agents：即使请求带上也不落授权。
func TestAdminKeyCreateIgnoresAgents(t *testing.T) {
	srv, store, token := newAdminServer(t)
	alpha := seedKeyAgent(t, store, "alpha")
	ownerID := seedOwner(t, store)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/keys", token, map[string]any{
		"name":    "created",
		"user_id": ownerID,
		"agents":  []map[string]any{{"agent_id": alpha.ID}},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[keyAgentsResp](t, body)
	if len(created.Agents) != 0 {
		t.Fatalf("agents = %+v, want empty", created.Agents)
	}
	rows, err := store.ListKeyAgents(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("ListKeyAgents: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("grants = %+v, want none", rows)
	}
}
