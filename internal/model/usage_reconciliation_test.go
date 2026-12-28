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

// reconcileItem 构造一条落在 token 桶上的预占明细（同一次预占内用 scope_id 区分桶）。
func reconcileItem(scopeID uint, reserved, actual int64) model.QuotaReservationItem {
	return model.QuotaReservationItem{
		Scope:          model.QuotaScopeKey,
		ScopeID:        scopeID,
		Unit:           model.QuotaUnitToken,
		WindowStart:    1000,
		WindowEnd:      2000,
		ReservedAmount: reserved,
		ActualAmount:   actual,
	}
}

// insertReconcileReservation 写入一条预占及其明细。
func insertReconcileReservation(
	t *testing.T,
	store *model.Store,
	status string,
	admittedAt, expiresAt time.Time,
	usageID *string,
	items ...model.QuotaReservationItem,
) *model.QuotaReservation {
	t.Helper()
	res := &model.QuotaReservation{
		Status:     status,
		AdmittedAt: admittedAt,
		ExpiresAt:  expiresAt,
		UsageID:    usageID,
	}
	if err := store.CreateQuotaReservation(testCtx(), res, items); err != nil {
		t.Fatalf("create reservation %q: %v", status, err)
	}
	return res
}

// insertReconcileUsage 写入一条用量账本行（可指定计价与计数属性）。
func insertReconcileUsage(
	t *testing.T,
	store *model.Store,
	usageID string,
	createdAt time.Time,
	totalTokens int,
	costPlatformNanos int64,
	priceID uint,
	countTowardQuota *bool,
) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UsageID:           strPtr(usageID),
		Model:             "test-model",
		Provider:          "mock",
		PromptTokens:      totalTokens,
		TotalTokens:       totalTokens,
		CostPlatformNanos: costPlatformNanos,
		PriceID:           priceID,
		CountTowardQuota:  countTowardQuota,
		CreatedAt:         createdAt,
	}
	if _, err := store.InsertUsageLogIdempotent(testCtx(), entry); err != nil {
		t.Fatalf("insert usage log %q: %v", usageID, err)
	}
}

// insertReconcileOutbox 写入一条 outbox 行，updatedAt 同时作为创建时间与下次尝试时间。
func insertReconcileOutbox(
	t *testing.T,
	store *model.Store,
	usageID, status string,
	attempts int,
	lastError string,
	updatedAt time.Time,
) *model.UsageOutbox {
	t.Helper()
	row := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        status,
		Attempts:      attempts,
		NextAttemptAt: updatedAt,
		LastError:     lastError,
		Payload:       "{}",
		CreatedAt:     updatedAt,
		UpdatedAt:     updatedAt,
	}
	if err := store.InsertUsageOutbox(testCtx(), row); err != nil {
		t.Fatalf("insert outbox %q: %v", usageID, err)
	}
	return row
}

// reconcileBoolPtr 返回 bool 指针，用于显式写入 count_toward_quota=false。
func reconcileBoolPtr(v bool) *bool { return &v }

