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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"aigate/internal/model"
)

// float64Ptr 返回 float64 指针（测试断言辅助）。
func float64Ptr(v float64) *float64 { return &v }

// int64Ptr 返回 int64 指针（测试断言辅助）。
func int64Ptr(v int64) *int64 { return &v }

// sameFloatPtr 按值比较两个可空 float64。
func sameFloatPtr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// sameInt64Ptr 按值比较两个可空 int64。
func sameInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// formatOverride 格式化覆盖值便于断言失败时阅读（nil 显示为 null）。
func formatOverride(mult *float64, min *int64) string {
	ms, ns := "null", "null"
	if mult != nil {
		ms = fmt.Sprintf("%g", *mult)
	}
	if min != nil {
		ns = fmt.Sprintf("%d", *min)
	}
	return "(" + ms + ", " + ns + ")"
}

// parseOverrideFields 从响应体中取出两个覆盖键；键缺失视为失败，显式 null 解析为 nil。
func parseOverrideFields(t *testing.T, body []byte) (*float64, *int64) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode override body: %v, body: %s", err, body)
	}
	multRaw, ok := raw["cost_spike_multiplier"]
	if !ok {
		t.Fatalf("response missing cost_spike_multiplier, body: %s", body)
	}
	minRaw, ok := raw["cost_spike_min_amount"]
	if !ok {
		t.Fatalf("response missing cost_spike_min_amount, body: %s", body)
	}
	var mult *float64
	if !bytes.Equal(bytes.TrimSpace(multRaw), []byte("null")) {
		var v float64
		if err := json.Unmarshal(multRaw, &v); err != nil {
			t.Fatalf("decode cost_spike_multiplier: %v", err)
		}
		mult = &v
	}
	var min *int64
	if !bytes.Equal(bytes.TrimSpace(minRaw), []byte("null")) {
		var v int64
		if err := json.Unmarshal(minRaw, &v); err != nil {
			t.Fatalf("decode cost_spike_min_amount: %v", err)
		}
		min = &v
	}
	return mult, min
}

// assertOverride 断言响应包含两个覆盖键且取值符合预期（nil 期望值表示 null）。
func assertOverride(t *testing.T, label string, body []byte, wantMult *float64, wantMin *int64) {
	t.Helper()
	gotMult, gotMin := parseOverrideFields(t, body)
	if !sameFloatPtr(gotMult, wantMult) || !sameInt64Ptr(gotMin, wantMin) {
		t.Fatalf("%s override = %s, want %s, body: %s",
			label, formatOverride(gotMult, gotMin), formatOverride(wantMult, wantMin), body)
	}
}

