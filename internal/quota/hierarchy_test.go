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

package quota_test

import (
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// mustSetKeyRules 更新密钥规则并返回更新后的密钥实体。
func mustSetKeyRules(t *testing.T, store *model.Store, keyID uint, rules string) *model.APIKey {
	t.Helper()
	key, err := store.UpdateAPIKey(testCtx(), keyID, map[string]any{"token_quota_rules": rules})
	if err != nil {
		t.Fatalf("update key rules: %v", err)
	}
	return key
}

// assertSoftAlert 逐字段断言软告警快照（WindowEnd 按值比较）。
func assertSoftAlert(t *testing.T, got, want quota.SoftAlert) {
	t.Helper()
	if got.Scope != want.Scope || got.ScopeID != want.ScopeID ||
		got.RuleIndex != want.RuleIndex || got.Mode != want.Mode ||
		got.Unit != want.Unit || got.Used != want.Used ||
		got.SoftLimit != want.SoftLimit || got.Limit != want.Limit ||
		got.WindowStart != want.WindowStart || !sameInt64(got.WindowEnd, want.WindowEnd) {
		t.Fatalf("SoftAlert = %+v, want %+v", got, want)
	}
}

// TestCheckRequest_OrgAndGroupBudgetsBothApply 证明 Org 与 Group 预算同时生效：
// 先用组规则命中（kind=group），再提高组限额并增加用量使站点规则命中（kind=global）。
func TestCheckRequest_OrgAndGroupBudgetsBothApply(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUser(t, store, "u-org-group")
	g := mustCreateGroupWithGlobal(t, store, "team-a", "[]", `[{"mode":"day","limit":50}]`)
	key := mustCreateKey(t, store, u.ID, g.ID)
	mustSetSettings(t, store, "[]", `[{"mode":"day","limit":100}]`, "site")
	mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 60, now)

	st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindGroup, Used: 60, Limit: 50, RetryAfter: 10 * time.Hour,
	})
	if len(alerts) != 0 {
		t.Fatalf("alerts = %+v, want empty when group limit exceeded", alerts)
	}

	// 提高组限额后，Org 站点规则仍然生效（Group 不再覆盖 Org）。
	if _, err := store.UpdateGroup(testCtx(), g.ID, map[string]any{
		"global_token_quota_rules": `[{"mode":"day","limit":1000}]`,
	}); err != nil {
		t.Fatalf("update group rules: %v", err)
	}
	mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 60, now)
	st, alerts = quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindGlobal, Used: 120, Limit: 100, RetryAfter: 10 * time.Hour,
	})
	if len(alerts) != 0 {
		t.Fatalf("alerts = %+v, want empty when org limit exceeded", alerts)
	}
}

// TestCheckRequest_UserBudgetPrecedence 覆盖用户规则 fallback 链：
// 个人规则 → 组策略 → 站点默认；非法 JSON 视为未配置，[] 显式不限并终止回退。
func TestCheckRequest_UserBudgetPrecedence(t *testing.T) {
	cases := []struct {
		name         string
		userRules    string
		groupRules   string
		orgRules     string
		defaultRules string
		wantExceeded bool
		wantLimit    int
	}{
		{
			name:         "personal rules take precedence",
			userRules:    `[{"mode":"day","limit":50}]`,
			groupRules:   `[{"mode":"day","limit":500}]`,
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":900}]`,
			wantExceeded: true,
			wantLimit:    50,
		},
		{
			name:         "empty personal rules fall back to group",
			userRules:    "",
			groupRules:   `[{"mode":"day","limit":50}]`,
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":900}]`,
			wantExceeded: true,
			wantLimit:    50,
		},
		{
			name:         "invalid personal rules json fall back to group",
			userRules:    "not-json",
			groupRules:   `[{"mode":"day","limit":50}]`,
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":900}]`,
			wantExceeded: true,
			wantLimit:    50,
		},
		{
			name:         "empty group rules fall back to site default",
			userRules:    "",
			groupRules:   "",
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":50}]`,
			wantExceeded: true,
			wantLimit:    50,
		},
		{
			name:         "invalid group rules json fall back to site default",
			userRules:    "",
			groupRules:   "not-json",
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":50}]`,
			wantExceeded: true,
			wantLimit:    50,
		},
		{
			name:         "explicit empty personal rules terminate fallback",
			userRules:    "[]",
			groupRules:   `[{"mode":"day","limit":50}]`,
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":50}]`,
			wantExceeded: false,
		},
		{
			name:         "explicit empty group rules terminate fallback",
			userRules:    "",
			groupRules:   "[]",
			orgRules:     "[]",
			defaultRules: `[{"mode":"day","limit":50}]`,
			wantExceeded: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			now := localTime(t, "2026-04-03 14:00:00")
			u := mustCreateUserWithRules(t, store, "u-precedence", tc.userRules)
			g := mustCreateGroupWithGlobal(t, store, "g-precedence", tc.groupRules, "")
			key := mustCreateKey(t, store, u.ID, g.ID)
			mustSetSettings(t, store, tc.defaultRules, tc.orgRules, "site")
			mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 60, now)

			st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
			if tc.wantExceeded {
				assertStatus(t, st, quota.Status{
					Exceeded: true, Kind: kindUser, Used: 60, Limit: tc.wantLimit, RetryAfter: 10 * time.Hour,
				})
			} else {
				assertStatus(t, st, quota.Status{})
			}
			if len(alerts) != 0 {
				t.Fatalf("alerts = %+v, want empty", alerts)
			}
		})
	}
}

