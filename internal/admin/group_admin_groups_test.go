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
	"net/http/httptest"
	"testing"

	"aigate/internal/model"
)

// groupAdminUserResp 是分组管理员列表视图（测试专用）。
type groupAdminUserResp struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type groupAdminsResp struct {
	Admins []groupAdminUserResp `json:"admins"`
}

// createGroupUnder 在指定父分组下创建分组。
func createGroupUnder(t *testing.T, srv *httptest.Server, token, name string, parentID uint) groupResp {
	t.Helper()
	status, raw := doRequest(t, srv, http.MethodPost, "/admin/user-groups", token, map[string]any{
		"name":            name,
		"parent_group_id": parentID,
	})
	assertStatus(t, status, http.StatusCreated, raw)
	return mustDecode[groupResp](t, raw)
}

// TestGroupAdminGroups 覆盖分组读写的部门作用域：group_admin 仅能列出并修改范围内分组，
// 不能创建分组、不能修改父分组与上限字段；系统管理员可绑定/解绑分组管理员。
func TestGroupAdminGroups(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := createGroup(t, srv, adminToken, "root", nil)
	child := createGroupUnder(t, srv, adminToken, "child", root.ID)
	sibling := createGroup(t, srv, adminToken, "sibling", nil)

	gaID, gaToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	normalID, _ := seedUser(t, store, "normal", model.RoleUser, true)
	otherAdminID, _ := seedUser(t, store, "other-admin", model.RoleAdmin, true)

	t.Run("admin binds group admin", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut,
			"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
			map[string]any{"user_ids": []uint{gaID}})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[groupAdminsResp](t, body)
		if len(got.Admins) != 1 {
			t.Fatalf("admins = %+v, want 1 entry", got.Admins)
		}
		a := got.Admins[0]
		if a.ID != gaID || a.Username != "dept-admin" || a.Role != model.RoleGroupAdmin {
			t.Errorf("admin entry = %+v, want id=%d username=dept-admin role=%s", a, gaID, model.RoleGroupAdmin)
		}
	})

	t.Run("get admins echoes bindings", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[groupAdminsResp](t, body)
		if len(got.Admins) != 1 || got.Admins[0].ID != gaID {
			t.Errorf("get admins = %+v, want [%d]", got.Admins, gaID)
		}
	})

	t.Run("binding non group_admin or missing user fails", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			userIDs []uint
		}{
			{name: "regular user", userIDs: []uint{normalID}},
			{name: "admin user", userIDs: []uint{otherAdminID}},
			{name: "missing user", userIDs: []uint{999999}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				status, body := doRequest(t, srv, http.MethodPut,
					"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
					map[string]any{"user_ids": tc.userIDs})
				if status != http.StatusBadRequest {
					t.Errorf("want 400, got %d, body: %s", status, body)
				}
			})
		}
	})

	t.Run("group_admin cannot create group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", gaToken,
			map[string]any{"name": "forbidden"})
		assertStatus(t, status, http.StatusForbidden, body)
	})

	t.Run("group_admin lists only scoped groups in id order", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[groupListResp](t, body)
		if len(got.UserGroups) != 2 {
			t.Fatalf("groups = %+v, want root and child only", got.UserGroups)
		}
		if got.UserGroups[0].ID != root.ID || got.UserGroups[1].ID != child.ID {
			t.Errorf("groups = [%d %d], want [%d %d]", got.UserGroups[0].ID, got.UserGroups[1].ID, root.ID, child.ID)
		}
	})

	t.Run("group_admin get and put scope", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(child.ID), gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(sibling.ID), gaToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), gaToken,
			map[string]any{"name": "root-renamed"})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.Name != "root-renamed" {
			t.Errorf("name = %q, want root-renamed", got.Name)
		}

		status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(sibling.ID), gaToken,
			map[string]any{"name": "nope"})
		assertStatus(t, status, http.StatusNotFound, body)
	})

	t.Run("group_admin cannot set parent or cap fields", func(t *testing.T) {
		offenses := []map[string]any{
			{"parent_group_id": sibling.ID},
			{"allowed_model_ids_cap": []uint{}},
			{"member_token_quota_cap": `[{"mode":"day","limit":1}]`},
			{"shared_token_quota_cap": `[{"mode":"day","limit":1}]`},
			{"rpm_limit_cap": 1},
			{"tpm_limit_cap": 1},
			{"max_parallel_requests_cap": 1},
		}
		for _, payload := range offenses {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), gaToken, payload)
			if status != http.StatusForbidden {
				t.Errorf("payload %v: want 403, got %d, body: %s", payload, status, body)
			}
		}
	})

	t.Run("admin sets caps and group_admin sets allowed models", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), adminToken,
			map[string]any{
				"rpm_limit_cap":             10,
				"tpm_limit_cap":             1000,
				"max_parallel_requests_cap": 2,
				"member_token_quota_cap":    `[{"mode":"day","limit":100}]`,
				"shared_token_quota_cap":    `[{"mode":"day","limit":200}]`,
			})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[groupResp](t, body)
		if got.RPMLimitCap != 10 || got.TPMLimitCap != 1000 || got.MaxParallelRequestsCap != 2 {
			t.Errorf("caps = (%d,%d,%d), want (10,1000,2)",
				got.RPMLimitCap, got.TPMLimitCap, got.MaxParallelRequestsCap)
		}
		if got.MemberTokenQuotaCap != `[{"mode":"day","limit":100}]` ||
			got.SharedTokenQuotaCap != `[{"mode":"day","limit":200}]` {
			t.Errorf("quota caps = %q / %q", got.MemberTokenQuotaCap, got.SharedTokenQuotaCap)
		}

		upstream := createModel(t, srv, adminToken, "gpt-group-admin", model.ModelTypeOpenAI)
		downstream := createServiceModel(t, srv, adminToken, "Downstream-Group-Admin", upstream)
		status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), gaToken,
			map[string]any{"allowed_model_ids": []uint{downstream.ID}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); len(got.AllowedModelIDs) != 1 || got.AllowedModelIDs[0] != downstream.ID {
			t.Errorf("allowed_model_ids = %v, want [%d]", got.AllowedModelIDs, downstream.ID)
		}

		status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), adminToken,
			map[string]any{"allowed_model_ids": []uint{}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); len(got.AllowedModelIDs) != 0 {
			t.Errorf("allowed_model_ids after clear = %v, want empty", got.AllowedModelIDs)
		}
		status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(root.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); len(got.AllowedModelIDs) != 0 {
			t.Errorf("persisted allowed_model_ids after clear = %v, want empty", got.AllowedModelIDs)
		}
	})

	t.Run("admin unbinds admins", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut,
			"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
			map[string]any{"user_ids": []uint{}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupAdminsResp](t, body); len(got.Admins) != 0 {
			t.Errorf("admins after unbind = %+v, want empty", got.Admins)
		}
	})

	t.Run("group_admin cannot manage admins", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/user-groups/"+itoa(root.ID)+"/admins", gaToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
		status, body = doRequest(t, srv, http.MethodPut,
			"/admin/user-groups/"+itoa(root.ID)+"/admins", gaToken,
			map[string]any{"user_ids": []uint{gaID}})
		assertStatus(t, status, http.StatusForbidden, body)
	})

	t.Run("invalid allowed model id rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID), adminToken,
			map[string]any{"allowed_model_ids": []uint{999999}})
		if status != http.StatusBadRequest {
			t.Errorf("want 400, got %d, body: %s", status, body)
		}
	})
}

