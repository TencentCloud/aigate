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

package proxy

// 本文件钉住配额预占句柄（quotaState）的退回/结算/转移语义与心跳停止时机：
// 未结算兜底释放、结算后不释放、transfer 后入口兜底不释放而强制兜底释放。

import (
	"context"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// newQuotaStateStore 创建一个已建表的隔离 Store（内部测试用）。
func newQuotaStateStore(t *testing.T) *model.Store {
	t.Helper()
	return newFallbackKindStore(t)
}

// newActiveQuotaReservation 入库一条 active 预占并返回对应的预占句柄。
func newActiveQuotaReservation(t *testing.T, store *model.Store, scopeID uint) *quota.Reservation {
	t.Helper()
	ctx := context.Background()
	bucket := model.QuotaBucketKey{
		Scope:       model.QuotaScopeGlobal,
		ScopeID:     scopeID,
		Unit:        model.QuotaUnitToken,
		WindowStart: 1_700_000_000,
		WindowEnd:   1_700_086_400,
	}
	if err := store.EnsureQuotaBuckets(ctx, []model.QuotaBucketKey{bucket}); err != nil {
		t.Fatalf("ensure quota bucket: %v", err)
	}
	now := time.Now().UTC()
	row := &model.QuotaReservation{
		Status:     model.QuotaReservationActive,
		AdmittedAt: now,
		ExpiresAt:  now.Add(quota.ReservationTTL),
	}
	items := []model.QuotaReservationItem{{
		Scope:          bucket.Scope,
		ScopeID:        bucket.ScopeID,
		Unit:           bucket.Unit,
		WindowStart:    bucket.WindowStart,
		WindowEnd:      bucket.WindowEnd,
		ReservedAmount: 10,
	}}
	if err := store.CreateQuotaReservation(ctx, row, items); err != nil {
		t.Fatalf("create quota reservation: %v", err)
	}
	return &quota.Reservation{
		ID:        row.ID,
		ExpiresAt: row.ExpiresAt,
		Items:     []quota.ReservationItem{{Bucket: bucket, ReservedAmount: 10}},
	}
}

// quotaReservationStatus 读取预占主记录的状态。
func quotaReservationStatus(t *testing.T, store *model.Store, id uint) string {
	t.Helper()
	var row model.QuotaReservation
	if err := store.UnscopedDB().First(&row, id).Error; err != nil {
		t.Fatalf("read quota reservation %d: %v", id, err)
	}
	return row.Status
}

// TestQuotaStateRefundAndTransfer 覆盖兜底退回与转移语义：
// 未结算时 defer 兜底释放预占；markSettled 后不再释放；transfer 后普通兜底不释放，
// 强制兜底仍释放；重复调用无副作用。
func TestQuotaStateRefundAndTransfer(t *testing.T) {
	t.Run("unsettled refund releases", func(t *testing.T) {
		store := newQuotaStateStore(t)
		st := &quotaState{store: store}
		res := newActiveQuotaReservation(t, store, 1)
		st.addReservation(res)
		if got := len(st.allReservations()); got != 1 {
			t.Fatalf("allReservations = %d, want 1", got)
		}

		st.refundUnsettled()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationReleased {
			t.Fatalf("status after refund = %q, want released", got)
		}
		if got := len(st.allReservations()); got != 0 {
			t.Fatalf("allReservations after refund = %d, want 0", got)
		}

		// 重复调用无副作用。
		st.refundUnsettled()
		st.refundUnsettledForce()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationReleased {
			t.Fatalf("status after repeated refund = %q, want released", got)
		}
	})

	t.Run("settled does not release", func(t *testing.T) {
		store := newQuotaStateStore(t)
		st := &quotaState{store: store}
		res := newActiveQuotaReservation(t, store, 2)
		st.addReservation(res)

		st.markSettled()
		st.refundUnsettled()
		st.refundUnsettledForce()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationActive {
			t.Fatalf("status after settled refund = %q, want active", got)
		}
	})

	t.Run("transfer defers to forced refund", func(t *testing.T) {
		store := newQuotaStateStore(t)
		st := &quotaState{store: store}
		res := newActiveQuotaReservation(t, store, 3)
		st.addReservation(res)

		st.transfer()
		st.refundUnsettled()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationActive {
			t.Fatalf("status after transferred refund = %q, want active", got)
		}

		st.refundUnsettledForce()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationReleased {
			t.Fatalf("status after forced refund = %q, want released", got)
		}
		// 重复强制兜底无副作用。
		st.refundUnsettledForce()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationReleased {
			t.Fatalf("status after repeated forced refund = %q, want released", got)
		}
	})

	t.Run("refund after settled ignores forced flag", func(t *testing.T) {
		store := newQuotaStateStore(t)
		st := &quotaState{store: store}
		res := newActiveQuotaReservation(t, store, 4)
		st.addReservation(res)
		st.markSettled()
		st.transfer()
		st.refundUnsettledForce()
		if got := quotaReservationStatus(t, store, res.ID); got != model.QuotaReservationActive {
			t.Fatalf("status after settled forced refund = %q, want active", got)
		}
	})
}

// TestQuotaStateHeartbeatStopsOnRelease 覆盖心跳句柄的关闭时机：
// 退回兜底后 stop 通道必须关闭，心跳 goroutine 随之退出。
func TestQuotaStateHeartbeatStopsOnRelease(t *testing.T) {
	store := newQuotaStateStore(t)
	st := &quotaState{store: store}
	st.addReservation(newActiveQuotaReservation(t, store, 11))
	st.startHeartbeat()
	st.refundUnsettled()

	stop := st.stop
	if stop == nil {
		t.Fatal("startHeartbeat did not initialize stop channel")
	}
	select {
	case <-stop:
	case <-time.After(time.Second):
		t.Fatal("stop channel was not closed after refundUnsettled")
	}
}
