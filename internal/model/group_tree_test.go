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
	"sort"
	"testing"
	"time"

	"gorm.io/gorm"

	"aigate/internal/model"
)

// mustCreateGroup 入库一个分组并返回实体。
func mustCreateGroup(t *testing.T, store *model.Store, g *model.Group) *model.Group {
	t.Helper()
	if err := store.CreateGroup(testCtx(), g); err != nil {
		t.Fatalf("create group %q: %v", g.Name, err)
	}
	return g
}

// newGroup 构造一个未入库的分组。
func newGroup(name string, parentID uint) *model.Group {
	return &model.Group{Name: name, ParentGroupID: parentID}
}

// TestGroupTree_ChainSubtreeAndLimits 覆盖三层链（root→child→grandchild）的
// ChainFromRoot 顺序、SubtreeIDs 排序与集合、EffectiveLimits 取非零最小值。
func TestGroupTree_ChainSubtreeAndLimits(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	root := mustCreateGroup(t, store, &model.Group{Name: "root", RPMLimit: 100, TPMLimit: 1000, MaxParallelRequests: 10})
	child := mustCreateGroup(t, store, &model.Group{Name: "child", ParentGroupID: root.ID, RPMLimit: 200, TPMLimit: 500, MaxParallelRequests: 20})
	grandchild := mustCreateGroup(t, store, &model.Group{Name: "grandchild", ParentGroupID: child.ID, RPMLimit: 50})

	tree, err := store.LoadGroupTree(ctx)
	if err != nil {
		t.Fatalf("LoadGroupTree: %v", err)
	}

	// ChainFromRoot 顺序：根→子→孙。
	chain := tree.ChainFromRoot(grandchild.ID)
	if len(chain) != 3 {
		t.Fatalf("ChainFromRoot(grandchild) len = %d, want 3: %+v", len(chain), chain)
	}
	for i, want := range []uint{root.ID, child.ID, grandchild.ID} {
		if chain[i].ID != want {
			t.Errorf("ChainFromRoot(grandchild)[%d] = %d, want %d", i, chain[i].ID, want)
		}
	}
	if got := tree.ChainFromRoot(root.ID); len(got) != 1 || got[0].ID != root.ID {
		t.Errorf("ChainFromRoot(root) = %+v, want [%d]", got, root.ID)
	}
	if got := tree.ChainFromRoot(999999); got != nil {
		t.Errorf("ChainFromRoot(unknown) = %+v, want nil", got)
	}

	// SubtreeIDs：含自身、升序、集合正确。
	assertIDs := func(name string, got, want []uint) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s = %v, want %v", name, got, want)
			return
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s = %v, want %v", name, got, want)
				return
			}
		}
	}
	rootSubtree := []uint{root.ID, child.ID, grandchild.ID}
	sort.Slice(rootSubtree, func(i, j int) bool { return rootSubtree[i] < rootSubtree[j] })
	childSubtree := []uint{child.ID, grandchild.ID}
	sort.Slice(childSubtree, func(i, j int) bool { return childSubtree[i] < childSubtree[j] })
	assertIDs("SubtreeIDs(root)", tree.SubtreeIDs(root.ID), rootSubtree)
	assertIDs("SubtreeIDs(child)", tree.SubtreeIDs(child.ID), childSubtree)
	assertIDs("SubtreeIDs(grandchild)", tree.SubtreeIDs(grandchild.ID), []uint{grandchild.ID})
	if got := tree.SubtreeIDs(999999); got != nil {
		t.Errorf("SubtreeIDs(unknown) = %v, want nil", got)
	}

	// EffectiveLimits：沿链各维度取非零最小值。
	assertLimits := func(name string, got, want model.GroupLimits) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	assertLimits("root", tree.EffectiveLimits(root.ID), model.GroupLimits{RPM: 100, TPM: 1000, MaxParallel: 10})
	assertLimits("child", tree.EffectiveLimits(child.ID), model.GroupLimits{RPM: 100, TPM: 500, MaxParallel: 10})
	assertLimits("grandchild", tree.EffectiveLimits(grandchild.ID), model.GroupLimits{RPM: 50, TPM: 500, MaxParallel: 10})
	assertLimits("unknown", tree.EffectiveLimits(999999), model.GroupLimits{})

	// HasActiveChildren。
	if !tree.HasActiveChildren(root.ID) || !tree.HasActiveChildren(child.ID) {
		t.Error("HasActiveChildren(root/child) = false, want true")
	}
	if tree.HasActiveChildren(grandchild.ID) {
		t.Error("HasActiveChildren(grandchild) = true, want false")
	}

	// 全 0 链路有效限额为 0。
	zeroRoot := mustCreateGroup(t, store, newGroup("zero-root", 0))
	zeroChild := mustCreateGroup(t, store, newGroup("zero-child", zeroRoot.ID))
	tree, err = store.LoadGroupTree(ctx)
	if err != nil {
		t.Fatalf("LoadGroupTree(second): %v", err)
	}
	assertLimits("zero-child", tree.EffectiveLimits(zeroChild.ID), model.GroupLimits{})
}