// TestCheckRequest_UserUsageSpansKeys 证明同一用户名下多把 Key 的用量均计入用户限额。
func TestCheckRequest_UserUsageSpansKeys(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUserWithRules(t, store, "u-multi-key", `[{"mode":"day","limit":50}]`)
	g := mustCreateGroup(t, store, "g-multi-key", "")
	key1 := mustCreateKey(t, store, u.ID, g.ID)
	key2 := mustCreateKey(t, store, u.ID, g.ID)
	mustSetSettings(t, store, "[]", "[]", "site")
	mustLogKeyUsage(t, store, key1.ID, u.ID, g.ID, 30, now)
	mustLogKeyUsage(t, store, key2.ID, u.ID, g.ID, 25, now)

	st, _ := quota.CheckRequest(testCtx(), store, key1, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindUser, Used: 55, Limit: 50, RetryAfter: 10 * time.Hour,
	})
}

// TestCheckRequest_ModelDailyOrder 证明检查顺序为 Org → 模型日配额 → Group → User → Key：
// 即使 User/Key 也将超额，模型日配额先命中。
func TestCheckRequest_ModelDailyOrder(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUserWithRules(t, store, "u-model-order", `[{"mode":"day","limit":1}]`)
	g := mustCreateGroupWithGlobal(t, store, "g-model-order", "", "[]")
	key := mustCreateKey(t, store, u.ID, g.ID)
	m := mustCreateModel(t, store, "m-model-order", 500000)
	mustSetSettings(t, store, "[]", `[{"mode":"day","limit":1000}]`, "site")
	mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 10, now)
	mustSumDailyUsage(t, store, u.ID, m.ID, 500000)

	st, alerts := quota.CheckRequest(testCtx(), store, key, ref(m, m.QuotaDay), now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindModel, Used: 500000, Limit: 500000, RetryAfter: 10 * time.Hour,
	})
	if len(alerts) != 0 {
		t.Fatalf("alerts = %+v, want empty when hard exceeded", alerts)
	}
}

// TestCheckRequest_SoftAlertOncePerWindow 证明 Group 与 Key 的软预算各触发一次，
// 同一窗口重复请求不再返回告警，推进到下一日窗口后再次触发，并落库 quota_soft_alerts。
func TestCheckRequest_SoftAlertOncePerWindow(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUser(t, store, "u-soft-alert")
	g := mustCreateGroupWithGlobal(t, store, "g-soft-alert", "[]",
		`[{"mode":"day","limit":100,"soft_limit":50}]`)
	key := mustCreateKey(t, store, u.ID, g.ID)
	key = mustSetKeyRules(t, store, key.ID, `[{"mode":"day","limit":80,"soft_limit":30}]`)
	mustSetSettings(t, store, "[]", "[]", "site")
	mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 60, now)

	windowStart := localTime(t, "2026-04-03 00:00:00").Unix()
	windowEnd := localTime(t, "2026-04-04 00:00:00").Unix()

	st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 2 {
		t.Fatalf("alerts len = %d (%+v), want 2", len(alerts), alerts)
	}
	byScope := make(map[string]quota.SoftAlert, len(alerts))
	for _, a := range alerts {
		byScope[a.Scope] = a
	}
	assertSoftAlert(t, byScope["group"], quota.SoftAlert{
		Scope: kindGroup, ScopeID: g.ID, RuleIndex: 0, Mode: quota.ModeDay,
		Unit: quota.UnitToken, Used: 60, SoftLimit: 50, Limit: 100,
		WindowStart: windowStart, WindowEnd: i64(windowEnd),
	})
	assertSoftAlert(t, byScope["key"], quota.SoftAlert{
		Scope: kindKey, ScopeID: key.ID, RuleIndex: 0, Mode: quota.ModeDay,
		Unit: quota.UnitToken, Used: 60, SoftLimit: 30, Limit: 80,
		WindowStart: windowStart, WindowEnd: i64(windowEnd),
	})

	var rows []model.QuotaSoftAlert
	if err := store.UnscopedDB().Find(&rows).Error; err != nil {
		t.Fatalf("query soft alerts: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("quota_soft_alerts rows = %d, want 2", len(rows))
	}
	for _, row := range rows {
		if row.RuleIndex != 0 || row.WindowStart != windowStart {
			t.Fatalf("soft alert row = %+v, want rule_index=0 window_start=%d", row, windowStart)
		}
		switch row.Scope {
		case kindGroup:
			if row.ScopeID != g.ID {
				t.Fatalf("group scope_id = %d, want %d", row.ScopeID, g.ID)
			}
		case kindKey:
			if row.ScopeID != key.ID {
				t.Fatalf("key scope_id = %d, want %d", row.ScopeID, key.ID)
			}
		default:
			t.Fatalf("unexpected soft alert scope %q", row.Scope)
		}
	}

	// 同一窗口第二次请求不再返回告警。
	st, alerts = quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 0 {
		t.Fatalf("second call alerts = %+v, want empty", alerts)
	}

	// 推进到下一日窗口并产生新用量 → 再次触发 2 条告警。
	next := now.Add(24 * time.Hour)
	mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 60, next)
	st, alerts = quota.CheckRequest(testCtx(), store, key, nil, next)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 2 {
		t.Fatalf("next window alerts = %d (%+v), want 2", len(alerts), alerts)
	}
	rows = nil
	if err := store.UnscopedDB().Find(&rows).Error; err != nil {
		t.Fatalf("query soft alerts again: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("quota_soft_alerts rows after next window = %d, want 4", len(rows))
	}
}

