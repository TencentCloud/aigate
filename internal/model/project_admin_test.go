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

// TestReplaceProjectAdmins 覆盖项目管理员绑定的全量替换、去重与反向查询：
// 输入乱序且重复时按用户 ID 升序去重写入；再次替换后旧绑定全部消失。
func TestReplaceProjectAdmins(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	// 三个管理员先入库，用户 ID 依次为 1、2、3；项目随后入库。
	for _, name := range []string{"admins-1", "admins-2", "admins-3"} {
		mustCreateUser(t, store, name)
	}
	project := &model.User{Username: "project-1", Type: model.UserTypeProject, Role: model.RoleUser}
	if err := store.CreateUser(ctx, project); err != nil {
		t.Fatalf("CreateUser(project): %v", err)
	}

	if err := store.ReplaceProjectAdmins(ctx, project.ID, []uint{3, 1, 3, 2}); err != nil {
		t.Fatalf("ReplaceProjectAdmins: %v", err)
	}
	if got, err := store.ListProjectAdminUserIDs(ctx, project.ID); err != nil {
		t.Fatalf("ListProjectAdminUserIDs: %v", err)
	} else if want := []uint{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListProjectAdminUserIDs = %v, want %v", got, want)
	}
	if got, err := store.ListAdminProjectIDs(ctx, 1); err != nil {
		t.Fatalf("ListAdminProjectIDs(1): %v", err)
	} else if !containsUint(got, project.ID) {
		t.Errorf("ListAdminProjectIDs(1) = %v, want to contain %d", got, project.ID)
	}

	// 再次替换为仅用户 2：用户 1 的旧绑定消失，项目只剩用户 2。
	if err := store.ReplaceProjectAdmins(ctx, project.ID, []uint{2}); err != nil {
		t.Fatalf("ReplaceProjectAdmins(second): %v", err)
	}
	if got, err := store.ListProjectAdminUserIDs(ctx, project.ID); err != nil {
		t.Fatalf("ListProjectAdminUserIDs(second): %v", err)
	} else if want := []uint{2}; !reflect.DeepEqual(got, want) {
		t.Errorf("ListProjectAdminUserIDs(second) = %v, want %v", got, want)
	}
	if got, err := store.ListAdminProjectIDs(ctx, 1); err != nil {
		t.Fatalf("ListAdminProjectIDs(1,second): %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListAdminProjectIDs(1,second) = %v, want empty", got)
	}
	if got, err := store.ListAdminProjectIDs(ctx, 2); err != nil {
		t.Fatalf("ListAdminProjectIDs(2): %v", err)
	} else if !containsUint(got, project.ID) {
		t.Errorf("ListAdminProjectIDs(2) = %v, want to contain %d", got, project.ID)
	}
}

// TestDeleteUserCleansProjectAdmins 回归：删除用户时同步清理 user_project_admins 绑定行，
// 无论被删的是管理员还是项目，都不留下悬空绑定。
func TestDeleteUserCleansProjectAdmins(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	project := &model.User{Username: "project-2", Type: model.UserTypeProject, Role: model.RoleUser}
	if err := store.CreateUser(ctx, project); err != nil {
		t.Fatalf("CreateUser(project): %v", err)
	}
	admin := mustCreateUser(t, store, "admins-4")
	if err := store.ReplaceProjectAdmins(ctx, project.ID, []uint{admin.ID}); err != nil {
		t.Fatalf("ReplaceProjectAdmins: %v", err)
	}

	// 删除管理员后，项目侧绑定为空。
	if err := store.DeleteUser(ctx, admin.ID); err != nil {
		t.Fatalf("DeleteUser(admin): %v", err)
	}
	if got, err := store.ListProjectAdminUserIDs(ctx, project.ID); err != nil {
		t.Fatalf("ListProjectAdminUserIDs: %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListProjectAdminUserIDs after deleting admin = %v, want empty", got)
	}

	// 重建管理员并绑定，删除项目后管理员侧绑定为空。
	admin2 := mustCreateUser(t, store, "admins-5")
	if err := store.ReplaceProjectAdmins(ctx, project.ID, []uint{admin2.ID}); err != nil {
		t.Fatalf("ReplaceProjectAdmins(second): %v", err)
	}
	if err := store.DeleteUser(ctx, project.ID); err != nil {
		t.Fatalf("DeleteUser(project): %v", err)
	}
	if got, err := store.ListAdminProjectIDs(ctx, admin2.ID); err != nil {
		t.Fatalf("ListAdminProjectIDs: %v", err)
	} else if len(got) != 0 {
		t.Errorf("ListAdminProjectIDs after deleting project = %v, want empty", got)
	}
}

// containsUint 判断切片中是否包含目标值。
func containsUint(values []uint, target uint) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}
