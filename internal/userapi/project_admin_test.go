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

// 项目工作区（project_admin RBAC）用户面测试：
// 覆盖项目目标解析、项目列表、项目 Key 管理、项目配额/用量/模型视图与个人工作区兼容。

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/admin"
	"aigate/internal/billing"
	"aigate/internal/model"
	"aigate/internal/userapi"
)

// ---------------------------------------------------------------------------
// 响应结构（仅本文件使用）
// ---------------------------------------------------------------------------

type projectItemResp struct {
	ID                  uint      `json:"id"`
	Name                string    `json:"name"`
	GroupID             uint      `json:"group_id"`
	GroupName           string    `json:"group_name"`
	Enabled             bool      `json:"enabled"`
	TokenQuotaRules     string    `json:"token_quota_rules"`
	RPMLimit            int       `json:"rpm_limit"`
	TPMLimit            int       `json:"tpm_limit"`
	MaxParallelRequests int       `json:"max_parallel_requests"`
	AllowedModelIDs     []uint    `json:"allowed_model_ids"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type projectListResp struct {
	Projects []projectItemResp `json:"projects"`
}

type projectModelsResp struct {
	ServiceModels []task4ModelOption `json:"service_models"` // renamed:asserts-absence
}

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

// seedProject 写入一个项目行（复用 users 表，Type=project、Role=user），返回项目 id。
func seedProject(t *testing.T, store *model.Store, name string, groupID uint, allowedModels ...uint) uint {
	t.Helper()
	_, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate project token hash: %v", err)
	}
	u := &model.User{
		Username:        name,
		Type:            model.UserTypeProject,
		Role:            model.RoleUser,
		GroupID:         groupID,
		AllowedModelIDs: model.ModelIDList(allowedModels),
		APITokenHash:    hash,
		Enabled:         true,
	}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create project: %v", err)
	}
	return u.ID
}

// bindProjectAdmins 全量绑定项目管理员。
func bindProjectAdmins(t *testing.T, store *model.Store, projectID uint, userIDs ...uint) {
	t.Helper()
	if err := store.ReplaceProjectAdmins(context.Background(), projectID, userIDs); err != nil {
		t.Fatalf("replace project admins: %v", err)
	}
}

// newTestServerAt 与 newTestServer 相同，但额外返回 SQLite 文件路径，供故障注入测试打开原始连接。
func newTestServerAt(t *testing.T) (*httptest.Server, *model.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	store, err := model.Open(model.DBTypeSQLite, path)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("migrate test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mux := http.NewServeMux()
	admin.Register(mux, store, billing.NewStoreSource(store), nil, nil, nil, nil, nil, nil)
	userapi.Register(mux, store, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, store, path
}

// ---------------------------------------------------------------------------
// 用例
// ---------------------------------------------------------------------------

// TestProjectAdmin_ListProjects 覆盖 GET /api/user/projects：
// 只返回已绑定项目、按 id 升序、字段完整、allowed_model_ids 始终为数组；
// 绑定到已删除/非项目行时跳过；普通用户返回空数组。
func TestProjectAdmin_ListProjects(t *testing.T) {
	srv, store := newTestServer(t)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, 0, true)
	gid := seedGroup(t, store, "team-a", "")

	p1 := seedProject(t, store, "proj-a", gid, 7)
	p2 := seedProject(t, store, "proj-b", 0)
	seedProject(t, store, "proj-unbound", 0)
	if _, err := store.UpdateUser(context.Background(), p1, map[string]any{
		"token_quota_rules":     `[{"mode":"day","limit":1000}]`,
		"rpm_limit":             12,
		"tpm_limit":             34,
		"max_parallel_requests": 5,
	}); err != nil {
		t.Fatalf("update project: %v", err)
	}

	// 绑定顺序故意打乱，验证按 id 升序返回。
	bindProjectAdmins(t, store, p2, pmID)
	bindProjectAdmins(t, store, p1, pmID)
	// 非项目行与已软删除的项目行同样被绑定，应被跳过。
	otherUID, _ := seedUser(t, store, "plain", model.RoleUser, 0, true)
	bindProjectAdmins(t, store, otherUID, pmID)
	deleted := seedProject(t, store, "proj-deleted", 0)
	if err := store.DeleteUser(context.Background(), deleted); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	bindProjectAdmins(t, store, deleted, pmID)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/projects", pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	got := mustDecode[projectListResp](t, body)
	if len(got.Projects) != 2 {
		t.Fatalf("project count: want 2, got %d, response: %s", len(got.Projects), body)
	}
	if got.Projects[0].ID != p1 || got.Projects[1].ID != p2 {
		t.Fatalf("projects must be sorted by id asc, got %d, %d", got.Projects[0].ID, got.Projects[1].ID)
	}
	first := got.Projects[0]
	if first.Name != "proj-a" || first.GroupID != gid || first.GroupName != "team-a" {
		t.Errorf("project identity mismatch, got %+v", first)
	}
	if !first.Enabled || first.RPMLimit != 12 || first.TPMLimit != 34 || first.MaxParallelRequests != 5 {
		t.Errorf("project limits mismatch, got %+v", first)
	}
	if first.TokenQuotaRules != `[{"mode":"day","limit":1000}]` {
		t.Errorf("token_quota_rules = %q", first.TokenQuotaRules)
	}
	if len(first.AllowedModelIDs) != 1 || first.AllowedModelIDs[0] != 7 {
		t.Errorf("allowed_model_ids = %v, want [7]", first.AllowedModelIDs)
	}
	if first.CreatedAt.IsZero() || first.UpdatedAt.IsZero() {
		t.Errorf("timestamps must be set, got %+v", first)
	}
	second := got.Projects[1]
	if second.Name != "proj-b" || second.GroupID != 0 || second.GroupName != "" {
		t.Errorf("second project mismatch, got %+v", second)
	}
	if second.AllowedModelIDs == nil || len(second.AllowedModelIDs) != 0 {
		t.Errorf("allowed_model_ids must be an empty array, got %#v", second.AllowedModelIDs)
	}

	t.Run("ordinary user gets empty array", func(t *testing.T) {
		_, userToken := seedUser(t, store, "plain-2", model.RoleUser, 0, true)
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/projects", userToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if !strings.Contains(string(body), `"projects":[]`) {
			t.Fatalf("body = %s, want empty projects array", body)
		}
	})
}

// TestProjectAdmin_KeyWorkflow 覆盖项目管理员带 project_id 的 Key 全流程：
// 列表/创建/更新/rotate/查 Key 用量；项目白名单约束创建与更新；不带 project_id 时看不到项目 Key。
func TestProjectAdmin_KeyWorkflow(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, 0, true)
	gid := seedGroup(t, store, "team-a", "")
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "pk-m1")
	m2 := seedServiceModelViaAPI(t, srv, adminToken, "pk-m2")
	pid := seedProject(t, store, "proj-a", gid, m1)
	bindProjectAdmins(t, store, pid, pmID)

	// 越出项目白名单的绑定被拒绝。
	status, body := doRequest(t, srv, http.MethodPost, "/api/user/keys?project_id="+itoa(pid), pmToken, map[string]any{
		"name":     "project-key",
		"bindings": []map[string]any{{"service_model_id": m2}},
	})
	assertStatus(t, status, http.StatusBadRequest, body)

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/keys?project_id="+itoa(pid), pmToken, map[string]any{
		"name":     "project-key",
		"bindings": []map[string]any{{"service_model_id": m1}},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[userKeyResp](t, body)
	if created.UserID != pid {
		t.Fatalf("created key owner: want project %d, got %d", pid, created.UserID)
	}
	if created.GroupID != gid {
		t.Fatalf("created key group: want %d, got %d", gid, created.GroupID)
	}
	keyID := created.ID

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys?project_id="+itoa(pid), pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[userKeyListResp](t, body)
	if len(list.Keys) != 1 || list.Keys[0].ID != keyID {
		t.Fatalf("project key list mismatch, got %+v", list.Keys)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys/"+itoa(keyID)+"?project_id="+itoa(pid), pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	// 不带 project_id 时个人工作区看不到项目 Key。
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys/"+itoa(keyID), pmToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)

	status, body = doRequest(t, srv, http.MethodPut, "/api/user/keys/"+itoa(keyID)+"?project_id="+itoa(pid), pmToken, map[string]any{
		"name": "renamed-key",
	})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[userKeyResp](t, body)
	if updated.Name != "renamed-key" {
		t.Fatalf("updated key name = %q, want renamed-key", updated.Name)
	}

	// 更新同样受项目白名单约束。
	status, body = doRequest(t, srv, http.MethodPut, "/api/user/keys/"+itoa(keyID)+"?project_id="+itoa(pid), pmToken, map[string]any{
		"bindings": []map[string]any{{"service_model_id": m2}},
	})
	assertStatus(t, status, http.StatusBadRequest, body)

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/keys/"+itoa(keyID)+"/rotate?project_id="+itoa(pid), pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	rotated := mustDecode[userKeyResp](t, body)
	if rotated.Token == "" {
		t.Fatalf("rotated key must return a new token, got %s", body)
	}

	seedUsage(t, store, pid, keyID, gid, m1, 55, time.Now().UTC())
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys/"+itoa(keyID)+"/usage?project_id="+itoa(pid), pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	usage := mustDecode[keyUsageResp](t, body)
	if usage.KeyID != keyID {
		t.Fatalf("key usage key_id: want %d, got %d", keyID, usage.KeyID)
	}
}

// TestProjectAdmin_QuotaUsageModels 覆盖项目配额、用量（summary/logs/by-model 按项目隔离）
// 与模型候选（按项目白名单）；同时验证个人视图仍按管理员自身账号计算。
func TestProjectAdmin_QuotaUsageModels(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	gid := seedGroup(t, store, "team-a", `[{"mode":"day","limit":1000}]`)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, gid, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "qm-m1")
	m2 := seedServiceModelViaAPI(t, srv, adminToken, "qm-m2")
	pid := seedProject(t, store, "proj-a", gid, m1)
	bindProjectAdmins(t, store, pid, pmID)

	now := time.Now().UTC()
	seedUsage(t, store, pid, 41, gid, m1, 100, now)
	seedUsage(t, store, pmID, 42, gid, m2, 40, now.Add(-time.Minute))

	t.Run("quota scoped to project", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/quota?project_id="+itoa(pid), pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaResp](t, body)
		if got.UserID != pid {
			t.Fatalf("quota user_id: want project %d, got %d", pid, got.UserID)
		}
		if len(got.Usages) != 1 || got.Usages[0].Used != "100" {
			t.Fatalf("project quota usage mismatch: %+v", got.Usages)
		}
	})

	t.Run("personal quota unchanged", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/quota", pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaResp](t, body)
		if got.UserID != pmID {
			t.Fatalf("personal quota user_id: want %d, got %d", pmID, got.UserID)
		}
		if len(got.Usages) != 1 || got.Usages[0].Used != "40" {
			t.Fatalf("personal quota usage mismatch: %+v", got.Usages)
		}
	})

	t.Run("logs scoped to project", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/logs?project_id="+itoa(pid), pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageLogsResp](t, body)
		if got.Total != 1 || len(got.Logs) != 1 || got.Logs[0].UserID != pid {
			t.Fatalf("project logs mismatch: total=%d logs=%+v", got.Total, got.Logs)
		}
	})

	t.Run("summary grouped by user reflects project only", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/summary?project_id="+itoa(pid)+"&group_by=user", pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageSummaryResp](t, body)
		var total int64
		for _, row := range got.Rows {
			if row.UserID != pid {
				t.Errorf("summary row user_id = %d, want project %d", row.UserID, pid)
			}
			total += row.TotalTokens
		}
		if total != 100 {
			t.Fatalf("project summary total: want 100, got %d (rows %+v)", total, got.Rows)
		}
	})

	t.Run("by-model scoped to project", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/by-model?project_id="+itoa(pid), pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageSummaryResp](t, body)
		if len(got.Rows) != 1 {
			t.Fatalf("by-model rows = %+v, want only the project's model", got.Rows)
		}
		if row := got.Rows[0]; row.ProviderModelID != m1 || row.TotalTokens != 100 {
			t.Fatalf("by-model row = %+v, want model %d with 100 tokens (personal model %d excluded)", row, m1, m2)
		}
	})

	t.Run("models scoped to project allowlist", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/models?project_id="+itoa(pid), pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[projectModelsResp](t, body)
		if len(got.ServiceModels) != 1 || got.ServiceModels[0].ID != m1 {
			t.Fatalf("project models = %+v, want only model %d", got.ServiceModels, m1)
		}

		status, body = doRequest(t, srv, http.MethodGet, "/api/user/models", pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		personal := mustDecode[projectModelsResp](t, body)
		if len(personal.ServiceModels) != 2 {
			t.Fatalf("personal models = %+v, want both models", personal.ServiceModels)
		}
	})
}

// TestProjectTarget_ResolutionErrors 覆盖目标解析的拒绝路径：
// 普通用户带 project_id → 403；未绑定/已删除/非项目 → 404；非法 project_id → 400；
// 解绑或角色改回 user 后下一次请求立即失效；非 admin 的 user_id 参数仍被忽略。
func TestProjectTarget_ResolutionErrors(t *testing.T) {
	srv, store := newTestServer(t)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, 0, true)
	plainID, plainToken := seedUser(t, store, "plain", model.RoleUser, 0, true)
	pid := seedProject(t, store, "proj-a", 0)
	unbound := seedProject(t, store, "proj-b", 0)
	bindProjectAdmins(t, store, pid, pmID)

	t.Run("ordinary user with project_id is forbidden", func(t *testing.T) {
		for _, path := range []string{
			"/api/user/quota?project_id=" + itoa(pid),
			"/api/user/keys?project_id=" + itoa(pid),
			"/api/user/models?project_id=" + itoa(pid),
		} {
			status, body := doRequest(t, srv, http.MethodGet, path, plainToken, nil)
			if status != http.StatusForbidden {
				t.Fatalf("%s: want 403, got %d, response: %s", path, status, body)
			}
		}
	})

	t.Run("project admin with unbound project is 404", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/keys?project_id="+itoa(unbound), pmToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
	})

	t.Run("invalid project_id is 400", func(t *testing.T) {
		for _, raw := range []string{"abc", "0", "-1", "2.5"} {
			status, body := doRequest(t, srv, http.MethodGet, "/api/user/keys?project_id="+raw, pmToken, nil)
			if status != http.StatusBadRequest {
				t.Fatalf("project_id=%s: want 400, got %d, response: %s", raw, status, body)
			}
		}
	})

	t.Run("unbind takes effect immediately", func(t *testing.T) {
		bindProjectAdmins(t, store, pid)
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/keys?project_id="+itoa(pid), pmToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
		bindProjectAdmins(t, store, pid, pmID)
	})

	t.Run("user_id still ignored for non-admin", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/quota?user_id="+itoa(pmID), plainToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaResp](t, body)
		if got.UserID != plainID {
			t.Fatalf("non-admin user_id must be ignored: want %d, got %d", plainID, got.UserID)
		}

		status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys?project_id="+itoa(pid)+"&user_id="+itoa(plainID), pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if list := mustDecode[userKeyListResp](t, body); len(list.Keys) != 0 {
			t.Fatalf("project scope must ignore user_id, got keys %+v", list.Keys)
		}
	})

	t.Run("role reverted to user is forbidden immediately", func(t *testing.T) {
		if _, err := store.UpdateUser(context.Background(), pmID, map[string]any{"role": model.RoleUser}); err != nil {
			t.Fatalf("revert role: %v", err)
		}
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/keys?project_id="+itoa(pid), pmToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
	})
}

// TestProjectAdmin_PersonalWorkspaceUnchanged 覆盖不带 project_id 时项目管理员的个人 Key/配额行为不变。
func TestProjectAdmin_PersonalWorkspaceUnchanged(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	gid := seedGroup(t, store, "team-a", `[{"mode":"day","limit":1000}]`)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, gid, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "pm-m1")
	pid := seedProject(t, store, "proj-a", gid)
	bindProjectAdmins(t, store, pid, pmID)

	personalKey := seedAdminKeyForUser(t, srv, adminToken, pmID, m1)

	status, body := doRequest(t, srv, http.MethodPost, "/api/user/keys?project_id="+itoa(pid), pmToken, map[string]any{
		"name":     "project-key",
		"bindings": []map[string]any{{"service_model_id": m1}},
	})
	assertStatus(t, status, http.StatusCreated, body)

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/keys", pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[userKeyListResp](t, body)
	if len(list.Keys) != 1 || list.Keys[0].ID != personalKey.ID {
		t.Fatalf("personal key list mismatch, got %+v", list.Keys)
	}

	now := time.Now().UTC()
	seedUsage(t, store, pmID, personalKey.ID, gid, m1, 40, now)
	seedUsage(t, store, pid, 99, gid, m1, 100, now)

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/quota", pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[quotaResp](t, body)
	if got.UserID != pmID {
		t.Fatalf("personal quota user_id: want %d, got %d", pmID, got.UserID)
	}
	if len(got.Usages) != 1 || got.Usages[0].Used != "40" {
		t.Fatalf("personal quota usage mismatch: %+v", got.Usages)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/usage/logs", pmToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	logs := mustDecode[usageLogsResp](t, body)
	if logs.Total != 1 || len(logs.Logs) != 1 || logs.Logs[0].UserID != pmID {
		t.Fatalf("personal logs mismatch: %+v", logs)
	}
}

// TestProjectTarget_ResolutionStoreFailureIs500 回归：项目目标解析期间的存储故障必须返回
// 500 通用文案，而不是被误判成 400 客户端错误并泄漏内部错误信息。
func TestProjectTarget_ResolutionStoreFailureIs500(t *testing.T) {
	srv, store, dbPath := newTestServerAt(t)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, 0, true)
	pid := seedProject(t, store, "proj-a", 0)
	bindProjectAdmins(t, store, pid, pmID)

	// 只删除绑定表：鉴权（users）仍正常，解析项目绑定时查询失败。
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("DROP TABLE user_project_admins"); err != nil {
		t.Fatalf("drop binding table: %v", err)
	}

	for _, path := range []string{
		"/api/user/usage/logs?project_id=" + itoa(pid),
		"/api/user/usage/summary?project_id=" + itoa(pid),
		"/api/user/usage/by-model?project_id=" + itoa(pid),
	} {
		status, body := doRequest(t, srv, http.MethodGet, path, pmToken, nil)
		if status != http.StatusInternalServerError {
			t.Fatalf("%s: want 500, got %d, response: %s", path, status, body)
		}
		if !strings.Contains(string(body), "internal server error") {
			t.Fatalf("%s: want generic internal error body, got %s", path, body)
		}
		for _, leak := range []string{"user_project_admins", "list admin projects", "no such table", "sql:"} {
			if strings.Contains(string(body), leak) {
				t.Fatalf("%s: response leaked internal detail %q: %s", path, leak, body)
			}
		}
	}
}

// TestProjectAdmin_AuthorizationBoundaries 覆盖项目管理员的安全边界：
// 绑定项目 A 的管理员访问项目 B 或他人的 Key 一律 404；admin/group_admin 带 project_id 一律 403；
// 非 project_admin 的 GET /api/user/projects 一律返回空数组。
func TestProjectAdmin_AuthorizationBoundaries(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	_, groupAdminToken := seedUser(t, store, "lead", model.RoleGroupAdmin, 0, true)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, 0, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "boundary-m1")
	projectA := seedProject(t, store, "proj-a", 0, m1)
	projectB := seedProject(t, store, "proj-b", 0, m1)
	otherID, _ := seedUser(t, store, "other", model.RoleUser, 0, true)
	bindProjectAdmins(t, store, projectA, pmID)

	keyB := seedAdminKeyForUser(t, srv, adminToken, projectB, m1)
	keyOther := seedAdminKeyForUser(t, srv, adminToken, otherID, m1)

	t.Run("bound admin gets 404 for foreign keys", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			keyID uint
		}{
			{name: "project B key", keyID: keyB.ID},
			{name: "other user key", keyID: keyOther.ID},
		} {
			base := "/api/user/keys/" + itoa(tc.keyID)
			for _, req := range []struct {
				method string
				path   string
				body   any
			}{
				{http.MethodGet, base + "?project_id=" + itoa(projectA), nil},
				{http.MethodPut, base + "?project_id=" + itoa(projectA), map[string]any{"name": "stolen"}},
				{http.MethodPost, base + "/rotate?project_id=" + itoa(projectA), nil},
				{http.MethodGet, base + "/usage?project_id=" + itoa(projectA), nil},
			} {
				status, body := doRequest(t, srv, req.method, req.path, pmToken, req.body)
				if status != http.StatusNotFound {
					t.Errorf("%s %s %s: want 404, got %d, response: %s", tc.name, req.method, req.path, status, body)
				}
			}
		}
	})

	t.Run("admin and group admin with project_id are 403", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			token string
		}{
			{name: "admin", token: adminToken},
			{name: "group_admin", token: groupAdminToken},
		} {
			for _, path := range []string{
				"/api/user/keys?project_id=" + itoa(projectA),
				"/api/user/quota?project_id=" + itoa(projectA),
				"/api/user/models?project_id=" + itoa(projectA),
			} {
				status, body := doRequest(t, srv, http.MethodGet, path, tc.token, nil)
				if status != http.StatusForbidden {
					t.Fatalf("%s %s: want 403, got %d, response: %s", tc.name, path, status, body)
				}
			}
		}
	})

	t.Run("non project_admin gets empty projects array", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			token string
		}{
			{name: "admin", token: adminToken},
			{name: "group_admin", token: groupAdminToken},
		} {
			status, body := doRequest(t, srv, http.MethodGet, "/api/user/projects", tc.token, nil)
			assertStatus(t, status, http.StatusOK, body)
			if !strings.Contains(string(body), `"projects":[]`) {
				t.Fatalf("%s: body = %s, want empty projects array", tc.name, body)
			}
		}
	})
}
