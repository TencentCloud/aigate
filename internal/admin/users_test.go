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
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/auth"
	"aigate/internal/model"
)

// TestCreateUser_Roles 覆盖创建不返回 token、角色默认与显式取值、非法角色 400。
func TestCreateUser_Roles(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	t.Run("default role is user and no token is returned", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "alice",
			"email":    "alice@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		got := mustDecode[userResp](t, body)
		if got.ID == 0 {
			t.Fatalf("create response missing id, body: %s", body)
		}
		if got.Role != model.RoleUser {
			t.Errorf("default role want %q, got %q", model.RoleUser, got.Role)
		}
		if !got.Enabled {
			t.Error("enabled default want true")
		}
		if bytes.Contains(body, []byte(`"token"`)) || bytes.Contains(body, []byte("api_token_prefix")) {
			t.Errorf("create response must not contain token fields, body: %s", body)
		}
	})

	t.Run("explicit admin creation", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "carol",
			"role":     model.RoleAdmin,
			"email":    "carol@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		if got := mustDecode[userResp](t, body); got.Role != model.RoleAdmin {
			t.Errorf("role want %q, got %q", model.RoleAdmin, got.Role)
		}
	})

	t.Run("explicitly disabled", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "dave",
			"role":     model.RoleUser,
			"enabled":  false,
			"email":    "dave@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		if got := mustDecode[userResp](t, body); got.Enabled {
			t.Error("enabled want false")
		}
	})

	t.Run("invalid role 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "eve",
			"role":     "root",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})
}

// TestListUsers_NoTokenHash 覆盖列表包装体且响应不含 token 哈希。
func TestListUsers_NoTokenHash(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedUser(t, store, "alice", model.RoleUser, true)
	projID := seedProject(t, store, "hidden-project")

	status, body := doRequest(t, srv, http.MethodGet, "/admin/users", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if bytes.Contains(body, []byte("api_token_hash")) {
		t.Errorf("user list should not contain api_token_hash field, body: %s", body)
	}
	if bytes.Contains(body, []byte("api_token_prefix")) {
		t.Errorf("user list should not contain api_token_prefix field, body: %s", body)
	}
	list := mustDecode[userListResp](t, body)
	if len(list.Users) != 2 {
		t.Fatalf("user list want 2 entries (including admin), got %d", len(list.Users))
	}
	for _, u := range list.Users {
		if u.ID == projID || u.Type != model.UserTypeUser {
			t.Errorf("user list should exclude project rows, got %+v", u)
		}
	}
}

// TestUpdateUser_PartialAndRoleValidation 覆盖局部更新与角色校验。
func TestUpdateUser_PartialAndRoleValidation(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "alice",
		"role":     model.RoleUser,
		"email":    "alice-update@example.com",
		"password": "secret123",
	})
	assertStatus(t, status, http.StatusCreated, body)
	id := mustDecode[userResp](t, body).ID

	t.Run("rename and promote", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"username": "alice-renamed",
			"role":     model.RoleAdmin,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[userResp](t, body)
		if got.Username != "alice-renamed" || got.Role != model.RoleAdmin {
			t.Errorf("update result mismatch: %+v", got)
		}
	})

	t.Run("invalid role 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"role": "root",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("zero value enabled=false can be written", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"enabled": false,
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[userResp](t, body); got.Enabled {
			t.Error("enabled want false")
		}
	})

	t.Run("unknown id 404", func(t *testing.T) {
		status, body := doRequest(
			t,
			srv,
			http.MethodPut,
			"/admin/users/999999",
			adminToken,
			map[string]any{"username": "nope"},
		)
		assertStatus(t, status, http.StatusNotFound, body)
	})
}

