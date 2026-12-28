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

package quota_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// fakeCostEstimator 是测试用 cost 预算估算器：固定返回 nanos 或 err，并记录调用次数。
type fakeCostEstimator struct {
	nanos int64
	err   error
	calls int
}

func (f *fakeCostEstimator) EstimatePlatformNanos(context.Context, uint, time.Time, billing.Tokens) (int64, error) {
	f.calls++
	return f.nanos, f.err
}

// mustCreateKeyWithRules 入库一个带指定密钥规则（nil 表示未配置）的数据面密钥。
func mustCreateKeyWithRules(t *testing.T, store *model.Store, ownerID, groupID uint, rules []quota.Rule) *model.APIKey {
	t.Helper()
	_, hash, prefix, err := model.GenerateToken(model.TokenPrefixKey)
	if err != nil {
		t.Fatalf("generate api key token: %v", err)
	}
	raw := ""
	if rules != nil {
		raw = quota.MarshalRules(rules)
	}
	key := &model.APIKey{
		Name:             "reserve-key",
		UserID:           ownerID,
		GroupID:          groupID,
		ProxyTokenHash:   hash,
		ProxyTokenPrefix: prefix,
		TokenQuotaRules:  raw,
	}
	if err := store.CreateAPIKeyWithServiceModels(testCtx(), key, nil); err != nil {
		t.Fatalf("create api key: %v", err)
	}
	return key
}

