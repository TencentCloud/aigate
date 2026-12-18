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
	"testing"

	"gorm.io/gorm"
)

// 删掉组内全部 up 行后：
//  1. EnsureAutoServiceModelForGroup 不得命中已软删行（组内无活跃行 → ErrRecordNotFound）；
//  2. 同 (provider, model_id) 重新创建必须成功（组锁不因已软删行冲突）。
func TestSoftDelete_GroupLockAfterDelete(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	up := mustCreateProviderModel(t, store, "soft-lock-up")
	if err := store.DeleteProviderModel(ctx, up.ID); err != nil {
		t.Fatalf("DeleteProviderModel: %v", err)
	}
	if _, err := store.EnsureAutoServiceModelForGroup(ctx, "test-provider", "soft-lock-up"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("EnsureAutoServiceModelForGroup after delete = %v, want ErrRecordNotFound (no active rows)", err)
	}
	recreated := newTestProviderModel("soft-lock-up")
	if err := store.CreateProviderModel(ctx, recreated); err != nil {
		t.Fatalf("recreate provider model after delete: %v", err)
	}
}
