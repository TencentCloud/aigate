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
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// TestInsertUsageLogIdempotent 验证账本幂等写入：同 UsageID 第二次返回 (false,nil) 且不覆盖原行；
// 缺 UsageID 报错；历史无 UsageID（NULL）的多行可并存。
func TestInsertUsageLogIdempotent(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	id1 := strings.Repeat("a", 64)
	first := &model.LLMUsageLog{UsageID: &id1, UserID: 1, TotalTokens: 10}
	inserted, err := store.InsertUsageLogIdempotent(ctx, first)
	if err != nil {
		t.Fatalf("InsertUsageLogIdempotent first: %v", err)
	}
	if !inserted {
		t.Fatal("first insert should report inserted=true")
	}

	// 同 UsageID 但字段不同：第二次不插入也不覆盖已有行。
	second := &model.LLMUsageLog{UsageID: &id1, UserID: 2, TotalTokens: 99}
	inserted, err = store.InsertUsageLogIdempotent(ctx, second)
	if err != nil {
		t.Fatalf("InsertUsageLogIdempotent second: %v", err)
	}
	if inserted {
		t.Fatal("duplicate insert should report inserted=false")
	}

	if n := countRows(t, db, &model.LLMUsageLog{}, "usage_id = ?", id1); n != 1 {
		t.Fatalf("rows with usage_id = %d, want 1", n)
	}
	var got model.LLMUsageLog
	if err := db.Where("usage_id = ?", id1).First(&got).Error; err != nil {
		t.Fatalf("read back usage row: %v", err)
	}
	if got.UserID != 1 || got.TotalTokens != 10 {
		t.Fatalf("existing row was overwritten: user_id=%d total_tokens=%d, want 1/10", got.UserID, got.TotalTokens)
	}

	// 不传 UsageID：nil 与空串都应报错。
	if _, err := store.InsertUsageLogIdempotent(ctx, &model.LLMUsageLog{UserID: 3, TotalTokens: 1}); err == nil {
		t.Fatal("InsertUsageLogIdempotent without UsageID should return an error")
	}
	empty := ""
	if _, err := store.InsertUsageLogIdempotent(ctx, &model.LLMUsageLog{UsageID: &empty, UserID: 3, TotalTokens: 1}); err == nil {
		t.Fatal("InsertUsageLogIdempotent with empty UsageID should return an error")
	}

	// 历史行（UsageID=nil）允许多 NULL：直接 InsertUsageLog 两次都成功。
	before := countRows(t, db, &model.LLMUsageLog{}, "")
	for i := 0; i < 2; i++ {
		if err := store.InsertUsageLog(ctx, &model.LLMUsageLog{UserID: 4, TotalTokens: 5}); err != nil {
			t.Fatalf("InsertUsageLog nil UsageID #%d: %v", i+1, err)
		}
	}
	if after := countRows(t, db, &model.LLMUsageLog{}, ""); after != before+2 {
		t.Fatalf("rows after two nil UsageID inserts = %d, want %d", after, before+2)
	}
}

// TestInsertUsageOutboxUnique 验证 outbox 的 usage_id 唯一键冲突由调用方可判定。
func TestInsertUsageOutboxUnique(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC()

	id1 := strings.Repeat("b", 64)
	row := &model.UsageOutbox{
		UsageID:       id1,
		Status:        model.UsageOutboxPending,
		Attempts:      0,
		NextAttemptAt: now,
		Payload:       "{}",
	}
	if err := store.InsertUsageOutbox(ctx, row); err != nil {
		t.Fatalf("InsertUsageOutbox first: %v", err)
	}
	if row.ID == 0 {
		t.Fatal("InsertUsageOutbox should assign ID")
	}

	dup := &model.UsageOutbox{
		UsageID:       id1,
		Status:        model.UsageOutboxPending,
		NextAttemptAt: now,
		Payload:       "{}",
	}
	err := store.InsertUsageOutbox(ctx, dup)
	if err == nil {
		t.Fatal("InsertUsageOutbox with duplicate usage_id should return an error")
	}
	if !model.IsDuplicated(err) {
		t.Fatalf("duplicate outbox error should be detectable by IsDuplicated, got: %v", err)
	}
}
