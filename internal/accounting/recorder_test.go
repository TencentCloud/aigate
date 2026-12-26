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

// Package accounting_test 以黑盒方式测试记账 Recorder（internal/accounting）的公开 API。
package accounting_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/billing"
	"aigate/internal/metrics"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// newTestStore 创建隔离的 SQLite Store（已建表）。
func newTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "accounting.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return store
}

// mustSetDefaultSettings 确保设置行存在并关闭站点默认规则（只保留用例显式配置的规则）。
func mustSetDefaultSettings(t *testing.T, store *model.Store) {
	t.Helper()
	if _, err := store.GetSettings(context.Background()); err != nil {
		t.Fatalf("get settings: %v", err)
	}
	if _, err := store.UpdateSettings(context.Background(), map[string]any{
		"default_token_quota_rules": "[]",
		"global_token_quota_rules":  "[]",
		"global_quota_scope":        "site",
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
}

// mustCreateRecorderKey 入库一个带指定密钥规则的数据面密钥。
func mustCreateRecorderKey(t *testing.T, store *model.Store, rules string) *model.APIKey {
	t.Helper()
	_, hash, prefix, err := model.GenerateToken(model.TokenPrefixKey)
	if err != nil {
		t.Fatalf("generate api key token: %v", err)
	}
	key := &model.APIKey{
		Name:             "recorder-key",
		ProxyTokenHash:   hash,
		ProxyTokenPrefix: prefix,
		TokenQuotaRules:  rules,
	}
	if err := store.CreateAPIKeyWithServiceModels(context.Background(), key, nil); err != nil {
		t.Fatalf("create api key: %v", err)
	}
	return key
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

// tokenCall / costCall 记录一次观测参数。
type tokenCall struct {
	endpoint, model string
	input, output   int64
}

type costCall struct {
	endpoint, model string
	nanos           int64
}

// recordingObserver 是 metrics.Observer 的桩：只记录调用，不做任何 I/O。
type recordingObserver struct {
	mu     sync.Mutex
	tokens []tokenCall
	costs  []costCall
}

var _ metrics.Observer = (*recordingObserver)(nil)

func (o *recordingObserver) ObserveRequest(string, int, time.Duration) {}

func (o *recordingObserver) ObserveTokens(endpoint, model string, input, output int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tokens = append(o.tokens, tokenCall{endpoint: endpoint, model: model, input: input, output: output})
}

func (o *recordingObserver) ObserveCost(endpoint, model string, nanos int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.costs = append(o.costs, costCall{endpoint: endpoint, model: model, nanos: nanos})
}

func (o *recordingObserver) ObserveUpstream(string, string, string, time.Duration) {}

func (o *recordingObserver) snapshot() ([]tokenCall, []costCall) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]tokenCall(nil), o.tokens...), append([]costCall(nil), o.costs...)
}

// okSource 让 Engine 计价成功：CNY 模型、一条已生效的空闲价目、同币种无需汇率。
type okSource struct{}

func (okSource) Model(context.Context, uint) (billing.ModelInfo, error) {
	return billing.ModelInfo{Currency: "CNY", UseUpstreamCost: true}, nil
}

func (okSource) Prices(_ context.Context, _ uint) ([]billing.DatedPrice, error) {
	return []billing.DatedPrice{{ID: 1, EffectiveAt: time.Now().Add(-time.Hour), Currency: "CNY",
		Base: billing.BasePrice{Output: 4_000_000_000}}}, nil
}

func (okSource) Rate(context.Context, string, string) ([]billing.DatedRate, error) { return nil, nil }

func (okSource) Calendar(context.Context, time.Time, time.Time) (billing.Calendar, error) {
	return billing.NewCalendar(nil), nil
}

func (okSource) PlatformCurrency(context.Context) (string, error) { return "CNY", nil }

// brokenSource 让 Engine 计价失败：没有任何生效价目。
type brokenSource struct{ okSource }

func (brokenSource) Prices(context.Context, uint) ([]billing.DatedPrice, error) { return nil, nil }

// missingRateSource 只缺汇率：模型币种 USD、平台 CNY 且无汇率，引擎仍返回模型币种金额。
type missingRateSource struct{ okSource }

func (missingRateSource) Model(context.Context, uint) (billing.ModelInfo, error) {
	return billing.ModelInfo{Currency: "USD", UseUpstreamCost: true}, nil
}