// mustLogQuotaUsage 写入一条可指定维度、用量与是否计入配额的用量日志。
func mustLogQuotaUsage(
	t *testing.T,
	store *model.Store,
	apiKeyID, userID, groupID, providerModelID uint,
	tokens int,
	costNanos int64,
	at time.Time,
	toward bool,
) {
	t.Helper()
	entry := &model.LLMUsageLog{
		APIKeyID:          apiKeyID,
		UserID:            userID,
		GroupID:           groupID,
		ProviderModelID:   providerModelID,
		TotalTokens:       tokens,
		CostPlatformNanos: costNanos,
		CreatedAt:         at.UTC(),
	}
	entry.SetCountTowardQuota(toward)
	if err := store.InsertUsageLog(testCtx(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
}

// countActiveReservations 返回 DB 中 active 预占数。
func countActiveReservations(t *testing.T, store *model.Store) int64 {
	t.Helper()
	var n int64
	if err := store.UnscopedDB().Model(&model.QuotaReservation{}).
		Where("status = ?", model.QuotaReservationActive).Count(&n).Error; err != nil {
		t.Fatalf("count active reservations: %v", err)
	}
	return n
}

// reservationRow 按 ID 读取预占主记录。
func reservationRow(t *testing.T, store *model.Store, id uint) model.QuotaReservation {
	t.Helper()
	var row model.QuotaReservation
	if err := store.UnscopedDB().First(&row, id).Error; err != nil {
		t.Fatalf("read reservation %d: %v", id, err)
	}
	return row
}

// reservationItems 按预占 ID 读取明细（按 id 升序）。
func reservationItems(t *testing.T, store *model.Store, reservationID uint) []model.QuotaReservationItem {
	t.Helper()
	var items []model.QuotaReservationItem
	if err := store.UnscopedDB().Where("reservation_id = ?", reservationID).
		Order("id ASC").Find(&items).Error; err != nil {
		t.Fatalf("read reservation items for %d: %v", reservationID, err)
	}
	return items
}

// dayWindow 返回 now 所在业务日 [00:00, 次日 00:00) 的边界。
func dayWindow(t *testing.T, now time.Time) (time.Time, time.Time) {
	t.Helper()
	from, to, active := quota.Rule{Mode: quota.ModeDay}.Window(now)
	if !active || to == nil {
		t.Fatalf("day window inactive for %v", now)
	}
	return from, *to
}

// TestEstimateTokensTotal 验证四档 token 之和。
func TestEstimateTokensTotal(t *testing.T) {
	got := quota.EstimateTokensTotal(billing.Tokens{Input: 1, CacheRead: 2, CacheWrite: 3, Output: 4})
	if got != 10 {
		t.Fatalf("EstimateTokensTotal = %d, want 10", got)
	}
}

// TestReserveRequestReservesAndRejectsOver 验证预占创建/拒绝/退回后的再次预占：
// 限额 100 预估 60 首次成功；第二次 active 60 + 60 超限拒绝 Kind=key；退回后第三次成功。
func TestReserveRequestReservesAndRejectsOver(t *testing.T) {
	store := newTestStore(t)
	mustSetSettings(t, store, "[]", "[]", "site")
	now := localTime(t, "2026-04-03 14:00:00")
	key := mustCreateKeyWithRules(t, store, 0, 0, []quota.Rule{{Mode: quota.ModeDay, Limit: 100}})
	resolved := &model.Resolved{QuotaDay: -1}
	estimate := billing.Tokens{Output: 60}
	from, to := dayWindow(t, now)
	wantBucket := model.QuotaBucketKey{
		Scope:       model.QuotaScopeKey,
		ScopeID:     key.ID,
		Unit:        model.QuotaUnitToken,
		WindowStart: from.Unix(),
		WindowEnd:   to.Unix(),
	}

	general, modelDaily, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, estimate, now)
	if err != nil {
		t.Fatalf("first ReserveRequest: %v", err)
	}
	if status != (quota.Status{}) {
		t.Fatalf("first status = %+v, want zero", status)
	}
	if general == nil || modelDaily != nil {
		t.Fatalf("first reservations = (%v, %v), want (non-nil, nil)", general, modelDaily)
	}
	if !general.ExpiresAt.Equal(now.Add(quota.ReservationTTL)) {
		t.Fatalf("ExpiresAt = %v, want %v", general.ExpiresAt, now.Add(quota.ReservationTTL))
	}
	if len(general.Items) != 1 || general.Items[0].Bucket != wantBucket || general.Items[0].ReservedAmount != 60 {
		t.Fatalf("first items = %+v, want bucket %+v reserved 60", general.Items, wantBucket)
	}
	if n := countActiveReservations(t, store); n != 1 {
		t.Fatalf("active reservations after first = %d, want 1", n)
	}
	rows := reservationItems(t, store, general.ID)
	if len(rows) != 1 || rows[0].ReservedAmount != 60 || rows[0].BucketKey() != wantBucket {
		t.Fatalf("db items = %+v, want %+v reserved 60", rows, wantBucket)
	}
	if row := reservationRow(t, store, general.ID); row.Status != model.QuotaReservationActive {
		t.Fatalf("reservation status = %q, want active", row.Status)
	}

	general2, modelDaily2, status2, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, estimate, now)
	if err != nil {
		t.Fatalf("second ReserveRequest: %v", err)
	}
	if !status2.Exceeded || status2.Kind != kindKey || status2.Limit != 100 || status2.Used != 0 {
		t.Fatalf("second status = %+v, want exceeded key limit 100 used 0", status2)
	}
	if status2.RetryAfter != 10*time.Hour {
		t.Fatalf("second RetryAfter = %v, want 10h", status2.RetryAfter)
	}
	if general2 != nil || modelDaily2 != nil {
		t.Fatalf("second reservations = (%v, %v), want (nil, nil)", general2, modelDaily2)
	}
	if n := countActiveReservations(t, store); n != 1 {
		t.Fatalf("active reservations after rejection = %d, want 1", n)
	}

	if err := quota.ReleaseReservations(testCtx(), store, []*quota.Reservation{general}, now); err != nil {
		t.Fatalf("ReleaseReservations: %v", err)
	}
	if n := countActiveReservations(t, store); n != 0 {
		t.Fatalf("active reservations after release = %d, want 0", n)
	}
	if row := reservationRow(t, store, general.ID); row.Status != model.QuotaReservationReleased {
		t.Fatalf("released status = %q, want released", row.Status)
	}

	general3, _, status3, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, estimate, now)
	if err != nil {
		t.Fatalf("third ReserveRequest: %v", err)
	}
	if status3.Exceeded {
		t.Fatalf("third status = %+v, want admitted after release", status3)
	}
	if general3 == nil {
		t.Fatal("third reservation = nil, want non-nil")
	}
	if n := countActiveReservations(t, store); n != 1 {
		t.Fatalf("active reservations after third = %d, want 1", n)
	}
}

