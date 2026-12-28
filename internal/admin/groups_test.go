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
	"strings"
	"testing"

	"aigate/internal/model"
)

// createGroup 经管理面创建分组并返回创建响应。
func createGroup(t *testing.T, srv *httptest.Server, adminToken, name string, rules any) groupResp {
	t.Helper()
	body := map[string]any{"name": name}
	if rules != nil {
		body["token_quota_rules"] = rules
	}
	status, raw := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, body)
	assertStatus(t, status, http.StatusCreated, raw)
	return mustDecode[groupResp](t, raw)
}

// TestCreateGroup_QuotaRulesSemantics 覆盖组策略写入语义：
// 省略/空串 = 未配置（回退全局默认）；"[]" = 显式不限；合法规则经校验规范化后落库；非法 → 400。
func TestCreateGroup_QuotaRulesSemantics(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	cases := []struct {
		name     string
		rules    any
		wantCode int
		wantRule string
	}{
		{name: "omitted rules means unconfigured", rules: nil, wantCode: http.StatusCreated, wantRule: ""},
		{name: "empty string means unconfigured", rules: "", wantCode: http.StatusCreated, wantRule: ""},
		{name: "empty array means explicitly unlimited", rules: "[]", wantCode: http.StatusCreated, wantRule: "[]"},
		{
			name:     "valid rules normalized and persisted",
			rules:    `[{"mode":"month","limit":1000000}]`,
			wantCode: http.StatusCreated,
			wantRule: `[{"mode":"month","limit":1000000}]`,
		},
		{name: "invalid JSON", rules: "not-json", wantCode: http.StatusBadRequest},
		{name: "non-array object", rules: "{}", wantCode: http.StatusBadRequest},
		{name: "null", rules: "null", wantCode: http.StatusBadRequest},
		{
			name:     "duplicate mode",
			rules:    `[{"mode":"day","limit":1},{"mode":"day","limit":2}]`,
			wantCode: http.StatusBadRequest,
		},
		{name: "limit less than -1", rules: `[{"mode":"day","limit":-2}]`, wantCode: http.StatusBadRequest},
		{name: "invalid mode", rules: `[{"mode":"week","limit":1}]`, wantCode: http.StatusBadRequest},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			createGroupExpect(t, srv, adminToken, "g"+itoa(uint(i)), tc.rules, tc.wantCode, tc.wantRule)
		})
	}
}

// createGroupExpect 按期望状态码创建分组，并在成功时校验落库的规则文本。
func createGroupExpect(
	t *testing.T,
	srv *httptest.Server,
	adminToken, name string,
	rules any,
	wantCode int,
	wantRule string,
) {
	t.Helper()
	body := map[string]any{"name": name}
	if rules != nil {
		body["token_quota_rules"] = rules
	}
	status, raw := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, body)
	assertStatus(t, status, wantCode, raw)
	if wantCode != http.StatusCreated {
		return
	}
	got := mustDecode[groupResp](t, raw)
	if got.ID == 0 {
		t.Fatalf("create response missing id, body: %s", raw)
	}
	if got.TokenQuotaRules != wantRule {
		t.Errorf("token_quota_rules want %q, got %q", wantRule, got.TokenQuotaRules)
	}
}

// TestGroups_HierarchyLimits 覆盖分组 RPM/TPM/并发上限的创建、局部更新、列表/详情回显与负值拒绝。
func TestGroups_HierarchyLimits(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name":                  "limited",
		"rpm_limit":             30,
		"tpm_limit":             30000,
		"max_parallel_requests": 4,
	})
	assertStatus(t, status, http.StatusCreated, body)
	g := mustDecode[groupResp](t, body)
	if g.RPMLimit != 30 || g.TPMLimit != 30000 || g.MaxParallelRequests != 4 {
		t.Fatalf("create echo want (30, 30000, 4), got (%d, %d, %d)",
			g.RPMLimit, g.TPMLimit, g.MaxParallelRequests)
	}

	// 未传字段默认 0（不限）。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name": "plain",
	})
	assertStatus(t, status, http.StatusCreated, body)
	plain := mustDecode[groupResp](t, body)
	if plain.RPMLimit != 0 || plain.TPMLimit != 0 || plain.MaxParallelRequests != 0 {
		t.Errorf("default limits want 0/0/0, got (%d, %d, %d)",
			plain.RPMLimit, plain.TPMLimit, plain.MaxParallelRequests)
	}

	t.Run("list echoes limits", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		found := false
		for _, item := range mustDecode[groupListResp](t, body).UserGroups {
			if item.ID == g.ID {
				found = true
				if item.RPMLimit != 30 || item.TPMLimit != 30000 || item.MaxParallelRequests != 4 {
					t.Errorf("list limits want (30, 30000, 4), got (%d, %d, %d)",
						item.RPMLimit, item.TPMLimit, item.MaxParallelRequests)
				}
			}
		}
		if !found {
			t.Error("list missing created group")
		}
	})

	t.Run("partial update and zero clear", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken,
			map[string]any{"rpm_limit": 0, "tpm_limit": 120, "max_parallel_requests": 2})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[groupResp](t, body)
		if got.RPMLimit != 0 || got.TPMLimit != 120 || got.MaxParallelRequests != 2 {
			t.Errorf("update echo want (0, 120, 2), got (%d, %d, %d)",
				got.RPMLimit, got.TPMLimit, got.MaxParallelRequests)
		}
		status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken,
			map[string]any{"rpm_limit": 7})
		assertStatus(t, status, http.StatusOK, body)
		got = mustDecode[groupResp](t, body)
		if got.RPMLimit != 7 || got.TPMLimit != 120 || got.MaxParallelRequests != 2 {
			t.Errorf("partial update want (7, 120, 2), got (%d, %d, %d)",
				got.RPMLimit, got.TPMLimit, got.MaxParallelRequests)
		}
	})

	for _, field := range []string{"rpm_limit", "tpm_limit", "max_parallel_requests"} {
		t.Run("create negative "+field, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken,
				map[string]any{"name": "bad-" + field, field: -1})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, field) {
				t.Errorf("error = %q, want containing %q", msg, field)
			}
		})
		t.Run("update negative "+field, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken,
				map[string]any{field: -1})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, field) {
				t.Errorf("error = %q, want containing %q", msg, field)
			}
		})
	}
}