func (missingRateSource) Prices(context.Context, uint) ([]billing.DatedPrice, error) {
	return []billing.DatedPrice{{ID: 1, EffectiveAt: time.Now().Add(-time.Hour), Currency: "USD",
		Base: billing.BasePrice{Output: 4_000_000_000}}}, nil
}

// peakSource 启用峰谷定价：工作日 09:00–12:00（UTC）为高峰，其余为空闲。
type peakSource struct{}

func (peakSource) Model(context.Context, uint) (billing.ModelInfo, error) {
	return billing.ModelInfo{Currency: "CNY", EnablePeak: true}, nil
}

func (peakSource) Prices(context.Context, uint) ([]billing.DatedPrice, error) {
	sched, _ := billing.ParsePeakSchedule(
		`{"timezone":"UTC","windows":[{"days":[1,2,3,4,5],"start":"09:00","end":"12:00"}]}`)
	return []billing.DatedPrice{{ID: 9, EffectiveAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Currency: "CNY",
		Schedule: sched,
		Base:     billing.BasePrice{Output: 4_000_000_000},
		Rates: []billing.Rate{{
			Component: billing.ComponentOutput, Period: "peak", AmountNanos: 8_000_000_000,
		}}}}, nil
}

func (peakSource) Rate(context.Context, string, string) ([]billing.DatedRate, error) { return nil, nil }

func (peakSource) Calendar(context.Context, time.Time, time.Time) (billing.Calendar, error) {
	return billing.NewCalendar(nil), nil
}

func (peakSource) PlatformCurrency(context.Context) (string, error) { return "CNY", nil }

// fixedCostEstimator 是测试用 cost 预算估算器：固定返回 nanos。
type fixedCostEstimator struct{ nanos int64 }

func (e fixedCostEstimator) EstimatePlatformNanos(context.Context, uint, time.Time, billing.Tokens) (int64, error) {
	return e.nanos, nil
}