// TestUserRotateRouteRemoved 断言管理端不再提供用户 token 轮换接口，原 token 保持不变。
func TestUserRotateRouteRemoved(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	targetID, oldToken := seedUser(t, store, "alice", model.RoleUser, true)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users/"+itoa(targetID)+"/rotate", adminToken, nil)
	if status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		t.Fatalf("rotate route should be gone (404/405), got %d, body: %s", status, body)
	}
	if _, err := store.GetUserByTokenHash(context.Background(), model.HashToken(oldToken)); err != nil {
		t.Errorf("existing token should remain valid, got err=%v", err)
	}
}

// TestDeleteUser_CascadesKeys 覆盖删除用户级联清理其名下密钥，并返回 404 于重复删除。
func TestDeleteUser_CascadesKeys(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ownerID, _ := seedUser(t, store, "victim", model.RoleUser, true)
	upstreamID := createModel(t, srv, adminToken, "gpt-cascade-user", model.ModelTypeOpenAI)
	svc := createServiceModel(t, srv, adminToken, "Downstream-User", upstreamID)
	created := createKey(t, srv, adminToken, ownerID, []map[string]any{
		{"service_model_id": svc.ID},
	})

	status, body := doRequest(t, srv, http.MethodDelete, "/admin/users/"+itoa(ownerID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if !mustDecode[okResp](t, body).OK {
		t.Errorf("delete response want ok=true, body: %s", body)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/keys/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if _, err := store.GetAPIKeyByID(context.Background(), created.ID); !model.IsNotFound(err) {
		t.Errorf("key should not exist after cascade delete, got err=%v", err)
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/users/"+itoa(ownerID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestUser_LastEnabledAdminGuard 覆盖「最后一个启用中的管理员」保护：
// 删除 / 降级 / 禁用都会被 409 拒绝；存在第二个启用管理员时放行。
func TestUser_LastEnabledAdminGuard(t *testing.T) {
	srv, store := newTestServer(t)
	adminID, adminToken := seedAdmin(t, store)

	t.Run("demote last admin rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, fmt.Sprintf("/admin/users/%d", adminID), adminToken,
			map[string]any{"role": model.RoleUser})
		assertStatus(t, status, http.StatusConflict, body)
		if got := decodeError(t, body); !strings.Contains(got.Error.Message, "last enabled admin") {
			t.Fatalf("error message = %q, want last-enabled-admin hint", got.Error.Message)
		}
	})

	t.Run("disable last admin rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, fmt.Sprintf("/admin/users/%d", adminID), adminToken,
			map[string]any{"enabled": false})
		assertStatus(t, status, http.StatusConflict, body)
	})

	t.Run("delete last admin rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodDelete, fmt.Sprintf("/admin/users/%d", adminID), adminToken, nil)
		assertStatus(t, status, http.StatusConflict, body)
	})

	t.Run("with a second enabled admin operations are allowed", func(t *testing.T) {
		secondID, secondToken := seedUser(t, store, "admin2", model.RoleAdmin, true)
		// 降级第一个管理员：现在允许（还剩 admin2）。此后原 token 已不是管理员。
		status, body := doRequest(t, srv, http.MethodPut, fmt.Sprintf("/admin/users/%d", adminID), adminToken,
			map[string]any{"role": model.RoleUser})
		assertStatus(t, status, http.StatusOK, body)
		// 删除第二个（仍是最后一个启用管理员）→ 拒绝；先创建第三个再删除第二个 → 允许。
		status, body = doRequest(t, srv, http.MethodDelete, fmt.Sprintf("/admin/users/%d", secondID), secondToken, nil)
		assertStatus(t, status, http.StatusConflict, body)
		seedUser(t, store, "admin3", model.RoleAdmin, true)
		status, body = doRequest(t, srv, http.MethodDelete, fmt.Sprintf("/admin/users/%d", secondID), secondToken, nil)
		assertStatus(t, status, http.StatusOK, body)
	})
}

