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

package model_test

import (
	"reflect"
	"strings"
	"testing"

	"aigate/internal/model"
)

const (
	// 缺省 unit 的规则按 token 处理。
	quotaRuleTokenJSON         = `[{"mode":"month","limit":10}]`
	quotaRuleTokenExplicitJSON = `[{"mode":"month","limit":10,"unit":"token"}]`
	quotaRuleCostJSON          = `[{"mode":"month","limit":10,"unit":"cost"}]`
)

// 测试用旧库更新时间，用于断言启动解析在失败或重复启动时没有改写设置行。
const frozenSettingsUpdatedAt = "2000-01-01 00:00:00"

// createQuotaRuleUser 入库带指定配额规则的用户（userType 为空时按普通用户）。
func createQuotaRuleUser(t *testing.T, store *model.Store, name, userType, rules string) *model.User {
	t.Helper()
	u, _ := newTestUser(t, name)
	if userType == "" {
		userType = model.UserTypeUser
	}
	u.Type = userType
	u.TokenQuotaRules = rules
	if err := store.CreateUser(testCtx(), u); err != nil {
		t.Fatalf("create user %q: %v", name, err)
	}
	return u
}

// createQuotaRuleKey 入库带指定配额规则的密钥。
func createQuotaRuleKey(t *testing.T, store *model.Store, ownerID uint, rules string) *model.APIKey {
	t.Helper()
	k, _ := newAPIKey(t, ownerID)
	k.TokenQuotaRules = rules
	if err := store.CreateAPIKeyWithServiceModels(testCtx(), k, nil); err != nil {
		t.Fatalf("create api key: %v", err)
	}
	return k
}

// createQuotaRuleGroup 入库分组。
func createQuotaRuleGroup(t *testing.T, store *model.Store, g *model.Group) *model.Group {
	t.Helper()
	if err := store.CreateGroup(testCtx(), g); err != nil {
		t.Fatalf("create group %q: %v", g.Name, err)
	}
	return g
}

// clearQuotaUnit 确保设置行存在并把 quota_unit 置空，模拟升级前存量空值。
func clearQuotaUnit(t *testing.T, store *model.Store, dsn string) {
	t.Helper()
	if _, err := store.GetSettings(testCtx()); err != nil {
		t.Fatalf("ensure settings: %v", err)
	}
	st, err := store.UpdateSettings(testCtx(), map[string]any{"quota_unit": ""})
	if err != nil {
		t.Fatalf("clear quota_unit: %v", err)
	}
	if st.QuotaUnit != "" {
		// map 更新空串若未生效，用第二条连接直接写回旧库状态。
		db := openReadDB(t, dsn)
		if err := db.Exec("UPDATE settings SET quota_unit = '' WHERE id = 1").Error; err != nil {
			t.Fatalf("force clear quota_unit: %v", err)
		}
	}
	reloaded, err := store.GetSettings(testCtx())
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if reloaded.QuotaUnit != "" {
		t.Fatalf("quota_unit = %q after clear, want empty legacy value", reloaded.QuotaUnit)
	}
}

// freezeSettingsUpdatedAt 把设置行更新时间改为历史时间，便于断言设置未被改写。
func freezeSettingsUpdatedAt(t *testing.T, dsn string) {
	t.Helper()
	db := openReadDB(t, dsn)
	if err := db.Exec("UPDATE settings SET updated_at = ? WHERE id = 1", frozenSettingsUpdatedAt).Error; err != nil {
		t.Fatalf("freeze settings updated_at: %v", err)
	}
}

// assertSettingsNotRewritten 断言设置行更新时间仍为冻结值（即未被任何写操作改写）。
func assertSettingsNotRewritten(t *testing.T, dsn string) {
	t.Helper()
	db := openReadDB(t, dsn)
	var frozen int64
	if err := db.Raw(
		"SELECT COUNT(*) FROM settings WHERE id = 1 AND updated_at = ?",
		frozenSettingsUpdatedAt,
	).Scan(&frozen).Error; err != nil {
		t.Fatalf("read settings updated_at: %v", err)
	}
	if frozen != 1 {
		t.Fatalf("settings row was rewritten: updated_at is no longer %q", frozenSettingsUpdatedAt)
	}
}