// recordEntry 用给定计价引擎写入一条 entry，返回落库后的用量行。
func recordEntry(t *testing.T, biller *billing.Engine, entry *model.LLMUsageLog) model.LLMUsageLog {
	t.Helper()
	store := newTestStore(t)
	recorder := accounting.NewRecorder(store, biller)
	if err := recorder.Record(context.Background(), entry, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	logs, _, err := store.ListUsageLogs(context.Background(), model.UsageFilter{}, 1, 10)
	if err != nil {
		t.Fatalf("ListUsageLogs: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(logs))
	}
	return logs[0]
}

// TestRecordWritesLedgerOutboxAndSettles 钉住一次记账的四件事：
// 账本/outbox 同事务写入、预占结算、重复记账幂等且只观测一次。
func TestRecordWritesLedgerOutboxAndSettles(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	mustSetDefaultSettings(t, store)
	now := time.Date(2026, 4, 3, 14, 0, 0, 0, time.UTC)
	key := mustCreateRecorderKey(t, store, quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}))

	general, _, status, _, err := quota.ReserveRequest(
		ctx, store, nil, key, &model.Resolved{QuotaDay: -1}, billing.Tokens{Output: 5}, now)
	if err != nil {
		t.Fatalf("ReserveRequest: %v", err)
	}
	if status.Exceeded || general == nil {
		t.Fatalf("ReserveRequest = (%v, %+v), want admitted", general, status)
	}

	observer := &recordingObserver{}
	recorder := accounting.NewRecorder(store, nil)
	recorder.SetObserver(observer)
	entry := model.LLMUsageLog{
		APIKeyID:         key.ID,
		ProviderModelID:  7,
		Endpoint:         "/v1/chat/completions",
		ServiceModelName: "svc-downstream",
		Model:            "mock-model",
		Provider:         "mock-provider",
		PromptTokens:     3,
		TotalTokens:      3,
		StatusCode:       200,
		RawUserAgent:     "Writer/2.0",
		CreatedAt:        now,
	}
	if err := recorder.Record(ctx, &entry, []*quota.Reservation{general}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	if entry.UsageID == nil || len(*entry.UsageID) != 64 {
		t.Fatalf("entry.UsageID = %v, want 64-char hex string", entry.UsageID)
	}
	if _, err := hex.DecodeString(*entry.UsageID); err != nil {
		t.Fatalf("entry.UsageID = %q is not hex: %v", *entry.UsageID, err)
	}
	usageID := *entry.UsageID

	logs, _, err := store.ListUsageLogs(ctx, model.UsageFilter{}, 1, 10)
	if err != nil || len(logs) != 1 {
		t.Fatalf("usage rows = %+v err=%v, want 1", logs, err)
	}
	row := logs[0]
	if row.UsageID == nil || *row.UsageID != usageID {
		t.Fatalf("ledger usage_id = %v, want %q", row.UsageID, usageID)
	}

	var outboxCount int64
	if err := store.UnscopedDB().Model(&model.UsageOutbox{}).Count(&outboxCount).Error; err != nil {
		t.Fatalf("count outbox rows: %v", err)
	}
	if outboxCount != 1 {
		t.Fatalf("usage_outbox rows = %d, want 1", outboxCount)
	}
	var outbox model.UsageOutbox
	if err := store.UnscopedDB().Order("id ASC").First(&outbox).Error; err != nil {
		t.Fatalf("load outbox row: %v", err)
	}
	if outbox.UsageID != usageID || outbox.Status != model.UsageOutboxPending ||
		outbox.Attempts != 0 || outbox.NextAttemptAt.IsZero() {
		t.Fatalf("outbox = %+v, want usage_id=%q pending attempts=0 with next_attempt_at", outbox, usageID)
	}
	var payload model.LLMUsageLog
	if err := json.Unmarshal([]byte(outbox.Payload), &payload); err != nil {
		t.Fatalf("unmarshal outbox payload: %v", err)
	}
	if payload.RawUserAgent != "Writer/2.0" || payload.ServiceModelName != "svc-downstream" ||
		payload.Endpoint != "/v1/chat/completions" {
		t.Fatalf("payload transport fields = %+v, want RawUserAgent/ServiceModelName/Endpoint preserved", payload)
	}

	resRow := reservationRow(t, store, general.ID)
	if resRow.Status != model.QuotaReservationSettled {
		t.Fatalf("reservation status = %q, want settled", resRow.Status)
	}
	if resRow.UsageID == nil || *resRow.UsageID != usageID {
		t.Fatalf("reservation usage_id = %v, want %q", resRow.UsageID, usageID)
	}
	if n := countActiveReservations(t, store); n != 0 {
		t.Fatalf("active reservations = %d, want 0", n)
	}

	tokens, costs := observer.snapshot()
	if len(tokens) != 1 {
		t.Fatalf("ObserveTokens calls = %d, want 1", len(tokens))
	}
	wantToken := tokenCall{endpoint: "/v1/chat/completions", model: "svc-downstream", input: 3, output: 0}
	if tokens[0] != wantToken {
		t.Fatalf("ObserveTokens = %+v, want %+v", tokens[0], wantToken)
	}
	if len(costs) != 1 || costs[0].endpoint != "/v1/chat/completions" ||
		costs[0].model != "svc-downstream" || costs[0].nanos != 0 {
		t.Fatalf("ObserveCost = %+v, want one call with zero cost", costs)
	}

	// 同一条 entry 重复记账：账本/outbox 不增行，观测也不重复。
	if err := recorder.Record(ctx, &entry, []*quota.Reservation{general}); err != nil {
		t.Fatalf("second Record: %v", err)
	}
	logs, _, err = store.ListUsageLogs(ctx, model.UsageFilter{}, 1, 10)
	if err != nil || len(logs) != 1 {
		t.Fatalf("usage rows after replay = %+v err=%v, want 1", logs, err)
	}
	if err := store.UnscopedDB().Model(&model.UsageOutbox{}).Count(&outboxCount).Error; err != nil {
		t.Fatalf("count outbox rows after replay: %v", err)
	}
	if outboxCount != 1 {
		t.Fatalf("usage_outbox rows after replay = %d, want 1", outboxCount)
	}
	tokens, costs = observer.snapshot()
	if len(tokens) != 1 || len(costs) != 1 {
		t.Fatalf("observer calls after replay = %d tokens / %d costs, want 1/1", len(tokens), len(costs))
	}
}

// TestRecordSettlesCostBucketWithPlatformCost 钉住结算实际值口径：token 用 entry.TotalTokens
// （与分项不一致时仍以它为准），cost 用计价后的 entry.CostPlatformNanos。
func TestRecordSettlesCostBucketWithPlatformCost(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	mustSetDefaultSettings(t, store)
	now := time.Date(2026, 4, 3, 14, 0, 0, 0, time.UTC)
	key := mustCreateRecorderKey(t, store, quota.MarshalRules([]quota.Rule{
		{Mode: quota.ModeDay, Limit: 100},
		{Mode: quota.ModeMonth, Limit: 1, Unit: quota.UnitCost},
	}))
	general, _, status, _, err := quota.ReserveRequest(
		ctx, store, fixedCostEstimator{nanos: 250_000_000}, key,
		&model.Resolved{ProviderModelID: 7, QuotaDay: -1}, billing.Tokens{Input: 5, Output: 7}, now)
	if err != nil || status.Exceeded || general == nil {
		t.Fatalf("ReserveRequest = (%v, %+v, %v), want admitted", general, status, err)
	}
	if len(general.Items) != 2 {
		t.Fatalf("reservation items = %d, want 2 (day token + month cost)", len(general.Items))
	}

	recorder := accounting.NewRecorder(store, billing.NewEngine(okSource{}, time.UTC))
	entry := model.LLMUsageLog{
		APIKeyID: key.ID, ProviderModelID: 7, CompletionTokens: 500, TotalTokens: 7, CreatedAt: time.Now().UTC(),
	}
	if err := recorder.Record(ctx, &entry, []*quota.Reservation{general}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	var items []model.QuotaReservationItem
	if err := store.UnscopedDB().Where("reservation_id = ?", general.ID).Find(&items).Error; err != nil {
		t.Fatalf("load reservation items: %v", err)
	}
	actuals := map[string]int64{}
	for _, item := range items {
		actuals[item.Unit] = item.ActualAmount
	}
	// 500 输出 token × 4 元/百万 = 2_000_000 纳元；token 实际值取 TotalTokens=7。
	if actuals[model.QuotaUnitToken] != 7 || actuals[model.QuotaUnitCost] != 2_000_000 {
		t.Fatalf("settled actuals = %v, want token 7 and cost 2000000", actuals)
	}
}

// TestRecordBillSuccessAndFailureShapes 覆盖计价字段回写与失败/缺汇率/饱和/未装配 biller 的落库形态。
func TestRecordBillSuccessAndFailureShapes(t *testing.T) {
	t.Run("success writes pricing fields", func(t *testing.T) {
		row := recordEntry(t, billing.NewEngine(okSource{}, time.UTC), &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 7, CompletionTokens: 1000, TotalTokens: 1000, CreatedAt: time.Now().UTC(),
		})
		if row.CostVendorNanos != 4_000_000 || row.CostPlatformNanos != 4_000_000 {
			t.Fatalf("costs = %+v, want 4000000/4000000", row)
		}
		if row.PricingSource != model.PricingSourceComputed || row.PricingPeriod != "" ||
			row.PriceID != 1 || row.FXRateMicros != billing.SameCurrencyRate {
			t.Fatalf("pricing metadata = %+v, want computed/price=1/period=''/fx=1e6", row)
		}
	})

	t.Run("reported cost preferred", func(t *testing.T) {
		reported := 0.5
		row := recordEntry(t, billing.NewEngine(okSource{}, time.UTC), &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 7, CompletionTokens: 1000, TotalTokens: 1000,
			ReportedCost: &reported, CreatedAt: time.Now().UTC(),
		})
		if row.CostVendorNanos != 500_000_000 || row.CostPlatformNanos != 500_000_000 {
			t.Fatalf("costs = %+v, want 500000000/500000000 from upstream report", row)
		}
		if row.PricingSource != model.PricingSourceUpstream || row.PricingPeriod != "" ||
			row.PriceID != 1 || row.FXRateMicros != billing.SameCurrencyRate {
			t.Fatalf("pricing metadata = %+v, want upstream/price=1/period=''/fx=1e6", row)
		}
	})

	t.Run("pricing period persisted for peak and offpeak", func(t *testing.T) {
		store := newTestStore(t)
		recorder := accounting.NewRecorder(store, billing.NewEngine(peakSource{}, time.UTC))
		peakAt := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
		offAt := time.Date(2026, 11, 21, 3, 0, 0, 0, time.UTC)
		for _, at := range []time.Time{peakAt, offAt} {
			entry := &model.LLMUsageLog{
				UserID: 1, ProviderModelID: 7, CompletionTokens: 1000, TotalTokens: 1000, CreatedAt: at,
			}
			if err := recorder.Record(context.Background(), entry, nil); err != nil {
				t.Fatalf("Record(%v): %v", at, err)
			}
		}
		logs, _, err := store.ListUsageLogs(context.Background(), model.UsageFilter{}, 1, 10)
		if err != nil || len(logs) != 2 {
			t.Fatalf("usage rows = %+v err=%v, want 2", logs, err)
		}
		byPeriod := map[string]model.LLMUsageLog{}
		for _, row := range logs {
			byPeriod[row.PricingPeriod] = row
		}
		peak, ok := byPeriod[model.PricingPeriodPeak]
		if !ok || peak.CostVendorNanos != 8_000_000 || peak.PriceID != 9 ||
			peak.PricingSource != model.PricingSourceComputed || peak.FXRateMicros != billing.SameCurrencyRate {
			t.Fatalf("peak row = %+v, want period=peak cost=8000000 price=9 computed fx=1e6", peak)
		}
		offpeak, ok := byPeriod[model.PricingPeriodOffpeak]
		if !ok || offpeak.CostVendorNanos != 4_000_000 || offpeak.PriceID != 9 ||
			offpeak.PricingSource != model.PricingSourceComputed || offpeak.FXRateMicros != billing.SameCurrencyRate {
			t.Fatalf("offpeak row = %+v, want period=offpeak cost=4000000 price=9 computed fx=1e6", offpeak)
		}
	})

	t.Run("missing price stores zero cost and still writes row", func(t *testing.T) {
		row := recordEntry(t, billing.NewEngine(brokenSource{}, time.UTC), &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 7, TotalTokens: 10, CreatedAt: time.Now().UTC(),
		})
		if row.CostVendorNanos != 0 || row.CostPlatformNanos != 0 {
			t.Fatalf("costs must be zero on billing failure: %+v", row)
		}
		if row.PricingSource != "" || row.PriceID != 0 || row.PricingPeriod != "" || row.FXRateMicros != 0 {
			t.Fatalf("pricing metadata must be zero on billing failure: %+v", row)
		}
	})

	t.Run("missing rate keeps vendor cost", func(t *testing.T) {
		row := recordEntry(t, billing.NewEngine(missingRateSource{}, time.UTC), &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 7, CompletionTokens: 1000, TotalTokens: 1000, CreatedAt: time.Now().UTC(),
		})
		if row.CostVendorNanos != 4_000_000 || row.CostPlatformNanos != 0 {
			t.Fatalf("costs = %+v, want vendor=4000000 platform=0", row)
		}
		if row.PricingSource != model.PricingSourceComputed || row.PriceID != 1 ||
			row.FXRateMicros != 0 || row.PricingPeriod != "" {
			t.Fatalf("pricing metadata = %+v, want computed/price=1/fx=0/period=''", row)
		}
	})

	t.Run("nil biller skips pricing", func(t *testing.T) {
		row := recordEntry(t, nil, &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 7, TotalTokens: 10, CreatedAt: time.Now().UTC(),
		})
		if row.CostVendorNanos != 0 || row.CostPlatformNanos != 0 || row.Currency != "" {
			t.Fatalf("costs = %+v, want all zero without biller", row)
		}
		if row.PricingSource != "" || row.PriceID != 0 || row.FXRateMicros != 0 {
			t.Fatalf("pricing metadata must stay zero without biller: %+v", row)
		}
	})

	t.Run("saturation persists max int64 without error", func(t *testing.T) {
		reported := math.MaxFloat64
		row := recordEntry(t, billing.NewEngine(okSource{}, time.UTC), &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 7, CompletionTokens: 1, TotalTokens: 1,
			ReportedCost: &reported, CreatedAt: time.Now().UTC(),
		})
		if row.CostVendorNanos != math.MaxInt64 || row.CostPlatformNanos != math.MaxInt64 {
			t.Fatalf("costs = %d/%d, want both MaxInt64", row.CostVendorNanos, row.CostPlatformNanos)
		}
	})
}

