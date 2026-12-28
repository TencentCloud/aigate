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
	"fmt"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// mustCreateGroupUnder 入库一个挂在 parentID 下的分组（parentID=0 表示根分组）。
func mustCreateGroupUnder(
	t *testing.T,
	store *model.Store,
	name, userRules, globalRules string,
	parentID uint,
) *model.Group {
	t.Helper()
	g := &model.Group{
		Name:                  name,
		ParentGroupID:         parentID,
		TokenQuotaRules:       userRules,
		GlobalTokenQuotaRules: globalRules,
	}
	if err := store.CreateGroup(testCtx(), g); err != nil {
		t.Fatalf("create group %q: %v", name, err)
	}
	return g
}

// mustInsertUsageFlag 写入一条可显式指定是否计入配额（count_toward_quota）的用量日志。
func mustInsertUsageFlag(
	t *testing.T,
	store *model.Store,
	groupID uint,
	tokens int,
	costNanos int64,
	at time.Time,
	toward bool,
) {
	t.Helper()
	entry := &model.LLMUsageLog{
		GroupID:           groupID,
		TotalTokens:       tokens,
		CostPlatformNanos: costNanos,
		CreatedAt:         at.UTC(),
	}
	entry.SetCountTowardQuota(toward)
	if err := store.InsertUsageLog(testCtx(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
}

// TestResolveGroupRuleLayers_RootToLeafAndSubtrees 证明祖先层按根→叶顺序返回，
// 每层携带该祖先整棵子树的 ID（含已软删除后代），空串/非法 JSON/[] 的层被跳过。
func TestResolveGroupRuleLayers_RootToLeafAndSubtrees(t *testing.T) {
	store := newTestStore(t)
	root := mustCreateGroupUnder(t, store, "root", "[]", `[{"mode":"day","limit":100}]`, 0)
	mid := mustCreateGroupUnder(t, store, "mid", "", "not-json", root.ID)
	leaf := mustCreateGroupUnder(t, store, "leaf", "", `[{"mode":"day","limit":20}]`, mid.ID)
	kept := mustCreateGroupUnder(t, store, "kept", "", "", mid.ID)
	removed := mustCreateGroupUnder(t, store, "removed", "", "", mid.ID)
	if err := store.DeleteGroup(testCtx(), removed.ID); err != nil {
		t.Fatalf("delete group: %v", err)
	}

	layers, err := quota.ResolveGroupRuleLayers(testCtx(), store, leaf.ID)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(layers) != 2 {
		t.Fatalf("layers len = %d, want 2", len(layers))
	}
	if layers[0].GroupID != root.ID || layers[1].GroupID != leaf.ID {
		t.Fatalf("layer group ids = [%d %d], want root=%d leaf=%d",
			layers[0].GroupID, layers[1].GroupID, root.ID, leaf.ID)
	}
	wantRootSubtree := []uint{root.ID, mid.ID, leaf.ID, kept.ID, removed.ID}
	if !sameUintSlice(layers[0].SubtreeIDs, wantRootSubtree) {
		t.Fatalf("root subtree = %v, want %v", layers[0].SubtreeIDs, wantRootSubtree)
	}
	if !sameUintSlice(layers[1].SubtreeIDs, []uint{leaf.ID}) {
		t.Fatalf("leaf subtree = %v, want [%d]", layers[1].SubtreeIDs, leaf.ID)
	}
	assertRules(t, layers[0].Rules, `[{"mode":"day","limit":100}]`)
	assertRules(t, layers[1].Rules, `[{"mode":"day","limit":20}]`)
}

// TestResolveGroupRuleLayers_EmptyInputs 覆盖无分组、缺失分组、已删除分组与无规则链。
func TestResolveGroupRuleLayers_EmptyInputs(t *testing.T) {
	store := newTestStore(t)
	root := mustCreateGroupUnder(t, store, "root", "", `[{"mode":"day","limit":100}]`, 0)
	child := mustCreateGroupUnder(t, store, "child", "", "[]", root.ID)
	removed := mustCreateGroupUnder(t, store, "removed", "", `[{"mode":"month","limit":9}]`, 0)
	if err := store.DeleteGroup(testCtx(), removed.ID); err != nil {
		t.Fatalf("delete group: %v", err)
	}

	cases := []struct {
		name    string
		groupID uint
		want    int
	}{
		{name: "zero group id", groupID: 0, want: 0},
		{name: "missing group", groupID: 999999, want: 0},
		{name: "deleted group", groupID: removed.ID, want: 0},
		{name: "only unlimited layer", groupID: child.ID, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layers, err := quota.ResolveGroupRuleLayers(testCtx(), store, tc.groupID)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if len(layers) != tc.want {
				t.Fatalf("layers len = %d, want %d", len(layers), tc.want)
			}
		})
	}
}

// TestResolveUserRules_AncestorInheritance 覆盖成员默认规则沿活跃祖先链向上继承：
// 叶→根找第一个合法规则，空串/非法 JSON 继续，[] 终止并返回空规则，全无则站点默认。
func TestResolveUserRules_AncestorInheritance(t *testing.T) {
	defaultRules := `[{"mode":"year","limit":900}]`
	cases := []struct {
		name       string
		leafRules  string
		midRules   string
		rootRules  string
		wantRules  string
		wantNonNil bool
	}{
		{
			name:      "leaf valid rule wins over ancestors",
			leafRules: `[{"mode":"day","limit":10}]`,
			midRules:  `[{"mode":"day","limit":20}]`,
			rootRules: `[{"mode":"day","limit":30}]`,
			wantRules: `[{"mode":"day","limit":10}]`,
		},
		{
			name:      "leaf empty falls back to mid",
			midRules:  `[{"mode":"day","limit":20}]`,
			rootRules: `[{"mode":"day","limit":30}]`,
			wantRules: `[{"mode":"day","limit":20}]`,
		},
		{
			name:      "leaf invalid json falls back to root when mid also empty",
			leafRules: "not-json",
			rootRules: `[{"mode":"day","limit":30}]`,
			wantRules: `[{"mode":"day","limit":30}]`,
		},
		{
			name:       "leaf explicit unlimited terminates inheritance",
			leafRules:  "[]",
			midRules:   `[{"mode":"day","limit":20}]`,
			wantRules:  "[]",
			wantNonNil: true,
		},
		{
			name:       "mid explicit unlimited terminates root inheritance",
			midRules:   "[]",
			rootRules:  `[{"mode":"day","limit":30}]`,
			wantRules:  "[]",
			wantNonNil: true,
		},
		{
			name:      "all empty falls back to site default",
			leafRules: "",
			midRules:  "not-json",
			rootRules: "",
			wantRules: defaultRules,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			mustSetSettings(t, store, defaultRules, "[]", "site")
			root := mustCreateGroupUnder(t, store, "root", tc.rootRules, "", 0)
			mid := mustCreateGroupUnder(t, store, "mid", tc.midRules, "", root.ID)
			leaf := mustCreateGroupUnder(t, store, "leaf", tc.leafRules, "", mid.ID)

			rules, err := quota.ResolveUserRules(testCtx(), store, 0, leaf.ID, localTime(t, "2026-04-03 14:00:00"))
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if tc.wantNonNil && rules == nil {
				t.Fatalf("rules = nil, want empty non-nil slice")
			}
			assertRules(t, rules, tc.wantRules)
		})
	}

	t.Run("deleted key group falls back to site default", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, defaultRules, "[]", "site")
		root := mustCreateGroupUnder(t, store, "root", `[{"mode":"day","limit":30}]`, "", 0)
		leaf := mustCreateGroupUnder(t, store, "leaf", "", "", root.ID)
		if err := store.DeleteGroup(testCtx(), leaf.ID); err != nil {
			t.Fatalf("delete group: %v", err)
		}
		rules, err := quota.ResolveUserRules(testCtx(), store, 0, leaf.ID, localTime(t, "2026-04-03 14:00:00"))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		assertRules(t, rules, defaultRules)
	})
}