// TestGroupTree_SoftDeletedGroups 覆盖软删除组：仍参与祖先的子树集合，
// 但 ChainFromRoot 对已删组返回 nil、且祖先链遇到已删父节点截断。
func TestGroupTree_SoftDeletedGroups(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	root := mustCreateGroup(t, store, &model.Group{Name: "root", RPMLimit: 120})
	child := mustCreateGroup(t, store, newGroup("child", root.ID))
	grandchild := mustCreateGroup(t, store, &model.Group{Name: "grandchild", ParentGroupID: child.ID, RPMLimit: 300})

	// 先删孙（叶子）成。
	if err := store.DeleteGroup(ctx, grandchild.ID); err != nil {
		t.Fatalf("DeleteGroup(grandchild): %v", err)
	}
	tree, err := store.LoadGroupTree(ctx)
	if err != nil {
		t.Fatalf("LoadGroupTree: %v", err)
	}

	if got := tree.ChainFromRoot(grandchild.ID); got != nil {
		t.Errorf("ChainFromRoot(deleted) = %+v, want nil", got)
	}
	chain := tree.ChainFromRoot(child.ID)
	if len(chain) != 2 || chain[0].ID != root.ID || chain[1].ID != child.ID {
		t.Errorf("ChainFromRoot(child) = %+v, want [root, child]", chain)
	}
	subtree := tree.SubtreeIDs(root.ID)
	if len(subtree) != 3 {
		t.Fatalf("SubtreeIDs(root) = %v, want 3 IDs including deleted descendant", subtree)
	}
	foundDeleted := false
	for _, id := range subtree {
		if id == grandchild.ID {
			foundDeleted = true
		}
	}
	if !foundDeleted {
		t.Errorf("SubtreeIDs(root) = %v, missing deleted descendant %d", subtree, grandchild.ID)
	}
	if tree.HasActiveChildren(child.ID) {
		t.Error("HasActiveChildren(child) = true, want false (only deleted child remains)")
	}
}

// TestGroupTree_MemoryDeletedAndCycles 直接用内存构造覆盖：
// DeletedAt.Valid 的已删组截断祖先链；自环与互环不死循环。
func TestGroupTree_MemoryDeletedAndCycles(t *testing.T) {
	now := time.Now()
	groups := []model.Group{
		{ID: 1, Name: "a", ParentGroupID: 2},
		{ID: 2, Name: "b", ParentGroupID: 1},
		{ID: 3, Name: "self", ParentGroupID: 3},
		{ID: 10, Name: "root", RPMLimit: 10},
		{ID: 11, Name: "deleted", ParentGroupID: 10, DeletedAt: gorm.DeletedAt{Time: now, Valid: true}},
		{ID: 12, Name: "grand", ParentGroupID: 11, RPMLimit: 5},
	}
	tree := model.NewGroupTree(groups)

	// 互环：终止且包含两个环上节点。
	chain := tree.ChainFromRoot(1)
	if len(chain) != 2 {
		t.Fatalf("ChainFromRoot(cyclic 1) = %+v, want 2 nodes and terminate", chain)
	}
	// 自环：终止并返回自身。
	if got := tree.ChainFromRoot(3); len(got) != 1 || got[0].ID != 3 {
		t.Errorf("ChainFromRoot(self-cycle) = %+v, want [3]", got)
	}
	if got := tree.SubtreeIDs(1); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("SubtreeIDs(1) = %v, want [1 2]", got)
	}
	if got := tree.SubtreeIDs(3); len(got) != 1 || got[0] != 3 {
		t.Errorf("SubtreeIDs(self-cycle) = %v, want [3]", got)
	}

	// 已删父节点截断祖先链：孙节点活跃但父已删，链只剩自身。
	if got := tree.ChainFromRoot(12); len(got) != 1 || got[0].ID != 12 {
		t.Errorf("ChainFromRoot(12) = %+v, want [12] (deleted parent truncates)", got)
	}
	// 有效限额不受已删父节点影响。
	if got := tree.EffectiveLimits(12); got.RPM != 5 {
		t.Errorf("EffectiveLimits(12) = %+v, want RPM=5", got)
	}
	// 已删后代仍计入祖先子树。
	subtree := tree.SubtreeIDs(10)
	if len(subtree) != 3 {
		t.Errorf("SubtreeIDs(10) = %v, want [10 11 12]", subtree)
	}
}

