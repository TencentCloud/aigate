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
	"testing"

	"aigate/internal/model"
)

// projectAdminUserResp 是项目管理员绑定视图的对外元素（测试专用）。
type projectAdminUserResp struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type projectAdminsResp struct {
	Admins []projectAdminUserResp `json:"admins"`
}

// changeIDs 把审计差异的 before/after 解码为用户 ID 列表。
func changeIDs(t *testing.T, v any) []uint {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal change value: %v", err)
	}
	var ids []uint
	if err := json.Unmarshal(raw, &ids); err != nil {
		t.Fatalf("unmarshal change value %s: %v", raw, err)
	}
	return ids
}

// TestProjectAdmins_AdminListAndReplace 覆盖系统管理员对项目管理员绑定的查询、全量替换与持久化。
func TestProjectAdmins_AdminListAndReplace(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	project := createProjectAPI(t, srv, adminToken, "project-admins")
	firstID, _ := seedUser(t, store, "pa-first", model.RoleProjectAdmin, true)
	secondID, _ := seedUser(t, store, "pa-second", model.RoleProjectAdmin, true)
	path := "/admin/projects/" + itoa(project.ID) + "/admins"

	t.Run("empty bindings echo empty array", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, path, adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[projectAdminsResp](t, body)
		if got.Admins == nil || len(got.Admins) != 0 {
			t.Fatalf("admins = %+v, want empty array", got.Admins)
		}
	})

	t.Run("replace bindings and persist", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, path, adminToken,
			map[string]any{"user_ids": []uint{secondID, firstID}})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[projectAdminsResp](t, body)
		if len(got.Admins) != 2 {
			t.Fatalf("admins = %+v, want 2 entries", got.Admins)
		}
		for i, want := range []projectAdminUserResp{
			{ID: firstID, Username: "pa-first", Role: model.RoleProjectAdmin},
			{ID: secondID, Username: "pa-second", Role: model.RoleProjectAdmin},
		} {
			if got.Admins[i] != want {
				t.Errorf("admins[%d] = %+v, want %+v", i, got.Admins[i], want)
			}
		}
		stored, err := store.ListProjectAdminUserIDs(context.Background(), project.ID)
		if err != nil {
			t.Fatalf("ListProjectAdminUserIDs: %v", err)
		}
		if len(stored) != 2 || stored[0] != firstID || stored[1] != secondID {
			t.Errorf("stored bindings = %v, want [%d %d]", stored, firstID, secondID)
		}
		status, body = doRequest(t, srv, http.MethodGet, path, adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if reread := mustDecode[projectAdminsResp](t, body); len(reread.Admins) != 2 {
			t.Errorf("GET after PUT = %+v, want 2 entries", reread.Admins)
		}
	})

	t.Run("clear bindings", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, path, adminToken,
			map[string]any{"user_ids": []uint{}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[projectAdminsResp](t, body); len(got.Admins) != 0 {
			t.Errorf("admins after clear = %+v, want empty", got.Admins)
		}
	})
}

