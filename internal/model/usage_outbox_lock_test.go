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

// TestUsageOutboxLockedReadAndPayloadUpdate 验证按主键/usage_id 的锁定读取可定位 pending/dead/done 行、
// 缺失行返回 found=false；payload 改写只允许 pending/dead，命中 done 或缺失行返回
// ErrUsageOutboxConflict 且不改写原 payload；重复写入相同 payload 不误报冲突。
func TestUsageOutboxLockedReadAndPayloadUpdate(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	pending := insertTestOutbox(t, store, strings.Repeat("1", 64), model.UsageOutboxPending, 0, now)
	dead := insertTestOutbox(t, store, strings.Repeat("2", 64), model.UsageOutboxDead, 0, now)
	done := insertTestOutbox(t, store, strings.Repeat("3", 64), model.UsageOutboxDone, 0, now)

	got, found, err := store.GetUsageOutboxByIDForUpdate(ctx, pending.ID)
	if err != nil || !found || got.ID != pending.ID || got.UsageID != pending.UsageID || got.Payload != "{}" {
		t.Fatalf("locked read by id = %+v found=%v err=%v, want pending row", got, found, err)
	}
	if _, found, err := store.GetUsageOutboxByIDForUpdate(ctx, 999999); err != nil || found {
		t.Fatalf("locked read missing id = found=%v err=%v, want not found", found, err)
	}
	got, found, err = store.GetUsageOutboxByUsageIDForUpdate(ctx, dead.UsageID)
	if err != nil || !found || got.ID != dead.ID || got.Status != model.UsageOutboxDead {
		t.Fatalf("locked read by usage_id = %+v found=%v err=%v, want dead row", got, found, err)
	}
	if _, found, err := store.GetUsageOutboxByUsageIDForUpdate(ctx, strings.Repeat("9", 64)); err != nil || found {
		t.Fatalf("locked read missing usage_id = found=%v err=%v, want not found", found, err)
	}

	if err := store.UpdateUsageOutboxPayload(ctx, pending.ID, `{"v":1}`, now.Add(time.Minute)); err != nil {
		t.Fatalf("update pending payload: %v", err)
	}
	if got := readTestOutbox(t, store, pending.ID); got.Payload != `{"v":1}` || got.Status != model.UsageOutboxPending {
		t.Fatalf("pending after payload update = %+v", got)
	}
	if err := store.UpdateUsageOutboxPayload(ctx, pending.ID, `{"v":1}`, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("rewrite same pending payload: %v", err)
	}
	if err := store.UpdateUsageOutboxPayload(ctx, dead.ID, `{"v":2}`, now.Add(time.Minute)); err != nil {
		t.Fatalf("update dead payload: %v", err)
	}
	if got := readTestOutbox(t, store, dead.ID); got.Payload != `{"v":2}` || got.Status != model.UsageOutboxDead {
		t.Fatalf("dead after payload update = %+v", got)
	}
	if err := store.UpdateUsageOutboxPayload(ctx, done.ID, `{"v":3}`, now.Add(time.Minute)); !errors.Is(err, model.ErrUsageOutboxConflict) {
		t.Fatalf("update done payload err = %v, want ErrUsageOutboxConflict", err)
	}
	if got := readTestOutbox(t, store, done.ID); got.Payload != "{}" {
		t.Fatalf("done payload rewritten: %+v", got)
	}
	if err := store.UpdateUsageOutboxPayload(ctx, 999999, `{"v":4}`, now.Add(time.Minute)); !errors.Is(err, model.ErrUsageOutboxConflict) {
		t.Fatalf("update missing payload err = %v, want ErrUsageOutboxConflict", err)
	}
}
