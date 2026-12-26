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

// quotaItem 构造一条落在指定桶上的预占明细。
func quotaItem(key model.QuotaBucketKey, reserved int64) model.QuotaReservationItem {
	return model.QuotaReservationItem{
		Scope:          key.Scope,
		ScopeID:        key.ScopeID,
		Unit:           key.Unit,
		WindowStart:    key.WindowStart,
		WindowEnd:      key.WindowEnd,
		ReservedAmount: reserved,
	}
}

// TestQuotaBucketsAndActiveReserved 验证桶幂等创建、活跃预占求和在过期后失效，以及过期扫描。
func TestQuotaBucketsAndActiveReserved(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	k1 := model.QuotaBucketKey{Scope: model.QuotaScopeKey, ScopeID: 7, Unit: model.QuotaUnitToken, WindowStart: 1000, WindowEnd: 2000}
	k2 := model.QuotaBucketKey{Scope: model.QuotaScopeUser, ScopeID: 3, Unit: model.QuotaUnitCost, WindowStart: 1000, WindowEnd: 2000}

	// 同键重复传入、多次调用后每个键只保留一行桶。
	keys := []model.QuotaBucketKey{k2, k1, k2}
	for i := 0; i < 2; i++ {
		if err := store.EnsureQuotaBuckets(ctx, keys); err != nil {
			t.Fatalf("EnsureQuotaBuckets #%d: %v", i+1, err)
		}
	}
	if n := countRows(t, db, &model.QuotaBucket{}, ""); n != 2 {
		t.Fatalf("quota bucket rows = %d, want 2", n)
	}

	res := &model.QuotaReservation{
		Status:     model.QuotaReservationActive,
		AdmittedAt: now,
		ExpiresAt:  now.Add(time.Hour),
	}
	items := []model.QuotaReservationItem{quotaItem(k1, 120), quotaItem(k2, 80)}
	if err := store.CreateQuotaReservation(ctx, res, items); err != nil {
		t.Fatalf("CreateQuotaReservation: %v", err)
	}
	if res.ID == 0 {
		t.Fatal("CreateQuotaReservation should assign ID")
	}

	got, err := store.SumActiveQuotaReserved(ctx, k1, now)
	if err != nil {
		t.Fatalf("SumActiveQuotaReserved(k1): %v", err)
	}
	if got != 120 {
		t.Fatalf("active reserved k1 = %d, want 120", got)
	}
	got, err = store.SumActiveQuotaReserved(ctx, k2, now)
	if err != nil {
		t.Fatalf("SumActiveQuotaReserved(k2): %v", err)
	}
	if got != 80 {
		t.Fatalf("active reserved k2 = %d, want 80", got)
	}
	unknown := model.QuotaBucketKey{Scope: model.QuotaScopeUser, ScopeID: 99, Unit: model.QuotaUnitToken, WindowStart: 1000, WindowEnd: 2000}
	if got, err = store.SumActiveQuotaReserved(ctx, unknown, now); err != nil || got != 0 {
		t.Fatalf("active reserved unknown = %d (err %v), want 0", got, err)
	}

	// expires_at 改为过去后，该预占不再计入活跃预占。
	past := now.Add(-time.Hour)
	if err := db.Model(&model.QuotaReservation{}).Where("id = ?", res.ID).Update("expires_at", past).Error; err != nil {
		t.Fatalf("move expires_at to past: %v", err)
	}
	if got, err = store.SumActiveQuotaReserved(ctx, k1, now); err != nil || got != 0 {
		t.Fatalf("active reserved after expiry = %d (err %v), want 0", got, err)
	}

	expired, err := store.ExpireQuotaReservations(ctx, now)
	if err != nil {
		t.Fatalf("ExpireQuotaReservations: %v", err)
	}
	if expired != 1 {
		t.Fatalf("ExpireQuotaReservations = %d, want 1", expired)
	}
	var gotRes model.QuotaReservation
	if err := db.First(&gotRes, res.ID).Error; err != nil {
		t.Fatalf("read reservation: %v", err)
	}
	if gotRes.Status != model.QuotaReservationExpired {
		t.Fatalf("reservation status = %q, want %q", gotRes.Status, model.QuotaReservationExpired)
	}
	if expired, err = store.ExpireQuotaReservations(ctx, now); err != nil || expired != 0 {
		t.Fatalf("second ExpireQuotaReservations = %d (err %v), want 0", expired, err)
	}
}