// TestReserveRequestCountsCommittedUsageAndSharedBuckets 验证准入把窗口内历史用量算入、
// count_toward_quota=false 与窗口外用量不计入，且用户基础规则与成员上限共享桶时按较小限额判定。
func TestReserveRequestCountsCommittedUsageAndSharedBuckets(t *testing.T) {
	t.Run("counts committed usage in window only", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		now := localTime(t, "2026-04-03 14:00:00")
		key := mustCreateKeyWithRules(t, store, 0, 0, []quota.Rule{{Mode: quota.ModeDay, Limit: 100}})
		resolved := &model.Resolved{QuotaDay: -1}

		mustLogQuotaUsage(t, store, key.ID, 0, 0, 0, 40, 0, now, true)
		mustLogQuotaUsage(t, store, key.ID, 0, 0, 0, 1000, 0, now, false)
		mustLogQuotaUsage(t, store, key.ID, 0, 0, 0, 1000, 0, now.Add(-24*time.Hour), true)

		_, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 61}, now)
		if err != nil {
			t.Fatalf("ReserveRequest(61): %v", err)
		}
		if !status.Exceeded || status.Kind != kindKey || status.Used != 40 || status.Limit != 100 {
			t.Fatalf("status = %+v, want exceeded key used 40 limit 100 (only in-window counted usage)", status)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations after rejection = %d, want 0", n)
		}

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 60}, now)
		if err != nil {
			t.Fatalf("ReserveRequest(60): %v", err)
		}
		if status.Exceeded {
			t.Fatalf("status = %+v, want admitted at exactly used+estimate=limit", status)
		}
		if general == nil {
			t.Fatal("admitted reservation = nil")
		}
	})

	t.Run("user base and member cap share bucket and reject at smaller limit", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		now := localTime(t, "2026-04-03 14:00:00")
		user := mustCreateUserWithRules(t, store, "reserve-cap-user",
			quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}))
		group := mustCreateGroupUnder(t, store, "reserve-cap-group", "", "", 0)
		mustSetGroupCaps(t, store, group, quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 50}}), "")
		key := mustCreateKeyWithRules(t, store, user.ID, group.ID, nil)
		resolved := &model.Resolved{QuotaDay: -1}

		mustLogQuotaUsage(t, store, key.ID, user.ID, group.ID, 0, 45, 0, now, true)

		_, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Input: 10}, now)
		if err != nil {
			t.Fatalf("ReserveRequest over cap: %v", err)
		}
		if !status.Exceeded || status.Kind != kindUser || status.Limit != 50 || status.Used != 45 {
			t.Fatalf("status = %+v, want exceeded user limit 50 used 45", status)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations after cap rejection = %d, want 0", n)
		}

		// 估算 4：base 100 与 cap 50 落在同一日桶，通过后该桶只应生成一条预占明细。
		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Input: 4}, now)
		if err != nil {
			t.Fatalf("ReserveRequest under cap: %v", err)
		}
		if status.Exceeded {
			t.Fatalf("status = %+v, want admitted below smaller cap", status)
		}
		if general == nil {
			t.Fatal("admitted reservation = nil")
		}
		if len(general.Items) != 1 || general.Items[0].ReservedAmount != 4 {
			t.Fatalf("items = %+v, want single deduplicated bucket item reserved 4", general.Items)
		}
		from, to := dayWindow(t, now)
		wantBucket := model.QuotaBucketKey{
			Scope:       model.QuotaScopeUser,
			ScopeID:     user.ID,
			Unit:        model.QuotaUnitToken,
			WindowStart: from.Unix(),
			WindowEnd:   to.Unix(),
		}
		if general.Items[0].Bucket != wantBucket {
			t.Fatalf("item bucket = %+v, want %+v", general.Items[0].Bucket, wantBucket)
		}
	})
}

