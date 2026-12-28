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

package billing_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
)

// newTestStore 创建一个隔离的临时 SQLite Store（已建表，测试结束自动关闭）。
// 与 internal/model 的同名夹具同口径，但后者未导出到其他包，故在此另建一份。
func newTestStore(t *testing.T) *model.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	store, err := model.Open(model.DBTypeSQLite, path)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestStoreSource_ModelAndPriceCaches(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	m := &model.AIModel{ModelType: model.AIModelKindUp, ModelID: "m", URL: "https://x", Currency: "CNY", EnablePeakPricing: true, UseUpstreamCost: true}
	if err := store.CreateProviderModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: m.ID, Currency: "CNY",
		EffectiveAt: at, BaseOutputNanos: 8_000_000}, nil); err != nil {
		t.Fatal(err)
	}
	src := billing.NewStoreSource(store)
	mi, err := src.Model(ctx, m.ID)
	if err != nil || mi.Currency != "CNY" || !mi.EnablePeak || !mi.UseUpstreamCost {
		t.Fatalf("model = %+v err=%v", mi, err)
	}
	first, _ := src.Prices(ctx, m.ID)
	if len(first) != 1 {
		t.Fatalf("prices = %d", len(first))
	}
	// 不失效：仍返回缓存
	store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: m.ID, Currency: "CNY",
		EffectiveAt: at.Add(time.Hour), BaseOutputNanos: 9_000_000}, nil)
	if cached, _ := src.Prices(ctx, m.ID); len(cached) != 1 {
		t.Fatalf("cache should still hold 1, got %d", len(cached))
	}
	src.InvalidateModel(m.ID)
	if fresh, _ := src.Prices(ctx, m.ID); len(fresh) != 2 {
		t.Fatalf("after invalidate want 2, got %d", len(fresh))
	}
}

func TestStoreSource_PriceScheduleParsed(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: 1, Currency: "CNY",
		EffectiveAt: time.Now().UTC(),
		PeakHours:   `{"timezone":"Asia/Shanghai","windows":[{"days":[1],"start":"09:00","end":"12:00"}]}`}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := billing.NewStoreSource(store).Prices(ctx, 1)
	if err != nil || len(got) != 1 || len(got[0].Schedule.Windows) != 1 {
		t.Fatalf("schedule = %+v err=%v", got, err)
	}
}

// 快照映射：ID、基础价与扩展费率行都要完整读出；失效后能看到新快照与新费率。
func TestStoreSource_PriceSnapshotMapsIDBaseAndRates(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	p := &model.AIModelPrice{
		ProviderModelID:     1,
		Currency:            "CNY",
		EffectiveAt:         at,
		BaseInputNanos:      1_000_000,
		BaseOutputNanos:     2_000_000,
		BaseCacheReadNanos:  100_000,
		BaseCacheWriteNanos: 500_000,
	}
	rates := []model.AIModelPriceRate{
		{Component: "input", Period: "peak", ContextMinTokens: 128_000, AmountNanos: 3_000_000},
		{Component: "output", Period: "", ContextMinTokens: 0, AmountNanos: 4_000_000},
	}
	if err := store.CreateProviderModelPrice(ctx, p, rates); err != nil {
		t.Fatal(err)
	}
	src := billing.NewStoreSource(store)
	got, err := src.Prices(ctx, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("prices = %+v err=%v", got, err)
	}
	dp := got[0]
	if dp.ID != p.ID {
		t.Fatalf("ID = %d, want %d", dp.ID, p.ID)
	}
	wantBase := billing.BasePrice{Input: 1_000_000, Output: 2_000_000, CacheRead: 100_000, CacheWrite: 500_000}
	if dp.Base != wantBase {
		t.Fatalf("Base = %+v, want %+v", dp.Base, wantBase)
	}
	if len(dp.Rates) != 2 {
		t.Fatalf("Rates = %+v, want 2 rows", dp.Rates)
	}
	wantFirst := billing.Rate{Component: "input", Period: "peak", ContextMinTokens: 128_000, AmountNanos: 3_000_000}
	wantSecond := billing.Rate{Component: "output", Period: "", ContextMinTokens: 0, AmountNanos: 4_000_000}
	if dp.Rates[0] != wantFirst || dp.Rates[1] != wantSecond {
		t.Fatalf("Rates = %+v, want [%+v %+v]", dp.Rates, wantFirst, wantSecond)
	}

	// 追加新快照与新费率：失效前仍读缓存，失效后能看到新 ID 与新费率。
	p2 := &model.AIModelPrice{ProviderModelID: 1, Currency: "USD", EffectiveAt: at.Add(time.Hour), BaseInputNanos: 9_000_000}
	rates2 := []model.AIModelPriceRate{{Component: "input", Period: "", ContextMinTokens: 0, AmountNanos: 9_500_000}}
	if err := store.CreateProviderModelPrice(ctx, p2, rates2); err != nil {
		t.Fatal(err)
	}
	if cached, _ := src.Prices(ctx, 1); len(cached) != 1 {
		t.Fatalf("cache should still hold 1, got %d", len(cached))
	}
	src.InvalidateModel(1)
	fresh, _ := src.Prices(ctx, 1)
	if len(fresh) != 2 {
		t.Fatalf("after invalidate want 2, got %d", len(fresh))
	}
	if fresh[0].ID != p2.ID || len(fresh[0].Rates) != 1 || fresh[0].Rates[0].AmountNanos != 9_500_000 {
		t.Fatalf("newest snapshot = %+v, want ID %d with new rate", fresh[0], p2.ID)
	}
	if fresh[1].ID != p.ID {
		t.Fatalf("older snapshot ID = %d, want %d", fresh[1].ID, p.ID)
	}
}