// TestQuotaReservationTransitions 验证预占生命周期迁移：结算、退回与续期的条件更新语义。
func TestQuotaReservationTransitions(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	k1 := model.QuotaBucketKey{Scope: model.QuotaScopeGlobal, ScopeID: 0, Unit: model.QuotaUnitToken, WindowStart: 100, WindowEnd: 200}
	k2 := model.QuotaBucketKey{Scope: model.QuotaScopeKey, ScopeID: 5, Unit: model.QuotaUnitToken, WindowStart: 100, WindowEnd: 200}
	k3 := model.QuotaBucketKey{Scope: model.QuotaScopeUser, ScopeID: 6, Unit: model.QuotaUnitCost, WindowStart: 100, WindowEnd: 200}

	newReservation := func(admitted, expires time.Time) *model.QuotaReservation {
		return &model.QuotaReservation{
			Status:     model.QuotaReservationActive,
			AdmittedAt: admitted,
			ExpiresAt:  expires,
		}
	}

	// 结算首次成功：状态、usage_id、settled_at 与各项 actual_amount 均写入；map 缺省的键写 0。
	settled := newReservation(now, now.Add(time.Hour))
	if err := store.CreateQuotaReservation(ctx, settled,
		[]model.QuotaReservationItem{quotaItem(k1, 100), quotaItem(k2, 50), quotaItem(k3, 25)}); err != nil {
		t.Fatalf("CreateQuotaReservation(settled): %v", err)
	}
	ok, err := store.SettleQuotaReservation(ctx, settled.ID, "usage-settle-1", map[model.QuotaBucketKey]int64{k1: 70, k2: 10}, now)
	if err != nil {
		t.Fatalf("SettleQuotaReservation: %v", err)
	}
	if !ok {
		t.Fatal("first settle should return true")
	}
	var gotRes model.QuotaReservation
	if err := db.First(&gotRes, settled.ID).Error; err != nil {
		t.Fatalf("read settled reservation: %v", err)
	}
	if gotRes.Status != model.QuotaReservationSettled {
		t.Fatalf("status = %q, want %q", gotRes.Status, model.QuotaReservationSettled)
	}
	if gotRes.UsageID == nil || *gotRes.UsageID != "usage-settle-1" {
		t.Fatalf("usage_id = %v, want %q", gotRes.UsageID, "usage-settle-1")
	}
	if gotRes.SettledAt == nil || !gotRes.SettledAt.Equal(now) {
		t.Fatalf("settled_at = %v, want %v", gotRes.SettledAt, now)
	}
	var gotItems []model.QuotaReservationItem
	if err := db.Where("reservation_id = ?", settled.ID).Order("id ASC").Find(&gotItems).Error; err != nil {
		t.Fatalf("read settled items: %v", err)
	}
	if len(gotItems) != 3 {
		t.Fatalf("settled items = %d, want 3", len(gotItems))
	}
	wantActual := map[model.QuotaBucketKey]int64{k1: 70, k2: 10, k3: 0}
	for _, item := range gotItems {
		if item.ActualAmount != wantActual[item.BucketKey()] {
			t.Fatalf("item %+v actual = %d, want %d", item.BucketKey(), item.ActualAmount, wantActual[item.BucketKey()])
		}
	}

	// 已 settled 再 settle / release 均返回 false，且状态不被改写。
	if ok, err = store.SettleQuotaReservation(ctx, settled.ID, "usage-again", map[model.QuotaBucketKey]int64{k1: 999}, now); err != nil || ok {
		t.Fatalf("second settle = %v (err %v), want false, nil", ok, err)
	}
	if ok, err = store.ReleaseQuotaReservation(ctx, settled.ID, now); err != nil || ok {
		t.Fatalf("release settled = %v (err %v), want false, nil", ok, err)
	}

	// 已超过 expires_at 但仍为 active 的预占可正常结算。
	elapsed := newReservation(now.Add(-2*time.Hour), now.Add(-time.Hour))
	if err := store.CreateQuotaReservation(ctx, elapsed, []model.QuotaReservationItem{quotaItem(k1, 10)}); err != nil {
		t.Fatalf("CreateQuotaReservation(elapsed): %v", err)
	}
	if ok, err = store.SettleQuotaReservation(ctx, elapsed.ID, "usage-settle-elapsed", nil, now); err != nil || !ok {
		t.Fatalf("settle elapsed active = %v (err %v), want true, nil", ok, err)
	}
	var elapsedItem model.QuotaReservationItem
	if err := db.Where("reservation_id = ?", elapsed.ID).First(&elapsedItem).Error; err != nil {
		t.Fatalf("read elapsed item: %v", err)
	}
	if elapsedItem.ActualAmount != 0 {
		t.Fatalf("elapsed item actual = %d, want 0 for nil actual map", elapsedItem.ActualAmount)
	}

	// 已 expired 状态的预占同样可以结算（status IN ('active','expired')）。
	expiredNow := newReservation(now.Add(-2*time.Hour), now.Add(-time.Hour))
	if err := store.CreateQuotaReservation(ctx, expiredNow, []model.QuotaReservationItem{quotaItem(k1, 5)}); err != nil {
		t.Fatalf("CreateQuotaReservation(expiredNow): %v", err)
	}
	if n, err := store.ExpireQuotaReservations(ctx, now); err != nil || n != 1 {
		t.Fatalf("ExpireQuotaReservations = %d (err %v), want 1", n, err)
	}
	if ok, err = store.SettleQuotaReservation(ctx, expiredNow.ID, "usage-settle-expired", map[model.QuotaBucketKey]int64{k1: 5}, now); err != nil || !ok {
		t.Fatalf("settle expired = %v (err %v), want true, nil", ok, err)
	}

	// release 仅 active 生效一次；此后 settle / renew 均返回 false。
	released := newReservation(now, now.Add(time.Hour))
	if err := store.CreateQuotaReservation(ctx, released, []model.QuotaReservationItem{quotaItem(k2, 30)}); err != nil {
		t.Fatalf("CreateQuotaReservation(released): %v", err)
	}
	if ok, err = store.ReleaseQuotaReservation(ctx, released.ID, now); err != nil || !ok {
		t.Fatalf("first release = %v (err %v), want true, nil", ok, err)
	}
	gotRes = model.QuotaReservation{}
	if err := db.First(&gotRes, released.ID).Error; err != nil {
		t.Fatalf("read released reservation: %v", err)
	}
	if gotRes.Status != model.QuotaReservationReleased {
		t.Fatalf("released status = %q, want %q", gotRes.Status, model.QuotaReservationReleased)
	}
	if ok, err = store.ReleaseQuotaReservation(ctx, released.ID, now); err != nil || ok {
		t.Fatalf("second release = %v (err %v), want false, nil", ok, err)
	}
	if ok, err = store.SettleQuotaReservation(ctx, released.ID, "usage-release-late", nil, now); err != nil || ok {
		t.Fatalf("settle released = %v (err %v), want false, nil", ok, err)
	}
	if ok, err = store.RenewQuotaReservation(ctx, released.ID, now.Add(2*time.Hour)); err != nil || ok {
		t.Fatalf("renew released = %v (err %v), want false, nil", ok, err)
	}

	// renew 仅 active 更新过期时间；变为终态后不再生效。
	renewed := newReservation(now, now.Add(time.Hour))
	if err := store.CreateQuotaReservation(ctx, renewed, []model.QuotaReservationItem{quotaItem(k2, 40)}); err != nil {
		t.Fatalf("CreateQuotaReservation(renewed): %v", err)
	}
	newExpires := now.Add(3 * time.Hour)
	if ok, err = store.RenewQuotaReservation(ctx, renewed.ID, newExpires); err != nil || !ok {
		t.Fatalf("renew active = %v (err %v), want true, nil", ok, err)
	}
	gotRes = model.QuotaReservation{}
	if err := db.First(&gotRes, renewed.ID).Error; err != nil {
		t.Fatalf("read renewed reservation: %v", err)
	}
	if !gotRes.ExpiresAt.Equal(newExpires) {
		t.Fatalf("renewed expires_at = %v, want %v", gotRes.ExpiresAt, newExpires)
	}
	if ok, err = store.SettleQuotaReservation(ctx, renewed.ID, "usage-renewed", nil, now); err != nil || !ok {
		t.Fatalf("settle renewed = %v (err %v), want true, nil", ok, err)
	}
	if ok, err = store.RenewQuotaReservation(ctx, renewed.ID, now.Add(4*time.Hour)); err != nil || ok {
		t.Fatalf("renew settled = %v (err %v), want false, nil", ok, err)
	}
}