// TestGroupTree_Cache 验证 WithGroupTreeCache 的懒加载缓存命中不重复查库，
// 无缓存上下文直接查库。
func TestGroupTree_Cache(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	root := mustCreateGroup(t, store, newGroup("root", 0))

	cachedCtx := model.WithGroupTreeCache(testCtx(), store)
	tree1, err := store.LoadGroupTree(cachedCtx)
	if err != nil {
		t.Fatalf("LoadGroupTree(first): %v", err)
	}
	if got := tree1.SubtreeIDs(root.ID); len(got) != 1 {
		t.Fatalf("SubtreeIDs(root) = %v, want 1", got)
	}

	// 另一条连接写入新组，模拟期间库被更新。
	other, err := model.Open(model.DBTypeSQLite, dsn)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	t.Cleanup(func() { _ = other.Close() })
	added := mustCreateGroup(t, other, newGroup("added", 0))

	// 命中缓存：仍看到旧快照。
	tree2, err := store.LoadGroupTree(cachedCtx)
	if err != nil {
		t.Fatalf("LoadGroupTree(cached): %v", err)
	}
	if got := tree2.SubtreeIDs(root.ID); len(got) != 1 {
		t.Errorf("cached tree saw db update: %v", got)
	}
	// 无缓存：直接查库看到新组。
	tree3, err := store.LoadGroupTree(testCtx())
	if err != nil {
		t.Fatalf("LoadGroupTree(fresh): %v", err)
	}
	got := tree3.SubtreeIDs(root.ID)
	if len(got) != 1 {
		t.Fatalf("fresh SubtreeIDs(root) = %v, want 1 (added is sibling)", got)
	}
	if ids := tree3.SubtreeIDs(added.ID); len(ids) != 1 || ids[0] != added.ID {
		t.Errorf("fresh SubtreeIDs(added) = %v, want [%d]", ids, added.ID)
	}
}

// TestGroup_CRUDHierarchyValidation 覆盖父子关系写校验。
func TestGroup_CRUDHierarchyValidation(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	root := mustCreateGroup(t, store, newGroup("root", 0))
	child := &model.Group{Name: "child", ParentGroupID: root.ID}
	if err := store.CreateGroup(ctx, child); err != nil {
		t.Fatalf("CreateGroup(child): %v", err)
	}
	got, err := store.GetGroup(ctx, child.ID)
	if err != nil {
		t.Fatalf("GetGroup(child): %v", err)
	}
	if got.ParentGroupID != root.ID {
		t.Errorf("child.ParentGroupID = %d, want %d", got.ParentGroupID, root.ID)
	}

	// 父不存在。
	bad := &model.Group{Name: "bad", ParentGroupID: 999999}
	if err := store.CreateGroup(ctx, bad); !errors.Is(err, model.ErrGroupParentNotFound) {
		t.Fatalf("CreateGroup(missing parent) err = %v, want ErrGroupParentNotFound", err)
	}

	// 父已删除。
	leafParent := mustCreateGroup(t, store, newGroup("deleted-parent", 0))
	if err := store.DeleteGroup(ctx, leafParent.ID); err != nil {
		t.Fatalf("DeleteGroup(deleted-parent): %v", err)
	}
	orphan := &model.Group{Name: "orphan", ParentGroupID: leafParent.ID}
	if err := store.CreateGroup(ctx, orphan); !errors.Is(err, model.ErrGroupParentNotFound) {
		t.Fatalf("CreateGroup(deleted parent) err = %v, want ErrGroupParentNotFound", err)
	}

	// 设为自身。
	if _, err := store.UpdateGroup(ctx, root.ID, map[string]any{"parent_group_id": root.ID}); !errors.Is(err, model.ErrGroupParentSelf) {
		t.Fatalf("UpdateGroup(self) err = %v, want ErrGroupParentSelf", err)
	}
	// 设为不存在的父。
	if _, err := store.UpdateGroup(ctx, root.ID, map[string]any{"parent_group_id": uint(999999)}); !errors.Is(err, model.ErrGroupParentNotFound) {
		t.Fatalf("UpdateGroup(missing parent) err = %v, want ErrGroupParentNotFound", err)
	}
	// 设为后代（root → child → grandchild，把 root 挂到 grandchild 下）。
	grandchild := mustCreateGroup(t, store, &model.Group{Name: "grandchild", ParentGroupID: child.ID})
	if _, err := store.UpdateGroup(ctx, root.ID, map[string]any{"parent_group_id": grandchild.ID}); !errors.Is(err, model.ErrGroupParentDescendant) {
		t.Fatalf("UpdateGroup(descendant) err = %v, want ErrGroupParentDescendant", err)
	}
	rootNow, err := store.GetGroup(ctx, root.ID)
	if err != nil {
		t.Fatalf("GetGroup(root): %v", err)
	}
	if rootNow.ParentGroupID != 0 {
		t.Errorf("root.ParentGroupID = %d after rejected update, want 0", rootNow.ParentGroupID)
	}

	// 校验失败不得写入其它字段。
	if _, err := store.UpdateGroup(ctx, root.ID, map[string]any{"name": "changed", "parent_group_id": uint(999999)}); !errors.Is(err, model.ErrGroupParentNotFound) {
		t.Fatalf("UpdateGroup(name+bad parent) err = %v, want ErrGroupParentNotFound", err)
	}
	rootNow, _ = store.GetGroup(ctx, root.ID)
	if rootNow.Name != "root" {
		t.Errorf("name changed to %q despite failed parent validation", rootNow.Name)
	}

	// 合法重挂与升为根。
	otherRoot := mustCreateGroup(t, store, newGroup("other-root", 0))
	updated, err := store.UpdateGroup(ctx, root.ID, map[string]any{"parent_group_id": otherRoot.ID})
	if err != nil {
		t.Fatalf("UpdateGroup(valid reparent): %v", err)
	}
	if updated.ParentGroupID != otherRoot.ID {
		t.Errorf("updated.ParentGroupID = %d, want %d", updated.ParentGroupID, otherRoot.ID)
	}
	updated, err = store.UpdateGroup(ctx, root.ID, map[string]any{"parent_group_id": uint(0)})
	if err != nil {
		t.Fatalf("UpdateGroup(to root): %v", err)
	}
	if updated.ParentGroupID != 0 {
		t.Errorf("updated.ParentGroupID = %d, want 0", updated.ParentGroupID)
	}

	// 删除存在活跃子组的分组失败；删除叶子成功。
	if err := store.DeleteGroup(ctx, root.ID); !errors.Is(err, model.ErrGroupHasChildren) {
		t.Fatalf("DeleteGroup(root with children) err = %v, want ErrGroupHasChildren", err)
	}
	if _, err := store.GetGroup(ctx, root.ID); err != nil {
		t.Errorf("root gone after rejected delete: %v", err)
	}
	if err := store.DeleteGroup(ctx, grandchild.ID); err != nil {
		t.Fatalf("DeleteGroup(leaf): %v", err)
	}
	if _, err := store.GetGroup(ctx, grandchild.ID); !model.IsNotFound(err) {
		t.Errorf("leaf still readable after delete: %v", err)
	}
}