// TestProjectAdmins_PutValidation 覆盖 PUT 绑定的全部校验分支且校验失败不改动既有绑定。
func TestProjectAdmins_PutValidation(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	project := createProjectAPI(t, srv, adminToken, "project-validation")
	plainID, _ := seedUser(t, store, "plain", model.RoleUser, true)
	adminID, _ := seedUser(t, store, "other-admin", model.RoleAdmin, true)
	projectAdminID, _ := seedUser(t, store, "project-admin", model.RoleProjectAdmin, true)
	// 构造 type=project 但 role=project_admin 的行，专门覆盖 type 校验分支。
	projectRow := &model.User{
		Username: "project-row-admin",
		Type:     model.UserTypeProject,
		Role:     model.RoleProjectAdmin,
		Enabled:  true,
	}
	if err := store.CreateUser(context.Background(), projectRow); err != nil {
		t.Fatalf("create project row: %v", err)
	}
	path := "/admin/projects/" + itoa(project.ID) + "/admins"

	cases := []struct {
		name    string
		body    any
		wantMsg string
	}{
		{name: "missing user_ids", body: map[string]any{}, wantMsg: "user_ids is required"},
		{name: "null user_ids", body: map[string]any{"user_ids": nil}, wantMsg: "user_ids is required"},
		{
			name:    "nonexistent user",
			body:    map[string]any{"user_ids": []uint{999999}},
			wantMsg: "user 999999 not found",
		},
		{
			name:    "plain user",
			body:    map[string]any{"user_ids": []uint{plainID}},
			wantMsg: fmt.Sprintf("user %d must have role project_admin", plainID),
		},
		{
			name:    "admin user",
			body:    map[string]any{"user_ids": []uint{adminID}},
			wantMsg: fmt.Sprintf("user %d must have role project_admin", adminID),
		},
		{
			name:    "project row",
			body:    map[string]any{"user_ids": []uint{projectRow.ID}},
			wantMsg: fmt.Sprintf("user %d must have role project_admin", projectRow.ID),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, path, adminToken, tc.body)
			if status != http.StatusBadRequest {
				t.Fatalf("status: want 400, got %d, body: %s", status, body)
			}
			if got := decodeError(t, body).Error.Message; got != tc.wantMsg {
				t.Errorf("message = %q, want %q", got, tc.wantMsg)
			}
		})
	}

	// 所有失败分支都不应留下绑定。
	status, body := doRequest(t, srv, http.MethodGet, path, adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[projectAdminsResp](t, body); len(got.Admins) != 0 {
		t.Errorf("bindings after failed PUTs = %+v, want empty", got.Admins)
	}

	// 有效 ID 与非法 ID 混合时同样整体拒绝，不写入前面的有效 ID。
	status, body = doRequest(t, srv, http.MethodPut, path, adminToken,
		map[string]any{"user_ids": []uint{projectAdminID, plainID}})
	if status != http.StatusBadRequest {
		t.Fatalf("mixed ids: want 400, got %d, body: %s", status, body)
	}
	status, body = doRequest(t, srv, http.MethodPut, path, adminToken,
		map[string]any{"user_ids": []uint{projectAdminID}})
	assertStatus(t, status, http.StatusOK, body)
}

// TestProjectAdmins_AccessControl 覆盖非系统管理员（普通用户、group_admin、project_admin）均被拒绝，
// 而系统管理员可正常访问，证明这两条路由只对系统管理员开放。
func TestProjectAdmins_AccessControl(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	project := createProjectAPI(t, srv, adminToken, "project-access")
	_, userToken := seedUser(t, store, "plain", model.RoleUser, true)
	_, groupAdminToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	projectAdminID, projectAdminToken := seedUser(t, store, "project-admin", model.RoleProjectAdmin, true)
	path := "/admin/projects/" + itoa(project.ID) + "/admins"

	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "regular user", token: userToken},
		{name: "group_admin", token: groupAdminToken},
		{name: "project_admin", token: projectAdminToken},
	} {
		t.Run(tc.name+" cannot read bindings", func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet, path, tc.token, nil)
			assertStatus(t, status, http.StatusForbidden, body)
		})
		t.Run(tc.name+" cannot replace bindings", func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, path, tc.token,
				map[string]any{"user_ids": []uint{projectAdminID}})
			assertStatus(t, status, http.StatusForbidden, body)
		})
	}

	t.Run("missing token unauthorized", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, path, "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("admin allowed", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, path, adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
	})
}