// TestReserveRequestCostRule 验证 cost 规则的预估计价、准入条件、估算失败 fail-closed、
// 无 cost 规则时 estimator 可为 nil，以及限额 0 且估值为 0 仍拒绝。
func TestReserveRequestCostRule(t *testing.T) {
	now := localTimeForCost(t)

	t.Run("two half-unit estimates fill limit then third rejects", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		key := mustCreateKeyWithRules(t, store, 0, 0,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 1, Unit: quota.UnitCost}})
		resolved := &model.Resolved{ProviderModelID: 42, QuotaDay: -1}
		estimator := &fakeCostEstimator{nanos: 500_000_000}

		first, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Output: 1}, now)
		if err != nil {
			t.Fatalf("first ReserveRequest: %v", err)
		}
		if status.Exceeded || first == nil {
			t.Fatalf("first = (%v, %+v), want admitted with reservation", first, status)
		}
		if len(first.Items) != 1 || first.Items[0].Bucket.Unit != model.QuotaUnitCost ||
			first.Items[0].ReservedAmount != 500_000_000 {
			t.Fatalf("first items = %+v, want cost item reserved 500000000", first.Items)
		}

		// 500m + 500m == 1e9：等于限额放行（≤ limit 语义），第二笔应成功。
		second, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Output: 1}, now)
		if err != nil {
			t.Fatalf("second ReserveRequest: %v", err)
		}
		if status.Exceeded || second == nil {
			t.Fatalf("second = (%v, %+v), want admitted at exactly limit", second, status)
		}
		if n := countActiveReservations(t, store); n != 2 {
			t.Fatalf("active reservations after second = %d, want 2", n)
		}

		third, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Output: 1}, now)
		if err != nil {
			t.Fatalf("third ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindKey || status.Limit != 1 || status.Used != 0 {
			t.Fatalf("third status = %+v, want exceeded key limit 1 used 0", status)
		}
		if status.Unit != quota.UnitCost || status.Currency != model.DefaultPlatformCurrency {
			t.Fatalf("third unit/currency = %q/%q, want cost/%q", status.Unit, status.Currency, model.DefaultPlatformCurrency)
		}
		if third != nil {
			t.Fatalf("third reservation = %v, want nil on rejection", third)
		}
		if n := countActiveReservations(t, store); n != 2 {
			t.Fatalf("active reservations after third = %d, want 2", n)
		}
	})

	t.Run("estimate exceeding remaining limit rejects", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		key := mustCreateKeyWithRules(t, store, 0, 0,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 1, Unit: quota.UnitCost}})
		resolved := &model.Resolved{ProviderModelID: 42, QuotaDay: -1}
		estimator := &fakeCostEstimator{nanos: 600_000_000}

		first, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Output: 1}, now)
		if err != nil || status.Exceeded || first == nil {
			t.Fatalf("first = (%v, %+v, %v), want admitted", first, status, err)
		}
		_, _, status, _, err = quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Output: 1}, now)
		if err != nil {
			t.Fatalf("second ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindKey {
			t.Fatalf("second status = %+v, want exceeded key (600m+600m > 1e9)", status)
		}
	})

	t.Run("estimator error returns error not exceeded status", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		key := mustCreateKeyWithRules(t, store, 0, 0,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 1, Unit: quota.UnitCost}})
		resolved := &model.Resolved{ProviderModelID: 42, QuotaDay: -1}
		boom := errors.New("estimate boom")
		estimator := &fakeCostEstimator{err: boom}

		general, modelDaily, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{}, now)
		if err == nil || !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapped %v", err, boom)
		}
		if status.Exceeded || general != nil || modelDaily != nil {
			t.Fatalf("result = (%v, %v, %+v), want no reservations and non-exceeded status", general, modelDaily, status)
		}
		if estimator.calls == 0 {
			t.Fatal("estimator was not called")
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations after estimator error = %d, want 0", n)
		}
	})

	t.Run("nil estimator with cost rule returns error", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		key := mustCreateKeyWithRules(t, store, 0, 0,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 1, Unit: quota.UnitCost}})
		resolved := &model.Resolved{ProviderModelID: 42, QuotaDay: -1}

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 1}, now)
		if err == nil {
			t.Fatalf("ReserveRequest with nil estimator = (%v, %+v, nil), want error", general, status)
		}
		if status.Exceeded || general != nil {
			t.Fatalf("result = (%v, %+v), want no reservation and non-exceeded status", general, status)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations after nil estimator = %d, want 0", n)
		}
	})

	t.Run("nil estimator allowed without cost rule", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		key := mustCreateKeyWithRules(t, store, 0, 0, []quota.Rule{{Mode: quota.ModeDay, Limit: 100}})
		resolved := &model.Resolved{QuotaDay: -1}

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 10}, now)
		if err != nil {
			t.Fatalf("ReserveRequest: %v", err)
		}
		if status.Exceeded || general == nil {
			t.Fatalf("result = (%v, %+v), want admitted token reservation", general, status)
		}
	})

	t.Run("zero cost limit rejects even with zero estimate", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", "[]", "site")
		key := mustCreateKeyWithRules(t, store, 0, 0,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 0, Unit: quota.UnitCost}})
		resolved := &model.Resolved{ProviderModelID: 42, QuotaDay: -1}
		estimator := &fakeCostEstimator{nanos: 0}

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{}, now)
		if err != nil {
			t.Fatalf("ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindKey || status.Limit != 0 || status.Used != 0 {
			t.Fatalf("status = %+v, want exceeded key limit 0 used 0", status)
		}
		if status.Unit != quota.UnitCost {
			t.Fatalf("status unit = %q, want cost", status.Unit)
		}
		if general != nil {
			t.Fatalf("reservation = %v, want nil", general)
		}
		if estimator.calls == 0 {
			t.Fatal("estimator was not called for active cost rule")
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations = %d, want 0", n)
		}
	})
}