// TestUsageReconciliation 覆盖报告账本、预占、outbox 与一致性异常的各计数，
// 并确认时间区间只过滤账本（按 created_at 半开区间），预占与 outbox 不受时间范围影响。
func TestUsageReconciliation(t *testing.T) {
	store := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	t0 := now.Add(-2 * time.Hour)

	usage1 := strings.Repeat("a", 64)
	usage2 := strings.Repeat("b", 64)
	usage3 := strings.Repeat("c", 64)
	missingUsage := strings.Repeat("d", 64)

	// 账本三行：u1 在区间内计配额有价目；u2 在区间内不计配额且未定价；u3 在区间外未定价。
	insertReconcileUsage(t, store, usage1, t0, 100, 500, 7, nil)
	insertReconcileUsage(t, store, usage2, t0.Add(time.Hour), 50, 250, 0, reconcileBoolPtr(false))
	insertReconcileUsage(t, store, usage3, t0.Add(-24*time.Hour), 30, 100, 0, nil)

	// 活跃未过期预占：明细合计 30 计入在途预占。
	insertReconcileReservation(t, store, model.QuotaReservationActive, now, now.Add(time.Hour), nil,
		reconcileItem(1, 10, 0), reconcileItem(2, 20, 0))
	// 活跃但已过期（未被清理改写）：仍计入 active 状态，但不计入在途合计，记为 active_overdue。
	insertReconcileReservation(t, store, model.QuotaReservationActive, now.Add(-2*time.Hour), now.Add(-time.Hour), nil,
		reconcileItem(3, 100, 0))
	// 已结算且关联到存在账本行 u1：一项实际 15 > 预占 10（超出 5），另一项无超出。
	insertReconcileReservation(t, store, model.QuotaReservationSettled, now.Add(-2*time.Hour), now.Add(-time.Hour), strPtr(usage1),
		reconcileItem(4, 10, 15), reconcileItem(5, 20, 20))
	// 已结算但缺 usage_id。
	insertReconcileReservation(t, store, model.QuotaReservationSettled, now.Add(-2*time.Hour), now.Add(-time.Hour), nil,
		reconcileItem(6, 7, 7))
	// 已结算有 usage_id 但对应账本行不存在。
	insertReconcileReservation(t, store, model.QuotaReservationSettled, now.Add(-2*time.Hour), now.Add(-time.Hour), strPtr(missingUsage),
		reconcileItem(7, 9, 9))
	// 已释放仍关联存在账本行 u2。
	insertReconcileReservation(t, store, model.QuotaReservationReleased, now.Add(-2*time.Hour), now.Add(-time.Hour), strPtr(usage2),
		reconcileItem(8, 4, 0))
	// 已释放但无 usage_id（正常，不计异常）。
	insertReconcileReservation(t, store, model.QuotaReservationReleased, now.Add(-2*time.Hour), now.Add(-time.Hour), nil)
	// 已过期仍关联存在账本行 u3。
	insertReconcileReservation(t, store, model.QuotaReservationExpired, now.Add(-2*time.Hour), now.Add(-time.Hour), strPtr(usage3),
		reconcileItem(9, 6, 0))

	// outbox：2 pending、1 done、3 dead；dead 样本时间递增以便断言排序。
	insertReconcileOutbox(t, store, strings.Repeat("e", 64), model.UsageOutboxPending, 0, "", now.Add(-3*time.Hour))
	insertReconcileOutbox(t, store, strings.Repeat("f", 64), model.UsageOutboxPending, 1, "", now.Add(-2*time.Hour))
	insertReconcileOutbox(t, store, strings.Repeat("1", 64), model.UsageOutboxDone, 0, "", now.Add(-4*time.Hour))
	insertReconcileOutbox(t, store, strings.Repeat("2", 64), model.UsageOutboxDead, 3, "old error", now.Add(-3*time.Hour))
	insertReconcileOutbox(t, store, strings.Repeat("3", 64), model.UsageOutboxDead, 2, "mid error", now.Add(-2*time.Hour))
	insertReconcileOutbox(t, store, strings.Repeat("4", 64), model.UsageOutboxDead, 4, "latest error", now.Add(-time.Hour))

	wantLedger := model.UsageReconciliationLedger{
		Rows:                   3,
		CountTowardQuotaRows:   2,
		NonQuotaRows:           1,
		TotalTokens:            180,
		TotalCostPlatformNanos: 850,
		UnpricedRows:           2,
	}
	wantReservations := model.UsageReconciliationReservations{
		StatusCounts: model.UsageReconciliationStatusCounts{
			Active:   2,
			Settled:  3,
			Released: 2,
			Expired:  1,
		},
		ActiveReservedAmount:   30,
		OvershootCount:         1,
		OvershootTotal:         5,
		SettledMissingUsageID:  1,
		SettledMissingUsageRow: 1,
		ReleasedWithUsageRow:   1,
		ExpiredWithUsageRow:    1,
		ActiveOverdue:          1,
	}

	cases := []struct {
		name       string
		filter     model.UsageReconciliationFilter
		wantLedger model.UsageReconciliationLedger
	}{
		{
			name:       "unbounded includes all ledger rows",
			filter:     model.UsageReconciliationFilter{},
			wantLedger: wantLedger,
		},
		{
			name: "range filters ledger by created_at half-open",
			filter: model.UsageReconciliationFilter{
				Start: &t0,
				End:   func() *time.Time { end := t0.Add(2 * time.Hour); return &end }(),
			},
			wantLedger: model.UsageReconciliationLedger{
				Rows:                   2,
				CountTowardQuotaRows:   1,
				NonQuotaRows:           1,
				TotalTokens:            150,
				TotalCostPlatformNanos: 750,
				UnpricedRows:           1,
			},
		},
		{
			name: "end is exclusive",
			filter: model.UsageReconciliationFilter{
				Start: &t0,
				End:   func() *time.Time { end := t0.Add(time.Hour); return &end }(),
			},
			wantLedger: model.UsageReconciliationLedger{
				Rows:                   1,
				CountTowardQuotaRows:   1,
				NonQuotaRows:           0,
				TotalTokens:            100,
				TotalCostPlatformNanos: 500,
				UnpricedRows:           0,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report, err := store.UsageReconciliation(testCtx(), tc.filter)
			if err != nil {
				t.Fatalf("UsageReconciliation: %v", err)
			}
			if report.Ledger != tc.wantLedger {
				t.Fatalf("ledger = %+v, want %+v", report.Ledger, tc.wantLedger)
			}
			if report.Reservations != wantReservations {
				t.Fatalf("reservations = %+v, want %+v", report.Reservations, wantReservations)
			}
			if report.Outbox.Pending != 2 || report.Outbox.Dead != 3 {
				t.Fatalf("outbox counts = pending %d dead %d, want 2/3", report.Outbox.Pending, report.Outbox.Dead)
			}
			if len(report.Outbox.DeadSamples) != 3 {
				t.Fatalf("dead samples = %d, want 3", len(report.Outbox.DeadSamples))
			}
			newest := report.Outbox.DeadSamples[0]
			if newest.UsageID != strings.Repeat("4", 64) ||
				newest.Attempts != 4 ||
				newest.LastError != "latest error" ||
				!newest.UpdatedAt.Equal(now.Add(-time.Hour)) {
				t.Fatalf("newest dead sample = %+v", newest)
			}
			for _, sample := range report.Outbox.DeadSamples {
				if sample.UsageID == "" {
					t.Fatalf("dead sample missing usage_id: %+v", sample)
				}
			}
		})
	}
}