// TestCheckRequest_NoSoftAlertWhenHardExceeded 证明任一硬检查超限时不返回软告警。
func TestCheckRequest_NoSoftAlertWhenHardExceeded(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUser(t, store, "u-hard-soft")
	g := mustCreateGroupWithGlobal(t, store, "g-hard-soft", "[]",
		`[{"mode":"day","limit":100,"soft_limit":40}]`)
	key := mustCreateKey(t, store, u.ID, g.ID)
	key = mustSetKeyRules(t, store, key.ID, `[{"mode":"day","limit":50,"soft_limit":30}]`)
	mustSetSettings(t, store, "[]", "[]", "site")
	mustLogKeyUsage(t, store, key.ID, u.ID, g.ID, 60, now)

	st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindKey, Used: 60, Limit: 50, RetryAfter: 10 * time.Hour,
	})
	if len(alerts) != 0 {
		t.Fatalf("alerts = %+v, want empty when hard limit exceeded", alerts)
	}
	var n int64
	if err := store.UnscopedDB().Model(&model.QuotaSoftAlert{}).Count(&n).Error; err != nil {
		t.Fatalf("count soft alerts: %v", err)
	}
	if n != 0 {
		t.Fatalf("quota_soft_alerts rows = %d, want 0", n)
	}
}

// TestCheckRequest_CostSoftAlert 证明 cost 规则按 SoftLimit × 1e9 纳元比较软阈值。
func TestCheckRequest_CostSoftAlert(t *testing.T) {
	store := newTestStore(t)
	u := mustCreateUser(t, store, "u-cost-soft")
	g := mustCreateGroup(t, store, "g-cost-soft", "")
	key := mustCreateKey(t, store, u.ID, g.ID)
	key = mustSetKeyRules(t, store, key.ID, `[{"mode":"day","limit":5,"unit":"cost","soft_limit":2}]`)
	mustSetSettings(t, store, "[]", "[]", "site")

	now := localTime(t, "2026-04-03 14:00:00")
	windowStart := localTime(t, "2026-04-03 00:00:00").Unix()
	windowEnd := localTime(t, "2026-04-04 00:00:00").Unix()

	// 1.0 元（1e9 纳元）低于软阈值 2×1e9，不告警。
	mustLogKeyUsageCost(t, store, key.ID, u.ID, g.ID, 1, 1_000_000_000, now)
	st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 0 {
		t.Fatalf("alerts below soft limit = %+v, want empty", alerts)
	}

	// 再记 1.5 元 → 合计 2.5 元 ≥ 2×1e9 且 < 5×1e9，触发软告警。
	mustLogKeyUsageCost(t, store, key.ID, u.ID, g.ID, 1, 1_500_000_000, now)
	st, alerts = quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 1 {
		t.Fatalf("alerts len = %d (%+v), want 1", len(alerts), alerts)
	}
	assertSoftAlert(t, alerts[0], quota.SoftAlert{
		Scope: kindKey, ScopeID: key.ID, RuleIndex: 0, Mode: quota.ModeDay,
		Unit: quota.UnitCost, Used: 2_500_000_000, SoftLimit: 2, Limit: 5,
		WindowStart: windowStart, WindowEnd: i64(windowEnd),
	})
}