// TestCreateUser_TypeAndHierarchyBudgets 覆盖 type 默认/显式值、project 不发放明文 token、
// token_quota_rules 的规范化校验与三个限流/并发字段。
func TestCreateUser_TypeAndHierarchyBudgets(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	t.Run("default type is user", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "alice",
			"email":    "alice-type@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		got := mustDecode[userResp](t, body)
		if got.Type != model.UserTypeUser {
			t.Errorf("default type want %q, got %q", model.UserTypeUser, got.Type)
		}
		if got.TokenQuotaRules != "" {
			t.Errorf("default token_quota_rules want empty, got %q", got.TokenQuotaRules)
		}
		if got.RPMLimit != 0 || got.TPMLimit != 0 || got.MaxParallelRequests != 0 {
			t.Errorf("default limits want 0/0/0, got (%d, %d, %d)",
				got.RPMLimit, got.TPMLimit, got.MaxParallelRequests)
		}
	})

	t.Run("type=project rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "proj-a",
			"type":     model.UserTypeProject,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "type must be user" {
			t.Errorf("error message = %q, want %q", msg, "type must be user")
		}
	})

	t.Run("invalid type 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "bob",
			"type":     "team",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("token_quota_rules normalized", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username":              "carol",
			"token_quota_rules":     `[{"limit":10,"mode":"day"}]`,
			"rpm_limit":             5,
			"tpm_limit":             500,
			"max_parallel_requests": 2,
			"email":                 "carol-type@example.com",
			"password":              "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		got := mustDecode[userResp](t, body)
		if got.TokenQuotaRules != `[{"mode":"day","limit":10}]` {
			t.Errorf("token_quota_rules want normalized %q, got %q", `[{"mode":"day","limit":10}]`, got.TokenQuotaRules)
		}
		if got.RPMLimit != 5 || got.TPMLimit != 500 || got.MaxParallelRequests != 2 {
			t.Errorf("limits want (5, 500, 2), got (%d, %d, %d)",
				got.RPMLimit, got.TPMLimit, got.MaxParallelRequests)
		}
	})

	t.Run("empty token_quota_rules stays unset", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username":          "dave",
			"token_quota_rules": "",
			"email":             "dave-empty@example.com",
			"password":          "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		if got := mustDecode[userResp](t, body); got.TokenQuotaRules != "" {
			t.Errorf("empty rules want empty, got %q", got.TokenQuotaRules)
		}
	})

	for _, raw := range []string{
		"not-json",
		"{}",
		"null",
		`[{"mode":"day","limit":1},{"mode":"day","limit":2}]`,
		`[{"mode":"week","limit":1}]`,
	} {
		t.Run("invalid token_quota_rules "+raw, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
				"username":          "bad-rules",
				"token_quota_rules": raw,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
		})
	}

	for _, field := range []string{"rpm_limit", "tpm_limit", "max_parallel_requests"} {
		t.Run("create negative "+field, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
				"username": "neg-" + field,
				field:      -1,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, field) {
				t.Errorf("error = %q, want containing %q", msg, field)
			}
		})
	}
}