func TestStoreSource_PlatformCurrencyDefaultsToCNY(t *testing.T) {
	store := newTestStore(t)
	got, err := billing.NewStoreSource(store).PlatformCurrency(context.Background())
	if err != nil || got != "CNY" {
		t.Fatalf("platform = %q err=%v", got, err)
	}
}

func TestStoreSource_CalendarFromRows(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err := store.UpsertBillingCalendarDays(ctx, []model.BillingCalendarDay{{Date: day, IsWorkday: false}}); err != nil {
		t.Fatal(err)
	}
	cal, err := billing.NewStoreSource(store).Calendar(ctx, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1))
	if err != nil || cal.IsWorkday(day) {
		t.Fatalf("calendar err=%v workday=%v", err, cal.IsWorkday(day))
	}
}

// 负偏移时区下计费日历按日期标签生效，峰谷工作日判断不因二次换算错位。
func TestStoreSource_CalendarWorkdayNegativeOffsetTimezone(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	prev := model.BusinessLocation()
	model.SetLocation(loc)
	t.Cleanup(func() { model.SetLocation(prev) })

	holiday, err := model.ParseDateLabel("2026-10-01") // 周四
	if err != nil {
		t.Fatalf("parse holiday: %v", err)
	}
	makeup, err := model.ParseDateLabel("2026-10-03") // 周六
	if err != nil {
		t.Fatalf("parse makeup: %v", err)
	}
	if err := store.UpsertBillingCalendarDays(ctx, []model.BillingCalendarDay{
		{Date: holiday, IsWorkday: false},
		{Date: makeup, IsWorkday: true},
	}); err != nil {
		t.Fatalf("upsert calendar: %v", err)
	}

	sched, err := billing.ParsePeakSchedule(`{"timezone":"America/New_York","windows":[{"workdays":true,"start":"09:00","end":"12:00"}]}`)
	if err != nil {
		t.Fatalf("ParsePeakSchedule: %v", err)
	}
	src := billing.NewStoreSource(store)
	cases := []struct {
		label    string
		day      int
		wantPeak bool
	}{
		{label: "周四登记为节假日", day: 1, wantPeak: false},
		{label: "周五未登记工作日", day: 2, wantPeak: true},
		{label: "周六登记为调休上班", day: 3, wantPeak: true},
		{label: "周日未登记", day: 4, wantPeak: false},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			when := time.Date(2026, time.October, tc.day, 10, 0, 0, 0, loc)
			cal, err := src.Calendar(ctx, when.Add(-48*time.Hour), when)
			if err != nil {
				t.Fatalf("Calendar: %v", err)
			}
			peak, evaluable := billing.IsPeak(when, sched, cal)
			if !evaluable || peak != tc.wantPeak {
				t.Fatalf("IsPeak(%s) = (%v, %v), want (%v, true)", when.Format(time.RFC3339), peak, evaluable, tc.wantPeak)
			}
		})
	}
}