// TestUsageReconciliationEmpty 空库返回全零与空（非 null）死信样本列表。
func TestUsageReconciliationEmpty(t *testing.T) {
	store := newTestStore(t)
	report, err := store.UsageReconciliation(testCtx(), model.UsageReconciliationFilter{})
	if err != nil {
		t.Fatalf("UsageReconciliation: %v", err)
	}
	if report.Ledger != (model.UsageReconciliationLedger{}) {
		t.Fatalf("ledger = %+v, want zero", report.Ledger)
	}
	if report.Reservations != (model.UsageReconciliationReservations{}) {
		t.Fatalf("reservations = %+v, want zero", report.Reservations)
	}
	if report.Outbox.Pending != 0 || report.Outbox.Dead != 0 {
		t.Fatalf("outbox counts = %+v, want zero", report.Outbox)
	}
	if report.Outbox.DeadSamples == nil || len(report.Outbox.DeadSamples) != 0 {
		t.Fatalf("dead samples = %#v, want empty non-nil slice", report.Outbox.DeadSamples)
	}
}

// TestUsageReconciliationDeadSamplesBounded 死信样本按 updated_at 倒序且最多 20 条。
func TestUsageReconciliationDeadSamplesBounded(t *testing.T) {
	store := newTestStore(t)
	base := time.Now().UTC().Truncate(time.Millisecond).Add(-48 * time.Hour)
	const total = 25
	for i := 0; i < total; i++ {
		insertReconcileOutbox(
			t,
			store,
			strings.Repeat("9", 62)+string(rune('0'+i%10))+string(rune('a'+i/10)),
			model.UsageOutboxDead,
			i,
			"boom",
			base.Add(time.Duration(i)*time.Minute),
		)
	}
	report, err := store.UsageReconciliation(testCtx(), model.UsageReconciliationFilter{})
	if err != nil {
		t.Fatalf("UsageReconciliation: %v", err)
	}
	if report.Outbox.Dead != total {
		t.Fatalf("dead count = %d, want %d", report.Outbox.Dead, total)
	}
	if len(report.Outbox.DeadSamples) != 20 {
		t.Fatalf("dead samples = %d, want 20", len(report.Outbox.DeadSamples))
	}
	// 最新一条是 i=24，attempts=24。
	if report.Outbox.DeadSamples[0].Attempts != total-1 {
		t.Fatalf("first dead sample attempts = %d, want %d", report.Outbox.DeadSamples[0].Attempts, total-1)
	}
}
