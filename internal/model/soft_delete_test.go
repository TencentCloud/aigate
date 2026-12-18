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
	"testing"

	"aigate/internal/model"
)

// 软删语义：Delete 后普通查询查不到，Unscoped 能查到且 deleted_at 非哨兵值；
// 同名重建不撞唯一键。
func TestSoftDelete_SemanticsAndUniqueRecreate(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	ctx := testCtx()

	u := mustCreateUser(t, store, "soft-delete-owner")
	if err := store.DeleteUser(ctx, u.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := store.GetUserByID(ctx, u.ID); !model.IsNotFound(err) {
		t.Fatalf("deleted user readable: err = %v", err)
	}
	// 物理行仍在，且 deleted_at 不是哨兵值。
	db := openReadDB(t, dsn)
	var rows []model.User
	if err := db.Unscoped().Where("id = ?", u.ID).Find(&rows).Error; err != nil {
		t.Fatalf("unscoped find: %v", err)
	}
	if len(rows) != 1 || !rows[0].DeletedAt.Valid {
		t.Fatalf("soft-deleted user row = %+v, want 1 row with non-nil deleted_at", rows)
	}
	// 同名重建：删除 guardrail 后同名再建不撞 uk_guardrails_name。
	g := &model.Guardrail{Name: "soft-del-g", Kind: "keyword", Enabled: true, FailureMode: "fail_closed", Config: "{}"}
	if err := store.CreateGuardrail(ctx, g); err != nil {
		t.Fatalf("CreateGuardrail: %v", err)
	}
	if err := store.DeleteGuardrail(ctx, g.ID); err != nil {
		t.Fatalf("DeleteGuardrail: %v", err)
	}
	g2 := &model.Guardrail{Name: "soft-del-g", Kind: "keyword", Enabled: true, FailureMode: "fail_closed", Config: "{}"}
	if err := store.CreateGuardrail(ctx, g2); err != nil {
		t.Fatalf("recreate guardrail with same name: %v", err)
	}
}
