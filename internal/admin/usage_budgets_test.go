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
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// usageBudgetsGroupResp 是分组预算用量条目。
type usageBudgetsGroupResp struct {
	GroupID uint              `json:"group_id"`
	Usages  []quota.RuleUsage `json:"usages"`
}

// usageBudgetsUserResp 是用户预算用量条目。
type usageBudgetsUserResp struct {
	UserID uint              `json:"user_id"`
	Usages []quota.RuleUsage `json:"usages"`
}

// usageBudgetsKeyResp 是密钥预算用量条目。
type usageBudgetsKeyResp struct {
	APIKeyID uint              `json:"api_key_id"`
	Usages   []quota.RuleUsage `json:"usages"`
}

// usageBudgetsResp 解析批量预算用量接口的响应。
type usageBudgetsResp struct {
	Global []quota.RuleUsage       `json:"global"`
	Groups []usageBudgetsGroupResp `json:"groups"`
	Users  []usageBudgetsUserResp  `json:"users"`
	Keys   []usageBudgetsKeyResp   `json:"keys"`
}

// TestUsageBudgetsEndpoint 验证四层用量聚合、子树累计、显式规则口径与空数组。
func TestUsageBudgetsEndpoint(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ctx := context.Background()
	// UpdateSettings 只更新已存在的单行设置，先触发默认行创建。
	if _, err := store.GetSettings(ctx); err != nil {
		t.Fatalf("get settings: %v", err)
	}
	if _, err := store.UpdateSettings(ctx, map[string]any{
		"global_token_quota_rules": `[{"mode":"day","limit":100}]`,
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}

	parent := &model.Group{Name: "parent", GlobalTokenQuotaRules: `[{"mode":"day","limit":50}]`}
	if err := store.CreateGroup(ctx, parent); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	child := &model.Group{Name: "child", ParentGroupID: parent.ID}
	if err := store.CreateGroup(ctx, child); err != nil {
		t.Fatalf("create child: %v", err)
	}

	userID, _ := seedUser(t, store, "budget-user", model.RoleUser, true)
	if _, err := store.UpdateUser(ctx, userID, map[string]any{
		"token_quota_rules": `[{"mode":"day","limit":30}]`,
		"group_id":          parent.ID,
	}); err != nil {
		t.Fatalf("update user: %v", err)
	}
	projectID, _ := seedUser(t, store, "budget-project", model.RoleUser, true)
	if _, err := store.UpdateUser(ctx, projectID, map[string]any{
		"type":              model.UserTypeProject,
		"token_quota_rules": `[{"mode":"day","limit":40}]`,
	}); err != nil {
		t.Fatalf("update project: %v", err)
	}

	key := &model.APIKey{Name: "budget-key", UserID: userID, GroupID: parent.ID,
		TokenQuotaRules: `[{"mode":"day","limit":10}]`, ProxyTokenHash: "budget-key-hash"}
	if err := store.CreateAPIKeyWithServiceModels(ctx, key, nil); err != nil {
		t.Fatalf("create key: %v", err)
	}

	now := time.Now().UTC()
	seedUsage(t, store, userID, key.ID, parent.ID, 1, 6, now)
	seedUsage(t, store, 9999, 8888, child.ID, 1, 4, now)
	seedUsage(t, store, projectID, 7777, 0, 1, 3, now)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/budgets", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageBudgetsResp](t, body)

	// 全站用量累计全部用户（含项目）的 usage：6 + 4 + 3 = 13。
	if len(got.Global) != 1 {
		t.Fatalf("global usages len = %d, want 1, body: %s", len(got.Global), body)
	}
	if !got.Global[0].Active || got.Global[0].Limit != 100 || got.Global[0].Used != 13 {
		t.Fatalf("global usage = %+v, want active used=13 limit=100", got.Global[0])
	}

	// 分组按 ID 升序；父分组累计子树（自身 6 + 子分组 4 = 10），无规则的子分组 usages 为空数组。
	if len(got.Groups) != 2 || got.Groups[0].GroupID != parent.ID || got.Groups[1].GroupID != child.ID {
		t.Fatalf("groups = %+v, want ordered [%d %d]", got.Groups, parent.ID, child.ID)
	}
	if len(got.Groups[0].Usages) != 1 || !got.Groups[0].Usages[0].Active ||
		got.Groups[0].Usages[0].Limit != 50 || got.Groups[0].Usages[0].Used != 10 {
		t.Fatalf("parent usages = %+v, want active used=10 limit=50", got.Groups[0].Usages)
	}
	if got.Groups[1].Usages == nil || len(got.Groups[1].Usages) != 0 {
		t.Fatalf("child usages = %#v, want empty non-nil", got.Groups[1].Usages)
	}

	// 用户只列普通用户（不含项目），按 ID 升序；仅配置了规则的用户有 usages。
	if len(got.Users) != 2 {
		t.Fatalf("users len = %d, want 2 (admin + user, no project), body: %s", len(got.Users), body)
	}
	for i := 1; i < len(got.Users); i++ {
		if got.Users[i-1].UserID >= got.Users[i].UserID {
			t.Fatalf("users not ordered by id: %+v", got.Users)
		}
	}
	var userEntry *usageBudgetsUserResp
	for i := range got.Users {
		u := &got.Users[i]
		if u.UserID == projectID {
			t.Fatalf("project %d should not be listed in users", projectID)
		}
		if u.Usages == nil {
			t.Fatalf("user %d usages is nil, want []", u.UserID)
		}
		if u.UserID == userID {
			userEntry = u
		}
	}
	if userEntry == nil {
		t.Fatalf("user %d missing from users: %+v", userID, got.Users)
	}
	if len(userEntry.Usages) != 1 || !userEntry.Usages[0].Active ||
		userEntry.Usages[0].Limit != 30 || userEntry.Usages[0].Used != 6 {
		t.Fatalf("user usages = %+v, want active used=6 limit=30", userEntry.Usages)
	}

	// 密钥用量按单密钥统计。
	if len(got.Keys) != 1 || got.Keys[0].APIKeyID != key.ID {
		t.Fatalf("keys = %+v, want only key %d", got.Keys, key.ID)
	}
	if len(got.Keys[0].Usages) != 1 || !got.Keys[0].Usages[0].Active ||
		got.Keys[0].Usages[0].Limit != 10 || got.Keys[0].Usages[0].Used != 6 {
		t.Fatalf("key usages = %+v, want active used=6 limit=10", got.Keys[0].Usages)
	}
}

// TestUsageBudgetsEndpointEmptyAndAuth 覆盖无规则时的空数组与未登录 401。
func TestUsageBudgetsEndpointEmptyAndAuth(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/budgets", "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)

	status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/budgets", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	for _, want := range []string{`"global":[]`, `"groups":[]`, `"keys":[]`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
	got := mustDecode[usageBudgetsResp](t, body)
	if got.Global == nil || len(got.Global) != 0 {
		t.Fatalf("global = %#v, want empty non-nil", got.Global)
	}
	if len(got.Groups) != 0 {
		t.Fatalf("groups = %#v, want empty", got.Groups)
	}
	if len(got.Keys) != 0 {
		t.Fatalf("keys = %#v, want empty", got.Keys)
	}
	if len(got.Users) != 1 {
		t.Fatalf("users len = %d, want 1 (seeded admin), body: %s", len(got.Users), body)
	}
	for _, u := range got.Users {
		if u.Usages == nil || len(u.Usages) != 0 {
			t.Fatalf("user %d usages = %#v, want empty non-nil", u.UserID, u.Usages)
		}
	}
}
