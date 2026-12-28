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
	"fmt"
	"sort"
	"testing"
	"time"

	"gorm.io/gorm"

	"aigate/internal/model"
)

// modelIDSet 把集合转成升序切片，便于断言。
func modelIDSet(set map[uint]struct{}) []uint {
	out := make([]uint, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// sameModelIDs 逐元素比较两个有序模型 ID 切片。
func sameModelIDs(got, want []uint) bool {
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

// TestResolveAllowedModelIDs 覆盖允许模型集合的逐层交集语义：
// 全空表示不限制（nil, false）；否则取所有非空层交集，空交集返回空 map 与 true。
func TestResolveAllowedModelIDs(t *testing.T) {
	cases := []struct {
		name       string
		layers     []model.ModelIDList
		want       []uint
		restricted bool
	}{
		{
			name:       "no layers means unrestricted",
			layers:     nil,
			want:       []uint{},
			restricted: false,
		},
		{
			name:       "all empty layers means unrestricted",
			layers:     []model.ModelIDList{nil, {}, model.ModelIDList(nil)},
			want:       []uint{},
			restricted: false,
		},
		{
			name:       "cap intersects allocation",
			layers:     []model.ModelIDList{{1, 2, 3}, {2, 3, 4}},
			want:       []uint{2, 3},
			restricted: true,
		},
		{
			name:       "user layer disjoint from ancestor empties the set",
			layers:     []model.ModelIDList{{1, 2}, {3, 4}},
			want:       []uint{},
			restricted: true,
		},
		{
			name:       "ancestor cap with disjoint parent and child allocations empties the set",
			layers:     []model.ModelIDList{{1, 2}, {1}, {2}},
			want:       []uint{},
			restricted: true,
		},
		{
			name:       "later empty layer does not relax earlier restriction",
			layers:     []model.ModelIDList{{1, 2}, nil, {2}},
			want:       []uint{2},
			restricted: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, restricted := model.ResolveAllowedModelIDs(tc.layers...)
			if restricted != tc.restricted {
				t.Fatalf("restricted = %v, want %v", restricted, tc.restricted)
			}
			if !restricted {
				if got != nil {
					t.Fatalf("set = %v, want nil when unrestricted", got)
				}
				return
			}
			if got == nil {
				t.Fatal("set = nil, want non-nil map when restricted")
			}
			if ids := modelIDSet(got); !sameModelIDs(ids, tc.want) {
				t.Fatalf("set = %v, want %v", ids, tc.want)
			}
		})
	}
}

// TestGroupAllowedModelIDs 覆盖组树沿活跃祖先链从根到叶合并 cap 与分配集合的交集。
func TestGroupAllowedModelIDs(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	root := mustCreateGroup(t, store, &model.Group{
		Name:               "root",
		AllowedModelIDsCap: model.ModelIDList{1, 2, 3},
		AllowedModelIDs:    model.ModelIDList{2, 3, 4},
	})
	child := mustCreateGroup(t, store, &model.Group{
		Name:            "child",
		ParentGroupID:   root.ID,
		AllowedModelIDs: model.ModelIDList{2, 3},
	})
	leaf := mustCreateGroup(t, store, &model.Group{
		Name:               "leaf",
		ParentGroupID:      child.ID,
		AllowedModelIDsCap: model.ModelIDList{3},
		AllowedModelIDs:    model.ModelIDList{3},
	})
	tree, err := store.LoadGroupTree(ctx)
	if err != nil {
		t.Fatalf("LoadGroupTree: %v", err)
	}

	for _, tc := range []struct {
		name   string
		group  uint
		want   []uint
		limits bool
	}{
		{name: "root cap and allocation", group: root.ID, want: []uint{2, 3}, limits: true},
		{name: "child inherits root layers", group: child.ID, want: []uint{2, 3}, limits: true},
		{name: "leaf narrows with own cap and allocation", group: leaf.ID, want: []uint{3}, limits: true},
		{name: "unknown group unrestricted", group: 999999, want: []uint{}, limits: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, restricted := tree.GroupAllowedModelIDs(tc.group)
			if restricted != tc.limits {
				t.Fatalf("restricted = %v, want %v", restricted, tc.limits)
			}
			if !restricted {
				if got != nil {
					t.Fatalf("set = %v, want nil when unrestricted", got)
				}
				return
			}
			if ids := modelIDSet(got); !sameModelIDs(ids, tc.want) {
				t.Fatalf("set = %v, want %v", ids, tc.want)
			}
		})
	}

	// 父组已软删除时祖先链在该处截断：只保留自身层，不再受祖父约束。
	now := time.Now()
	memTree := model.NewGroupTree([]model.Group{
		{ID: 1, Name: "grand", AllowedModelIDsCap: model.ModelIDList{1, 2}},
		{ID: 2, Name: "deleted-parent", ParentGroupID: 1, DeletedAt: gorm.DeletedAt{Time: now, Valid: true}},
		{ID: 3, Name: "leaf", ParentGroupID: 2, AllowedModelIDs: model.ModelIDList{2}},
	})
	got, restricted := memTree.GroupAllowedModelIDs(3)
	if !restricted || !sameModelIDs(modelIDSet(got), []uint{2}) {
		t.Fatalf("deleted-parent chain = (%v, %v), want ({2}, true)", modelIDSet(got), restricted)
	}
}

// mustCreateUserWithAllowedModels 入库一个带允许模型集合的普通用户。
func mustCreateUserWithAllowedModels(
	t *testing.T,
	store *model.Store,
	name string,
	ids model.ModelIDList,
) *model.User {
	t.Helper()
	_, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate user token: %v", err)
	}
	u := &model.User{
		Username:        name,
		AllowedModelIDs: ids,
		APITokenHash:    hash,
		Enabled:         true,
	}
	if err := store.CreateUser(testCtx(), u); err != nil {
		t.Fatalf("create user %q: %v", name, err)
	}
	return u
}