// seedUserInGroup 写入一个普通用户并设置其所属分组。
func seedUserInGroup(t *testing.T, store *model.Store, name string, groupID uint) uint {
	t.Helper()
	id, _ := seedUser(t, store, name, model.RoleUser, true)
	if _, err := store.UpdateUser(context.Background(), id, map[string]any{"group_id": groupID}); err != nil {
		t.Fatalf("set group_id for %s: %v", name, err)
	}
	return id
}

// TestGroupAdminMembers 覆盖分组成员的加入与移除：仅范围可操作、仅普通用户可加入、
// 跨子树移动被拒且原分组保持不变。
func TestGroupAdminMembers(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := createGroup(t, srv, adminToken, "root", nil)
	child := createGroupUnder(t, srv, adminToken, "child", root.ID)
	sibling := createGroup(t, srv, adminToken, "sibling", nil)

	gaRootID, gaRootToken := seedUser(t, store, "root-admin", model.RoleGroupAdmin, true)
	gaSiblingID, gaSiblingToken := seedUser(t, store, "sibling-admin", model.RoleGroupAdmin, true)
	if status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
		map[string]any{"user_ids": []uint{gaRootID}}); status != http.StatusOK {
		t.Fatalf("bind root admin: %d %s", status, body)
	}
	if status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(sibling.ID)+"/admins", adminToken,
		map[string]any{"user_ids": []uint{gaSiblingID}}); status != http.StatusOK {
		t.Fatalf("bind sibling admin: %d %s", status, body)
	}

	aliceID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	bobID := seedUserInGroup(t, store, "bob", sibling.ID)
	adminID, _ := seedUser(t, store, "another-admin", model.RoleAdmin, true)
	userTokenID, userToken := seedUser(t, store, "plain-user", model.RoleUser, true)
	_ = userTokenID

	t.Run("add ungrouped user", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(root.ID)+"/members", gaRootToken,
			map[string]any{"user_id": aliceID})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[userResp](t, body)
		if got.ID != aliceID || got.GroupID != root.ID {
			t.Errorf("member response = {id:%d group:%d}, want {id:%d group:%d}", got.ID, got.GroupID, aliceID, root.ID)
		}
	})

	t.Run("move member within subtree", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(child.ID)+"/members", gaRootToken,
			map[string]any{"user_id": aliceID})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[userResp](t, body); got.GroupID != child.ID {
			t.Errorf("group_id = %d, want %d", got.GroupID, child.ID)
		}
	})

	t.Run("cannot add user from sibling group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(root.ID)+"/members", gaRootToken,
			map[string]any{"user_id": bobID})
		if status != http.StatusForbidden {
			t.Errorf("want 403, got %d, body: %s", status, body)
		}
		bob, err := store.GetUserByID(context.Background(), bobID)
		if err != nil {
			t.Fatalf("get bob: %v", err)
		}
		if bob.GroupID != sibling.ID {
			t.Errorf("bob group_id = %d, want %d unchanged", bob.GroupID, sibling.ID)
		}
	})

	t.Run("sibling admin cannot add user from other subtree", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(sibling.ID)+"/members", gaSiblingToken,
			map[string]any{"user_id": aliceID})
		if status != http.StatusForbidden {
			t.Errorf("want 403, got %d, body: %s", status, body)
		}
	})

	t.Run("cannot add admin or group admin account", func(t *testing.T) {
		for _, id := range []uint{adminID, gaSiblingID} {
			status, body := doRequest(t, srv, http.MethodPost,
				"/admin/user-groups/"+itoa(root.ID)+"/members", gaRootToken,
				map[string]any{"user_id": id})
			if status != http.StatusBadRequest {
				t.Errorf("user %d: want 400, got %d, body: %s", id, status, body)
			}
		}
	})

	t.Run("cannot add to out-of-scope group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(sibling.ID)+"/members", gaRootToken,
			map[string]any{"user_id": userTokenID})
		if status != http.StatusNotFound {
			t.Errorf("want 404, got %d, body: %s", status, body)
		}
	})

	t.Run("remove member from group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodDelete,
			"/admin/user-groups/"+itoa(child.ID)+"/members/"+itoa(aliceID), gaRootToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if !mustDecode[okResp](t, body).OK {
			t.Errorf("remove response want ok=true, body: %s", body)
		}
		user, err := store.GetUserByID(context.Background(), aliceID)
		if err != nil {
			t.Fatalf("get alice: %v", err)
		}
		if user.GroupID != 0 {
			t.Errorf("alice group_id = %d, want 0", user.GroupID)
		}
	})

	t.Run("remove non-member fails", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodDelete,
			"/admin/user-groups/"+itoa(root.ID)+"/members/"+itoa(bobID), gaRootToken, nil)
		if status != http.StatusBadRequest {
			t.Errorf("want 400, got %d, body: %s", status, body)
		}
	})

	t.Run("plain user cannot call member API", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(root.ID)+"/members", userToken,
			map[string]any{"user_id": aliceID})
		assertStatus(t, status, http.StatusForbidden, body)
		status, body = doRequest(t, srv, http.MethodPost,
			"/admin/user-groups/"+itoa(root.ID)+"/members", "",
			map[string]any{"user_id": aliceID})
		assertStatus(t, status, http.StatusUnauthorized, body)
	})
}