// TestUpdateUser_HierarchyBudgetsAndTypeImmutable 覆盖更新写入配额/限流字段，且 type 不可通过更新改变。
func TestUpdateUser_HierarchyBudgetsAndTypeImmutable(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "alice",
		"email":    "alice-budget@example.com",
		"password": "secret123",
	})
	assertStatus(t, status, http.StatusCreated, body)
	id := mustDecode[userResp](t, body).ID

	t.Run("type cannot be changed from user to project", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"type":                  model.UserTypeProject,
			"token_quota_rules":     `[{"limit":50,"mode":"month"}]`,
			"rpm_limit":             7,
			"tpm_limit":             700,
			"max_parallel_requests": 3,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[userResp](t, body)
		if got.Type != model.UserTypeUser {
			t.Errorf("type should stay %q after update, got %q", model.UserTypeUser, got.Type)
		}
		if got.TokenQuotaRules != `[{"mode":"month","limit":50}]` {
			t.Errorf("token_quota_rules want normalized rule, got %q", got.TokenQuotaRules)
		}
		if got.RPMLimit != 7 || got.TPMLimit != 700 || got.MaxParallelRequests != 3 {
			t.Errorf("limits want (7, 700, 3), got (%d, %d, %d)",
				got.RPMLimit, got.TPMLimit, got.MaxParallelRequests)
		}
	})

	t.Run("project rows are not reachable through the user API", func(t *testing.T) {
		proj := createProjectAPI(t, srv, adminToken, "proj")

		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(proj.ID), adminToken, map[string]any{
			"username": "hijacked",
		})
		assertStatus(t, status, http.StatusNotFound, body)
		if msg := decodeError(t, body).Error.Message; msg != "user not found" {
			t.Errorf("PUT project row via user API message = %q, want %q", msg, "user not found")
		}

		status, body = doRequest(t, srv, http.MethodDelete, "/admin/users/"+itoa(proj.ID), adminToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
		if msg := decodeError(t, body).Error.Message; msg != "user not found" {
			t.Errorf("DELETE project row via user API message = %q, want %q", msg, "user not found")
		}

		status, body = doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		kept := mustDecode[projectListResp](t, body).Projects
		if len(kept) != 1 || kept[0].ID != proj.ID || kept[0].Name != "proj" {
			t.Errorf("project row should stay intact, got %+v", kept)
		}
	})

	t.Run("list echoes type and limits", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/users", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		found := false
		for _, u := range mustDecode[userListResp](t, body).Users {
			if u.ID == id {
				found = true
				if u.Type != model.UserTypeUser || u.RPMLimit != 7 || u.TPMLimit != 700 ||
					u.MaxParallelRequests != 3 {
					t.Errorf("list user mismatch: %+v", u)
				}
			}
		}
		if !found {
			t.Error("list missing updated user")
		}
	})

	t.Run("empty token_quota_rules clears", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"token_quota_rules": "",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[userResp](t, body); got.TokenQuotaRules != "" {
			t.Errorf("token_quota_rules after clear want empty, got %q", got.TokenQuotaRules)
		}
	})

	for _, field := range []string{"rpm_limit", "tpm_limit", "max_parallel_requests"} {
		t.Run("update negative "+field, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
				field: -1,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, field) {
				t.Errorf("error = %q, want containing %q", msg, field)
			}
		})
	}

	t.Run("invalid token_quota_rules update 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"token_quota_rules": "not-json",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})
}

// TestUser_ProjectCannotBeAdmin 断言用户接口不能创建 project 行，普通用户仍可提升为 admin。
func TestUser_ProjectCannotBeAdmin(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	t.Run("user API cannot create project", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "proj-admin",
			"type":     model.UserTypeProject,
			"role":     model.RoleAdmin,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if got := decodeError(t, body).Error.Message; got != "type must be user" {
			t.Errorf("error message = %q, want %q", got, "type must be user")
		}

		status, body = doRequest(t, srv, http.MethodGet, "/admin/users", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		for _, u := range mustDecode[userListResp](t, body).Users {
			if u.Username == "proj-admin" {
				t.Errorf("rejected project admin should not be persisted, got %+v", u)
			}
		}
	})

	t.Run("regular user can be promoted to admin", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "promote-me",
			"email":    "promote-me@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		id := mustDecode[userResp](t, body).ID

		status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"role": model.RoleAdmin,
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[userResp](t, body); got.Role != model.RoleAdmin {
			t.Errorf("role after promote want %q, got %q", model.RoleAdmin, got.Role)
		}
	})
}