// TestSumGroupIDsInWindow 覆盖多分组 IN 求和：count_toward_quota 过滤、半开区间、空入参。
func TestSumGroupIDsInWindow(t *testing.T) {
	store := newTestStore(t)
	a := mustCreateGroup(t, store, "a", "")
	b := mustCreateGroup(t, store, "b", "")
	c := mustCreateGroup(t, store, "c", "")

	from := utc(2026, time.April, 3, 5, 0, 0)
	to := utc(2026, time.April, 3, 7, 0, 0)
	middle := utc(2026, time.April, 3, 6, 0, 0)
	mustInsertUsageFlag(t, store, a.ID, 10, 100, from, true)     // 下界包含
	mustInsertUsageFlag(t, store, b.ID, 20, 200, middle, true)   // 窗口内
	mustInsertUsageFlag(t, store, a.ID, 40, 400, to, true)       // 上界排除
	mustInsertUsageFlag(t, store, a.ID, 80, 800, middle, false)  // 不计配额
	mustInsertUsageFlag(t, store, c.ID, 160, 1600, middle, true) // 不在过滤集合

	tokens, err := store.SumGroupIDsTokensInWindow(testCtx(), []uint{a.ID, b.ID}, from, &to)
	if err != nil {
		t.Fatalf("sum tokens err = %v", err)
	}
	if tokens != 30 {
		t.Fatalf("tokens = %d, want 30", tokens)
	}
	cost, err := store.SumGroupIDsCostNanosInWindow(testCtx(), []uint{a.ID, b.ID}, from, &to)
	if err != nil {
		t.Fatalf("sum cost err = %v", err)
	}
	if cost != 300 {
		t.Fatalf("cost = %d, want 300", cost)
	}

	if n, err := store.SumGroupIDsTokensInWindow(testCtx(), nil, from, &to); err != nil || n != 0 {
		t.Fatalf("empty tokens = %d, err = %v, want 0, nil", n, err)
	}
	if n, err := store.SumGroupIDsCostNanosInWindow(testCtx(), []uint{}, from, &to); err != nil || n != 0 {
		t.Fatalf("empty cost = %d, err = %v, want 0, nil", n, err)
	}

	// to=nil 表示无上界，上界之外的用量也应计入。
	tokens, err = store.SumGroupIDsTokensInWindow(testCtx(), []uint{a.ID, b.ID}, from, nil)
	if err != nil {
		t.Fatalf("open-ended sum err = %v", err)
	}
	if tokens != 70 {
		t.Fatalf("open-ended tokens = %d, want 70", tokens)
	}
}

