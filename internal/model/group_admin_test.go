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
	"testing"

	"aigate/internal/model"
)

// TestReplaceGroupAdmins 覆盖分组管理员绑定的全量替换、去重、反向查询与删组清理。
func TestReplaceGroupAdmins(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	g1 := mustCreateGroup(t, store, &model.Group{Name: "g1"})
	g2 := mustCreateGroup(t, store, &model.Group{Name: "g2"})

	// 全量替换并去重：输入乱序且重复，结果按 ID 升序去重。
	if err := store.ReplaceGroupAdmins(ctx, g1.ID, []uint{3, 1, 3, 2}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(g1): %v", err)
	}
	if got, err := store.ListGroupAdminUserIDs(ctx, g1.ID); err != nil {
		t.Fatalf("ListGroupAdminUserIDs(g1): %v", err)
	} else if want := []uint{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListGroupAdminUserIDs(g1) = %v, want %v", got, want)
	}

	// 第二个分组与 g1 共享用户 2。
	if err := store.ReplaceGroupAdmins(ctx, g2.ID, []uint{2, 5}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(g2): %v", err)
	}

	// 再次替换 g1：旧绑定全部消失，新绑定生效。
	if err := store.ReplaceGroupAdmins(ctx, g1.ID, []uint{4, 2}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(g1) second: %v", err)
	}
	if got, err := store.ListGroupAdminUserIDs(ctx, g1.ID); err != nil {
		t.Fatalf("ListGroupAdminUserIDs(g1) second: %v", err)
	} else if want := []uint{2, 4}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListGroupAdminUserIDs(g1) second = %v, want %v", got, want)
	}

	// 反向查询：用户 2 同时管理两个分组（升序）；用户 5 只管理 g2。
	if got, err := store.ListAdminGroupIDs(ctx, 2); err != nil {
		t.Fatalf("ListAdminGroupIDs(2): %v", err)
	} else if want := []uint{g1.ID, g2.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListAdminGroupIDs(2) = %v, want %v", got, want)
	}
	if got, err := store.ListAdminGroupIDs(ctx, 5); err != nil {
		t.Fatalf("ListAdminGroupIDs(5): %v", err)
	} else if want := []uint{g2.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListAdminGroupIDs(5) = %v, want %v", got, want)
	}
	if got, err := store.ListAdminGroupIDs(ctx, 1); err != nil {
		t.Fatalf("ListAdminGroupIDs(1): %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListAdminGroupIDs(1) = %v, want empty", got)
	}

	// 空列表清空绑定。
	if err := store.ReplaceGroupAdmins(ctx, g1.ID, nil); err != nil {
		t.Fatalf("ReplaceGroupAdmins(g1, nil): %v", err)
	}
	if got, err := store.ListGroupAdminUserIDs(ctx, g1.ID); err != nil {
		t.Fatalf("ListGroupAdminUserIDs(g1) cleared: %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListGroupAdminUserIDs(g1) cleared = %v, want empty", got)
	}

	// 删除分组同步清理其绑定行，反向查询不再命中。
	if err := store.DeleteGroup(ctx, g2.ID); err != nil {
		t.Fatalf("DeleteGroup(g2): %v", err)
	}
	if got, err := store.ListAdminGroupIDs(ctx, 5); err != nil {
		t.Fatalf("ListAdminGroupIDs(5) after delete: %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListAdminGroupIDs(5) after delete = %v, want empty", got)
	}
}

// TestDeleteUserCleansGroupAdmins 回归：删除用户时同步清理其 user_group_admins 绑定行，
// 不留下指向已不存在用户的悬空绑定。
func TestDeleteUserCleansGroupAdmins(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	g := mustCreateGroup(t, store, &model.Group{Name: "dept"})
	u := mustCreateUser(t, store, "dept-admin")
	other := mustCreateUser(t, store, "other-admin")
	if err := store.ReplaceGroupAdmins(ctx, g.ID, []uint{u.ID, other.ID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins: %v", err)
	}
	if err := store.DeleteUser(ctx, u.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if got, err := store.ListGroupAdminUserIDs(ctx, g.ID); err != nil {
		t.Fatalf("ListGroupAdminUserIDs: %v", err)
	} else if want := []uint{other.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListGroupAdminUserIDs after DeleteUser = %v, want %v", got, want)
	}
	if got, err := store.ListAdminGroupIDs(ctx, u.ID); err != nil {
		t.Fatalf("ListAdminGroupIDs: %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListAdminGroupIDs(deleted user) = %v, want empty", got)
	}
}