// TestPruneQuotaLedger 验证清理：过期窗口桶被删、开区间桶保留；终态预占据其 items 被删、active 保留。
func TestPruneQuotaLedger(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)
	cutoff := now.Add(-24 * time.Hour)
	oldTime := now.Add(-48 * time.Hour)

	oldBucket := model.QuotaBucketKey{Scope: model.QuotaScopeGlobal, ScopeID: 0, Unit: model.QuotaUnitToken, WindowStart: 0, WindowEnd: cutoff.Add(-time.Hour).Unix()}
	freshBucket := model.QuotaBucketKey{Scope: model.QuotaScopeKey, ScopeID: 1, Unit: model.QuotaUnitToken, WindowStart: 0, WindowEnd: cutoff.Add(time.Hour).Unix()}
	openBucket := model.QuotaBucketKey{Scope: model.QuotaScopeUser, ScopeID: 2, Unit: model.QuotaUnitCost, WindowStart: 0, WindowEnd: 0}
	if err := store.EnsureQuotaBuckets(ctx, []model.QuotaBucketKey{oldBucket, freshBucket, openBucket}); err != nil {
		t.Fatalf("EnsureQuotaBuckets: %v", err)
	}

	// 旧 settled 预占：updated_at 在 cutoff 之前，连同 items 应被删除。
	oldSettled := &model.QuotaReservation{Status: model.QuotaReservationActive, AdmittedAt: oldTime, ExpiresAt: oldTime.Add(time.Hour)}
	if err := store.CreateQuotaReservation(ctx, oldSettled,
		[]model.QuotaReservationItem{quotaItem(oldBucket, 10), quotaItem(freshBucket, 20)}); err != nil {
		t.Fatalf("CreateQuotaReservation(oldSettled): %v", err)
	}
	if ok, err := store.SettleQuotaReservation(ctx, oldSettled.ID, "usage-old-settled", nil, oldTime); err != nil || !ok {
		t.Fatalf("settle oldSettled = %v (err %v), want true, nil", ok, err)
	}
	// 旧 released 预占：同样应连同 items 被删除。
	oldReleased := &model.QuotaReservation{Status: model.QuotaReservationActive, AdmittedAt: oldTime, ExpiresAt: oldTime.Add(time.Hour)}
	if err := store.CreateQuotaReservation(ctx, oldReleased, []model.QuotaReservationItem{quotaItem(oldBucket, 30)}); err != nil {
		t.Fatalf("CreateQuotaReservation(oldReleased): %v", err)
	}
	if ok, err := store.ReleaseQuotaReservation(ctx, oldReleased.ID, oldTime); err != nil || !ok {
		t.Fatalf("release oldReleased = %v (err %v), want true, nil", ok, err)
	}
	// 旧 active 预占：即使 updated_at 早于 cutoff，因非终态必须保留。
	oldActive := &model.QuotaReservation{Status: model.QuotaReservationActive, AdmittedAt: oldTime, ExpiresAt: oldTime.Add(72 * time.Hour), CreatedAt: oldTime, UpdatedAt: oldTime}
	if err := store.CreateQuotaReservation(ctx, oldActive, []model.QuotaReservationItem{quotaItem(freshBucket, 40)}); err != nil {
		t.Fatalf("CreateQuotaReservation(oldActive): %v", err)
	}
	// 新鲜 active 预占：保留。
	newActive := &model.QuotaReservation{Status: model.QuotaReservationActive, AdmittedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := store.CreateQuotaReservation(ctx, newActive, []model.QuotaReservationItem{quotaItem(freshBucket, 50)}); err != nil {
		t.Fatalf("CreateQuotaReservation(newActive): %v", err)
	}

	if err := store.PruneQuotaLedger(ctx, cutoff, cutoff); err != nil {
		t.Fatalf("PruneQuotaLedger: %v", err)
	}

	if n := countRows(t, db, &model.QuotaBucket{}, "scope = ? AND scope_id = ?", oldBucket.Scope, oldBucket.ScopeID); n != 0 {
		t.Fatalf("old bucket rows = %d, want 0", n)
	}
	if n := countRows(t, db, &model.QuotaBucket{}, "window_end = ?", freshBucket.WindowEnd); n != 1 {
		t.Fatalf("fresh bucket rows = %d, want 1", n)
	}
	if n := countRows(t, db, &model.QuotaBucket{}, "scope = ? AND scope_id = ?", openBucket.Scope, openBucket.ScopeID); n != 1 {
		t.Fatalf("open bucket rows = %d, want 1", n)
	}

	if n := countRows(t, db, &model.QuotaReservation{}, "id = ?", oldSettled.ID); n != 0 {
		t.Fatalf("old settled reservation rows = %d, want 0", n)
	}
	if n := countRows(t, db, &model.QuotaReservation{}, "id = ?", oldReleased.ID); n != 0 {
		t.Fatalf("old released reservation rows = %d, want 0", n)
	}
	if n := countRows(t, db, &model.QuotaReservationItem{}, "reservation_id IN (?, ?)", oldSettled.ID, oldReleased.ID); n != 0 {
		t.Fatalf("old terminal items rows = %d, want 0", n)
	}
	if n := countRows(t, db, &model.QuotaReservation{}, "id = ?", oldActive.ID); n != 1 {
		t.Fatalf("old active reservation rows = %d, want 1", n)
	}
	if n := countRows(t, db, &model.QuotaReservation{}, "id = ?", newActive.ID); n != 1 {
		t.Fatalf("new active reservation rows = %d, want 1", n)
	}
	if n := countRows(t, db, &model.QuotaReservationItem{}, "reservation_id IN (?, ?)", oldActive.ID, newActive.ID); n != 2 {
		t.Fatalf("active items rows = %d, want 2", n)
	}
}

