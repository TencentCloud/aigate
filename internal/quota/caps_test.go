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

	"aigate/internal/model"
	"aigate/internal/quota"
)

// mustSetGroupCaps 更新分组的成员预算上限与共享预算上限。
func mustSetGroupCaps(t *testing.T, store *model.Store, g *model.Group, memberCap, sharedCap string) {
	t.Helper()
	if _, err := store.UpdateGroup(testCtx(), g.ID, map[string]any{
		"member_token_quota_cap": memberCap,
		"shared_token_quota_cap": sharedCap,
	}); err != nil {
		t.Fatalf("update group caps: %v", err)
	}
}

// TestResolveUserRulesIncludesMemberCap 证明成员预算上限规则作为独立规则层追加到生效规则尾部：
// 基础规则（个人/组默认/站点默认）保持原解析，上限规则即使基础为 "[]" 也追加；非法上限忽略。
func TestResolveUserRulesIncludesMemberCap(t *testing.T) {
	t.Run("explicit empty base plus valid cap", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		g := mustCreateGroupUnder(t, store, "g", "[]", "", 0)
		mustSetGroupCaps(t, store, g, `[{"mode":"day","limit":10}]`, "")

		rules, err := quota.ResolveUserRules(testCtx(), store, 0, g.ID, localTime(t, "2026-04-03 14:00:00"))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if rules == nil {
			t.Fatal("rules = nil, want non-nil cap rules")
		}
		assertRules(t, rules, `[{"mode":"day","limit":10}]`)
	})

	t.Run("personal rules plus ancestor caps appended at tail", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		u := mustCreateUserWithRules(t, store, "u-caps", `[{"mode":"day","limit":5}]`)
		root := mustCreateGroupUnder(t, store, "root", "[]", "", 0)
		mustSetGroupCaps(t, store, root, `[{"mode":"year","limit":100}]`, "")
		child := mustCreateGroupUnder(t, store, "child", "", "", root.ID)
		mustSetGroupCaps(t, store, child, `[{"mode":"month","limit":9}]`, "")

		rules, err := quota.ResolveUserRules(testCtx(), store, u.ID, child.ID, localTime(t, "2026-04-03 14:00:00"))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		// 顺序：个人规则 → 根组 cap → 子组 cap。
		assertRules(t, rules, `[{"mode":"day","limit":5},{"mode":"year","limit":100},{"mode":"month","limit":9}]`)
	})

	t.Run("invalid cap ignored", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		g := mustCreateGroupUnder(t, store, "g", `[{"mode":"day","limit":20}]`, "", 0)
		mustSetGroupCaps(t, store, g, "not-json", "")

		rules, err := quota.ResolveUserRules(testCtx(), store, 0, g.ID, localTime(t, "2026-04-03 14:00:00"))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		assertRules(t, rules, `[{"mode":"day","limit":20}]`)
	})

	t.Run("explicit unlimited base without valid cap stays empty non-nil", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		g := mustCreateGroupUnder(t, store, "g", "[]", "", 0)
		mustSetGroupCaps(t, store, g, `{"bad"`, "")

		rules, err := quota.ResolveUserRules(testCtx(), store, 0, g.ID, localTime(t, "2026-04-03 14:00:00"))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if rules == nil {
			t.Fatal("rules = nil, want explicit empty non-nil slice")
		}
		assertRules(t, rules, `[]`)
	})

	t.Run("cap on deleted group is excluded", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		g := mustCreateGroupUnder(t, store, "gone", "[]", "", 0)
		mustSetGroupCaps(t, store, g, `[{"mode":"day","limit":10}]`, "")
		if err := store.DeleteGroup(testCtx(), g.ID); err != nil {
			t.Fatalf("delete group: %v", err)
		}

		rules, err := quota.ResolveUserRules(testCtx(), store, 0, g.ID, localTime(t, "2026-04-03 14:00:00"))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		assertRules(t, rules, `[]`)
	})
}

// TestResolveGroupRuleLayersIncludesSharedCap 证明组共享预算层同时纳入分配规则与共享预算上限规则：
// 分配为空、上限非空时该层仍返回；两者都在同层按「分配 → 上限」顺序合并；都为空则跳过。
func TestResolveGroupRuleLayersIncludesSharedCap(t *testing.T) {
	store := newTestStore(t)
	root := mustCreateGroupUnder(t, store, "root", "", "", 0)
	mustSetGroupCaps(t, store, root, "", `[{"mode":"day","limit":100}]`)
	child := mustCreateGroupUnder(t, store, "child", "", `[{"mode":"day","limit":20}]`, root.ID)
	mustSetGroupCaps(t, store, child, "", `[{"mode":"month","limit":50}]`)
	leaf := mustCreateGroupUnder(t, store, "leaf", "", "", child.ID)
	mustSetGroupCaps(t, store, leaf, "", "")
	invalid := mustCreateGroupUnder(t, store, "invalid", "", "", 0)
	mustSetGroupCaps(t, store, invalid, "", "not-json")
	unlimited := mustCreateGroupUnder(t, store, "unlimited", "", "[]", 0)
	mustSetGroupCaps(t, store, unlimited, "", "[]")

	t.Run("allocation empty cap non-empty still returns layer", func(t *testing.T) {
		layers, err := quota.ResolveGroupRuleLayers(testCtx(), store, root.ID)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(layers) != 1 || layers[0].GroupID != root.ID {
			t.Fatalf("layers = %+v, want single root layer", layers)
		}
		assertRules(t, layers[0].Rules, `[{"mode":"day","limit":100}]`)
	})

	t.Run("allocation and cap merged in same layer", func(t *testing.T) {
		layers, err := quota.ResolveGroupRuleLayers(testCtx(), store, leaf.ID)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(layers) != 2 {
			t.Fatalf("layers len = %d, want 2 (root and child, leaf skipped): %+v", len(layers), layers)
		}
		if layers[0].GroupID != root.ID || layers[1].GroupID != child.ID {
			t.Fatalf("layer group ids = [%d %d], want [%d %d]",
				layers[0].GroupID, layers[1].GroupID, root.ID, child.ID)
		}
		assertRules(t, layers[1].Rules, `[{"mode":"day","limit":20},{"mode":"month","limit":50}]`)
	})

	t.Run("invalid or empty caps do not create layers", func(t *testing.T) {
		for _, id := range []uint{invalid.ID, unlimited.ID} {
			layers, err := quota.ResolveGroupRuleLayers(testCtx(), store, id)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if len(layers) != 0 {
				t.Fatalf("layers for group %d = %+v, want none", id, layers)
			}
		}
	})
}