// TestGroups_CRUD 覆盖分组的读取/局部更新/删除与不存在时的 404。
func TestGroups_CRUD(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	const initialRules = `[{"mode":"day","limit":1000}]`
	g := createGroup(t, srv, adminToken, "team-a", initialRules)

	t.Run("list contains the new group", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		lst := mustDecode[groupListResp](t, body)
		found := false
		for _, item := range lst.UserGroups {
			if item.ID == g.ID && item.Name == "team-a" && item.TokenQuotaRules == initialRules {
				found = true
			}
		}
		if !found {
			t.Errorf("list does not contain the new group, body: %s", body)
		}
	})

	t.Run("get by id", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(g.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.ID != g.ID || got.Name != "team-a" {
			t.Errorf("group content mismatch, body: %s", body)
		}
	})

	t.Run("partial update of name keeps rules", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken, map[string]any{
			"name": "team-b",
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[groupResp](t, body)
		if got.Name != "team-b" || got.TokenQuotaRules != initialRules {
			t.Errorf("name/rules mismatch after partial update, body: %s", body)
		}
	})

	t.Run("update rules to explicitly unlimited", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken, map[string]any{
			"token_quota_rules": "[]",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.TokenQuotaRules != "[]" {
			t.Errorf("token_quota_rules want [], got %q", got.TokenQuotaRules)
		}
	})

	t.Run("update rules to unconfigured", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken, map[string]any{
			"token_quota_rules": "",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.TokenQuotaRules != "" {
			t.Errorf("token_quota_rules want empty string (unconfigured), got %q", got.TokenQuotaRules)
		}
	})

	t.Run("invalid rules update 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(g.ID), adminToken, map[string]any{
			"token_quota_rules": "oops",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("unknown group 404", func(t *testing.T) {
		for _, req := range []struct {
			method string
			path   string
			body   any
		}{
			{http.MethodGet, "/admin/user-groups/9999", nil},
			{http.MethodPut, "/admin/user-groups/9999", map[string]any{"name": "x"}},
			{http.MethodDelete, "/admin/user-groups/9999", nil},
		} {
			status, body := doRequest(t, srv, req.method, req.path, adminToken, req.body)
			if status != http.StatusNotFound {
				t.Errorf("%s %s want 404, got %d, body: %s", req.method, req.path, status, body)
			}
		}
	})

	t.Run("delete returns ok and subsequent get is 404", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(g.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[okResp](t, body); !got.OK {
			t.Errorf("delete response want ok=true, body: %s", body)
		}
		status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(g.ID), adminToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
	})
}