// seedUserSession 直接经 model 层写入一条登录会话，返回 token 哈希（用于断言删除）。
func seedUserSession(t *testing.T, store *model.Store, userID uint) string {
	t.Helper()
	tokenHash := fmt.Sprintf("session-%d-%d", userID, time.Now().UnixNano())
	if err := store.CreateUserSession(context.Background(), &model.UserSession{
		UserID:    userID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("create user session: %v", err)
	}
	return tokenHash
}

// userSessionExists 直接经 model 层断言会话是否仍存在。
func userSessionExists(t *testing.T, store *model.Store, tokenHash string) bool {
	t.Helper()
	if _, err := store.GetUserSessionByTokenHash(context.Background(), tokenHash); err != nil {
		if model.IsNotFound(err) {
			return false
		}
		t.Fatalf("lookup user session: %v", err)
	}
	return true
}

// TestCreateUser_DuplicateUsername 校验活跃普通用户用户名（大小写不敏感）不可重复。
func TestCreateUser_DuplicateUsername(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "alice",
		"email":    "alice@example.com",
		"password": "secret123",
	})
	assertStatus(t, status, http.StatusCreated, body)

	for _, username := range []string{"alice", "Alice", " alice "} {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": username,
			"email":    "new@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusConflict, body)
		if msg := decodeError(t, body).Error.Message; msg != "username already exists" {
			t.Errorf("error message = %q, want username already exists", msg)
		}
	}

	// 项目与普通用户分属不同命名空间，允许同名。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]string{"name": "alice"})
	assertStatus(t, status, http.StatusCreated, body)
}

// TestUpdateUser_DuplicateUsername 校验改名时同样拒绝与其它活跃普通用户重名。
func TestUpdateUser_DuplicateUsername(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	aliceID, _ := seedUser(t, store, "alice", model.RoleUser, true)
	bobID, _ := seedUser(t, store, "bob", model.RoleUser, true)

	status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(bobID), adminToken, map[string]any{
		"username": "ALICE",
	})
	assertStatus(t, status, http.StatusConflict, body)
	if msg := decodeError(t, body).Error.Message; msg != "username already exists" {
		t.Errorf("error message = %q, want username already exists", msg)
	}

	// 改成自己的用户名（大小写变化）允许通过。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(aliceID), adminToken, map[string]any{
		"username": "ALICE",
	})
	assertStatus(t, status, http.StatusOK, body)
}

// TestUserDisplayName 校验显示名在创建、列表、更新与清空中的往返。
func TestUserDisplayName(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username":     "alice",
		"display_name": " Alice Wang ",
		"email":        "alice@example.com",
		"password":     "secret123",
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[userResp](t, body)
	if created.ID == 0 || created.DisplayName != "Alice Wang" {
		t.Fatalf("create response = %+v, want trimmed display_name", created)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/users", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[userListResp](t, body)
	found := false
	for _, u := range list.Users {
		if u.ID == created.ID {
			found = true
			if u.DisplayName != "Alice Wang" {
				t.Errorf("list display_name = %q, want Alice Wang", u.DisplayName)
			}
		}
	}
	if !found {
		t.Fatalf("created user %d missing from list", created.ID)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(created.ID), adminToken, map[string]any{
		"display_name": "  ",
	})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[userResp](t, body); got.DisplayName != "" {
		t.Errorf("cleared display_name = %q, want empty", got.DisplayName)
	}
	u, err := store.GetUserByID(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.DisplayName != "" {
		t.Errorf("stored display_name = %q, want empty", u.DisplayName)
	}
}

// TestCreateUser_Credentials 覆盖创建用户时的邮箱/密码组合校验、规范化、哈希入库与响应脱敏。
func TestCreateUser_Credentials(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "alice",
		"email":    " Alice@Example.COM ",
		"password": "secret123",
	})
	assertStatus(t, status, http.StatusCreated, body)
	got := mustDecode[userResp](t, body)
	if got.Email != "alice@example.com" {
		t.Errorf("email = %q, want %q", got.Email, "alice@example.com")
	}
	if !got.HasPassword {
		t.Error("has_password want true")
	}
	if bytes.Contains(body, []byte(`"token"`)) || bytes.Contains(body, []byte("api_token_prefix")) {
		t.Errorf("create response must not contain token fields, body: %s", body)
	}
	if bytes.Contains(body, []byte("secret123")) {
		t.Errorf("response must not contain plaintext password, body: %s", body)
	}
	u, err := store.GetUserByID(context.Background(), got.ID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.Email == nil || *u.Email != "alice@example.com" {
		t.Fatalf("stored email = %v, want alice@example.com", u.Email)
	}
	if u.PasswordHash == "" || u.PasswordHash == "secret123" {
		t.Fatal("stored password hash should be set and differ from plaintext")
	}
	if !auth.VerifyPassword(u.PasswordHash, "secret123") {
		t.Error("stored password hash should verify against the plaintext")
	}
	if bytes.Contains(body, []byte(u.PasswordHash)) {
		t.Error("response must not contain password hash")
	}

	t.Run("duplicate email 409", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "alice2",
			"email":    "ALICE@example.com",
			"password": "secret456",
		})
		assertStatus(t, status, http.StatusConflict, body)
		if msg := decodeError(t, body).Error.Message; msg != "email already exists" {
			t.Errorf("error message = %q, want %q", msg, "email already exists")
		}
	})

	invalid := []struct {
		name    string
		payload map[string]any
		msg     string
	}{
		{
			name:    "invalid email",
			payload: map[string]any{"username": "bob", "email": "not-an-email", "password": "secret123"},
			msg:     "invalid email",
		},
		{
			name:    "too short password",
			payload: map[string]any{"username": "bob", "email": "bob@example.com", "password": "short"},
			msg:     "password must be 8-128 bytes",
		},
		{
			name:    "email without password",
			payload: map[string]any{"username": "bob", "email": "bob@example.com"},
			msg:     "email and password must be provided together",
		},
		{
			name:    "password without email",
			payload: map[string]any{"username": "bob", "password": "secret123"},
			msg:     "email and password must be provided together",
		},
		{
			name:    "no email and no password",
			payload: map[string]any{"username": "bob"},
			msg:     "email and password must be provided together",
		},
		{
			name:    "empty email and password",
			payload: map[string]any{"username": "bob", "email": "", "password": ""},
			msg:     "email and password must be provided together",
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, tc.payload)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != tc.msg {
				t.Errorf("error message = %q, want %q", msg, tc.msg)
			}
		})
	}
}

