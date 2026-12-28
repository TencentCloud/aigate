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
	"reflect"
	"testing"
	"time"

	"aigate/internal/model"
)

// userKeyAgentGrantResp 是用户面密钥响应里 agents 的黑盒契约。
type userKeyAgentGrantResp struct {
	AgentID uint   `json:"agent_id"`
	Name    string `json:"name"`
}

type userKeyAgentsResp struct {
	ID     uint                    `json:"id"`
	Agents []userKeyAgentGrantResp `json:"agents"`
}

func seedUserKeyAgent(t *testing.T, store *model.Store, name string) model.Agent {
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

func assertUserKeyAgents(t *testing.T, got, want []userKeyAgentGrantResp) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("agents = %+v, want %+v", got, want)
	}
}

// TestUserKeyAgentsScopeCeiling 覆盖用户面 Agent 授权的用户级上限：
// 用户没有任何已授 Agent 时带 agents 创建/更新返回 403；管理员授予 key A 后，
// 用户可为 key B 授予同一 Agent；越权 Agent 返回 403 且原密钥保持不变。
func TestUserKeyAgentsScopeCeiling(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	uid, userToken := seedUser(t, store, "u1", model.RoleUser, 0, true)
	modelID := seedServiceModelViaAPI(t, srv, adminToken, "uk-ag-m1")
	seed := seedAdminKeyForUser(t, srv, adminToken, uid, modelID)
	alpha := seedUserKeyAgent(t, store, "alpha")
	beta := seedUserKeyAgent(t, store, "beta")

	createBody := func(agents []map[string]any) map[string]any {
		return map[string]any{
			"name":     "self-key",
			"bindings": []map[string]any{{"service_model_id": modelID}},
			"agents":   agents,
		}
	}

	// 未持有任何 Agent 授权：创建带 agents 返回 403。
	status, body := doRequest(t, srv, http.MethodPost, "/api/user/keys", userToken,
		createBody([]map[string]any{{"agent_id": alpha.ID}}))
	assertStatus(t, status, http.StatusForbidden, body)
	if got := mustDecode[errBodyResp](t, body).Error.Message; got != "agent not available for this user" {
		t.Fatalf("error = %q, want agent not available for this user", got)
	}
	// 被拒后没有新密钥落库。
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys", userToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[userKeyListResp](t, body); len(got.Keys) != 1 {
		t.Fatalf("key list = %+v, want only the seeded key", got.Keys)
	}

	// 未持有任何 Agent 授权：更新已有密钥带 agents 同样返回 403，且不落库。
	seedPath := "/api/user/keys/" + itoa(seed.ID)
	status, body = doRequest(t, srv, http.MethodPut, seedPath, userToken, map[string]any{
		"agents": []map[string]any{{"agent_id": alpha.ID}},
	})
	assertStatus(t, status, http.StatusForbidden, body)
	if got := mustDecode[errBodyResp](t, body).Error.Message; got != "agent not available for this user" {
		t.Fatalf("error = %q, want agent not available for this user", got)
	}
	status, body = doRequest(t, srv, http.MethodGet, seedPath, userToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[userKeyAgentsResp](t, body); len(got.Agents) != 0 {
		t.Fatalf("agents after 403 = %+v, want none", got.Agents)
	}

	// 管理员给 key A 授予 alpha，用户级上限随之为 alpha。
	if err := store.ReplaceKeyAgents(context.Background(), seed.ID, []model.APIKeyAgent{
		{AgentID: alpha.ID},
	}); err != nil {
		t.Fatalf("ReplaceKeyAgents: %v", err)
	}

	// 用户创建 key B 可授予同一 Agent，响应带回 agent_id/name。
	status, body = doRequest(t, srv, http.MethodPost, "/api/user/keys", userToken,
		createBody([]map[string]any{{"agent_id": alpha.ID}}))
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[userKeyAgentsResp](t, body)
	assertUserKeyAgents(t, created.Agents, []userKeyAgentGrantResp{
		{AgentID: alpha.ID, Name: "alpha"},
	})

	// 越权 Agent：创建被拒。
	status, body = doRequest(t, srv, http.MethodPost, "/api/user/keys", userToken,
		createBody([]map[string]any{{"agent_id": beta.ID}}))
	assertStatus(t, status, http.StatusForbidden, body)
	if got := mustDecode[errBodyResp](t, body).Error.Message; got != "agent not available for this user" {
		t.Fatalf("error = %q, want agent not available for this user", got)
	}

	// 越权 Agent：更新被拒，且原 key 授权不变。
	detailPath := "/api/user/keys/" + itoa(created.ID)
	status, body = doRequest(t, srv, http.MethodPut, detailPath, userToken, map[string]any{
		"agents": []map[string]any{{"agent_id": beta.ID}},
	})
	assertStatus(t, status, http.StatusForbidden, body)
	if got := mustDecode[errBodyResp](t, body).Error.Message; got != "agent not available for this user" {
		t.Fatalf("error = %q, want agent not available for this user", got)
	}
	status, body = doRequest(t, srv, http.MethodGet, detailPath, userToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	after := mustDecode[userKeyAgentsResp](t, body)
	assertUserKeyAgents(t, after.Agents, []userKeyAgentGrantResp{
		{AgentID: alpha.ID, Name: "alpha"},
	})

	// 上限内的更新走全量替换：空数组清空授权。
	status, body = doRequest(t, srv, http.MethodPut, detailPath, userToken, map[string]any{
		"agents": []any{},
	})
	assertStatus(t, status, http.StatusOK, body)
	cleared := mustDecode[userKeyAgentsResp](t, body)
	assertUserKeyAgents(t, cleared.Agents, []userKeyAgentGrantResp{})
}