// TestSumProviderModelTokensInWindow 验证模型日配额用量求和只计入目标模型、[from,to) 窗口内且计入配额的行。
func TestSumProviderModelTokensInWindow(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	base := time.Now().UTC().Truncate(time.Millisecond)
	from := base.Add(-time.Hour)
	to := base.Add(time.Hour)

	insert := func(id string, providerModelID uint, towardQuota bool, at time.Time, tokens int) {
		t.Helper()
		entry := &model.LLMUsageLog{
			UsageID:         &id,
			ProviderModelID: providerModelID,
			TotalTokens:     tokens,
			CreatedAt:       at,
		}
		entry.SetCountTowardQuota(towardQuota)
		if _, err := store.InsertUsageLogIdempotent(ctx, entry); err != nil {
			t.Fatalf("insert usage %s: %v", id, err)
		}
	}
	insert(strings.Repeat("1", 64), 10, true, base, 100)                   // 计入
	insert(strings.Repeat("2", 64), 10, false, base, 500)                  // 不计配额，排除
	insert(strings.Repeat("3", 64), 20, true, base, 200)                   // 其他模型，排除
	insert(strings.Repeat("4", 64), 10, true, from, 7)                     // 窗口左闭，计入
	insert(strings.Repeat("5", 64), 10, true, from.Add(-time.Second), 300) // 窗口外（之前），排除
	insert(strings.Repeat("6", 64), 10, true, to, 400)                     // 窗口右开，排除

	got, err := store.SumProviderModelTokensInWindow(ctx, 10, from, &to)
	if err != nil {
		t.Fatalf("SumProviderModelTokensInWindow: %v", err)
	}
	if got != 107 {
		t.Fatalf("tokens in window = %d, want 107", got)
	}
	// to 为 nil 时无上界：[from, +∞) 包含 to 边界的 400。
	if got, err = store.SumProviderModelTokensInWindow(ctx, 10, from, nil); err != nil || got != 507 {
		t.Fatalf("tokens without upper bound = %d (err %v), want 507", got, err)
	}
	// 其他模型只计入自己的行。
	if got, err = store.SumProviderModelTokensInWindow(ctx, 20, from, &to); err != nil || got != 200 {
		t.Fatalf("other model tokens = %d (err %v), want 200", got, err)
	}
}
