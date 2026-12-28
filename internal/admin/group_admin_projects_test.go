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

// createProjectInGroup 经 Project API 在指定分组下创建项目。
func createProjectInGroup(
	t *testing.T,
	srv *httptest.Server,
	token, name string,
	groupID uint,
) projectResp {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodPost, "/admin/projects", token, map[string]any{
		"name":     name,
		"group_id": groupID,
	})
	assertStatus(t, status, http.StatusCreated, body)
	return mustDecode[projectResp](t, body)
}

// TestGroupAdminProjects 覆盖 Project API 的部门作用域：列表过滤、范围内创建/改名/改预算/改模型/删除，
// 范围外与未分组项目不可操作、不能跨组移动，系统管理员保持原有行为。
func TestGroupAdminProjects(t *testing.T) {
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

	upstream := createModel(t, srv, adminToken, "gpt-project-scope", model.ModelTypeOpenAI)
	downstream := createServiceModel(t, srv, adminToken, "Downstream-Project-Scope", upstream)

	rootProject := createProjectInGroup(t, srv, adminToken, "root-project", root.ID)
	childProject := createProjectInGroup(t, srv, adminToken, "child-project", child.ID)
	siblingProject := createProjectInGroup(t, srv, adminToken, "sibling-project", sibling.ID)
	zeroProject := createProjectInGroup(t, srv, adminToken, "zero-project", 0)

	t.Run("list only scoped projects", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/projects", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := make(map[uint]bool)
		for _, p := range mustDecode[projectListResp](t, body).Projects {
			got[p.ID] = true
		}
		if len(got) != 2 || !got[rootProject.ID] || !got[childProject.ID] {
			t.Errorf("scoped projects = %v, want only %d and %d", got, rootProject.ID, childProject.ID)
		}
		if got[siblingProject.ID] || got[zeroProject.ID] {
			t.Error("scoped list leaked out-of-scope projects")
		}

		status, body = doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if all := mustDecode[projectListResp](t, body).Projects; len(all) != 4 {
			t.Errorf("admin projects count = %d, want 4", len(all))
		}
	})

	t.Run("create project in scoped group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/projects", gaToken, map[string]any{
			"name":              "ga-created",
			"group_id":          child.ID,
			"allowed_model_ids": []uint{downstream.ID},
		})
		assertStatus(t, status, http.StatusCreated, body)
		created := mustDecode[projectResp](t, body)
		if created.GroupID != child.ID {
			t.Errorf("group_id = %d, want %d", created.GroupID, child.ID)
		}
		if len(created.AllowedModelIDs) != 1 || created.AllowedModelIDs[0] != downstream.ID {
			t.Errorf("allowed_model_ids = %v, want [%d]", created.AllowedModelIDs, downstream.ID)
		}
	})

	t.Run("create project requires scoped group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/projects", gaToken, map[string]any{
			"name": "no-group",
		})
		if status != http.StatusBadRequest {
			t.Errorf("missing group_id: want 400, got %d, body: %s", status, body)
		}
		status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", gaToken, map[string]any{
			"name":     "sibling-project",
			"group_id": sibling.ID,
		})
		if status != http.StatusForbidden {
			t.Errorf("out-of-scope group_id: want 403, got %d, body: %s", status, body)
		}
		// 系统管理员保持可创建未分组项目的旧行为。
		status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
			"name": "admin-zero",
		})
		assertStatus(t, status, http.StatusCreated, body)
	})

	t.Run("update scoped project", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), gaToken,
			map[string]any{
				"name":                  "root-renamed",
				"rpm_limit":             9,
				"tpm_limit":             90,
				"max_parallel_requests": 2,
				"allowed_model_ids":     []uint{downstream.ID},
			})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[projectResp](t, body)
		if got.Name != "root-renamed" || got.RPMLimit != 9 || got.TPMLimit != 90 ||
			got.MaxParallelRequests != 2 {
			t.Errorf("update result = %+v", got)
		}
		if len(got.AllowedModelIDs) != 1 || got.AllowedModelIDs[0] != downstream.ID {
			t.Errorf("allowed_model_ids = %v, want [%d]", got.AllowedModelIDs, downstream.ID)
		}

		status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), gaToken,
			map[string]any{"allowed_model_ids": []uint{}})
		assertStatus(t, status, http.StatusOK, body)
		if cleared := mustDecode[projectResp](t, body); len(cleared.AllowedModelIDs) != 0 {
			t.Errorf("allowed_model_ids after clear = %v, want empty", cleared.AllowedModelIDs)
		}

		// 范围内跨组移动允许。
		status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), gaToken,
			map[string]any{"group_id": child.ID})
		assertStatus(t, status, http.StatusOK, body)
		if moved := mustDecode[projectResp](t, body); moved.GroupID != child.ID {
			t.Errorf("moved group_id = %d, want %d", moved.GroupID, child.ID)
		}
	})

	t.Run("update cannot move out of scope", func(t *testing.T) {
		for _, groupID := range []uint{sibling.ID, 0} {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), gaToken,
				map[string]any{"group_id": groupID})
			if status != http.StatusForbidden {
				t.Errorf("group_id %d: want 403, got %d, body: %s", groupID, status, body)
			}
		}
		status, body := doRequest(t, srv, http.MethodGet, "/admin/projects", gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		for _, p := range mustDecode[projectListResp](t, body).Projects {
			if p.ID == rootProject.ID && p.GroupID != child.ID {
				t.Errorf("project group_id = %d after rejected move, want %d", p.GroupID, child.ID)
			}
		}
	})

	t.Run("out-of-scope project hidden", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(siblingProject.ID), gaToken,
			map[string]any{"name": "hijack"})
		if status != http.StatusNotFound {
			t.Errorf("update out-of-scope project: want 404, got %d, body: %s", status, body)
		}
		status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(siblingProject.ID), gaToken, nil)
		if status != http.StatusNotFound {
			t.Errorf("delete out-of-scope project: want 404, got %d, body: %s", status, body)
		}
		status, body = doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		found := false
		for _, p := range mustDecode[projectListResp](t, body).Projects {
			if p.ID == siblingProject.ID && p.Name == "sibling-project" {
				found = true
			}
		}
		if !found {
			t.Error("out-of-scope project should remain intact")
		}
	})

	t.Run("invalid allowed models rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(rootProject.ID), gaToken,
			map[string]any{"allowed_model_ids": []uint{999999}})
		if status != http.StatusBadRequest {
			t.Errorf("invalid allowed_model_ids: want 400, got %d, body: %s", status, body)
		}
	})

	t.Run("delete scoped project", func(t *testing.T) {
		created := createProjectInGroup(t, srv, gaToken, "to-delete", child.ID)
		status, body := doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(created.ID), gaToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if !mustDecode[okResp](t, body).OK {
			t.Errorf("delete response want ok=true, body: %s", body)
		}
		status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(created.ID), gaToken, nil)
		if status != http.StatusNotFound {
			t.Errorf("delete twice: want 404, got %d, body: %s", status, body)
		}
	})

	t.Run("plain user remains forbidden", func(t *testing.T) {
		_, userToken := seedUser(t, store, "plain-project-user", model.RoleUser, true)
		status, body := doRequest(t, srv, http.MethodGet, "/admin/projects", userToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
	})
}
