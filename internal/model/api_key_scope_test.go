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
	"errors"
	"fmt"
	"testing"

	"aigate/internal/model"
)

// TestLookupServiceModel_AllowedScope 覆盖数据面模型授权的生效顺序：
// Key 绑定校验之后，还要满足 Key 所在分组与成员（Key 的 user_id）的有效允许模型集合；
// 分组与成员都没有白名单时保持既有行为（仅受密钥绑定限制）。
func TestLookupServiceModel_AllowedScope(t *testing.T) {
	store := newTestStore(t)
	up := mustCreateProviderModel(t, store, "scope-upstream")
	a := mustCreateServiceModel(t, store, "scope-a")
	b := mustCreateServiceModel(t, store, "scope-b")
	mustCreateRouteTarget(t, store, a.ID, up.ID, 1, true)
	mustCreateRouteTarget(t, store, b.ID, up.ID, 1, true)

	seq := 0
	newKey := func(t *testing.T, groupAllowed, userAllowed, bound []uint) *model.APIKey {
		t.Helper()
		seq++
		group := mustCreateGroup(t, store, &model.Group{
			Name:            fmt.Sprintf("scope-group-%d", seq),
			AllowedModelIDs: model.ModelIDList(groupAllowed),
		})
		owner := mustCreateUserWithAllowedModels(
			t, store, fmt.Sprintf("scope-user-%d", seq), model.ModelIDList(userAllowed),
		)
		key, _ := newAPIKey(t, owner.ID)
		key.GroupID = group.ID
		if err := store.CreateAPIKeyWithServiceModels(testCtx(), key, bound); err != nil {
			t.Fatalf("CreateAPIKeyWithServiceModels: %v", err)
		}
		return key
	}

	t.Run("group narrows user to intersection", func(t *testing.T) {
		key := newKey(t, []uint{a.ID}, []uint{a.ID, b.ID}, []uint{a.ID, b.ID})
		got, _, err := store.LookupServiceModel(testCtx(), key, a.NameKey)
		if err != nil {
			t.Fatalf("lookup a: %v", err)
		}
		if got.ID != a.ID {
			t.Fatalf("lookup a returned %d, want %d", got.ID, a.ID)
		}
		if _, _, err := store.LookupServiceModel(testCtx(), key, b.NameKey); !errors.Is(err, model.ErrModelNotAllowed) {
			t.Fatalf("lookup b error = %v, want ErrModelNotAllowed", err)
		}
	})

	t.Run("user narrows group to intersection", func(t *testing.T) {
		key := newKey(t, []uint{a.ID, b.ID}, []uint{b.ID}, []uint{a.ID, b.ID})
		if _, _, err := store.LookupServiceModel(testCtx(), key, a.NameKey); !errors.Is(err, model.ErrModelNotAllowed) {
			t.Fatalf("lookup a error = %v, want ErrModelNotAllowed", err)
		}
		got, _, err := store.LookupServiceModel(testCtx(), key, b.NameKey)
		if err != nil {
			t.Fatalf("lookup b: %v", err)
		}
		if got.ID != b.ID {
			t.Fatalf("lookup b returned %d, want %d", got.ID, b.ID)
		}
	})

	t.Run("no whitelist keeps binding-only behavior", func(t *testing.T) {
		key := newKey(t, nil, nil, []uint{a.ID})
		if got, _, err := store.LookupServiceModel(testCtx(), key, a.NameKey); err != nil || got.ID != a.ID {
			t.Fatalf("lookup bound a = (%+v, %v), want service %d", got, err, a.ID)
		}
		if _, _, err := store.LookupServiceModel(testCtx(), key, b.NameKey); !errors.Is(err, model.ErrModelNotAllowed) {
			t.Fatalf("lookup unbound b error = %v, want ErrModelNotAllowed", err)
		}
	})

	t.Run("disjoint whitelist denies everything", func(t *testing.T) {
		key := newKey(t, []uint{a.ID}, []uint{b.ID}, []uint{a.ID, b.ID})
		for _, name := range []string{a.NameKey, b.NameKey} {
			if _, _, err := store.LookupServiceModel(testCtx(), key, name); !errors.Is(err, model.ErrModelNotAllowed) {
				t.Fatalf("lookup %s error = %v, want ErrModelNotAllowed", name, err)
			}
		}
	})
}