// localTimeForCost 返回 cost 用例固定业务时间（Asia/Shanghai 下午 14:00）。
func localTimeForCost(t *testing.T) time.Time {
	t.Helper()
	return localTime(t, "2026-04-03 14:00:00")
}

// TestReserveRequestHierarchyOrder 验证准入按 Org → 模型日配额 → Group → User/Key 顺序返回首个超限项。
func TestReserveRequestHierarchyOrder(t *testing.T) {
	setAllScopes := func(t *testing.T, store *model.Store) (*model.APIKey, *model.Resolved) {
		t.Helper()
		m := mustCreateModel(t, store, "reserve-order-model", 10)
		group := mustCreateGroupUnder(t, store, "reserve-order-group", "[]",
			quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 10}}), 0)
		user := mustCreateUserWithRules(t, store, "reserve-order-user",
			quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 10}}))
		key := mustCreateKeyWithRules(t, store, user.ID, group.ID,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 10}})
		return key, &model.Resolved{ProviderModelID: m.ID, QuotaDay: 10}
	}

	t.Run("org exceeded returns global", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 10}}), "site")
		now := localTime(t, "2026-04-03 14:00:00")
		key, resolved := setAllScopes(t, store)

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 20}, now)
		if err != nil {
			t.Fatalf("ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindGlobal || status.Limit != 10 || status.Used != 0 {
			t.Fatalf("status = %+v, want exceeded global limit 10 used 0", status)
		}
		if general != nil {
			t.Fatalf("reservation = %v, want nil", general)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations = %d, want 0 (no partial commit)", n)
		}
	})

	t.Run("org passes but model daily exceeded returns model", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}), "site")
		now := localTime(t, "2026-04-03 14:00:00")
		key, resolved := setAllScopes(t, store)

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 20}, now)
		if err != nil {
			t.Fatalf("ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindModel || status.Limit != 10 || status.Used != 0 {
			t.Fatalf("status = %+v, want exceeded model limit 10 used 0", status)
		}
		if general != nil {
			t.Fatalf("reservation = %v, want nil", general)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations = %d, want 0 (no partial commit)", n)
		}
	})

	t.Run("group exceeded returns group before user and key", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}), "site")
		now := localTime(t, "2026-04-03 14:00:00")
		key, resolved := setAllScopes(t, store)
		resolved.QuotaDay = -1

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 20}, now)
		if err != nil {
			t.Fatalf("ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindGroup || status.Limit != 10 || status.Used != 0 {
			t.Fatalf("status = %+v, want exceeded group limit 10 used 0", status)
		}
		if general != nil {
			t.Fatalf("reservation = %v, want nil", general)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations = %d, want 0 (no partial commit)", n)
		}
	})

	t.Run("group passes but user exceeded returns user", func(t *testing.T) {
		store := newTestStore(t)
		mustSetSettings(t, store, "[]", quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}), "site")
		now := localTime(t, "2026-04-03 14:00:00")
		m := mustCreateModel(t, store, "reserve-order-model-user", 10)
		group := mustCreateGroupUnder(t, store, "reserve-order-group-2", "[]",
			quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}), 0)
		user := mustCreateUserWithRules(t, store, "reserve-order-user-2",
			quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 10}}))
		key := mustCreateKeyWithRules(t, store, user.ID, group.ID,
			[]quota.Rule{{Mode: quota.ModeDay, Limit: 10}})
		resolved := &model.Resolved{ProviderModelID: m.ID, QuotaDay: -1}

		general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 20}, now)
		if err != nil {
			t.Fatalf("ReserveRequest: %v", err)
		}
		if !status.Exceeded || status.Kind != kindUser || status.Limit != 10 || status.Used != 0 {
			t.Fatalf("status = %+v, want exceeded user limit 10 used 0", status)
		}
		if general != nil {
			t.Fatalf("reservation = %v, want nil", general)
		}
	})
}

