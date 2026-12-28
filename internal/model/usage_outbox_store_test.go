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
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// insertTestOutbox 写入一条 outbox 行，next 同时作为创建/更新时间，便于构造过期行。
func insertTestOutbox(
	t *testing.T,
	store *model.Store,
	usageID, status string,
	attempts int,
	next time.Time,
) *model.UsageOutbox {
	t.Helper()
	row := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        status,
		Attempts:      attempts,
		NextAttemptAt: next,
		Payload:       "{}",
		CreatedAt:     next,
		UpdatedAt:     next,
	}
	if err := store.InsertUsageOutbox(testCtx(), row); err != nil {
		t.Fatalf("insert outbox %q: %v", usageID, err)
	}
	return row
}

// readTestOutbox 按主键直读 outbox 行，断言落库状态。
func readTestOutbox(t *testing.T, store *model.Store, id uint) model.UsageOutbox {
	t.Helper()
	var row model.UsageOutbox
	if err := store.UnscopedDB().Where("id = ?", id).First(&row).Error; err != nil {
		t.Fatalf("read outbox %d: %v", id, err)
	}
	return row
}

// TestClaimDueUsageOutbox 验证到期抢占：只返回 pending 且到期的行，attempts+1、
// next_attempt_at 推后一个租约；同一 now 再次抢占不会重复拿到同一行，租约到期后可再次抢占；
// 未到期与非 pending（done/dead）行不返回。
func TestClaimDueUsageOutbox(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	due := insertTestOutbox(t, store, strings.Repeat("1", 64), model.UsageOutboxPending, 0, now.Add(-time.Minute))
	insertTestOutbox(t, store, strings.Repeat("2", 64), model.UsageOutboxPending, 0, now.Add(time.Hour))
	insertTestOutbox(t, store, strings.Repeat("3", 64), model.UsageOutboxDone, 0, now.Add(-time.Minute))
	insertTestOutbox(t, store, strings.Repeat("4", 64), model.UsageOutboxDead, 0, now.Add(-time.Minute))

	claimNow := now
	wantNext := claimNow.Add(time.Minute)
	claimed, err := store.ClaimDueUsageOutbox(ctx, claimNow, time.Minute, 10)
	if err != nil {
		t.Fatalf("ClaimDueUsageOutbox first: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != due.ID {
		t.Fatalf("claimed rows = %+v, want only id %d", claimed, due.ID)
	}
	if claimed[0].Attempts != 1 {
		t.Fatalf("claimed attempts = %d, want 1", claimed[0].Attempts)
	}
	if !claimed[0].NextAttemptAt.Equal(wantNext) {
		t.Fatalf("claimed next_attempt_at = %v, want %v", claimed[0].NextAttemptAt, wantNext)
	}
	got := readTestOutbox(t, store, due.ID)
	if got.Attempts != 1 || got.Status != model.UsageOutboxPending ||
		!got.NextAttemptAt.Equal(wantNext) || !got.UpdatedAt.Equal(claimNow) {
		t.Fatalf("persisted claim row = %+v, want attempts=1 status=pending next=%v updated=%v",
			got, wantNext, claimNow)
	}

	// 同一 now 再抢占：该行刚被推后到一个租约之后，不应再次返回。
	again, err := store.ClaimDueUsageOutbox(ctx, claimNow, time.Minute, 10)
	if err != nil {
		t.Fatalf("ClaimDueUsageOutbox same now: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("same-now claim returned %+v, want empty", again)
	}

	// 租约到期后可再次抢占，attempts 继续累加。
	claimed2, err := store.ClaimDueUsageOutbox(ctx, wantNext, time.Minute, 10)
	if err != nil {
		t.Fatalf("ClaimDueUsageOutbox after lease: %v", err)
	}
	if len(claimed2) != 1 || claimed2[0].ID != due.ID || claimed2[0].Attempts != 2 {
		t.Fatalf("after-lease claim = %+v, want id %d attempts=2", claimed2, due.ID)
	}
}

// TestOutboxFailedAndDone 验证失败/完成状态迁移写回 status、last_error、next_attempt_at，
// 以及 PruneDoneUsageOutbox 只删除 done 且 updated_at 早于 cutoff 的行。
func TestOutboxFailedAndDone(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	row := insertTestOutbox(t, store, strings.Repeat("a", 64), model.UsageOutboxPending, 1, now.Add(-time.Minute))
	nextAt := now.Add(5 * time.Second)
	if err := store.MarkUsageOutboxFailed(ctx, row.ID, "boom", nextAt, false, now); err != nil {
		t.Fatalf("MarkUsageOutboxFailed pending: %v", err)
	}
	got := readTestOutbox(t, store, row.ID)
	if got.Status != model.UsageOutboxPending || got.LastError != "boom" ||
		!got.NextAttemptAt.Equal(nextAt) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("failed(pending) row = %+v, want status=pending last_error=boom next=%v updated=%v", got, nextAt, now)
	}

	deadAt := now.Add(time.Minute)
	deadNow := now.Add(time.Second)
	if err := store.MarkUsageOutboxFailed(ctx, row.ID, "boom-dead", deadAt, true, deadNow); err != nil {
		t.Fatalf("MarkUsageOutboxFailed dead: %v", err)
	}
	got = readTestOutbox(t, store, row.ID)
	if got.Status != model.UsageOutboxDead || got.LastError != "boom-dead" ||
		!got.NextAttemptAt.Equal(deadAt) || !got.UpdatedAt.Equal(deadNow) {
		t.Fatalf("failed(dead) row = %+v, want status=dead last_error=boom-dead next=%v updated=%v", got, deadAt, deadNow)
	}

	done := insertTestOutbox(t, store, strings.Repeat("b", 64), model.UsageOutboxPending, 1, now)
	doneNow := now.Add(2 * time.Second)
	if err := store.MarkUsageOutboxDone(ctx, done.ID, doneNow); err != nil {
		t.Fatalf("MarkUsageOutboxDone: %v", err)
	}
	got = readTestOutbox(t, store, done.ID)
	if got.Status != model.UsageOutboxDone || !got.UpdatedAt.Equal(doneNow) {
		t.Fatalf("done row = %+v, want status=done updated=%v", got, doneNow)
	}

	cutoff := now.Add(-7 * 24 * time.Hour)
	oldDone := insertTestOutbox(t, store, strings.Repeat("c", 64), model.UsageOutboxDone, 0, now.Add(-8*24*time.Hour))
	newDone := insertTestOutbox(t, store, strings.Repeat("d", 64), model.UsageOutboxDone, 0, now.Add(-time.Hour))
	oldPending := insertTestOutbox(t, store, strings.Repeat("e", 64), model.UsageOutboxPending, 0, now.Add(-8*24*time.Hour))
	oldDead := insertTestOutbox(t, store, strings.Repeat("f", 64), model.UsageOutboxDead, 0, now.Add(-8*24*time.Hour))

	deleted, err := store.PruneDoneUsageOutbox(ctx, cutoff)
	if err != nil {
		t.Fatalf("PruneDoneUsageOutbox: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("PruneDoneUsageOutbox deleted = %d, want 1", deleted)
	}
	for _, tc := range []struct {
		name string
		id   uint
		want int64
	}{
		{"old done", oldDone.ID, 0},
		{"new done", newDone.ID, 1},
		{"old pending", oldPending.ID, 1},
		{"old dead", oldDead.ID, 1},
	} {
		if n := countRows(t, store.UnscopedDB(), &model.UsageOutbox{}, "id = ?", tc.id); n != tc.want {
			t.Fatalf("%s outbox rows = %d, want %d", tc.name, n, tc.want)
		}
	}
}

// TestRedriveDeadUsageOutbox 验证死信重驱动：指定 usage_ids 只重驱动匹配的 dead 行，
// 空列表重驱动全部 dead 行；结果置回 pending、attempts=0、next_attempt_at 约等于当前时间，
// 非 dead 行不受影响。
func TestRedriveDeadUsageOutbox(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)
	past := now.Add(-time.Hour)

	dead1 := insertTestOutbox(t, store, strings.Repeat("1", 64), model.UsageOutboxDead, 5, past)
	dead2 := insertTestOutbox(t, store, strings.Repeat("2", 64), model.UsageOutboxDead, 7, past)
	pending := insertTestOutbox(t, store, strings.Repeat("3", 64), model.UsageOutboxPending, 1, past)
	done := insertTestOutbox(t, store, strings.Repeat("4", 64), model.UsageOutboxDone, 0, past)

	before := time.Now().UTC().Add(-time.Second)
	n, err := store.RedriveDeadUsageOutbox(ctx, []string{dead1.UsageID})
	after := time.Now().UTC().Add(time.Second)
	if err != nil {
		t.Fatalf("RedriveDeadUsageOutbox filtered: %v", err)
	}
	if n != 1 {
		t.Fatalf("filtered redrive = %d, want 1", n)
	}
	got := readTestOutbox(t, store, dead1.ID)
	if got.Status != model.UsageOutboxPending || got.Attempts != 0 {
		t.Fatalf("redriven row = %+v, want status=pending attempts=0", got)
	}
	if got.NextAttemptAt.Before(before) || got.NextAttemptAt.After(after) {
		t.Fatalf("redriven next_attempt_at = %v, want within [%v, %v]", got.NextAttemptAt, before, after)
	}
	// 未被指定的 dead 行保持 dead。
	untouched := readTestOutbox(t, store, dead2.ID)
	if untouched.Status != model.UsageOutboxDead || untouched.Attempts != 7 {
		t.Fatalf("filtered redrive touched dead2: %+v", untouched)
	}

	// 空列表重驱动全部剩余 dead 行。
	beforeAll := time.Now().UTC().Add(-time.Second)
	n, err = store.RedriveDeadUsageOutbox(ctx, nil)
	afterAll := time.Now().UTC().Add(time.Second)
	if err != nil {
		t.Fatalf("RedriveDeadUsageOutbox all: %v", err)
	}
	if n != 1 {
		t.Fatalf("all redrive = %d, want 1", n)
	}
	got = readTestOutbox(t, store, dead2.ID)
	if got.Status != model.UsageOutboxPending || got.Attempts != 0 {
		t.Fatalf("all redriven row = %+v, want status=pending attempts=0", got)
	}
	if got.NextAttemptAt.Before(beforeAll) || got.NextAttemptAt.After(afterAll) {
		t.Fatalf("all redriven next_attempt_at = %v, want within [%v, %v]", got.NextAttemptAt, beforeAll, afterAll)
	}
	// pending/done 行不被重驱动改写。
	stillPending := readTestOutbox(t, store, pending.ID)
	if stillPending.Status != model.UsageOutboxPending || stillPending.Attempts != 1 ||
		!stillPending.NextAttemptAt.Equal(past) {
		t.Fatalf("pending row was rewritten: %+v", stillPending)
	}
	stillDone := readTestOutbox(t, store, done.ID)
	if stillDone.Status != model.UsageOutboxDone {
		t.Fatalf("done row was rewritten: %+v", stillDone)
	}

	// 没有 dead 行时返回 0。
	n, err = store.RedriveDeadUsageOutbox(ctx, []string{})
	if err != nil {
		t.Fatalf("RedriveDeadUsageOutbox empty: %v", err)
	}
	if n != 0 {
		t.Fatalf("empty redrive = %d, want 0", n)
	}
}

// TestMarkUsageOutboxDoneConflict 验证 MarkUsageOutboxDone/MarkUsageOutboxFailed 对非 pending 行
// 命中 0 行时返回 ErrUsageOutboxConflict，且不改写已 done 行的状态、last_error 与更新时间。
func TestMarkUsageOutboxDoneConflict(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	row := insertTestOutbox(t, store, strings.Repeat("7", 64), model.UsageOutboxPending, 0, now)
	if err := store.MarkUsageOutboxDone(ctx, row.ID, now); err != nil {
		t.Fatalf("MarkUsageOutboxDone: %v", err)
	}
	// 模拟租约过期后的旧 claim 再次提交：行已 done，必须暴露冲突而不是静默成功。
	if err := store.MarkUsageOutboxDone(ctx, row.ID, now.Add(time.Minute)); !errors.Is(err, model.ErrUsageOutboxConflict) {
		t.Fatalf("second MarkUsageOutboxDone err = %v, want ErrUsageOutboxConflict", err)
	}
	got := readTestOutbox(t, store, row.ID)
	if got.Status != model.UsageOutboxDone || !got.UpdatedAt.Equal(now) {
		t.Fatalf("done row rewritten by conflicting mark: %+v", got)
	}
	// 失败标记同样不得把已 done 行改写成 pending/dead，也不得写入 last_error。
	if err := store.MarkUsageOutboxFailed(ctx, row.ID, "late-failure", now.Add(time.Minute), true, now.Add(time.Minute)); !errors.Is(err, model.ErrUsageOutboxConflict) {
		t.Fatalf("MarkUsageOutboxFailed on done row err = %v, want ErrUsageOutboxConflict", err)
	}
	got = readTestOutbox(t, store, row.ID)
	if got.Status != model.UsageOutboxDone || got.LastError != "" || !got.UpdatedAt.Equal(now) {
		t.Fatalf("done row rewritten by failed mark: %+v", got)
	}

	// 不存在的行同样返回冲突哨兵。
	if err := store.MarkUsageOutboxDone(ctx, 999999, now); !errors.Is(err, model.ErrUsageOutboxConflict) {
		t.Fatalf("MarkUsageOutboxDone on missing row err = %v, want ErrUsageOutboxConflict", err)
	}
}