// TestCheckRequest_AncestorBudgetRollup 证明祖先预算按整棵子树用量判定：
// 子孙用量汇总到根；根先于子命中；子层也能用子孙汇总命中。
func TestCheckRequest_AncestorBudgetRollup(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUser(t, store, "u-rollup")
	root := mustCreateGroupUnder(t, store, "root", "[]", `[{"mode":"day","limit":40}]`, 0)
	mid := mustCreateGroupUnder(t, store, "mid", "", `[{"mode":"day","limit":30}]`, root.ID)
	leaf := mustCreateGroupUnder(t, store, "leaf", "", "", mid.ID)
	key := mustCreateKey(t, store, u.ID, leaf.ID)
	mustSetSettings(t, store, "[]", "[]", "site")

	// 用量分散在中间组与孙组：20 + 30 = 50，超过根预算 40 也超过中间组预算 30。
	mustLogKeyUsage(t, store, key.ID, u.ID, mid.ID, 20, now)
	mustLogKeyUsage(t, store, key.ID, u.ID, leaf.ID, 30, now)

	st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindGroup, Used: 50, Limit: 40, RetryAfter: 10 * time.Hour,
	})
	if len(alerts) != 0 {
		t.Fatalf("alerts = %+v, want empty when hard exceeded", alerts)
	}

	// 放宽根预算后，中间组预算先命中（仍计入孙组用量）。
	if _, err := store.UpdateGroup(testCtx(), root.ID, map[string]any{
		"global_token_quota_rules": `[{"mode":"day","limit":100}]`,
	}); err != nil {
		t.Fatalf("update root rules: %v", err)
	}
	st, _ = quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindGroup, Used: 50, Limit: 30, RetryAfter: 10 * time.Hour,
	})
}

// TestCheckRequest_InvalidAncestorLayerSkipped 证明某祖先层规则解析失效时只跳过该层，
// 后续祖先（更上层）仍会被判定，不发生短路。
func TestCheckRequest_InvalidAncestorLayerSkipped(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUser(t, store, "u-skip-layer")
	root := mustCreateGroupUnder(t, store, "root", "[]", `[{"mode":"day","limit":10}]`, 0)
	mid := mustCreateGroupUnder(t, store, "mid", "", "not-json", root.ID)
	leaf := mustCreateGroupUnder(t, store, "leaf", "", "", mid.ID)
	key := mustCreateKey(t, store, u.ID, leaf.ID)
	mustSetSettings(t, store, "[]", "[]", "site")
	mustLogKeyUsage(t, store, key.ID, u.ID, leaf.ID, 50, now)

	// 中间层非法 JSON 被跳过，根层预算仍命中。
	st, _ := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{
		Exceeded: true, Kind: kindGroup, Used: 50, Limit: 10, RetryAfter: 10 * time.Hour,
	})
}