// TestProjectAdmins_PathAndProjectValidation 覆盖非法路径 id（400）与项目不存在/非项目（404）。
func TestProjectAdmins_PathAndProjectValidation(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	plainID, _ := seedUser(t, store, "plain", model.RoleUser, true)
	projectAdminID, _ := seedUser(t, store, "project-admin", model.RoleProjectAdmin, true)

	cases := []struct {
		name       string
		method     string
		path       string
		body       any
		wantStatus int
		wantMsg    string
	}{
		{
			name: "get non-numeric id", method: http.MethodGet,
			path: "/admin/projects/abc/admins", wantStatus: http.StatusBadRequest,
			wantMsg: "invalid project id",
		},
		{
			name: "get zero id", method: http.MethodGet,
			path: "/admin/projects/0/admins", wantStatus: http.StatusBadRequest,
			wantMsg: "invalid project id",
		},
		{
			name: "put non-numeric id", method: http.MethodPut,
			path: "/admin/projects/abc/admins", body: map[string]any{"user_ids": []uint{projectAdminID}},
			wantStatus: http.StatusBadRequest, wantMsg: "invalid project id",
		},
		{
			name: "get missing project", method: http.MethodGet,
			path: "/admin/projects/999999/admins", wantStatus: http.StatusNotFound,
			wantMsg: "project not found",
		},
		{
			name: "put missing project", method: http.MethodPut,
			path: "/admin/projects/999999/admins", body: map[string]any{"user_ids": []uint{projectAdminID}},
			wantStatus: http.StatusNotFound, wantMsg: "project not found",
		},
		{
			name: "get non-project row", method: http.MethodGet,
			path: "/admin/projects/" + itoa(plainID) + "/admins", wantStatus: http.StatusNotFound,
			wantMsg: "project not found",
		},
		{
			name: "put non-project row", method: http.MethodPut,
			path: "/admin/projects/" + itoa(plainID) + "/admins", body: map[string]any{"user_ids": []uint{projectAdminID}},
			wantStatus: http.StatusNotFound, wantMsg: "project not found",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, tc.method, tc.path, adminToken, tc.body)
			if status != tc.wantStatus {
				t.Fatalf("status: want %d, got %d, body: %s", tc.wantStatus, status, body)
			}
			if got := decodeError(t, body).Error.Message; got != tc.wantMsg {
				t.Errorf("message = %q, want %q", got, tc.wantMsg)
			}
		})
	}
}

// TestProjectAdmins_Audit 断言全量替换绑定会记录一条 update/project 审计，含 admins 差异。
func TestProjectAdmins_Audit(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	project := createProjectAPI(t, srv, adminToken, "project-audit")
	firstID, _ := seedUser(t, store, "pa-first", model.RoleProjectAdmin, true)
	secondID, _ := seedUser(t, store, "pa-second", model.RoleProjectAdmin, true)
	path := "/admin/projects/" + itoa(project.ID) + "/admins"

	status, body := doRequest(t, srv, http.MethodPut, path, adminToken,
		map[string]any{"user_ids": []uint{firstID}})
	assertStatus(t, status, http.StatusOK, body)
	status, body = doRequest(t, srv, http.MethodPut, path, adminToken,
		map[string]any{"user_ids": []uint{secondID}})
	assertStatus(t, status, http.StatusOK, body)

	status, auditBody := doRequest(t, srv, http.MethodGet,
		"/admin/audit-logs?action=update&resource_type=project&resource_id="+itoa(project.ID),
		adminToken, nil)
	assertStatus(t, status, http.StatusOK, auditBody)
	list := mustDecode[auditLogListResp](t, auditBody)

	var sawEmptyToFirst, sawFirstToSecond bool
	for _, log := range list.Logs {
		if log.Action != "update" || log.ResourceType != "project" || log.ResourceID != project.ID {
			continue
		}
		if log.ResourceName != project.Name {
			t.Errorf("audit resource_name = %q, want %q", log.ResourceName, project.Name)
		}
		for _, change := range log.Changes {
			field, _ := change["field"].(string)
			if field != "admins" {
				continue
			}
			before, after := changeIDs(t, change["before"]), changeIDs(t, change["after"])
			if len(before) == 0 && len(after) == 1 && after[0] == firstID {
				sawEmptyToFirst = true
			}
			if len(before) == 1 && before[0] == firstID && len(after) == 1 && after[0] == secondID {
				sawFirstToSecond = true
			}
		}
	}
	if !sawEmptyToFirst || !sawFirstToSecond {
		t.Errorf("admins audit changes not found (empty->first=%v, first->second=%v), body: %s",
			sawEmptyToFirst, sawFirstToSecond, auditBody)
	}
}