// TestRecordObserverAfterCommitFailureNotCalled 钉住记账失败时不调用 observer。
func TestRecordObserverAfterCommitFailureNotCalled(t *testing.T) {
	store := newTestStore(t)
	observer := &recordingObserver{}
	recorder := accounting.NewRecorder(store, nil)
	recorder.SetObserver(observer)
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	entry := &model.LLMUsageLog{TotalTokens: 1, PromptTokens: 1, CreatedAt: time.Now().UTC()}
	if err := recorder.Record(context.Background(), entry, nil); err == nil {
		t.Fatal("Record on closed store = nil, want error")
	}
	tokens, costs := observer.snapshot()
	if len(tokens) != 0 || len(costs) != 0 {
		t.Fatalf("observer calls = %d tokens / %d costs, want none after failure", len(tokens), len(costs))
	}
}

// TestRecordNilStoreReturnsError 钉住 store 为 nil 时返回英文错误。
func TestRecordNilStoreReturnsError(t *testing.T) {
	recorder := accounting.NewRecorder(nil, nil)
	entry := &model.LLMUsageLog{TotalTokens: 1, CreatedAt: time.Now().UTC()}
	if err := recorder.Record(context.Background(), entry, nil); err == nil {
		t.Fatal("Record with nil store = nil, want error")
	}
}