// TestReserveModelDaily 验证模型日配额：负限额不限制、按业务日窗口计入历史用量、
// 同日再次预占超限拒绝、次日使用新桶且历史用量不跨日复用。
func TestReserveModelDaily(t *testing.T) {
	t.Run("negative quota day returns nil", func(t *testing.T) {
		store := newTestStore(t)
		now := localTime(t, "2026-04-03 14:00:00")
		m := mustCreateModel(t, store, "reserve-daily-neg", -1)

		res, status, err := quota.ReserveModelDaily(testCtx(), store, m.ID, -1, billing.Tokens{Output: 6}, now)
		if err != nil {
			t.Fatalf("ReserveModelDaily: %v", err)
		}
		if res != nil || status != (quota.Status{}) {
			t.Fatalf("result = (%v, %+v), want (nil, zero)", res, status)
		}
		if n := countActiveReservations(t, store); n != 0 {
			t.Fatalf("active reservations = %d, want 0", n)
		}
	})

	t.Run("reserves, rejects same day and uses new bucket next day", func(t *testing.T) {
		store := newTestStore(t)
		now := localTime(t, "2026-04-03 23:59:00")
		m := mustCreateModel(t, store, "reserve-daily", 10)

		// 历史当日该模型计入 4；旧计数、其他模型不计入。
		mustLogQuotaUsage(t, store, 0, 0, 0, m.ID, 4, 0, now, true)
		mustLogQuotaUsage(t, store, 0, 0, 0, m.ID, 100, 0, now, false)
		mustLogQuotaUsage(t, store, 0, 0, 0, m.ID+100, 100, 0, now, true)

		res, status, err := quota.ReserveModelDaily(testCtx(), store, m.ID, 10, billing.Tokens{Input: 6}, now)
		if err != nil {
			t.Fatalf("first ReserveModelDaily: %v", err)
		}
		if status.Exceeded || res == nil {
			t.Fatalf("first = (%v, %+v), want admitted", res, status)
		}
		from, to := dayWindow(t, now)
		wantBucket := model.QuotaBucketKey{
			Scope:       model.QuotaScopeModel,
			ScopeID:     m.ID,
			Unit:        model.QuotaUnitToken,
			WindowStart: from.Unix(),
			WindowEnd:   to.Unix(),
		}
		if len(res.Items) != 1 || res.Items[0].Bucket != wantBucket || res.Items[0].ReservedAmount != 6 {
			t.Fatalf("first items = %+v, want %+v reserved 6", res.Items, wantBucket)
		}
		if n := countActiveReservations(t, store); n != 1 {
			t.Fatalf("active reservations after first = %d, want 1", n)
		}

		sameDay := localTime(t, "2026-04-03 23:59:10")
		res2, status2, err := quota.ReserveModelDaily(testCtx(), store, m.ID, 10, billing.Tokens{Input: 6}, sameDay)
		if err != nil {
			t.Fatalf("second ReserveModelDaily: %v", err)
		}
		if !status2.Exceeded || status2.Kind != kindModel || status2.Limit != 10 || status2.Used != 4 {
			t.Fatalf("second status = %+v, want exceeded model limit 10 used 4", status2)
		}
		if status2.RetryAfter != 50*time.Second {
			t.Fatalf("second RetryAfter = %v, want 50s", status2.RetryAfter)
		}
		if res2 != nil {
			t.Fatalf("second reservation = %v, want nil", res2)
		}

		nextDay := localTime(t, "2026-04-04 00:00:30")
		res3, status3, err := quota.ReserveModelDaily(testCtx(), store, m.ID, 10, billing.Tokens{Input: 6}, nextDay)
		if err != nil {
			t.Fatalf("next-day ReserveModelDaily: %v", err)
		}
		if status3.Exceeded || res3 == nil {
			t.Fatalf("next-day = (%v, %+v), want admitted on new day bucket", res3, status3)
		}
		nextFrom, nextTo := dayWindow(t, nextDay)
		wantNextBucket := model.QuotaBucketKey{
			Scope:       model.QuotaScopeModel,
			ScopeID:     m.ID,
			Unit:        model.QuotaUnitToken,
			WindowStart: nextFrom.Unix(),
			WindowEnd:   nextTo.Unix(),
		}
		if len(res3.Items) != 1 || res3.Items[0].Bucket != wantNextBucket {
			t.Fatalf("next-day items = %+v, want %+v", res3.Items, wantNextBucket)
		}
		if wantNextBucket == wantBucket {
			t.Fatal("next-day bucket equals same-day bucket, fixture invalid")
		}
	})
}