// 失效粒度：清模型行缓存必须同时清价目缓存，且互不牵连其他模型。
func TestStoreSource_InvalidateModelClearsRowAndPrices(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"a", "b"} {
		if err := store.CreateProviderModel(ctx, &model.AIModel{ModelType: model.AIModelKindUp, ModelID: id, URL: "https://x", Currency: "CNY"}); err != nil {
			t.Fatal(err)
		}
	}
	src := billing.NewStoreSource(store)
	if _, err := src.Model(ctx, 1); err != nil {
		t.Fatal(err)
	}
	for _, mid := range []uint{1, 2} {
		if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: mid, Currency: "CNY",
			EffectiveAt: at, BaseOutputNanos: 1_000_000}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, mid := range []uint{1, 2} {
		if got, _ := src.Prices(ctx, mid); len(got) != 1 {
			t.Fatalf("model %d prices = %d, want 1", mid, len(got))
		}
	}

	// 改模型行的计价开关并追加价目，失效前必须仍读缓存。
	if _, err := store.UpdateProviderModel(ctx, 1, map[string]any{"currency": "USD"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: 1, Currency: "USD",
		EffectiveAt: at.Add(time.Hour), BaseOutputNanos: 2_000_000}, nil); err != nil {
		t.Fatal(err)
	}
	if mi, _ := src.Model(ctx, 1); mi.Currency != "CNY" {
		t.Fatalf("model row must stay cached, got %q", mi.Currency)
	}
	if got, _ := src.Prices(ctx, 1); len(got) != 1 {
		t.Fatalf("prices must stay cached, got %d", len(got))
	}

	src.InvalidateModel(1)
	if mi, _ := src.Model(ctx, 1); mi.Currency != "USD" {
		t.Fatalf("model row after invalidate = %q, want USD", mi.Currency)
	}
	if got, _ := src.Prices(ctx, 1); len(got) != 2 {
		t.Fatalf("model 1 prices after invalidate = %d, want 2", len(got))
	}
	// 其他模型的缓存不受牵连。
	if got, _ := src.Prices(ctx, 2); len(got) != 1 {
		t.Fatalf("model 2 prices = %d, want 1", len(got))
	}
}

// 日历按区间缓存：登记新日期后必须显式失效才可见。
func TestStoreSource_CalendarCacheAndInvalidate(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	src := billing.NewStoreSource(store)
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	day := from.AddDate(0, 0, 1) // 2026-10-02，周五

	cal, err := src.Calendar(ctx, from, to)
	if err != nil || !cal.IsWorkday(day) {
		t.Fatalf("empty calendar workday=%v err=%v", cal.IsWorkday(day), err)
	}
	if err := store.UpsertBillingCalendarDays(ctx, []model.BillingCalendarDay{{Date: day, IsWorkday: false}}); err != nil {
		t.Fatal(err)
	}
	if cached, _ := src.Calendar(ctx, from, to); !cached.IsWorkday(day) {
		t.Fatal("calendar must stay cached before invalidate")
	}
	src.InvalidateCalendar()
	if fresh, _ := src.Calendar(ctx, from, to); fresh.IsWorkday(day) {
		t.Fatal("holiday override must be visible after invalidate")
	}
}

// 汇率按币种对缓存：追加新汇率后必须显式失效才可见。
func TestStoreSource_RateCacheAndInvalidate(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if err := store.CreateCurrencyRate(ctx, &model.CurrencyRate{FromCurrency: "USD", ToCurrency: "CNY",
		EffectiveAt: at, RateMicros: 7_000_000}); err != nil {
		t.Fatal(err)
	}
	src := billing.NewStoreSource(store)
	first, err := src.Rate(ctx, "USD", "CNY")
	if err != nil || len(first) != 1 || first[0].RateMicros != 7_000_000 {
		t.Fatalf("rate = %+v err=%v", first, err)
	}
	if err := store.CreateCurrencyRate(ctx, &model.CurrencyRate{FromCurrency: "USD", ToCurrency: "CNY",
		EffectiveAt: at.Add(24 * time.Hour), RateMicros: 7_100_000}); err != nil {
		t.Fatal(err)
	}
	if cached, _ := src.Rate(ctx, "USD", "CNY"); len(cached) != 1 {
		t.Fatalf("rate cache should still hold 1, got %d", len(cached))
	}
	src.InvalidateRates()
	if fresh, _ := src.Rate(ctx, "USD", "CNY"); len(fresh) != 2 {
		t.Fatalf("after invalidate want 2, got %d", len(fresh))
	}
	// 未登记的币种对返回空集而非错误（由 SelectRate 判定缺失）。
	if none, err := src.Rate(ctx, "EUR", "CNY"); err != nil || len(none) != 0 {
		t.Fatalf("unknown pair = %+v err=%v", none, err)
	}
}