// TestEffectiveAllowedModelIDs 覆盖成员有效集合 = 成员 allowed_model_ids ∩ 所在组有效集合。
func TestEffectiveAllowedModelIDs(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	open := mustCreateGroup(t, store, &model.Group{Name: "open"})
	scoped := mustCreateGroup(t, store, &model.Group{
		Name:            "scoped",
		AllowedModelIDs: model.ModelIDList{2, 3, 4},
	})
	narrow := mustCreateGroup(t, store, &model.Group{
		Name:            "narrow",
		ParentGroupID:   scoped.ID,
		AllowedModelIDs: model.ModelIDList{2},
	})

	openUser := mustCreateUserWithAllowedModels(t, store, "open-user", nil)
	userScoped := mustCreateUserWithAllowedModels(t, store, "scoped-user", model.ModelIDList{3, 4, 5})
	userDisjoint := mustCreateUserWithAllowedModels(t, store, "disjoint-user", model.ModelIDList{9})
	userNarrow := mustCreateUserWithAllowedModels(t, store, "narrow-user", model.ModelIDList{2, 5})

	for _, tc := range []struct {
		name       string
		owner      uint
		group      uint
		want       []uint
		restricted bool
	}{
		{name: "open group open user", owner: openUser.ID, group: open.ID, want: []uint{}, restricted: false},
		{name: "open group user list applies", owner: userScoped.ID, group: open.ID, want: []uint{3, 4, 5}, restricted: true},
		{name: "group narrows user list", owner: userScoped.ID, group: scoped.ID, want: []uint{3, 4}, restricted: true},
		{name: "disjoint user list yields empty set", owner: userDisjoint.ID, group: scoped.ID, want: []uint{}, restricted: true},
		{name: "ancestor narrowing applies to user", owner: userNarrow.ID, group: narrow.ID, want: []uint{2}, restricted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, restricted, err := store.EffectiveAllowedModelIDs(ctx, tc.owner, tc.group)
			if err != nil {
				t.Fatalf("EffectiveAllowedModelIDs: %v", err)
			}
			if restricted != tc.restricted {
				t.Fatalf("restricted = %v, want %v", restricted, tc.restricted)
			}
			if !restricted {
				if got != nil {
					t.Fatalf("set = %v, want nil when unrestricted", got)
				}
				return
			}
			if got == nil {
				t.Fatal("set = nil, want non-nil map when restricted")
			}
			if ids := modelIDSet(got); !sameModelIDs(ids, tc.want) {
				t.Fatalf("set = %v, want %v", ids, tc.want)
			}
		})
	}

	if _, _, err := store.EffectiveAllowedModelIDs(ctx, 999999, open.ID); err == nil {
		t.Fatal("missing user err = nil, want error")
	} else if !model.IsNotFound(err) {
		t.Fatalf("missing user err = %v, want not-found", err)
	}
}

// TestValidateDownstreamModelIDs 覆盖下游模型 ID 校验：仅 >0 的 ID 需要存在且为未删除的下游模型。
func TestValidateDownstreamModelIDs(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	svc := mustCreateServiceModel(t, store, "chat-a")
	up := mustCreateProviderModel(t, store, "up-1")
	deleted := mustCreateServiceModel(t, store, "chat-b")
	if err := store.DeleteServiceModel(ctx, deleted.ID); err != nil {
		t.Fatalf("DeleteServiceModel: %v", err)
	}

	if err := store.ValidateDownstreamModelIDs(ctx, nil); err != nil {
		t.Fatalf("nil ids err = %v, want nil", err)
	}
	if err := store.ValidateDownstreamModelIDs(ctx, []uint{0}); err != nil {
		t.Fatalf("zero id err = %v, want nil", err)
	}
	if err := store.ValidateDownstreamModelIDs(ctx, []uint{svc.ID, 0}); err != nil {
		t.Fatalf("existing downstream id err = %v, want nil", err)
	}

	for _, tc := range []struct {
		name string
		id   uint
	}{
		{name: "missing id", id: 999999},
		{name: "upstream model id", id: up.ID},
		{name: "soft-deleted downstream id", id: deleted.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := store.ValidateDownstreamModelIDs(ctx, []uint{tc.id})
			if err == nil {
				t.Fatalf("err = nil, want model %d not found", tc.id)
			}
			want := fmt.Sprintf("model %d not found", tc.id)
			if err.Error() != want {
				t.Fatalf("err = %q, want %q", err.Error(), want)
			}
		})
	}
}