// TestConcurrentReserveNeverExceeds 验证并发准入不超卖：限额 5、预估 1、20 个并发请求中
// 恰好 5 个成功，DB active 预占为 5，其余全部是 Status.Exceeded（不把数据库错误当成功）。
func TestConcurrentReserveNeverExceeds(t *testing.T) {
	store := newTestStore(t)
	mustSetSettings(t, store, "[]", "[]", "site")
	now := localTime(t, "2026-04-03 14:00:00")
	key := mustCreateKeyWithRules(t, store, 0, 0, []quota.Rule{{Mode: quota.ModeDay, Limit: 5}})
	resolved := &model.Resolved{QuotaDay: -1}

	const workers = 20
	type outcome struct {
		res    *quota.Reservation
		status quota.Status
		err    error
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 1}, now)
			outcomes <- outcome{res: general, status: status, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	successes := 0
	for out := range outcomes {
		if out.err != nil {
			t.Fatalf("ReserveRequest returned error: %v", out.err)
		}
		if out.status.Exceeded {
			if out.status.Kind != kindKey {
				t.Fatalf("rejected status = %+v, want kind key", out.status)
			}
			if out.res != nil {
				t.Fatalf("rejected call returned reservation %v", out.res)
			}
			continue
		}
		if out.res == nil {
			t.Fatal("admitted call returned nil reservation")
		}
		successes++
	}
	if successes != 5 {
		t.Fatalf("successes = %d, want 5", successes)
	}
	if n := countActiveReservations(t, store); n != 5 {
		t.Fatalf("active reservations = %d, want 5", n)
	}
}

// TestSettleAndReleaseReservations 验证结算写入状态/usage_id/actual 并释放两个计量单位的在途占用，
// 重复结算幂等不改数据；ReleaseReservations 只作用于 active 预占。
func TestSettleAndReleaseReservations(t *testing.T) {
	store := newTestStore(t)
	mustSetSettings(t, store, "[]", "[]", "site")
	now := localTime(t, "2026-04-03 14:00:00")
	key := mustCreateKeyWithRules(t, store, 0, 0, []quota.Rule{
		{Mode: quota.ModeDay, Limit: 100},
		{Mode: quota.ModeMonth, Limit: 1, Unit: quota.UnitCost},
	})
	resolved := &model.Resolved{ProviderModelID: 42, QuotaDay: -1}
	estimator := &fakeCostEstimator{nanos: 250_000_000}

	general, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Input: 5, Output: 7}, now)
	if err != nil || status.Exceeded || general == nil {
		t.Fatalf("ReserveRequest = (%v, %+v, %v), want admitted with reservation", general, status, err)
	}
	if len(general.Items) != 2 {
		t.Fatalf("items len = %d, want 2 (day token + month cost)", len(general.Items))
	}

	if err := store.WithTx(testCtx(), func(tx *model.Store) error {
		return quota.SettleReservations(testCtx(), tx, []*quota.Reservation{general}, "usage-settle-1", 7, 123_000_000, now)
	}); err != nil {
		t.Fatalf("SettleReservations: %v", err)
	}
	row := reservationRow(t, store, general.ID)
	if row.Status != model.QuotaReservationSettled {
		t.Fatalf("status = %q, want settled", row.Status)
	}
	if row.UsageID == nil || *row.UsageID != "usage-settle-1" {
		t.Fatalf("usage_id = %v, want usage-settle-1", row.UsageID)
	}
	if row.SettledAt == nil || !row.SettledAt.Equal(now) {
		t.Fatalf("settled_at = %v, want %v", row.SettledAt, now)
	}
	items := reservationItems(t, store, general.ID)
	actuals := map[string]int64{}
	for _, item := range items {
		actuals[item.Unit] = item.ActualAmount
	}
	if actuals[model.QuotaUnitToken] != 7 || actuals[model.QuotaUnitCost] != 123_000_000 {
		t.Fatalf("actuals = %v, want token 7 and cost 123000000", actuals)
	}
	if n := countActiveReservations(t, store); n != 0 {
		t.Fatalf("active reservations after settle = %d, want 0", n)
	}
	for _, item := range general.Items {
		reserved, err := store.SumActiveQuotaReserved(testCtx(), item.Bucket, now)
		if err != nil {
			t.Fatalf("SumActiveQuotaReserved(%+v): %v", item.Bucket, err)
		}
		if reserved != 0 {
			t.Fatalf("in-flight reserved for %+v = %d after settle, want 0", item.Bucket, reserved)
		}
	}

	// 重复结算：不报错且不改变状态、usage_id 与 actual。
	if err := store.WithTx(testCtx(), func(tx *model.Store) error {
		return quota.SettleReservations(testCtx(), tx, []*quota.Reservation{general}, "usage-settle-2", 99, 999_000_000, now.Add(time.Minute))
	}); err != nil {
		t.Fatalf("second SettleReservations: %v", err)
	}
	row = reservationRow(t, store, general.ID)
	if row.Status != model.QuotaReservationSettled || row.UsageID == nil || *row.UsageID != "usage-settle-1" {
		t.Fatalf("second settle changed reservation: %+v", row)
	}
	items = reservationItems(t, store, general.ID)
	got := map[string]int64{}
	for _, item := range items {
		got[item.Unit] = item.ActualAmount
	}
	if got[model.QuotaUnitToken] != 7 || got[model.QuotaUnitCost] != 123_000_000 {
		t.Fatalf("second settle changed actual = %v", got)
	}

	// 对已 settled 预占调用 Release 无副作用。
	if err := quota.ReleaseReservations(testCtx(), store, []*quota.Reservation{general}, now); err != nil {
		t.Fatalf("ReleaseReservations(settled): %v", err)
	}
	if row = reservationRow(t, store, general.ID); row.Status != model.QuotaReservationSettled {
		t.Fatalf("release changed settled reservation status = %q", row.Status)
	}

	// 新建 active 预占并退回：只影响 active 状态。
	general2, _, status, _, err := quota.ReserveRequest(testCtx(), store, estimator, key, resolved, billing.Tokens{Input: 5, Output: 7}, now)
	if err != nil || status.Exceeded || general2 == nil {
		t.Fatalf("second ReserveRequest = (%v, %+v, %v), want admitted", general2, status, err)
	}
	if err := quota.ReleaseReservations(testCtx(), store, []*quota.Reservation{general2}, now); err != nil {
		t.Fatalf("ReleaseReservations(active): %v", err)
	}
	if row = reservationRow(t, store, general2.ID); row.Status != model.QuotaReservationReleased {
		t.Fatalf("active release status = %q, want released", row.Status)
	}
	if err := quota.ReleaseReservations(testCtx(), store, []*quota.Reservation{general2}, now); err != nil {
		t.Fatalf("second ReleaseReservations: %v", err)
	}
	if row = reservationRow(t, store, general2.ID); row.Status != model.QuotaReservationReleased {
		t.Fatalf("second release status = %q, want released", row.Status)
	}
	if row = reservationRow(t, store, general.ID); row.Status != model.QuotaReservationSettled {
		t.Fatalf("second active release affected settled reservation: %q", row.Status)
	}
}

