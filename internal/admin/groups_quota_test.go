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

// TestGroupQuotaEndpoint 验证分组共享配额视图：用量按子树累计、空规则返回空数组、
// 非法 ID 返回 400、不存在的分组返回 404。
func TestGroupQuotaEndpoint(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	g := &model.Group{Name: "team-a", GlobalTokenQuotaRules: `[{"mode":"day","limit":100}]`}
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group: %v", err)
	}
	child := &model.Group{Name: "team-a-child", ParentGroupID: g.ID}
	if err := store.CreateGroup(context.Background(), child); err != nil {
		t.Fatalf("create child: %v", err)
	}
	other := &model.Group{Name: "other"}
	if err := store.CreateGroup(context.Background(), other); err != nil {
		t.Fatalf("create other: %v", err)
	}
	now := time.Now().UTC()
	seedUsage(t, store, 1, 11, g.ID, 31, 10, now)
	seedUsage(t, store, 1, 12, child.ID, 32, 20, now)
	seedUsage(t, store, 1, 13, other.ID, 33, 40, now)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(g.ID)+"/quota", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[struct {
		GroupID uint              `json:"group_id"`
		Usages  []quota.RuleUsage `json:"usages"`
	}](t, body)
	if got.GroupID != g.ID || len(got.Usages) != 1 {
		t.Fatalf("quota response = %+v", got)
	}
	if used := got.Usages[0]; !used.Active || used.Used != 30 || used.Limit != 100 || used.Unit != "token" {
		t.Fatalf("usage = %+v, want token 30/100 active", used)
	}

	empty := &model.Group{Name: "empty", GlobalTokenQuotaRules: "[]"}
	if err := store.CreateGroup(context.Background(), empty); err != nil {
		t.Fatalf("create empty: %v", err)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(empty.ID)+"/quota", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if !strings.Contains(string(body), `"usages":[]`) {
		t.Fatalf("empty rule response = %s", body)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/abc/quota", adminToken, nil)
	assertStatus(t, status, http.StatusBadRequest, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/999999/quota", adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}