// TestUpdateUser_Credentials 覆盖设置/修改邮箱密码、会话失效与局部更新组合规则。
func TestUpdateUser_Credentials(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ctx := context.Background()

	id, _ := seedUser(t, store, "legacy", model.RoleUser, true)

	t.Run("legacy account requires email and password together", func(t *testing.T) {
		for _, payload := range []map[string]any{
			{"email": "legacy@example.com"},
			{"password": "secret123"},
		} {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, payload)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != "email and password must be provided together" {
				t.Errorf("error message = %q, want %q", msg, "email and password must be provided together")
			}
		}
	})

	t.Run("set both email and password deletes existing sessions", func(t *testing.T) {
		sessions := []string{seedUserSession(t, store, id), seedUserSession(t, store, id)}
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"email":    " Legacy@Example.COM ",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[userResp](t, body)
		if got.Email != "legacy@example.com" || !got.HasPassword {
			t.Errorf("update result = %+v, want email legacy@example.com and has_password true", got)
		}
		for _, tokenHash := range sessions {
			if userSessionExists(t, store, tokenHash) {
				t.Errorf("session %s should be deleted after password change", tokenHash)
			}
		}
		u, err := store.GetUserByID(ctx, id)
		if err != nil {
			t.Fatalf("get user: %v", err)
		}
		if !auth.VerifyPassword(u.PasswordHash, "secret123") {
			t.Error("stored password hash should verify against the new plaintext")
		}
	})

	t.Run("change email only keeps sessions and allows same email", func(t *testing.T) {
		kept := seedUserSession(t, store, id)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"email": "changed@example.com",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[userResp](t, body); got.Email != "changed@example.com" || !got.HasPassword {
			t.Errorf("update result = %+v", got)
		}
		if !userSessionExists(t, store, kept) {
			t.Error("email-only update should not delete sessions")
		}
		status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"email": "changed@example.com",
		})
		assertStatus(t, status, http.StatusOK, body)
	})

	t.Run("change password only deletes sessions", func(t *testing.T) {
		kept := seedUserSession(t, store, id)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"password": "secret456",
		})
		assertStatus(t, status, http.StatusOK, body)
		if userSessionExists(t, store, kept) {
			t.Error("password change should delete sessions")
		}
		u, err := store.GetUserByID(ctx, id)
		if err != nil {
			t.Fatalf("get user: %v", err)
		}
		if !auth.VerifyPassword(u.PasswordHash, "secret456") {
			t.Error("stored password hash should verify against the new plaintext")
		}
	})

	t.Run("unchanged enabled keeps sessions", func(t *testing.T) {
		kept := seedUserSession(t, store, id)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"enabled": true,
		})
		assertStatus(t, status, http.StatusOK, body)
		if !userSessionExists(t, store, kept) {
			t.Error("enabled=true on an enabled account should not delete sessions")
		}
	})

	t.Run("disable deletes sessions", func(t *testing.T) {
		kept := seedUserSession(t, store, id)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"enabled": false,
		})
		assertStatus(t, status, http.StatusOK, body)
		if userSessionExists(t, store, kept) {
			t.Error("disabling account should delete sessions")
		}
	})

	t.Run("duplicate email rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username": "other",
			"email":    "other@example.com",
			"password": "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)
		status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
			"email": "other@example.com",
		})
		assertStatus(t, status, http.StatusConflict, body)
		if msg := decodeError(t, body).Error.Message; msg != "email already exists" {
			t.Errorf("error message = %q, want %q", msg, "email already exists")
		}
	})
}

