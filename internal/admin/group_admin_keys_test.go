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
	"net/http"
	"net/http/httptest"
	"testing"

	"aigate/internal/model"
)

// createKeyWithGroup 经管理面创建带分组归因的 Key。
func createKeyWithGroup(
	t *testing.T,
	srv *httptest.Server,
	token, name string,
	ownerID, groupID uint,
	bindings []map[string]any,
) keyResp {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodPost, "/admin/keys", token, map[string]any{
		"name":     name,
		"user_id":  ownerID,
		"group_id": groupID,
		"bindings": bindings,
	})
	assertStatus(t, status, http.StatusCreated, body)
	return mustDecode[keyResp](t, body)
}

// TestGroupAdminKeys 覆盖 Key API 的部门作用域：仅可见/可管理授权子树内项目名下 Key，
// 普通用户 Key 与其他子树 Key 一律 404；新建 Key 必须落在项目所属分组；绑定受模型集合约束。
func TestGroupAdminKeys(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := createGroup(t, srv, adminToken, "root", nil)
	child := createGroupUnder(t, srv, adminToken, "child", root.ID)
	sibling := createGroup(t, srv, adminToken, "sibling", nil)

	gaID, gaToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	if status, body := doRequest(t, srv, http.MethodPut,
		"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
		map[string]any{"user_ids": []uint{gaID}}); status != http.StatusOK {
		t.Fatalf("bind group admin: %d %s", status, body)
	}

	upstreamA := createModel(t, srv, adminToken, "gpt-key-scope-a", model.ModelTypeOpenAI)
	upstreamB := createModel(t, srv, adminToken, "gpt-key-scope-b", model.ModelTypeOpenAI)
	downstreamA := createServiceModel(t, srv, adminToken, "Downstream-Key-Scope-A", upstreamA)
	downstreamB := createServiceModel(t, srv, adminToken, "Downstream-Key-Scope-B", upstreamB)

	rootProject := createProjectInGroup(t, srv, adminToken, "root-project", root.ID)
	childProject := createProjectInGroup(t, srv, adminToken, "child-project", child.ID)
	siblingProject := createProjectInGroup(t, srv, adminToken, "sibling-project", sibling.ID)
	ungroupedProject := createProjectInGroup(t, srv, adminToken, "ungrouped-project", 0)
	plainUserID := seedUserInGroup(t, store, "plain-in-root", root.ID)

	rootKey := createKeyWithGroup(t, srv, adminToken, "root-key", rootProject.ID, root.ID,
		[]map[string]any{{"service_model_id": downstreamA.ID}})
	childKey := createKeyWithGroup(t, srv, adminToken, "child-key", childProject.ID, child.ID, nil)
	siblingKey := createKeyWithGroup(t, srv, adminToken, "sibling-key", siblingProject.ID, sibling.ID, nil)
	ungroupedKey := createKeyWithGroup(t, srv, adminToken, "ungrouped-key", ungroupedProject.ID, 0, nil)
	plainKey := createKeyWithGroup(t, srv, adminToken, "plain-key", plainUserID, root.ID, nil)

	t.Run("admin keeps full key access", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/keys/"+itoa(siblingKey.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
	})

	t.Run("list only scoped project keys", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/keys", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := make(map[uint]bool)
		for _, k := range mustDecode[keyListResp](t, body).Keys {
			got[k.ID] = true
		}
		if len(got) != 2 || !got[rootKey.ID] || !got[childKey.ID] {
			t.Errorf("scoped keys = %v, want only %d and %d", got, rootKey.ID, childKey.ID)
		}
		for _, id := range []uint{siblingKey.ID, ungroupedKey.ID, plainKey.ID} {
			if got[id] {
				t.Errorf("scoped list leaked key %d", id)
			}
		}
	})

	t.Run("create key within scope", func(t *testing.T) {
		created := createKeyWithGroup(t, srv, gaToken, "ga-root-key", rootProject.ID, root.ID,
			[]map[string]any{{"service_model_id": downstreamA.ID}})
		if created.GroupID != root.ID || created.UserID != rootProject.ID {
			t.Errorf("created key owner/group = %d/%d, want %d/%d",
				created.UserID, created.GroupID, rootProject.ID, root.ID)
		}
		createKeyWithGroup(t, srv, gaToken, "ga-child-key", childProject.ID, child.ID, nil)
	})

	t.Run("key group must match project group", func(t *testing.T) {
		cases := []struct {
			name    string
			ownerID uint
			groupID uint
		}{
			{name: "other scope group", ownerID: rootProject.ID, groupID: child.ID},
			{name: "ungrouped key", ownerID: rootProject.ID, groupID: 0},
			{name: "parent group", ownerID: childProject.ID, groupID: root.ID},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, body := doRequest(t, srv, http.MethodPost, "/admin/keys", gaToken, map[string]any{
					"name":     "mismatch",
					"user_id":  tc.ownerID,
					"group_id": tc.groupID,
				})
				if status != http.StatusBadRequest {
					t.Errorf("want 400, got %d, body: %s", status, body)
				}
			})
		}
	})

	t.Run("cannot create key for plain user or out-of-scope project", func(t *testing.T) {
		cases := []struct {
			name    string
			ownerID uint
			groupID uint
		}{
			{name: "plain user", ownerID: plainUserID, groupID: root.ID},
			{name: "sibling project", ownerID: siblingProject.ID, groupID: sibling.ID},
			{name: "ungrouped project", ownerID: ungroupedProject.ID, groupID: 0},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, body := doRequest(t, srv, http.MethodPost, "/admin/keys", gaToken, map[string]any{
					"name":     "forbidden",
					"user_id":  tc.ownerID,
					"group_id": tc.groupID,
				})
				if status != http.StatusForbidden {
					t.Errorf("want 403, got %d, body: %s", status, body)
				}
			})
		}
	})

	t.Run("scoped key lifecycle", func(t *testing.T) {
		created := createKeyWithGroup(t, srv, gaToken, "lifecycle", rootProject.ID, root.ID, nil)
		base := "/admin/keys/" + itoa(created.ID)

		status, body := doRequest(t, srv, http.MethodGet, base, gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, base, gaToken, map[string]any{"name": "renamed"})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[keyResp](t, body); got.Name != "renamed" {
			t.Errorf("name = %q, want renamed", got.Name)
		}

		status, body = doRequest(t, srv, http.MethodPost, base+"/rotate", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[keyResp](t, body); got.Token == "" {
			t.Error("rotate response missing token")
		}

		status, body = doRequest(t, srv, http.MethodDelete, base, gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodGet, base, gaToken, nil)
		if status != http.StatusNotFound {
			t.Errorf("get deleted key: want 404, got %d, body: %s", status, body)
		}
	})

	t.Run("other keys are invisible and immutable", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			id   uint
		}{
			{name: "sibling project", id: siblingKey.ID},
			{name: "ungrouped project", id: ungroupedKey.ID},
			{name: "plain user", id: plainKey.ID},
		} {
			t.Run(tc.name, func(t *testing.T) {
				base := "/admin/keys/" + itoa(tc.id)
				for _, req := range []struct {
					method string
					path   string
					body   any
				}{
					{http.MethodGet, base, nil},
					{http.MethodPut, base, map[string]any{"enabled": false}},
					{http.MethodDelete, base, nil},
					{http.MethodPost, base + "/rotate", nil},
				} {
					status, body := doRequest(t, srv, req.method, req.path, gaToken, req.body)
					if status != http.StatusNotFound {
						t.Errorf("%s %s: want 404, got %d, body: %s", req.method, req.path, status, body)
					}
				}
			})
		}
		// 被拒绝的更新/删除不得留下副作用。
		status, body := doRequest(t, srv, http.MethodGet, "/admin/keys/"+itoa(plainKey.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[keyResp](t, body); !got.Enabled {
			t.Error("plain user key should remain enabled")
		}
	})

	t.Run("bindings respect group allowed models", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), adminToken,
			map[string]any{"allowed_model_ids": []uint{downstreamA.ID}})
		assertStatus(t, status, http.StatusOK, body)
		defer func() {
			doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), adminToken,
				map[string]any{"allowed_model_ids": []uint{}})
		}()

		status, body = doRequest(t, srv, http.MethodPost, "/admin/keys", gaToken, map[string]any{
			"name":     "group-restricted",
			"user_id":  rootProject.ID,
			"group_id": root.ID,
			"bindings": []map[string]any{{"service_model_id": downstreamB.ID}},
		})
		if status != http.StatusBadRequest {
			t.Errorf("binding outside group scope: want 400, got %d, body: %s", status, body)
		}
		created := createKeyWithGroup(t, srv, gaToken, "group-allowed", rootProject.ID, root.ID,
			[]map[string]any{{"service_model_id": downstreamA.ID}})
		if len(created.Bindings) != 1 || created.Bindings[0].ServiceModelID != downstreamA.ID {
			t.Errorf("created bindings = %+v, want [%d]", created.Bindings, downstreamA.ID)
		}
	})

	t.Run("bindings respect member allowed models", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), adminToken,
			map[string]any{"allowed_model_ids": []uint{downstreamB.ID}})
		assertStatus(t, status, http.StatusOK, body)
		defer func() {
			doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), adminToken,
				map[string]any{"allowed_model_ids": []uint{}})
		}()

		status, body = doRequest(t, srv, http.MethodPost, "/admin/keys", gaToken, map[string]any{
			"name":     "member-restricted",
			"user_id":  rootProject.ID,
			"group_id": root.ID,
			"bindings": []map[string]any{{"service_model_id": downstreamA.ID}},
		})
		if status != http.StatusBadRequest {
			t.Errorf("binding outside member scope: want 400, got %d, body: %s", status, body)
		}
		created := createKeyWithGroup(t, srv, gaToken, "member-allowed", rootProject.ID, root.ID,
			[]map[string]any{{"service_model_id": downstreamB.ID}})

		// 更新旧绑定到白名单外同样被拒，且原绑定保持不变。
		status, body = doRequest(t, srv, http.MethodPut, "/admin/keys/"+itoa(created.ID), gaToken,
			map[string]any{"bindings": []map[string]any{{"service_model_id": downstreamA.ID}}})
		if status != http.StatusBadRequest {
			t.Errorf("update binding outside member scope: want 400, got %d, body: %s", status, body)
		}

		// wildcard 0 不被该白名单校验拒绝。
		wildcard := createKeyWithGroup(t, srv, gaToken, "wildcard", rootProject.ID, root.ID,
			[]map[string]any{{"service_model_id": 0}})
		if len(wildcard.Bindings) != 1 || wildcard.Bindings[0].ServiceModelID != 0 {
			t.Errorf("wildcard bindings = %+v, want [0]", wildcard.Bindings)
		}
	})

	t.Run("service models catalog readable for group admin", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/service-models", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", gaToken, map[string]any{})
		if status != http.StatusForbidden {
			t.Errorf("write service model as group_admin: want 403, got %d, body: %s", status, body)
		}
	})

	t.Run("plain user remains forbidden", func(t *testing.T) {
		_, userToken := seedUser(t, store, "plain-key-user", model.RoleUser, true)
		status, body := doRequest(t, srv, http.MethodGet, "/admin/keys", userToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
	})
}