// TestCheckRequest_AncestorSoftAlerts 证明软告警沿活跃祖先链逐层判定，
// ScopeID 落到对应祖先组，且同窗口内各自去重。
func TestCheckRequest_AncestorSoftAlerts(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	u := mustCreateUser(t, store, "u-soft-chain")
	root := mustCreateGroupUnder(t, store, "root", "[]",
		`[{"mode":"day","limit":100,"soft_limit":40}]`, 0)
	mid := mustCreateGroupUnder(t, store, "mid", "",
		`[{"mode":"day","limit":100,"soft_limit":50}]`, root.ID)
	leaf := mustCreateGroupUnder(t, store, "leaf", "", "", mid.ID)
	key := mustCreateKey(t, store, u.ID, leaf.ID)
	mustSetSettings(t, store, "[]", "[]", "site")
	mustLogKeyUsage(t, store, key.ID, u.ID, leaf.ID, 60, now)

	windowStart := localTime(t, "2026-04-03 00:00:00").Unix()
	windowEnd := localTime(t, "2026-04-04 00:00:00").Unix()

	st, alerts := quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 2 {
		t.Fatalf("alerts len = %d (%+v), want 2", len(alerts), alerts)
	}
	byID := make(map[uint]quota.SoftAlert, len(alerts))
	for _, a := range alerts {
		if a.Scope != kindGroup {
			t.Fatalf("alert scope = %q, want %q", a.Scope, kindGroup)
		}
		byID[a.ScopeID] = a
	}
	assertSoftAlert(t, byID[root.ID], quota.SoftAlert{
		Scope: kindGroup, ScopeID: root.ID, RuleIndex: 0, Mode: quota.ModeDay,
		Unit: quota.UnitToken, Used: 60, SoftLimit: 40, Limit: 100,
		WindowStart: windowStart, WindowEnd: i64(windowEnd),
	})
	assertSoftAlert(t, byID[mid.ID], quota.SoftAlert{
		Scope: kindGroup, ScopeID: mid.ID, RuleIndex: 0, Mode: quota.ModeDay,
		Unit: quota.UnitToken, Used: 60, SoftLimit: 50, Limit: 100,
		WindowStart: windowStart, WindowEnd: i64(windowEnd),
	})

	// 同一窗口重复请求不再返回告警。
	st, alerts = quota.CheckRequest(testCtx(), store, key, nil, now)
	assertStatus(t, st, quota.Status{})
	if len(alerts) != 0 {
		t.Fatalf("second call alerts = %+v, want empty", alerts)
	}

	var rows []model.QuotaSoftAlert
	if err := store.UnscopedDB().Find(&rows).Error; err != nil {
		t.Fatalf("list soft alerts: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("quota_soft_alerts rows = %d, want 2", len(rows))
	}
	rowIDs := make(map[uint]bool, len(rows))
	for _, row := range rows {
		rowIDs[row.ScopeID] = true
	}
	if !rowIDs[root.ID] || !rowIDs[mid.ID] {
		t.Fatalf("soft alert rows scope ids = %v, want %d and %d", rowIDs, root.ID, mid.ID)
	}
}

// sameUintSlice 按顺序比较两个 uint 切片。
func sameUintSlice(got, want []uint) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestGroupRuleUsages(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-04-03 14:00:00")
	future := localTime(t, "2026-04-05 00:00:00").Unix()
	root := mustCreateGroupUnder(t, store, "root", "", "", 0)
	child := mustCreateGroupUnder(t, store, "child", "", "", root.ID)
	sibling := mustCreateGroupUnder(t, store, "sibling", "", "", 0)
	mustInsertUsageFlag(t, store, root.ID, 10, 1_000_000_000, now, true)
	mustInsertUsageFlag(t, store, child.ID, 20, 2_000_000_000, now, true)
	mustInsertUsageFlag(t, store, sibling.ID, 30, 3_000_000_000, now, true)
	mustInsertUsageFlag(t, store, root.ID, 5, 4_000_000_000, now, false)

	rules := mustParseRules(t, fmt.Sprintf(`[
		{"mode":"day","limit":100},
		{"mode":"month","limit":5,"unit":"cost"},
		{"mode":"custom","limit":10,"start":%d,"refresh":"daily"}
	]`, future))

	usages, err := quota.GroupRuleUsages(testCtx(), store, root.ID, rules, now)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(usages) != 3 {
		t.Fatalf("usages len = %d, want 3", len(usages))
	}
	if !usages[0].Active || usages[0].Used != 30 || usages[0].Unit != quota.UnitToken {
		t.Fatalf("token usage = %+v, want active=true used=30", usages[0])
	}
	if !usages[1].Active || usages[1].Used != 3_000_000_000 || usages[1].Unit != quota.UnitCost {
		t.Fatalf("cost usage = %+v, want active=true used=3000000000", usages[1])
	}
	if usages[2].Active || usages[2].Used != 0 {
		t.Fatalf("future rule = %+v, want inactive with 0 usage", usages[2])
	}
	if missing, err := quota.GroupRuleUsages(testCtx(), store, 999999, rules, now); err != nil || len(missing) != 0 {
		t.Fatalf("missing group = (%v, %v), want empty/nil", missing, err)
	}
	if empty, err := quota.GroupRuleUsages(testCtx(), store, root.ID, nil, now); err != nil || len(empty) != 0 {
		t.Fatalf("no rules = (%v, %v), want empty/nil", empty, err)
	}
}