// TestRecordRollsBackWhenOutboxInsertFails 钉住账本与 outbox 同事务：outbox 失败时账本回滚、预占不结算。
func TestRecordRollsBackWhenOutboxInsertFails(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	mustSetDefaultSettings(t, store)
	now := time.Date(2026, 4, 3, 14, 0, 0, 0, time.UTC)
	key := mustCreateRecorderKey(t, store, quota.MarshalRules([]quota.Rule{{Mode: quota.ModeDay, Limit: 100}}))
	general, _, status, _, err := quota.ReserveRequest(
		ctx, store, nil, key, &model.Resolved{QuotaDay: -1}, billing.Tokens{Output: 5}, now)
	if err != nil || status.Exceeded || general == nil {
		t.Fatalf("ReserveRequest = (%v, %+v, %v), want admitted", general, status, err)
	}
	if err := store.UnscopedDB().Migrator().DropTable(&model.UsageOutbox{}); err != nil {
		t.Fatalf("drop usage_outbox: %v", err)
	}

	observer := &recordingObserver{}
	recorder := accounting.NewRecorder(store, nil)
	recorder.SetObserver(observer)
	entry := &model.LLMUsageLog{
		APIKeyID: key.ID, ProviderModelID: 7, Endpoint: "/v1/chat/completions",
		PromptTokens: 3, TotalTokens: 3, CreatedAt: now,
	}
	if err := recorder.Record(ctx, entry, []*quota.Reservation{general}); err == nil {
		t.Fatal("Record with missing usage_outbox = nil, want error")
	}
	logs, _, err := store.ListUsageLogs(ctx, model.UsageFilter{}, 1, 10)
	if err != nil || len(logs) != 0 {
		t.Fatalf("usage rows = %+v err=%v, want 0 (ledger rolled back with outbox)", logs, err)
	}
	if n := countActiveReservations(t, store); n != 1 {
		t.Fatalf("active reservations = %d, want 1 (settlement rolled back)", n)
	}
	if row := reservationRow(t, store, general.ID); row.Status != model.QuotaReservationActive {
		t.Fatalf("reservation status = %q, want active", row.Status)
	}
	tokens, costs := observer.snapshot()
	if len(tokens) != 0 || len(costs) != 0 {
		t.Fatalf("observer calls = %d tokens / %d costs, want none after rollback", len(tokens), len(costs))
	}
}

// TestRecordObserverClampsNegativeValues 钉住负值观测前夹到 0（Counter 不接受负值）。
func TestRecordObserverClampsNegativeValues(t *testing.T) {
	store := newTestStore(t)
	observer := &recordingObserver{}
	recorder := accounting.NewRecorder(store, nil)
	recorder.SetObserver(observer)
	entry := &model.LLMUsageLog{
		Endpoint:          "/v1/chat/completions",
		ServiceModelName:  "svc-downstream",
		PromptTokens:      -3,
		CompletionTokens:  -5,
		TotalTokens:       -8,
		CostPlatformNanos: -7,
		CreatedAt:         time.Now().UTC(),
	}
	if err := recorder.Record(context.Background(), entry, nil); err != nil {
		t.Fatalf("Record: %v", err)
	}
	tokens, costs := observer.snapshot()
	if len(tokens) != 1 || tokens[0].input != 0 || tokens[0].output != 0 {
		t.Fatalf("ObserveTokens = %+v, want one call with 0/0", tokens)
	}
	if len(costs) != 1 || costs[0].nanos != 0 {
		t.Fatalf("ObserveCost = %+v, want one call with 0", costs)
	}
}