// TestGroups_ParentHierarchy 覆盖父字段的创建回显、局部更新语义、成环/父组存在性校验、
// 删除保护与改父组的审计 diff。
func TestGroups_ParentHierarchy(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := createGroup(t, srv, adminToken, "root", nil)
	if root.ParentGroupID != 0 {
		t.Fatalf("omitted parent_group_id want 0, got %d", root.ParentGroupID)
	}

	status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name": "child", "parent_group_id": root.ID,
	})
	assertStatus(t, status, http.StatusCreated, body)
	child := mustDecode[groupResp](t, body)
	if child.ParentGroupID != root.ID {
		t.Fatalf("create echo parent_group_id want %d, got %d", root.ID, child.ParentGroupID)
	}

	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name": "grandchild", "parent_group_id": child.ID,
	})
	assertStatus(t, status, http.StatusCreated, body)
	grandchild := mustDecode[groupResp](t, body)

	t.Run("list and get echo parent_group_id", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		parents := map[uint]uint{}
		for _, item := range mustDecode[groupListResp](t, body).UserGroups {
			parents[item.ID] = item.ParentGroupID
		}
		if parents[root.ID] != 0 || parents[child.ID] != root.ID || parents[grandchild.ID] != child.ID {
			t.Errorf("list parent_group_id mismatch: %+v", parents)
		}
		status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(child.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.ParentGroupID != root.ID {
			t.Errorf("get parent_group_id want %d, got %d", root.ID, got.ParentGroupID)
		}
	})

	t.Run("omitted parent keeps existing", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(child.ID), adminToken,
			map[string]any{"name": "child-renamed"})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.ParentGroupID != root.ID {
			t.Errorf("omitted parent should keep %d, got %d", root.ID, got.ParentGroupID)
		}
	})

	other := createGroup(t, srv, adminToken, "other", nil)
	t.Run("reparent and audit diff", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(child.ID), adminToken,
			map[string]any{"parent_group_id": other.ID})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.ParentGroupID != other.ID {
			t.Errorf("reparent want %d, got %d", other.ID, got.ParentGroupID)
		}
		rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
			Action:       "update",
			ResourceType: "user_group",
			ResourceID:   child.ID,
		})
		if len(rows) == 0 {
			t.Fatal("missing update audit row for reparent")
		}
		change := auditChangeByField(t, decodeAuditChanges(t, rows[0]), "parent_group_id")
		if uint(change["before"].(float64)) != root.ID || uint(change["after"].(float64)) != other.ID {
			t.Errorf("parent_group_id audit change = %+v, want before=%d after=%d", change, root.ID, other.ID)
		}
	})

	t.Run("self and descendant parent rejected", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			parentID uint
			wantMsg  string
		}{
			{"self", child.ID, "parent group must not be the group itself"},
			{"descendant", grandchild.ID, "parent group must not be a descendant of the group"},
		} {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(child.ID), adminToken,
				map[string]any{"parent_group_id": tc.parentID})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != tc.wantMsg {
				t.Errorf("%s error = %q, want %q", tc.name, msg, tc.wantMsg)
			}
		}
	})

	t.Run("unknown parent rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
			"name": "orphan", "parent_group_id": 999999,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "parent group not found" {
			t.Errorf("create error = %q, want parent group not found", msg)
		}
		status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(other.ID), adminToken,
			map[string]any{"parent_group_id": 999999})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "parent group not found" {
			t.Errorf("update error = %q, want parent group not found", msg)
		}
	})

	t.Run("explicit zero clears to root", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(child.ID), adminToken,
			map[string]any{"parent_group_id": 0})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[groupResp](t, body); got.ParentGroupID != 0 {
			t.Errorf("clear parent want 0, got %d", got.ParentGroupID)
		}
	})

	t.Run("soft-deleted parent not found", func(t *testing.T) {
		temp := createGroup(t, srv, adminToken, "temp", nil)
		status, body := doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(temp.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
			"name": "child-of-deleted", "parent_group_id": temp.ID,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "parent group not found" {
			t.Errorf("deleted parent error = %q, want parent group not found", msg)
		}
	})

	t.Run("delete protected while child exists", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(child.ID), adminToken,
			map[string]any{"parent_group_id": other.ID})
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(other.ID), adminToken, nil)
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "group has child groups" {
			t.Errorf("delete parent error = %q, want group has child groups", msg)
		}
		status, body = doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(grandchild.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(child.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(other.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
	})
}

// TestDeleteGroup_DoesNotCascadeUsers 断言删除分组只删分组本身：
// 引用它的用户 group_id 保留为悬空值，用户不被级联删除。
func TestDeleteGroup_DoesNotCascadeUsers(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	g := createGroup(t, srv, adminToken, "team-a", `[{"mode":"day","limit":1000}]`)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username": "alice",
		"email":    "alice@example.com",
		"password": "secret123",
		"group_id": g.ID,
	})
	assertStatus(t, status, http.StatusCreated, body)
	userID := mustDecode[userResp](t, body).ID
	if userID == 0 {
		t.Fatalf("create user response missing id, body: %s", body)
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/user-groups/"+itoa(g.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv, http.MethodGet, "/admin/users", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	found := false
	for _, u := range mustDecode[userListResp](t, body).Users {
		if u.ID == userID {
			found = true
			if u.GroupID != g.ID {
				t.Errorf("user group_id after group delete want %d, got %d", g.ID, u.GroupID)
			}
		}
	}
	if !found {
		t.Error("deleting a group should not cascade delete users")
	}
}
