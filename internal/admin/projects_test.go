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

// projectResp 是 Project API 的测试响应结构。
type projectResp struct {
	ID                  uint   `json:"id"`
	Name                string `json:"name"`
	GroupID             uint   `json:"group_id"`
	Enabled             bool   `json:"enabled"`
	TokenQuotaRules     string `json:"token_quota_rules"`
	RPMLimit            int    `json:"rpm_limit"`
	TPMLimit            int    `json:"tpm_limit"`
	MaxParallelRequests int    `json:"max_parallel_requests"`
	AllowedModelIDs     []uint `json:"allowed_model_ids"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
}

type projectListResp struct {
	Projects []projectResp `json:"projects"`
}

// createProjectAPI 经 Project API 创建项目。
func createProjectAPI(t *testing.T, srv *httptest.Server, adminToken, name string) projectResp {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
		"name": name,
	})
	assertStatus(t, status, http.StatusCreated, body)
	return mustDecode[projectResp](t, body)
}

// seedProject 直接经 model 层写入一条项目行（用于构造用户列表隔离用例）。
func seedProject(t *testing.T, store *model.Store, name string) uint {
	t.Helper()
	_, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate project token: %v", err)
	}
	u := &model.User{
		Username:     name,
		Type:         model.UserTypeProject,
		Role:         model.RoleUser,
		APITokenHash: hash,
		Enabled:      true,
	}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create project row: %v", err)
	}
	return u.ID
}

// TestProjectsCreateListUpdateDelete 覆盖 Project API 的完整读写链路与对外字段集合。
func TestProjectsCreateListUpdateDelete(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	raw := mustDecode[map[string]any](t, body)
	projects, ok := raw["projects"].([]any)
	if !ok {
		t.Fatalf("projects should be an array, body: %s", body)
	}
	if len(projects) != 0 {
		t.Fatalf("initial projects want empty, body: %s", body)
	}

	status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
		"name":                  " proj-a ",
		"group_id":              2,
		"enabled":               false,
		"token_quota_rules":     `[{"limit":10,"mode":"day"}]`,
		"rpm_limit":             5,
		"tpm_limit":             50,
		"max_parallel_requests": 2,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[projectResp](t, body)
	if created.ID == 0 {
		t.Fatalf("create response missing id, body: %s", body)
	}
	if created.Name != "proj-a" {
		t.Errorf("name want trimmed %q, got %q", "proj-a", created.Name)
	}
	if created.GroupID != 2 {
		t.Errorf("group_id want 2, got %d", created.GroupID)
	}
	if created.Enabled {
		t.Error("enabled want false")
	}
	if created.TokenQuotaRules != `[{"mode":"day","limit":10}]` {
		t.Errorf("token_quota_rules want normalized, got %q", created.TokenQuotaRules)
	}
	if created.RPMLimit != 5 || created.TPMLimit != 50 || created.MaxParallelRequests != 2 {
		t.Errorf("limits want (5, 50, 2), got (%d, %d, %d)",
			created.RPMLimit, created.TPMLimit, created.MaxParallelRequests)
	}
	createdRaw := mustDecode[map[string]any](t, body)
	for _, field := range []string{"token", "api_token_prefix", "role", "type"} {
		if _, exists := createdRaw[field]; exists {
			t.Errorf("project response should not contain %q, body: %s", field, body)
		}
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[projectListResp](t, body)
	found := false
	for _, p := range list.Projects {
		if p.ID == created.ID && p.Name == "proj-a" {
			found = true
		}
	}
	if !found {
		t.Fatalf("project list missing created project %d, body: %s", created.ID, body)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(created.ID), adminToken, map[string]any{
		"name":    "proj-a2",
		"enabled": true,
	})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[projectResp](t, body)
	if updated.Name != "proj-a2" || !updated.Enabled {
		t.Errorf("update result mismatch: %+v", updated)
	}
	if updated.GroupID != 2 || updated.RPMLimit != 5 || updated.TPMLimit != 50 ||
		updated.MaxParallelRequests != 2 {
		t.Errorf("partial update should keep untouched fields: %+v", updated)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(created.ID), adminToken, map[string]any{
		"enabled": false,
	})
	assertStatus(t, status, http.StatusOK, body)
	updated = mustDecode[projectResp](t, body)
	if updated.Enabled || updated.Name != "proj-a2" {
		t.Errorf("enabled=false update mismatch: %+v", updated)
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if !mustDecode[okResp](t, body).OK {
		t.Errorf("delete response want ok=true, body: %s", body)
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := decodeError(t, body).Error.Message; msg != "project not found" {
		t.Errorf("delete missing project message = %q, want %q", msg, "project not found")
	}
}

// TestProjectsValidation 覆盖 Project API 的字段校验与非法 ID 文案。
func TestProjectsValidation(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	for _, name := range []string{"", "   "} {
		t.Run("blank name "+name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
				"name": name,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != "name is required" {
				t.Errorf("message = %q, want %q", msg, "name is required")
			}
		})
	}

	for _, tc := range []struct{ field, want string }{
		{"rpm_limit", "rpm_limit must not be negative"},
		{"tpm_limit", "tpm_limit must not be negative"},
		{"max_parallel_requests", "max_parallel_requests must not be negative"},
	} {
		t.Run("create negative "+tc.field, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
				"name":   "proj-neg",
				tc.field: -1,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != tc.want {
				t.Errorf("message = %q, want %q", msg, tc.want)
			}
		})
	}

	status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/abc", adminToken, map[string]any{
		"enabled": true,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	if msg := decodeError(t, body).Error.Message; msg != "invalid project id" {
		t.Errorf("message = %q, want %q", msg, "invalid project id")
	}

	created := createProjectAPI(t, srv, adminToken, "proj-update")
	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(created.ID), adminToken, map[string]any{
		"name": "  ",
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	if msg := decodeError(t, body).Error.Message; msg != "name is required" {
		t.Errorf("update blank name message = %q, want %q", msg, "name is required")
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(created.ID), adminToken, map[string]any{
		"rpm_limit": -1,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	if msg := decodeError(t, body).Error.Message; msg != "rpm_limit must not be negative" {
		t.Errorf("update negative rpm message = %q, want %q", msg, "rpm_limit must not be negative")
	}
}

// TestProjectsRejectNonProjectIDs 断言普通用户行在 Project API 上按 404 project not found 处理。
func TestProjectsRejectNonProjectIDs(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "plain-user",
		"email":    "plain-user@example.com",
		"password": "secret123",
	})
	assertStatus(t, status, http.StatusCreated, body)
	userID := mustDecode[userResp](t, body).ID

	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(userID), adminToken, map[string]any{
		"name": "renamed",
	})
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := decodeError(t, body).Error.Message; msg != "project not found" {
		t.Errorf("update user via project API message = %q, want %q", msg, "project not found")
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(userID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := decodeError(t, body).Error.Message; msg != "project not found" {
		t.Errorf("delete user via project API message = %q, want %q", msg, "project not found")
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/999999", adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := decodeError(t, body).Error.Message; msg != "project not found" {
		t.Errorf("delete missing project message = %q, want %q", msg, "project not found")
	}
}

// TestProjectDeleteCascadesKeys 断言删除项目级联清理其名下 Key。
func TestProjectDeleteCascadesKeys(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	proj := createProjectAPI(t, srv, adminToken, "proj-cascade")
	upstreamID := createModel(t, srv, adminToken, "gpt-cascade-project", model.ModelTypeOpenAI)
	svc := createServiceModel(t, srv, adminToken, "Downstream-Project", upstreamID)
	created := createKey(t, srv, adminToken, proj.ID, []map[string]any{
		{"service_model_id": svc.ID},
	})

	status, body := doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(proj.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv, http.MethodGet, "/admin/keys/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if _, err := store.GetAPIKeyByID(context.Background(), created.ID); !model.IsNotFound(err) {
		t.Errorf("key should not exist after project cascade delete, got err=%v", err)
	}
}

// TestProjectWriteAudit 断言项目写操作落审计资源 project。
func TestProjectWriteAudit(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	proj := createProjectAPI(t, srv, adminToken, "proj-audit")

	status, body := doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(proj.ID), adminToken, map[string]any{
		"name": "proj-audit2",
	})
	assertStatus(t, status, http.StatusOK, body)
	status, body = doRequest(t, srv, http.MethodDelete, "/admin/projects/"+itoa(proj.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{ResourceType: "project", ResourceID: proj.ID})
	if len(rows) != 3 {
		t.Fatalf("project audit rows = %d, want 3 (create/update/delete)", len(rows))
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.ActorUsername != "root" {
			t.Errorf("actor_username = %q, want root", row.ActorUsername)
		}
		if row.ResourceType != "project" || row.ResourceID != proj.ID {
			t.Errorf("resource = %q/%d, want project/%d", row.ResourceType, row.ResourceID, proj.ID)
		}
		seen[row.Action] = true
		if row.Action == "delete" && row.ResourceName != "proj-audit2" {
			t.Errorf("delete resource_name = %q, want proj-audit2", row.ResourceName)
		}
	}
	for _, action := range []string{"create", "update", "delete"} {
		if !seen[action] {
			t.Errorf("missing audit action %q in %+v", action, rows)
		}
	}
}