// TestUserCredentialAuditRedaction 断言审计记录只出现密码变更标记，不含明文密码或哈希。
func TestUserCredentialAuditRedaction(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "audit",
		"email":    "audit-legacy@example.com",
		"password": "old-password",
	})
	assertStatus(t, status, http.StatusCreated, body)
	id := mustDecode[userResp](t, body).ID

	const newPassword = "audit-secret-123"
	status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(id), adminToken, map[string]any{
		"email":    "audit@example.com",
		"password": newPassword,
	})
	assertStatus(t, status, http.StatusOK, body)

	u, err := store.GetUserByID(context.Background(), id)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if bytes.Contains(body, []byte(newPassword)) || bytes.Contains(body, []byte(u.PasswordHash)) {
		t.Error("update response must not contain plaintext password or hash")
	}

	status, auditBody := doRequest(t, srv, http.MethodGet,
		"/admin/audit-logs?action=update&resource_type=user&resource_id="+itoa(id), adminToken, nil)
	assertStatus(t, status, http.StatusOK, auditBody)
	if bytes.Contains(auditBody, []byte(newPassword)) {
		t.Errorf("audit changes_json must not contain plaintext password, body: %s", auditBody)
	}
	if bytes.Contains(auditBody, []byte(u.PasswordHash)) {
		t.Errorf("audit changes_json must not contain password hash, body: %s", auditBody)
	}

	list := mustDecode[auditLogListResp](t, auditBody)
	foundPasswordChanged, foundEmail, foundPasswordField := false, false, false
	for _, log := range list.Logs {
		if log.Action != "update" || log.ResourceType != "user" || log.ResourceID != id {
			continue
		}
		for _, change := range log.Changes {
			field, _ := change["field"].(string)
			switch field {
			case "password_changed":
				foundPasswordChanged = true
				if change["after"] != true {
					t.Errorf("password_changed after = %v, want true", change["after"])
				}
			case "email":
				foundEmail = true
				if change["after"] != "audit@example.com" {
					t.Errorf("email audit after = %v, want audit@example.com", change["after"])
				}
			case "password", "password_hash":
				foundPasswordField = true
			}
		}
	}
	if !foundPasswordChanged {
		t.Error("audit record should mark password_changed")
	}
	if !foundEmail {
		t.Error("audit record should include email change")
	}
	if foundPasswordField {
		t.Error("audit record must not include password or password_hash fields")
	}
}