// 平台结算币种缓存：改设置后必须显式失效才可见。
func TestStoreSource_PlatformCurrencyCacheAndInvalidate(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	src := billing.NewStoreSource(store)
	if got, _ := src.PlatformCurrency(ctx); got != "CNY" {
		t.Fatalf("platform = %q, want CNY", got)
	}
	if _, err := store.UpdateSettings(ctx, map[string]any{"platform_currency": "USD"}); err != nil {
		t.Fatal(err)
	}
	if cached, _ := src.PlatformCurrency(ctx); cached != "CNY" {
		t.Fatalf("platform must stay cached, got %q", cached)
	}
	src.InvalidatePlatformCurrency()
	if got, _ := src.PlatformCurrency(ctx); got != "USD" {
		t.Fatalf("platform after invalidate = %q, want USD", got)
	}
}

// 多副本收敛：TTL 内命中本地缓存（其它副本的管理面写入不可见），过期后重新读取存储；
// 本进程显式 Invalidate* 仍立即生效（由上面各用例覆盖）。
func TestStoreSource_CacheExpiresAfterTTL(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	src := billing.NewStoreSource(store, billing.WithStoreSourceClock(clock))

	m := &model.AIModel{ModelType: model.AIModelKindUp, ModelID: "m", URL: "https://x", Currency: "CNY",
		EnablePeakPricing: false, UseUpstreamCost: true}
	if err := store.CreateProviderModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: m.ID, Currency: "CNY",
		EffectiveAt: now, BaseOutputNanos: 1_000_000}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateCurrencyRate(ctx, &model.CurrencyRate{FromCurrency: "USD", ToCurrency: "CNY",
		EffectiveAt: now, RateMicros: 7_000_000}); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if err := store.UpsertBillingCalendarDays(ctx, []model.BillingCalendarDay{{Date: day, IsWorkday: true}}); err != nil {
		t.Fatal(err)
	}

	// 预热四个缓存。
	mi, err := src.Model(ctx, m.ID)
	if err != nil || mi.Currency != "CNY" || mi.EnablePeak || !mi.UseUpstreamCost {
		t.Fatalf("initial model = %+v err=%v", mi, err)
	}
	if got, _ := src.Prices(ctx, m.ID); len(got) != 1 {
		t.Fatalf("initial prices = %d", len(got))
	}
	if got, _ := src.Rate(ctx, "USD", "CNY"); len(got) != 1 {
		t.Fatalf("initial rates = %d", len(got))
	}
	if got, err := src.Calendar(ctx, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1)); err != nil || !got.IsWorkday(day) {
		t.Fatalf("initial calendar workday=%v err=%v", got.IsWorkday(day), err)
	}
	if got, err := src.PlatformCurrency(ctx); err != nil || got != "CNY" {
		t.Fatalf("initial platform = %q err=%v", got, err)
	}

	// 模拟另一副本直接写存储：本副本无 Invalidate* 调用。
	if _, err := store.UpdateProviderModel(ctx, m.ID, map[string]any{
		"currency": "USD", "enable_peak_pricing": true, "use_upstream_cost": false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: m.ID, Currency: "USD",
		EffectiveAt: now.Add(time.Hour), BaseOutputNanos: 2_000_000}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateCurrencyRate(ctx, &model.CurrencyRate{FromCurrency: "USD", ToCurrency: "CNY",
		EffectiveAt: now.Add(24 * time.Hour), RateMicros: 7_100_000}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertBillingCalendarDays(ctx, []model.BillingCalendarDay{{Date: day, IsWorkday: false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateSettings(ctx, map[string]any{"platform_currency": "USD"}); err != nil {
		t.Fatal(err)
	}

	// 过期前：仍命中本地缓存。
	now = now.Add(billing.DefaultStoreSourceTTL - time.Second)
	if mi, _ := src.Model(ctx, m.ID); mi.Currency != "CNY" || mi.EnablePeak || !mi.UseUpstreamCost {
		t.Fatalf("model must stay cached before TTL, got %+v", mi)
	}
	if got, _ := src.Prices(ctx, m.ID); len(got) != 1 {
		t.Fatalf("prices must stay cached before TTL, got %d", len(got))
	}
	if got, _ := src.Rate(ctx, "USD", "CNY"); len(got) != 1 {
		t.Fatalf("rates must stay cached before TTL, got %d", len(got))
	}
	if got, _ := src.Calendar(ctx, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1)); !got.IsWorkday(day) {
		t.Fatal("calendar must stay cached before TTL")
	}
	if got, _ := src.PlatformCurrency(ctx); got != "CNY" {
		t.Fatalf("platform must stay cached before TTL, got %q", got)
	}

	// 过期后：重新读取存储，看到另一副本的写入。
	now = now.Add(2 * time.Second)
	if mi, _ := src.Model(ctx, m.ID); mi.Currency != "USD" || !mi.EnablePeak || mi.UseUpstreamCost {
		t.Fatalf("model after expiry = %+v, want USD/peak/no-upstream", mi)
	}
	if got, _ := src.Prices(ctx, m.ID); len(got) != 2 {
		t.Fatalf("prices after expiry = %d, want 2", len(got))
	}
	if got, _ := src.Rate(ctx, "USD", "CNY"); len(got) != 2 {
		t.Fatalf("rates after expiry = %d, want 2", len(got))
	}
	if got, _ := src.Calendar(ctx, day.AddDate(0, 0, -1), day.AddDate(0, 0, 1)); got.IsWorkday(day) {
		t.Fatal("calendar after expiry must see holiday override")
	}
	if got, _ := src.PlatformCurrency(ctx); got != "USD" {
		t.Fatalf("platform after expiry = %q, want USD", got)
	}
}

// 短 TTL 与 ttl<=0 的收敛语义：TTL 内命中本地缓存，过期后重读；非正 TTL 写入即过期，
// 等价于不缓存，每次读取都能看到其它进程刚写入的值。
func TestStoreSource_ShortTTLAndNonPositiveTTL(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	m := &model.AIModel{ModelType: model.AIModelKindUp, ModelID: "m", URL: "https://x", Currency: "CNY"}
	if err := store.CreateProviderModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	setCurrency := func(cur string) {
		t.Helper()
		if _, err := store.UpdateProviderModel(ctx, m.ID, map[string]any{"currency": cur}); err != nil {
			t.Fatal(err)
		}
	}

	short := billing.NewStoreSource(store, billing.WithStoreSourceClock(clock), billing.WithStoreSourceTTL(time.Second))
	if mi, err := short.Model(ctx, m.ID); err != nil || mi.Currency != "CNY" {
		t.Fatalf("short TTL initial model = %+v err=%v", mi, err)
	}
	setCurrency("USD")
	now = now.Add(500 * time.Millisecond)
	if mi, err := short.Model(ctx, m.ID); err != nil || mi.Currency != "CNY" {
		t.Fatalf("short TTL within cache model = %+v err=%v, want CNY", mi, err)
	}
	now = now.Add(time.Second)
	if mi, err := short.Model(ctx, m.ID); err != nil || mi.Currency != "USD" {
		t.Fatalf("short TTL after expiry model = %+v err=%v, want USD", mi, err)
	}

	zero := billing.NewStoreSource(store, billing.WithStoreSourceClock(clock), billing.WithStoreSourceTTL(0))
	if mi, err := zero.Model(ctx, m.ID); err != nil || mi.Currency != "USD" {
		t.Fatalf("zero TTL initial model = %v err=%v", mi, err)
	}
	setCurrency("CNY")
	if mi, err := zero.Model(ctx, m.ID); err != nil || mi.Currency != "CNY" {
		t.Fatalf("zero TTL after write model = %+v err=%v, want CNY (must not cache)", mi, err)
	}
}

// 负例：模型不存在必须返回错误且不写缓存；`peak_hours` 非法时回落零值调度，
// 运行期由 IsPeak 判为不可评估，引擎据此 fail-closed 取峰价。
func TestStoreSource_MissingModelAndBrokenSchedule(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	src := billing.NewStoreSource(store)
	if _, err := src.Model(ctx, 404); err == nil {
		t.Fatal("missing model must return error")
	}
	if got, err := src.Prices(ctx, 404); err != nil || len(got) != 0 {
		t.Fatalf("missing model prices = %+v err=%v", got, err)
	}

	at := time.Now().UTC()
	if err := store.CreateProviderModelPrice(ctx, &model.AIModelPrice{ProviderModelID: 7, Currency: "CNY",
		EffectiveAt: at, PeakHours: `{"timezone":`}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := src.Prices(ctx, 7)
	if err != nil || len(got) != 1 {
		t.Fatalf("broken schedule row must survive: %+v err=%v", got, err)
	}
	if len(got[0].Schedule.Windows) != 0 || got[0].Schedule.Timezone != "" {
		t.Fatalf("broken schedule must fall back to zero value: %+v", got[0].Schedule)
	}
	if _, evaluable := billing.IsPeak(at, got[0].Schedule, nil); evaluable {
		t.Fatal("zero schedule must be not evaluable so the engine bills peak")
	}
}
