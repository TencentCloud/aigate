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
)

// 规则文本测试常量：token 规则省略 unit（缺省语义），cost 规则显式声明 unit。
const (
	tokenUnitRules = `[{"mode":"day","limit":1000}]`
	costUnitRules  = `[{"mode":"day","limit":10,"unit":"cost"}]`
)

// assertErrorMessageContains 断言统一错误体中的 message 同时包含所有片段。
func assertErrorMessageContains(t *testing.T, body []byte, wants ...string) {
	t.Helper()
	msg := decodeError(t, body).Error.Message
	for _, want := range wants {
		if !strings.Contains(msg, want) {
			t.Fatalf("error message = %q, want it to contain %q", msg, want)
		}
	}
}

// TestRuleWritesEnforceQuotaUnit 验证所有规则写入口都按当前全局单位校验：
// 默认 token 单位拒绝 cost 规则、接受缺省 unit 的 token 规则；切到 cost 后相反。
func TestRuleWritesEnforceQuotaUnit(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ctx := context.Background()

	// 默认 token 单位：settings 两条规则字段分别验证拒绝 cost / 接受 token。
	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"default_token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "default_token_quota_rules", "quota_unit")

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"global_token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)

	// 默认 token 单位：分组规则拒绝 cost、接受 token。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name":              "group-cost-rejected",
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, `token_quota_rules`, `quota_unit`)

	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name":              "group-token-ok",
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusCreated, body)

	// 切到 cost 单位（Task 4 之前直接经 store 写入）。
	if _, err := store.UpdateSettings(ctx, map[string]any{"quota_unit": "cost"}); err != nil {
		t.Fatalf("switch quota_unit to cost: %v", err)
	}

	// cost 单位：分组 4 个规则字段（含两个上限字段）接受 cost 规则并读回保留 unit。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name":                     "group-cost-ok",
		"token_quota_rules":        costUnitRules,
		"global_token_quota_rules": costUnitRules,
		"member_token_quota_cap":   costUnitRules,
		"shared_token_quota_cap":   costUnitRules,
	})
	assertStatus(t, status, http.StatusCreated, body)
	costGroup := mustDecode[groupResp](t, body)
	for field, value := range map[string]string{
		"token_quota_rules":        costGroup.TokenQuotaRules,
		"global_token_quota_rules": costGroup.GlobalTokenQuotaRules,
		"member_token_quota_cap":   costGroup.MemberTokenQuotaCap,
		"shared_token_quota_cap":   costGroup.SharedTokenQuotaCap,
	} {
		if !strings.Contains(value, `"unit":"cost"`) {
			t.Fatalf("create response %s = %q, want preserved unit cost", field, value)
		}
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/user-groups/"+itoa(costGroup.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	readGroup := mustDecode[groupResp](t, body)
	for field, value := range map[string]string{
		"token_quota_rules":        readGroup.TokenQuotaRules,
		"global_token_quota_rules": readGroup.GlobalTokenQuotaRules,
		"member_token_quota_cap":   readGroup.MemberTokenQuotaCap,
		"shared_token_quota_cap":   readGroup.SharedTokenQuotaCap,
	} {
		if !strings.Contains(value, `"unit":"cost"`) {
			t.Fatalf("read back %s = %q, want preserved unit cost", field, value)
		}
	}

	// cost 单位：分组的 4 个规则字段逐个拒绝省略 unit 的 token 规则。
	for _, field := range []string{
		"token_quota_rules",
		"global_token_quota_rules",
		"member_token_quota_cap",
		"shared_token_quota_cap",
	} {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
			"name": "group-reject-" + field,
			field:  tokenUnitRules,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		wants := []string{"quota_unit"}
		if field == "token_quota_rules" || field == "member_token_quota_cap" || field == "shared_token_quota_cap" {
			wants = append(wants, field)
		}
		assertErrorMessageContains(t, body, wants...)
	}

	// cost 单位：分组更新同样按 4 个规则字段校验（拒绝 token、接受 cost）。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name": "group-update-target",
	})
	assertStatus(t, status, http.StatusCreated, body)
	updateGroupID := mustDecode[groupResp](t, body).ID
	for _, field := range []string{
		"token_quota_rules",
		"global_token_quota_rules",
		"member_token_quota_cap",
		"shared_token_quota_cap",
	} {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(updateGroupID), adminToken, map[string]any{
			field: tokenUnitRules,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		assertErrorMessageContains(t, body, "quota_unit")
	}
	status, body = doRequest(t, srv, http.MethodPut, "/admin/user-groups/"+itoa(updateGroupID), adminToken, map[string]any{
		"token_quota_rules":        costUnitRules,
		"global_token_quota_rules": costUnitRules,
		"member_token_quota_cap":   costUnitRules,
		"shared_token_quota_cap":   costUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)
	updatedGroup := mustDecode[groupResp](t, body)
	for field, value := range map[string]string{
		"token_quota_rules":        updatedGroup.TokenQuotaRules,
		"global_token_quota_rules": updatedGroup.GlobalTokenQuotaRules,
		"member_token_quota_cap":   updatedGroup.MemberTokenQuotaCap,
		"shared_token_quota_cap":   updatedGroup.SharedTokenQuotaCap,
	} {
		if !strings.Contains(value, `"unit":"cost"`) {
			t.Fatalf("updated %s = %q, want preserved unit cost", field, value)
		}
	}

	// cost 单位：用户创建/更新。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username":          "cost-user",
		"email":             "cost-user@example.com",
		"password":          "secret123",
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "token_quota_rules", "quota_unit")

	status, body = doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
		"username":          "cost-user",
		"email":             "cost-user@example.com",
		"password":          "secret123",
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusCreated, body)
	costUser := mustDecode[userResp](t, body)
	if !strings.Contains(costUser.TokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("user token_quota_rules = %q, want preserved unit cost", costUser.TokenQuotaRules)
	}
	status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(costUser.ID), adminToken, map[string]any{
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "token_quota_rules", "quota_unit")
	status, body = doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(costUser.ID), adminToken, map[string]any{
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[userResp](t, body); !strings.Contains(got.TokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("updated user token_quota_rules = %q, want preserved unit cost", got.TokenQuotaRules)
	}

	// cost 单位：项目创建/更新。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
		"name":              "cost-project",
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "token_quota_rules", "quota_unit")

	status, body = doRequest(t, srv, http.MethodPost, "/admin/projects", adminToken, map[string]any{
		"name":              "cost-project",
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusCreated, body)
	costProject := mustDecode[projectResp](t, body)
	if !strings.Contains(costProject.TokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("project token_quota_rules = %q, want preserved unit cost", costProject.TokenQuotaRules)
	}
	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(costProject.ID), adminToken, map[string]any{
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "token_quota_rules", "quota_unit")
	status, body = doRequest(t, srv, http.MethodPut, "/admin/projects/"+itoa(costProject.ID), adminToken, map[string]any{
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[projectResp](t, body); !strings.Contains(got.TokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("updated project token_quota_rules = %q, want preserved unit cost", got.TokenQuotaRules)
	}

	// cost 单位：密钥创建/更新。
	keyOwnerID := seedOwner(t, store)
	status, body = doRequest(t, srv, http.MethodPost, "/admin/keys", adminToken, map[string]any{
		"name":              "cost-key-bad",
		"user_id":           keyOwnerID,
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "token_quota_rules", "quota_unit")

	status, body = doRequest(t, srv, http.MethodPost, "/admin/keys", adminToken, map[string]any{
		"name":              "cost-key",
		"user_id":           keyOwnerID,
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusCreated, body)
	costKey := mustDecode[keyResp](t, body)
	if !strings.Contains(costKey.TokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("key token_quota_rules = %q, want preserved unit cost", costKey.TokenQuotaRules)
	}
	status, body = doRequest(t, srv, http.MethodPut, "/admin/keys/"+itoa(costKey.ID), adminToken, map[string]any{
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "token_quota_rules", "quota_unit")
	status, body = doRequest(t, srv, http.MethodPut, "/admin/keys/"+itoa(costKey.ID), adminToken, map[string]any{
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[keyResp](t, body); !strings.Contains(got.TokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("updated key token_quota_rules = %q, want preserved unit cost", got.TokenQuotaRules)
	}

	// cost 单位：导入的分组规则逐条报错（HTTP 200），cost 规则正常导入。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/import", adminToken, map[string]any{
		"user_groups": []map[string]any{
			{"name": "import-group-token-rejected", "token_quota_rules": tokenUnitRules},
			{"name": "import-group-cost-ok", "token_quota_rules": costUnitRules},
		},
	})
	assertStatus(t, status, http.StatusOK, body)
	imported := mustDecode[importResp](t, body)
	rejectedDetail := findDetail(t, imported, "group", "import-group-token-rejected")
	if rejectedDetail.Action != "error" || !strings.Contains(rejectedDetail.Message, "quota_unit") {
		t.Fatalf("rejected import detail = %+v, want error containing quota_unit", rejectedDetail)
	}
	createdDetail := findDetail(t, imported, "group", "import-group-cost-ok")
	if createdDetail.Action != "created" {
		t.Fatalf("cost import detail = %+v, want created", createdDetail)
	}
	if imported.Summary.Created != 1 || imported.Summary.Errors != 1 {
		t.Fatalf("import summary = %+v, want created=1 errors=1", imported.Summary)
	}

	// cost 单位：settings 两条规则字段分别验证拒绝 token / 接受 cost。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"default_token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "default_token_quota_rules", "quota_unit")

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"default_token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[settingsResp](t, body); !strings.Contains(got.DefaultTokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("settings default_token_quota_rules = %q, want preserved unit cost", got.DefaultTokenQuotaRules)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"global_token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, "global_token_quota_rules", "quota_unit")

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"global_token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[settingsResp](t, body); !strings.Contains(got.GlobalTokenQuotaRules, `"unit":"cost"`) {
		t.Fatalf("settings global_token_quota_rules = %q, want preserved unit cost", got.GlobalTokenQuotaRules)
	}
}

// TestRuleWritesFallbackToTokenWhenUnset 验证存量空 quota_unit 回退 token 校验而非 500。
func TestRuleWritesFallbackToTokenWhenUnset(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ctx := context.Background()

	// 先确保设置行存在，再把 quota_unit 置空（模拟升级前存量空值）。
	if _, err := store.GetSettings(ctx); err != nil {
		t.Fatalf("ensure settings row: %v", err)
	}
	if _, err := store.UpdateSettings(ctx, map[string]any{"quota_unit": ""}); err != nil {
		t.Fatalf("clear quota_unit: %v", err)
	}
	st, err := store.GetSettings(ctx)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if st.QuotaUnit != "" {
		t.Fatalf("quota_unit = %q after clear, want empty legacy value", st.QuotaUnit)
	}

	status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name":              "group-fallback-rejected",
		"token_quota_rules": costUnitRules,
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	assertErrorMessageContains(t, body, `quota_unit "token"`)

	status, body = doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
		"name":              "group-fallback-token",
		"token_quota_rules": tokenUnitRules,
	})
	assertStatus(t, status, http.StatusCreated, body)
}