// projectRawFromList 从项目列表响应中取出指定项目的原始 JSON。
func projectRawFromList(t *testing.T, body []byte, id uint) []byte {
	t.Helper()
	var list struct {
		Projects []json.RawMessage `json:"projects"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode project list: %v, body: %s", err, body)
	}
	for _, item := range list.Projects {
		var head struct {
			ID uint `json:"id"`
		}
		if err := json.Unmarshal(item, &head); err != nil {
			t.Fatalf("decode project item: %v, body: %s", err, item)
		}
		if head.ID == id {
			return item
		}
	}
	t.Fatalf("project %d not found in list, body: %s", id, body)
	return nil
}

// overrideAuditHas 在指定资源的更新审计中查找一条覆盖字段差异；数字按 JSON 解码后的 float64 比较。
func overrideAuditHas(
	t *testing.T,
	srv *httptest.Server,
	token, resourceType string,
	id uint,
	field string,
	wantBefore, wantAfter any,
) bool {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodGet,
		"/admin/audit-logs?action=update&resource_type="+resourceType+"&resource_id="+itoa(id), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[auditLogListResp](t, body)
	for _, log := range list.Logs {
		for _, change := range log.Changes {
			if change["field"] != field {
				continue
			}
			if reflect.DeepEqual(change["before"], wantBefore) && reflect.DeepEqual(change["after"], wantAfter) {
				return true
			}
		}
	}
	return false
}

// TestGroupAndProjectCostSpikeOverrides 覆盖组/项目成本突增覆盖字段的写入、清除、继承与审计。
func TestGroupAndProjectCostSpikeOverrides(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	// 新建分组：覆盖字段显式返回 null。
	status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name": "cost-group",
	})
	assertStatus(t, status, http.StatusCreated, body)
	group := mustDecode[groupResp](t, body)
	assertOverride(t, "group create response", body, nil, nil)
	groupPath := "/admin/user-groups/" + itoa(group.ID)

	// 管理员同时设置倍率与最小金额：响应与详情均为 3/10。
	status, body = doRequest(t, srv, http.MethodPut, groupPath, adminToken, map[string]any{
		"cost_spike_multiplier": 3,
		"cost_spike_min_amount": 10,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group put response", body, float64Ptr(3), int64Ptr(10))
	status, body = doRequest(t, srv, http.MethodGet, groupPath, adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group get response", body, float64Ptr(3), int64Ptr(10))

	// 审计包含两个覆盖字段的差异。
	if !overrideAuditHas(t, srv, adminToken, "user_group", group.ID, "cost_spike_multiplier", nil, float64(3)) {
		t.Fatal("group audit missing cost_spike_multiplier change null -> 3")
	}
	if !overrideAuditHas(t, srv, adminToken, "user_group", group.ID, "cost_spike_min_amount", nil, float64(10)) {
		t.Fatal("group audit missing cost_spike_min_amount change null -> 10")
	}

	// 仅改最小金额：倍率保持不动（字段级补丁不覆盖另一字段）。
	status, body = doRequest(t, srv, http.MethodPut, groupPath, adminToken, map[string]any{
		"cost_spike_min_amount": 20,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group patch min only", body, float64Ptr(3), int64Ptr(20))

	// 显式 null 仅清除倍率，最小金额保留。
	status, body = doRequest(t, srv, http.MethodPut, groupPath, adminToken, map[string]any{
		"cost_spike_multiplier": nil,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group clear multiplier", body, nil, int64Ptr(20))

	// 仅改名：覆盖值保持不变。
	status, body = doRequest(t, srv, http.MethodPut, groupPath, adminToken, map[string]any{
		"name": "cost-group-renamed",
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group rename keeps override", body, nil, int64Ptr(20))

	// 显式 null 清除最小金额：两者均回到 null。
	status, body = doRequest(t, srv, http.MethodPut, groupPath, adminToken, map[string]any{
		"cost_spike_min_amount": nil,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group clear min amount", body, nil, nil)

	// 非法值分别 400，文案固定，且不写入覆盖。
	for _, tc := range []struct {
		name    string
		payload map[string]any
		wantMsg string
	}{
		{
			name:    "multiplier below range",
			payload: map[string]any{"cost_spike_multiplier": 0.5},
			wantMsg: "cost_spike_multiplier must be between 1 and 1000",
		},
		{
			name:    "multiplier above range",
			payload: map[string]any{"cost_spike_multiplier": 1001},
			wantMsg: "cost_spike_multiplier must be between 1 and 1000",
		},
		{
			name:    "negative min amount",
			payload: map[string]any{"cost_spike_min_amount": -1},
			wantMsg: "cost_spike_min_amount must not be negative",
		},
		{
			name:    "fractional min amount",
			payload: map[string]any{"cost_spike_min_amount": 1.5},
			wantMsg: "cost_spike_min_amount must be an integer",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, groupPath, adminToken, tc.payload)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != tc.wantMsg {
				t.Fatalf("message = %q, want %q", msg, tc.wantMsg)
			}
		})
	}
	status, body = doRequest(t, srv, http.MethodGet, groupPath, adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "group unchanged after invalid values", body, nil, nil)

	// 项目同构：创建、更新、列表回显与审计。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
		"name": "cost-project",
	})
	assertStatus(t, status, http.StatusCreated, body)
	project := mustDecode[projectResp](t, body)
	assertOverride(t, "project create response", body, nil, nil)
	projectPath := "/admin/projects/" + itoa(project.ID)

	status, body = doRequest(t, srv, http.MethodPut, projectPath, adminToken, map[string]any{
		"cost_spike_multiplier": 4.5,
		"cost_spike_min_amount": 20,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "project put response", body, float64Ptr(4.5), int64Ptr(20))

	status, body = doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "project list entry", projectRawFromList(t, body, project.ID), float64Ptr(4.5), int64Ptr(20))

	if !overrideAuditHas(t, srv, adminToken, "project", project.ID, "cost_spike_multiplier", nil, float64(4.5)) {
		t.Fatal("project audit missing cost_spike_multiplier change null -> 4.5")
	}

	// 仅改最小金额：倍率保持不动。
	status, body = doRequest(t, srv, http.MethodPut, projectPath, adminToken, map[string]any{
		"cost_spike_min_amount": 25,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "project patch min only", body, float64Ptr(4.5), int64Ptr(25))

	// 项目显式 null 仅清除倍率。
	status, body = doRequest(t, srv, http.MethodPut, projectPath, adminToken, map[string]any{
		"cost_spike_multiplier": nil,
	})
	assertStatus(t, status, http.StatusOK, body)
	assertOverride(t, "project clear multiplier", body, nil, int64Ptr(25))
}

// TestGroupAdminCannotUpdateCostSpikeOverrides 覆盖非系统管理员写覆盖字段被拒且不改动数据。
func TestGroupAdminCannotUpdateCostSpikeOverrides(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := createGroup(t, srv, adminToken, "root", nil)
	gaID, gaToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	if status, body := doRequest(t, srv, http.MethodPut,
		"/admin/user-groups/"+itoa(root.ID)+"/admins", adminToken,
		map[string]any{"user_ids": []uint{gaID}}); status != http.StatusOK {
		t.Fatalf("bind group admin: %d %s", status, body)
	}
	project := createProjectInGroup(t, srv, adminToken, "scoped-project", root.ID)
	groupPath := "/admin/user-groups/" + itoa(root.ID)
	projectPath := "/admin/projects/" + itoa(project.ID)

	status, body := doRequest(t, srv, http.MethodPut, groupPath, gaToken,
		map[string]any{"cost_spike_multiplier": 5})
	assertStatus(t, status, http.StatusForbidden, body)
	if msg := decodeError(t, body).Error.Message; msg != "only admin can update cost alert overrides" {
		t.Fatalf("group override message = %q", msg)
	}

	status, body = doRequest(t, srv, http.MethodPut, projectPath, gaToken,
		map[string]any{"cost_spike_multiplier": 5})
	assertStatus(t, status, http.StatusForbidden, body)
	if msg := decodeError(t, body).Error.Message; msg != "only admin can update cost alert overrides" {
		t.Fatalf("project override message = %q", msg)
	}

	// 显式 null 也属于覆盖字段写入：非管理员同样 403。
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "group explicit null", path: groupPath},
		{name: "project explicit null", path: projectPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, tc.path, gaToken,
				map[string]any{"cost_spike_multiplier": nil})
			assertStatus(t, status, http.StatusForbidden, body)
			if msg := decodeError(t, body).Error.Message; msg != "only admin can update cost alert overrides" {
				t.Fatalf("override message = %q", msg)
			}
		})
	}

	// 混合载荷（普通字段 + 覆盖字段）：整请求被拒，普通字段也不得写入。
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "group mixed payload", path: groupPath},
		{name: "project mixed payload", path: projectPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, tc.path, gaToken,
				map[string]any{"name": "x", "cost_spike_min_amount": 10})
			assertStatus(t, status, http.StatusForbidden, body)
			if msg := decodeError(t, body).Error.Message; msg != "only admin can update cost alert overrides" {
				t.Fatalf("override message = %q", msg)
			}
		})
	}

	// 被拒请求不写入覆盖值也不改 name：详情与列表仍为原值。
	status, body = doRequest(t, srv, http.MethodGet, groupPath, adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[groupResp](t, body); got.Name != "root" {
		t.Fatalf("group name after forbidden mixed update = %q, want root", got.Name)
	}
	assertOverride(t, "group after forbidden update", body, nil, nil)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/projects", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	found := false
	for _, p := range mustDecode[projectListResp](t, body).Projects {
		if p.ID != project.ID {
			continue
		}
		found = true
		if p.Name != "scoped-project" {
			t.Fatalf("project name after forbidden mixed update = %q, want scoped-project", p.Name)
		}
	}
	if !found {
		t.Fatalf("project %d missing from admin project list", project.ID)
	}
	assertOverride(t, "project after forbidden update", projectRawFromList(t, body, project.ID), nil, nil)

	// 同一管理员仅改 name 仍然允许。
	status, body = doRequest(t, srv, http.MethodPut, groupPath, gaToken,
		map[string]any{"name": "ok"})
	assertStatus(t, status, http.StatusOK, body)
}