// TestGroupAdminKeyGrantsLocked 断言 GroupAdmin 不能借 Key 更新接口改动全局 MCP/Agent 授权。
func TestGroupAdminKeyGrantsLocked(t *testing.T) {
	seedScopedKey := func(t *testing.T, srv *httptest.Server, store *model.Store, adminToken, name string) (string, uint) {
		t.Helper()
		root := createGroup(t, srv, adminToken, name+"-group", nil)
		gaID, gaToken := seedUser(t, store, name+"-ga", model.RoleGroupAdmin, true)
		if status, body := doRequest(t, srv, http.MethodPut,
			"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
			map[string]any{"user_ids": []uint{gaID}}); status != http.StatusOK {
			t.Fatalf("bind group admin: %d %s", status, body)
		}
		proj := createProjectInGroup(t, srv, adminToken, name+"-project", root.ID)
		key := createKeyWithGroup(t, srv, adminToken, name+"-key", proj.ID, root.ID, nil)
		return gaToken, key.ID
	}

	t.Run("mcp_servers", func(t *testing.T) {
		f := newMCPFixture(t)
		github := createMCPServer(t, f, map[string]any{
			"name": "github", "url": "http://127.0.0.1:1/mcp",
		})
		jira := createMCPServer(t, f, map[string]any{
			"name": "jira", "url": "http://127.0.0.1:2/mcp",
		})
		gaToken, keyID := seedScopedKey(t, f.srv, f.store, f.token, "mcp")
		path := "/admin/keys/" + itoa(keyID)

		status, body := doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
			"mcp_servers": []map[string]any{{"server_id": github.ID}},
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, f.srv, http.MethodPut, path, gaToken, map[string]any{
			"mcp_servers": []map[string]any{{"server_id": jira.ID}},
		})
		if status != http.StatusForbidden {
			t.Fatalf("group_admin update mcp_servers: status = %d, want 403, body: %s", status, body)
		}

		status, body = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[keyMCPResp](t, body)
		if len(got.MCPServers) != 1 || got.MCPServers[0].ServerID != github.ID {
			t.Fatalf("mcp_servers after rejected update = %+v, want [%d]", got.MCPServers, github.ID)
		}

		status, body = doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
			"mcp_servers": []map[string]any{{"server_id": jira.ID}},
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[keyMCPResp](t, body); len(got.MCPServers) != 1 || got.MCPServers[0].ServerID != jira.ID {
			t.Fatalf("mcp_servers after admin update = %+v, want [%d]", got.MCPServers, jira.ID)
		}
	})

	t.Run("agents", func(t *testing.T) {
		srv, store, adminToken := newAgentAdminServer(t)
		alpha := seedKeyAgent(t, store, "alpha")
		beta := seedKeyAgent(t, store, "beta")
		gaToken, keyID := seedScopedKey(t, srv, store, adminToken, "agent")
		path := "/admin/keys/" + itoa(keyID)

		status, body := doRequest(t, srv, http.MethodPut, path, adminToken, map[string]any{
			"agents": []map[string]any{{"agent_id": alpha.ID}},
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, path, gaToken, map[string]any{
			"agents": []map[string]any{{"agent_id": beta.ID}},
		})
		if status != http.StatusForbidden {
			t.Fatalf("group_admin update agents: status = %d, want 403, body: %s", status, body)
		}

		status, body = doRequest(t, srv, http.MethodGet, path, adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[keyAgentsResp](t, body)
		if len(got.Agents) != 1 || got.Agents[0].AgentID != alpha.ID {
			t.Fatalf("agents after rejected update = %+v, want [%d]", got.Agents, alpha.ID)
		}

		status, body = doRequest(t, srv, http.MethodPut, path, adminToken, map[string]any{
			"agents": []map[string]any{{"agent_id": beta.ID}},
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[keyAgentsResp](t, body); len(got.Agents) != 1 || got.Agents[0].AgentID != beta.ID {
			t.Fatalf("agents after admin update = %+v, want [%d]", got.Agents, beta.ID)
		}
	})
}