// TestRenewReservations 验证续租延长 active 预占的过期时间，且对非 active 预占无副作用。
func TestRenewReservations(t *testing.T) {
	store := newTestStore(t)
	mustSetSettings(t, store, "[]", "[]", "site")
	now := localTime(t, "2026-04-03 14:00:00")
	key := mustCreateKeyWithRules(t, store, 0, 0, []quota.Rule{{Mode: quota.ModeDay, Limit: 100}})
	resolved := &model.Resolved{QuotaDay: -1}

	general, _, status, _, err := quota.ReserveRequest(testCtx(), store, nil, key, resolved, billing.Tokens{Output: 10}, now)
	if err != nil || status.Exceeded || general == nil {
		t.Fatalf("ReserveRequest = (%v, %+v, %v), want admitted", general, status, err)
	}
	newExpiry := now.Add(10 * time.Minute)
	if err := quota.RenewReservations(testCtx(), store, []*quota.Reservation{general}, newExpiry); err != nil {
		t.Fatalf("RenewReservations: %v", err)
	}
	if !general.ExpiresAt.Equal(newExpiry) {
		t.Fatalf("in-memory ExpiresAt = %v, want %v", general.ExpiresAt, newExpiry)
	}
	row := reservationRow(t, store, general.ID)
	if !row.ExpiresAt.Equal(newExpiry) {
		t.Fatalf("db ExpiresAt = %v, want %v", row.ExpiresAt, newExpiry)
	}
	if row.Status != model.QuotaReservationActive {
		t.Fatalf("status = %q, want active", row.Status)
	}

	if err := quota.ReleaseReservations(testCtx(), store, []*quota.Reservation{general}, now); err != nil {
		t.Fatalf("ReleaseReservations: %v", err)
	}
	laterExpiry := newExpiry.Add(time.Minute)
	if err := quota.RenewReservations(testCtx(), store, []*quota.Reservation{general}, laterExpiry); err != nil {
		t.Fatalf("RenewReservations(released): %v", err)
	}
	row = reservationRow(t, store, general.ID)
	if row.Status != model.QuotaReservationReleased {
		t.Fatalf("renew changed released status = %q", row.Status)
	}
	if !row.ExpiresAt.Equal(newExpiry) {
		t.Fatalf("renew changed released ExpiresAt = %v, want %v", row.ExpiresAt, newExpiry)
	}
}