// assertQuotaScopes 断言扫描结果完全一致（含顺序与字段集合）。
func assertQuotaScopes(t *testing.T, got, want []model.QuotaRuleScope) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListQuotaRuleScopes = %+v, want %+v", got, want)
	}
}

// ListQuotaRuleScopes 只返回已配置规则的字段，按字段升序，并去重升序汇总有效单位。
func TestListQuotaRuleScopes(t *testing.T) {
	ctx := testCtx()

	t.Run("reports only configured fields", func(t *testing.T) {
		store := newTestStore(t)
		if _, err := store.GetSettings(ctx); err != nil {
			t.Fatalf("ensure settings: %v", err)
		}

		owner := createQuotaRuleUser(t, store, "owner", model.UserTypeUser, "")
		createQuotaRuleUser(t, store, "user-cost", model.UserTypeUser, quotaRuleCostJSON)
		createQuotaRuleUser(t, store, "project-cost", model.UserTypeProject, quotaRuleCostJSON)
		createQuotaRuleGroup(t, store, &model.Group{
			Name:                "cap-group",
			MemberTokenQuotaCap: quotaRuleTokenExplicitJSON,
			SharedTokenQuotaCap: quotaRuleCostJSON,
		})
		createQuotaRuleKey(t, store, owner.ID, quotaRuleTokenJSON)
		if _, err := store.UpdateSettings(ctx, map[string]any{
			"default_token_quota_rules": quotaRuleTokenJSON,
		}); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}

		got, err := store.ListQuotaRuleScopes(ctx)
		if err != nil {
			t.Fatalf("ListQuotaRuleScopes: %v", err)
		}
		want := []model.QuotaRuleScope{
			{Field: model.QuotaRuleFieldAPIKey, Rules: 1, Units: []string{model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldProject, Rules: 1, Units: []string{model.QuotaUnitCost}},
			{Field: model.QuotaRuleFieldSettingsDefault, Rules: 1, Units: []string{model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldGroupMemberCap, Rules: 1, Units: []string{model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldGroupSharedCap, Rules: 1, Units: []string{model.QuotaUnitCost}},
			{Field: model.QuotaRuleFieldUser, Rules: 1, Units: []string{model.QuotaUnitCost}},
		}
		assertQuotaScopes(t, got, want)
	})

	t.Run("counts rules and deduplicates units across rows", func(t *testing.T) {
		store := newTestStore(t)
		if _, err := store.GetSettings(ctx); err != nil {
			t.Fatalf("ensure settings: %v", err)
		}

		owner := createQuotaRuleUser(t, store, "owner", model.UserTypeUser, "")
		createQuotaRuleUser(t, store, "multi-unit-user", model.UserTypeUser,
			`[{"mode":"day","limit":1,"unit":"cost"},{"mode":"month","limit":2,"unit":"cost"},{"mode":"year","limit":3}]`)
		createQuotaRuleKey(t, store, owner.ID, quotaRuleTokenJSON)
		createQuotaRuleKey(t, store, owner.ID, `[{"mode":"day","limit":1},{"mode":"month","limit":2}]`)
		createQuotaRuleGroup(t, store, &model.Group{
			Name:                  "group-a",
			TokenQuotaRules:       `[{"mode":"day","limit":1},{"mode":"month","limit":2}]`,
			GlobalTokenQuotaRules: quotaRuleCostJSON,
			MemberTokenQuotaCap:   quotaRuleTokenJSON,
			SharedTokenQuotaCap:   quotaRuleCostJSON,
		})
		createQuotaRuleGroup(t, store, &model.Group{
			Name:                "group-b",
			TokenQuotaRules:     quotaRuleTokenJSON,
			MemberTokenQuotaCap: quotaRuleCostJSON,
			SharedTokenQuotaCap: quotaRuleTokenJSON,
		})
		if _, err := store.UpdateSettings(ctx, map[string]any{
			"global_token_quota_rules": `[{"mode":"day","limit":10,"unit":"cost"},{"mode":"month","limit":20,"unit":"cost"}]`,
		}); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}

		got, err := store.ListQuotaRuleScopes(ctx)
		if err != nil {
			t.Fatalf("ListQuotaRuleScopes: %v", err)
		}
		want := []model.QuotaRuleScope{
			{Field: model.QuotaRuleFieldAPIKey, Rules: 3, Units: []string{model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldSettingsGlobal, Rules: 2, Units: []string{model.QuotaUnitCost}},
			{Field: model.QuotaRuleFieldGroupShared, Rules: 1, Units: []string{model.QuotaUnitCost}},
			{Field: model.QuotaRuleFieldGroupMemberCap, Rules: 2, Units: []string{model.QuotaUnitCost, model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldGroupSharedCap, Rules: 2, Units: []string{model.QuotaUnitCost, model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldGroupMembers, Rules: 3, Units: []string{model.QuotaUnitToken}},
			{Field: model.QuotaRuleFieldUser, Rules: 3, Units: []string{model.QuotaUnitCost, model.QuotaUnitToken}},
		}
		assertQuotaScopes(t, got, want)
	})

	t.Run("ignores empty invalid empty-array and null values", func(t *testing.T) {
		store := newTestStore(t)
		if _, err := store.GetSettings(ctx); err != nil {
			t.Fatalf("ensure settings: %v", err)
		}

		owner := createQuotaRuleUser(t, store, "owner", model.UserTypeUser, "")
		createQuotaRuleUser(t, store, "empty-user", model.UserTypeUser, "")
		createQuotaRuleUser(t, store, "null-user", model.UserTypeUser, "null")
		createQuotaRuleUser(t, store, "invalid-project", model.UserTypeProject, `[{"unit":`)
		createQuotaRuleGroup(t, store, &model.Group{
			Name:                  "no-rules",
			TokenQuotaRules:       "",
			GlobalTokenQuotaRules: "[]",
			MemberTokenQuotaCap:   "null",
			SharedTokenQuotaCap:   "not-json",
		})
		createQuotaRuleKey(t, store, owner.ID, "[]")
		if _, err := store.UpdateSettings(ctx, map[string]any{
			"default_token_quota_rules": "",
			"global_token_quota_rules":  "[]",
		}); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}

		got, err := store.ListQuotaRuleScopes(ctx)
		if err != nil {
			t.Fatalf("ListQuotaRuleScopes: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("ListQuotaRuleScopes = %+v, want no scopes", got)
		}
	})

	t.Run("counts rules whose limit is -1", func(t *testing.T) {
		store := newTestStore(t)
		createQuotaRuleUser(t, store, "unlimited-cost-user", model.UserTypeUser,
			`[{"mode":"month","limit":-1,"unit":"cost"}]`)

		got, err := store.ListQuotaRuleScopes(ctx)
		if err != nil {
			t.Fatalf("ListQuotaRuleScopes: %v", err)
		}
		want := []model.QuotaRuleScope{
			{Field: model.QuotaRuleFieldUser, Rules: 1, Units: []string{model.QuotaUnitCost}},
		}
		assertQuotaScopes(t, got, want)
	})
}

// ResolveQuotaUnit 启动解析：空设置按存量规则推断并写回，非空设置只校验，冲突时报错不改写。
func TestResolveQuotaUnit(t *testing.T) {
	ctx := testCtx()

	t.Run("fresh database resolves token", func(t *testing.T) {
		store := newTestStore(t)
		got, err := store.ResolveQuotaUnit(ctx)
		if err != nil {
			t.Fatalf("ResolveQuotaUnit: %v", err)
		}
		if got != model.QuotaUnitToken {
			t.Fatalf("ResolveQuotaUnit = %q, want %q", got, model.QuotaUnitToken)
		}
		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.QuotaUnit != model.QuotaUnitToken {
			t.Fatalf("settings QuotaUnit = %q, want %q", st.QuotaUnit, model.QuotaUnitToken)
		}
	})

	t.Run("empty setting with token rules resolves token", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		clearQuotaUnit(t, store, dsn)
		createQuotaRuleUser(t, store, "token-user", model.UserTypeUser, quotaRuleTokenJSON)

		got, err := store.ResolveQuotaUnit(ctx)
		if err != nil {
			t.Fatalf("ResolveQuotaUnit: %v", err)
		}
		if got != model.QuotaUnitToken {
			t.Fatalf("ResolveQuotaUnit = %q, want %q", got, model.QuotaUnitToken)
		}
		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.QuotaUnit != model.QuotaUnitToken {
			t.Fatalf("settings QuotaUnit = %q, want %q after writeback", st.QuotaUnit, model.QuotaUnitToken)
		}
	})

	t.Run("empty setting with cost rules resolves cost", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		clearQuotaUnit(t, store, dsn)
		createQuotaRuleUser(t, store, "cost-user", model.UserTypeUser, quotaRuleCostJSON)
		createQuotaRuleGroup(t, store, &model.Group{
			Name:                "cost-cap-group",
			MemberTokenQuotaCap: quotaRuleCostJSON,
		})

		got, err := store.ResolveQuotaUnit(ctx)
		if err != nil {
			t.Fatalf("ResolveQuotaUnit: %v", err)
		}
		if got != model.QuotaUnitCost {
			t.Fatalf("ResolveQuotaUnit = %q, want %q", got, model.QuotaUnitCost)
		}
		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.QuotaUnit != model.QuotaUnitCost {
			t.Fatalf("settings QuotaUnit = %q, want %q after writeback", st.QuotaUnit, model.QuotaUnitCost)
		}
	})

	t.Run("empty setting counts limit -1 rule", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		clearQuotaUnit(t, store, dsn)
		createQuotaRuleUser(t, store, "unlimited-cost-user", model.UserTypeUser,
			`[{"mode":"month","limit":-1,"unit":"cost"}]`)

		got, err := store.ResolveQuotaUnit(ctx)
		if err != nil {
			t.Fatalf("ResolveQuotaUnit: %v", err)
		}
		if got != model.QuotaUnitCost {
			t.Fatalf("ResolveQuotaUnit = %q, want %q", got, model.QuotaUnitCost)
		}
	})

	t.Run("empty setting with mixed units fails without writing", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		clearQuotaUnit(t, store, dsn)
		freezeSettingsUpdatedAt(t, dsn)

		owner := createQuotaRuleUser(t, store, "mixed-owner", model.UserTypeUser, "")
		user := createQuotaRuleUser(t, store, "mixed-user", model.UserTypeUser, quotaRuleTokenJSON)
		key := createQuotaRuleKey(t, store, owner.ID, quotaRuleCostJSON)

		_, err := store.ResolveQuotaUnit(ctx)
		if err == nil {
			t.Fatal("ResolveQuotaUnit succeeded, want mixed-unit error")
		}
		for _, want := range []string{
			"quota rules use mixed units",
			model.QuotaRuleFieldUser,
			model.QuotaRuleFieldAPIKey,
		} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("ResolveQuotaUnit error = %q, want it to contain %q", err.Error(), want)
			}
		}

		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.QuotaUnit != "" {
			t.Fatalf("settings QuotaUnit = %q after failed resolve, want empty", st.QuotaUnit)
		}
		assertSettingsNotRewritten(t, dsn)

		reloadedUser, err := store.GetUserByID(ctx, user.ID)
		if err != nil {
			t.Fatalf("GetUserByID: %v", err)
		}
		if reloadedUser.TokenQuotaRules != quotaRuleTokenJSON {
			t.Fatalf("user rules = %q after failed resolve, want %q", reloadedUser.TokenQuotaRules, quotaRuleTokenJSON)
		}
		reloadedKey, err := store.GetAPIKeyByID(ctx, key.ID)
		if err != nil {
			t.Fatalf("GetAPIKeyByID: %v", err)
		}
		if reloadedKey.TokenQuotaRules != quotaRuleCostJSON {
			t.Fatalf("key rules = %q after failed resolve, want %q", reloadedKey.TokenQuotaRules, quotaRuleCostJSON)
		}
	})

	t.Run("configured unit conflicts with existing rules", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		if _, err := store.GetSettings(ctx); err != nil {
			t.Fatalf("ensure settings: %v", err)
		}
		if _, err := store.UpdateSettings(ctx, map[string]any{"quota_unit": model.QuotaUnitToken}); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}
		freezeSettingsUpdatedAt(t, dsn)
		user := createQuotaRuleUser(t, store, "cost-user", model.UserTypeUser, quotaRuleCostJSON)

		_, err := store.ResolveQuotaUnit(ctx)
		if err == nil {
			t.Fatal("ResolveQuotaUnit succeeded, want conflict error")
		}
		for _, want := range []string{"quota_unit", model.QuotaRuleFieldUser} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("ResolveQuotaUnit error = %q, want it to contain %q", err.Error(), want)
			}
		}

		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.QuotaUnit != model.QuotaUnitToken {
			t.Fatalf("settings QuotaUnit = %q after failed resolve, want %q", st.QuotaUnit, model.QuotaUnitToken)
		}
		assertSettingsNotRewritten(t, dsn)

		reloadedUser, err := store.GetUserByID(ctx, user.ID)
		if err != nil {
			t.Fatalf("GetUserByID: %v", err)
		}
		if reloadedUser.TokenQuotaRules != quotaRuleCostJSON {
			t.Fatalf("user rules = %q after failed resolve, want %q", reloadedUser.TokenQuotaRules, quotaRuleCostJSON)
		}
	})

	t.Run("compliant configuration only validates on repeat", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		if _, err := store.GetSettings(ctx); err != nil {
			t.Fatalf("ensure settings: %v", err)
		}
		if _, err := store.UpdateSettings(ctx, map[string]any{"quota_unit": model.QuotaUnitCost}); err != nil {
			t.Fatalf("UpdateSettings: %v", err)
		}
		createQuotaRuleUser(t, store, "cost-user", model.UserTypeUser, quotaRuleCostJSON)
		createQuotaRuleGroup(t, store, &model.Group{
			Name:                "cost-cap-group",
			MemberTokenQuotaCap: quotaRuleCostJSON,
		})
		freezeSettingsUpdatedAt(t, dsn)

		for range 2 {
			got, err := store.ResolveQuotaUnit(ctx)
			if err != nil {
				t.Fatalf("ResolveQuotaUnit: %v", err)
			}
			if got != model.QuotaUnitCost {
				t.Fatalf("ResolveQuotaUnit = %q, want %q", got, model.QuotaUnitCost)
			}
		}
		assertSettingsNotRewritten(t, dsn)
	})

	t.Run("soft-deleted user rules are ignored", func(t *testing.T) {
		store, dsn := newTestStoreAt(t)
		clearQuotaUnit(t, store, dsn)
		deleted := createQuotaRuleUser(t, store, "deleted-user", model.UserTypeUser, quotaRuleCostJSON)
		if err := store.DeleteUser(ctx, deleted.ID); err != nil {
			t.Fatalf("DeleteUser: %v", err)
		}

		// 确认这是软删除：行与规则仍在表中，仅靠默认作用域排除。
		db := openReadDB(t, dsn)
		var remaining int64
		if err := db.Raw(
			"SELECT COUNT(*) FROM users WHERE id = ? AND token_quota_rules = ?",
			deleted.ID,
			quotaRuleCostJSON,
		).Scan(&remaining).Error; err != nil {
			t.Fatalf("read soft-deleted user row: %v", err)
		}
		if remaining != 1 {
			t.Fatalf("soft-deleted user rows remaining = %d, want 1", remaining)
		}

		got, err := store.ResolveQuotaUnit(ctx)
		if err != nil {
			t.Fatalf("ResolveQuotaUnit: %v", err)
		}
		if got != model.QuotaUnitToken {
			t.Fatalf("ResolveQuotaUnit = %q, want %q (soft-deleted rules ignored)", got, model.QuotaUnitToken)
		}
		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.QuotaUnit != model.QuotaUnitToken {
			t.Fatalf("settings QuotaUnit = %q, want %q", st.QuotaUnit, model.QuotaUnitToken)
		}
	})
}