// TestGroup_CRUDUnknownParentStillAllowedForRoot 确保根分组创建与旧扁平行为不受影响。
func TestGroup_CRUDUnknownParentStillAllowedForRoot(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	g := mustCreateGroup(t, store, newGroup("plain", 0))
	if g.ID == 0 {
		t.Fatal("created group has zero ID")
	}
	// 局部更新不含 parent_group_id 时不做层级校验。
	updated, err := store.UpdateGroup(ctx, g.ID, map[string]any{"name": "plain2"})
	if err != nil {
		t.Fatalf("UpdateGroup(name only): %v", err)
	}
	if updated.Name != "plain2" {
		t.Errorf("Name = %q, want plain2", updated.Name)
	}
	// 删除空组成功。
	if err := store.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatalf("DeleteGroup(): %v", err)
	}
	// 删除不存在的组保持幂等（不报错）。
	if err := store.DeleteGroup(ctx, 999999); err != nil {
		t.Errorf("DeleteGroup(unknown) = %v, want nil", err)
	}
}

// TestEffectiveLimitsWithCaps 覆盖有效限额同时纳入分配值与系统上限：
// 沿活跃祖先链各维度取所有非零值（含 cap）的最小值，cap 为 0 时不生效。
func TestEffectiveLimitsWithCaps(t *testing.T) {
	store := newTestStore(t)
	root := mustCreateGroup(t, store, &model.Group{
		Name:                   "root",
		RPMLimit:               100,
		RPMLimitCap:            80,
		TPMLimit:               0,
		TPMLimitCap:            2000,
		MaxParallelRequests:    0,
		MaxParallelRequestsCap: 0,
	})
	child := mustCreateGroup(t, store, &model.Group{
		Name:                   "child",
		ParentGroupID:          root.ID,
		RPMLimit:               50,
		RPMLimitCap:            0,
		TPMLimit:               500,
		TPMLimitCap:            300,
		MaxParallelRequests:    10,
		MaxParallelRequestsCap: 5,
	})
	tree, err := store.LoadGroupTree(testCtx())
	if err != nil {
		t.Fatalf("LoadGroupTree: %v", err)
	}

	assertLimits := func(name string, got, want model.GroupLimits) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	assertLimits("root", tree.EffectiveLimits(root.ID), model.GroupLimits{RPM: 80, TPM: 2000, MaxParallel: 0})
	assertLimits("child", tree.EffectiveLimits(child.ID), model.GroupLimits{RPM: 50, TPM: 300, MaxParallel: 5})
}
