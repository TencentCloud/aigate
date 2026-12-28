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
	"testing"

	"aigate/internal/model"
)

// TestGroupAdminUsers 覆盖用户 API 的部门作用域：列表过滤、未分组用户发现、
// 成员预算与模型范围编辑、越权目标与角色修改拒绝、已移除的 rotate 路由。
func TestGroupAdminUsers(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := createGroup(t, srv, adminToken, "root", nil)
	child := createGroupUnder(t, srv, adminToken, "child", root.ID)
	sibling := createGroup(t, srv, adminToken, "sibling", nil)

	gaID, gaToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	adminID, _ := seedUser(t, store, "other-admin", model.RoleAdmin, true)
	if status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID)+"/admins",
		adminToken, map[string]any{"user_ids": []uint{gaID}}); status != http.StatusOK {
		t.Fatalf("bind group admin: %d %s", status, body)
	}

	aliceID := seedUserInGroup(t, store, "alice", root.ID)
	daveID := seedUserInGroup(t, store, "dave", child.ID)
	bobID, _ := seedUser(t, store, "bob", model.RoleUser, true)
	carolID := seedUserInGroup(t, store, "carol", sibling.ID)
	zedID, _ := seedUser(t, store, "Zed", model.RoleUser, true)

	upstream := createModel(t, srv, adminToken, "gpt-group-admin-users", model.ModelTypeOpenAI)
	downstream := createServiceModel(t, srv, adminToken, "Downstream-Group-Admin-Users", upstream)

	t.Run("list only scoped regular users", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/users", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		list := mustDecode[userListResp](t, body)
		ids := make(map[uint]bool, len(list.Users))
		for _, u := range list.Users {
			ids[u.ID] = true
			if u.Role != model.RoleUser {
				t.Errorf("list leaked role %q for user %d", u.Role, u.ID)
			}
		}
		if len(ids) != 2 || !ids[aliceID] || !ids[daveID] {
			t.Errorf("scoped list = %v, want only alice=%d and dave=%d", ids, aliceID, daveID)
		}
		if ids[bobID] || ids[carolID] || ids[adminID] || ids[gaID] || ids[zedID] {
			t.Error("scoped list leaked out-of-scope or privileged users")
		}
	})

	t.Run("list unassigned with case-insensitive q", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/users?unassigned=1", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		list := mustDecode[userListResp](t, body)
		ids := make(map[uint]bool, len(list.Users))
		for _, u := range list.Users {
			ids[u.ID] = true
			if u.Role != model.RoleUser {
				t.Errorf("unassigned list leaked role %q for user %d", u.Role, u.ID)
			}
		}
		if len(ids) != 2 || !ids[bobID] || !ids[zedID] {
			t.Errorf("unassigned list = %v, want bob=%d and Zed=%d", ids, bobID, zedID)
		}

		status, body = doRequest(t, srv, http.MethodGet, "/admin/users?unassigned=1&q=ZED", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		filtered := mustDecode[userListResp](t, body)
		if len(filtered.Users) != 1 || filtered.Users[0].ID != zedID {
			t.Errorf("q filter = %+v, want only Zed=%d", filtered.Users, zedID)
		}
	})

	t.Run("admin sees all users", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/users", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		list := mustDecode[userListResp](t, body)
		ids := make(map[uint]bool, len(list.Users))
		for _, u := range list.Users {
			ids[u.ID] = true
		}
		for _, id := range []uint{aliceID, daveID, bobID, carolID, zedID, adminID, gaID} {
			if !ids[id] {
				t.Errorf("admin list missing user %d", id)
			}
		}
	})

	t.Run("update budgets and model scope", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"username":              "alice-renamed",
			"enabled":               false,
			"token_quota_rules":     `[{"limit":5,"mode":"day"}]`,
			"rpm_limit":             7,
			"tpm_limit":             700,
			"max_parallel_requests": 3,
			"allowed_model_ids":     []uint{downstream.ID},
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[userResp](t, body)
		if got.Username != "alice-renamed" || got.Enabled {
			t.Errorf("update result = %+v", got)
		}
		if got.TokenQuotaRules != `[{"mode":"day","limit":5}]` || got.RPMLimit != 7 ||
			got.TPMLimit != 700 || got.MaxParallelRequests != 3 {
			t.Errorf("budgets = %+v", got)
		}
		if len(got.AllowedModelIDs) != 1 || got.AllowedModelIDs[0] != downstream.ID {
			t.Errorf("allowed_model_ids = %v, want [%d]", got.AllowedModelIDs, downstream.ID)
		}
		status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"allowed_model_ids": []uint{},
		})
		assertStatus(t, status, http.StatusOK, body)
		if cleared := mustDecode[userResp](t, body); len(cleared.AllowedModelIDs) != 0 {
			t.Errorf("allowed_model_ids after clear = %v, want empty", cleared.AllowedModelIDs)
		}
	})

	t.Run("move member within scope", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"group_id": child.ID,
		})
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"group_id": sibling.ID,
		})
		assertStatus(t, status, http.StatusForbidden, body)
		status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"group_id": 0,
		})
		assertStatus(t, status, http.StatusForbidden, body)
	})

	t.Run("role change and out-of-scope targets rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"role": model.RoleAdmin,
		})
		assertStatus(t, status, http.StatusForbidden, body)
		for _, id := range []uint{adminID, bobID, carolID} {
			status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), gaToken, map[string]any{
				"enabled": false,
			})
			assertStatus(t, status, http.StatusForbidden, body)
		}
		user, err := store.GetUserByID(t.Context(), aliceID)
		if err != nil {
			t.Fatalf("get alice: %v", err)
		}
		if user.Role != model.RoleUser {
			t.Errorf("alice role = %q, want user", user.Role)
		}
	})

	t.Run("invalid allowed model id rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), gaToken, map[string]any{
			"allowed_model_ids": []uint{999999},
		})
		if status != http.StatusBadRequest {
			t.Errorf("want 400, got %d, body: %s", status, body)
		}
	})

	t.Run("rotate route is gone", func(t *testing.T) {
		// 部门管理员不再有用户 token 轮换入口：回落到管理面全局鉴权（403）。
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users/"+itoa(aliceID)+"/rotate", gaToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
		// 系统管理员匹配不到已删除的路由（404）。
		status, body = doRequest(t, srv, http.MethodPost, "/admin/users/"+itoa(aliceID)+"/rotate", adminToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
	})

	t.Run("plain user remains blocked", func(t *testing.T) {
		_, userToken := seedUser(t, store, "plain-user", model.RoleUser, true)
		status, body := doRequest(t, srv, http.MethodGet, "/admin/users", userToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
		status, body = doRequest(t, srv, http.MethodGet, "/admin/users", "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})
}
