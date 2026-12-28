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

package billing

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"aigate/internal/model"
)

// DefaultStoreSourceTTL 是 StoreSource 缓存条目的默认存活时间。多副本部署下，
// 其它副本的管理面写入无法触达本副本的 Invalidate*，因此缓存最长存活一个 TTL 后
// 重新读取存储，保证价目/汇率/开关/结算币种在合理时间内收敛（与护栏快照同口径）。
const DefaultStoreSourceTTL = 30 * time.Second

// StoreSourceOption 配置 StoreSource 的可选行为（时钟与缓存 TTL）。
type StoreSourceOption func(*StoreSource)

// WithStoreSourceClock 注入时钟，测试用它控制缓存过期，无需真实等待。
func WithStoreSourceClock(now func() time.Time) StoreSourceOption {
	return func(s *StoreSource) {
		if now != nil {
			s.now = now
		}
	}
}

// WithStoreSourceTTL 覆盖缓存存活时间。ttl <= 0 时条目写入即过期（等价于不缓存）。
func WithStoreSourceTTL(ttl time.Duration) StoreSourceOption {
	return func(s *StoreSource) { s.ttl = ttl }
}

// cacheEntry 是带过期时间的缓存条目；expiresAt 为零值表示未缓存。
type cacheEntry[T any] struct {
	value     T
	expiresAt time.Time
}

// fresh 判断条目在当前时刻是否仍有效。
func fresh[T any](e cacheEntry[T], now time.Time) bool {
	return !e.expiresAt.IsZero() && now.Before(e.expiresAt)
}

// StoreSource 是 Source 的存储实现：从 model.Store 读出模型配置、价目、汇率、日历与
// 平台结算币种，并在进程内缓存。
//
// 缓存安全性：价目、汇率、日历都是「按 effective_at / 日期追加」的不可变快照，模型行
// 在两次管理面写入之间也不变。管理面在写入后必须调用对应的 Invalidate* 方法让本副本
// 立即生效；其它副本则依赖缓存条目的有限 TTL（DefaultStoreSourceTTL）重新读取存储。
// 数据面只读，不写缓存以外的任何状态。
type StoreSource struct {
	store *model.Store

	// warnOnce 记录已告警过「peak_hours 无法解析」的模型，避免每笔请求都刷日志。
	warnOnce sync.Map // map[uint]struct{}

	now func() time.Time
	ttl time.Duration

	mu sync.RWMutex
	// models 按模型 ID 缓存计价配置（币种与两个开关）。
	models map[uint]cacheEntry[ModelInfo]
	// prices 按模型 ID 缓存全部价目快照。
	prices map[uint]cacheEntry[[]DatedPrice]
	// rates 按 "FROM/TO" 缓存某币种对的全部汇率快照。
	rates map[string]cacheEntry[[]DatedRate]
	// cal 是已加载的日历；calFrom/calTo 记录它覆盖的日期区间（闭区间）。
	cal     cacheEntry[Calendar]
	calFrom time.Time
	calTo   time.Time
	// platform 是平台结算币种缓存（未配置时存默认值）。
	platform cacheEntry[string]
}

// NewStoreSource 构造基于存储层的 Source。
func NewStoreSource(store *model.Store, opts ...StoreSourceOption) *StoreSource {
	s := &StoreSource{
		store:  store,
		now:    time.Now,
		ttl:    DefaultStoreSourceTTL,
		models: make(map[uint]cacheEntry[ModelInfo]),
		prices: make(map[uint]cacheEntry[[]DatedPrice]),
		rates:  make(map[string]cacheEntry[[]DatedRate]),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// clock 返回当前时刻；now 为 nil 时回落 time.Now，避免手工构造零值实例时 panic。
func (s *StoreSource) clock() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now()
}

// expiry 计算新写入条目的过期时刻。
func (s *StoreSource) expiry() time.Time {
	return s.clock().Add(s.ttl)
}

// 编译期断言：StoreSource 必须满足 Source 接口。
var _ Source = (*StoreSource)(nil)

// Model 返回模型的计价配置，命中缓存时不访问数据库。
func (s *StoreSource) Model(ctx context.Context, modelID uint) (ModelInfo, error) {
	s.mu.RLock()
	e, ok := s.models[modelID]
	s.mu.RUnlock()
	if ok && fresh(e, s.clock()) {
		return e.value, nil
	}

	m, err := s.store.GetProviderModel(ctx, modelID)
	if err != nil {
		return ModelInfo{}, fmt.Errorf("get provider model %d: %w", modelID, err)
	}
	mi := ModelInfo{
		Currency:        m.Currency,
		EnablePeak:      m.EnablePeakPricing,
		UseUpstreamCost: m.UseUpstreamCost,
	}

	s.mu.Lock()
	s.models[modelID] = cacheEntry[ModelInfo]{value: mi, expiresAt: s.expiry()}
	s.mu.Unlock()
	return mi, nil
}

// Prices 返回某模型的全部价目快照（按 effective_at 倒序），每条都带上解析后的峰谷时段。
//
// peak_hours 解析失败时回落到零值调度：运行期 IsPeak 判为不可评估，引擎据此 fail-closed
// 取高峰价，绝不静默打折。同一模型只会告警一次，避免逐笔请求刷日志。
func (s *StoreSource) Prices(ctx context.Context, modelID uint) ([]DatedPrice, error) {
	s.mu.RLock()
	e, ok := s.prices[modelID]
	s.mu.RUnlock()
	if ok && fresh(e, s.clock()) {
		return e.value, nil
	}

	snaps, err := s.store.ListProviderModelPriceSnapshots(ctx, modelID)
	if err != nil {
		return nil, fmt.Errorf("list prices for model %d: %w", modelID, err)
	}
	out := make([]DatedPrice, 0, len(snaps))
	for _, snap := range snaps {
		p := snap.Price
		sched, perr := ParsePeakSchedule(p.PeakHours)
		if perr != nil {
			if _, warned := s.warnOnce.LoadOrStore(modelID, struct{}{}); !warned {
				slog.Warn("invalid peak_hours, billing peak price until fixed",
					"provider_model_id", modelID, "price_id", p.ID, "error", perr)
			}
			sched = PeakSchedule{}
		}
		out = append(out, DatedPrice{
			ID:          p.ID,
			EffectiveAt: p.EffectiveAt,
			Base: BasePrice{
				Input:      p.BaseInputNanos,
				Output:     p.BaseOutputNanos,
				CacheRead:  p.BaseCacheReadNanos,
				CacheWrite: p.BaseCacheWriteNanos,
			},
			Rates:    convertRates(snap.Rates),
			Schedule: sched,
			Currency: p.Currency,
		})
	}

	s.mu.Lock()
	s.prices[modelID] = cacheEntry[[]DatedPrice]{value: out, expiresAt: s.expiry()}
	s.mu.Unlock()
	return out, nil
}

// convertRates 把存储层的扩展费率行逐字段映射为计费包的 Rate。
func convertRates(rows []model.AIModelPriceRate) []Rate {
	out := make([]Rate, 0, len(rows))
	for _, r := range rows {
		out = append(out, Rate{
			Component:        r.Component,
			Period:           r.Period,
			ContextMinTokens: r.ContextMinTokens,
			AmountNanos:      r.AmountNanos,
		})
	}
	return out
}

// Rate 返回 from→to 的全部汇率快照（按 effective_at 倒序）。
// 未登记的币种对返回空集与 nil 错误：缺失汇率由 SelectRate 判定，引擎据 ErrMissingRate 记账。
func (s *StoreSource) Rate(ctx context.Context, from, to string) ([]DatedRate, error) {
	key := from + "/" + to
	s.mu.RLock()
	e, ok := s.rates[key]
	s.mu.RUnlock()
	if ok && fresh(e, s.clock()) {
		return e.value, nil
	}

	rows, err := s.store.ListCurrencyRates(ctx, from, to)
	if err != nil {
		return nil, fmt.Errorf("list rates %s: %w", key, err)
	}
	out := make([]DatedRate, 0, len(rows))
	for _, r := range rows {
		out = append(out, DatedRate{EffectiveAt: r.EffectiveAt, RateMicros: r.RateMicros})
	}

	s.mu.Lock()
	s.rates[key] = cacheEntry[[]DatedRate]{value: out, expiresAt: s.expiry()}
	s.mu.Unlock()
	return out, nil
}

// Calendar 返回覆盖 [from, to] 的日历。已缓存的日历完全包住请求区间时直接复用，
// 否则按请求区间重新加载——引擎每笔只取记账时刻前 48 小时的窗口，
// 包不住时重载即可，不必扩表也不必按年切分。
// 入参是时刻；读取日历前先按业务时区换算成日期标签，Store 侧只认标签。
func (s *StoreSource) Calendar(ctx context.Context, from, to time.Time) (Calendar, error) {
	fromDay, toDay := model.LocalDate(from), model.LocalDate(to)
	now := s.clock()
	s.mu.RLock()
	if fresh(s.cal, now) && !fromDay.Before(s.calFrom) && !toDay.After(s.calTo) {
		cal := s.cal.value
		s.mu.RUnlock()
		return cal, nil
	}
	s.mu.RUnlock()

	rows, err := s.store.ListBillingCalendarDays(ctx, fromDay, toDay)
	if err != nil {
		return nil, fmt.Errorf("list billing calendar: %w", err)
	}
	overrides := make(map[string]bool, len(rows))
	for _, r := range rows {
		overrides[r.Date.Format(calendarDateLayout)] = r.IsWorkday
	}
	cal := NewCalendar(overrides)

	s.mu.Lock()
	s.cal = cacheEntry[Calendar]{value: cal, expiresAt: s.expiry()}
	s.calFrom = fromDay
	s.calTo = toDay
	s.mu.Unlock()
	return cal, nil
}

// PlatformCurrency 返回平台结算币种；设置行首次读取后缓存。
func (s *StoreSource) PlatformCurrency(ctx context.Context) (string, error) {
	s.mu.RLock()
	e := s.platform
	s.mu.RUnlock()
	if fresh(e, s.clock()) {
		return e.value, nil
	}

	st, err := s.store.GetSettings(ctx)
	if err != nil {
		return "", fmt.Errorf("get settings: %w", err)
	}
	// 未配置时按默认结算币种记账，与设置表列默认值一致。
	cur := st.PlatformCurrency
	if cur == "" {
		cur = model.DefaultPlatformCurrency
	}

	s.mu.Lock()
	s.platform = cacheEntry[string]{value: cur, expiresAt: s.expiry()}
	s.mu.Unlock()
	return cur, nil
}

// InvalidateModel 清除某模型的计价配置与价目缓存（改模型行或追加/删除价目后调用）。
// 同时清掉该模型的告警去重标记，使修正后的 peak_hours 若再次出错仍会告警。
func (s *StoreSource) InvalidateModel(modelID uint) {
	s.mu.Lock()
	delete(s.models, modelID)
	delete(s.prices, modelID)
	s.mu.Unlock()
	s.warnOnce.Delete(modelID)
}

// InvalidateCalendar 清除日历缓存（登记或删除日历后调用）。
func (s *StoreSource) InvalidateCalendar() {
	s.mu.Lock()
	s.cal = cacheEntry[Calendar]{}
	s.calFrom = time.Time{}
	s.calTo = time.Time{}
	s.mu.Unlock()
}

// InvalidateRates 清除全部汇率缓存（追加或删除汇率后调用）。
func (s *StoreSource) InvalidateRates() {
	s.mu.Lock()
	s.rates = make(map[string]cacheEntry[[]DatedRate])
	s.mu.Unlock()
}

// InvalidatePlatformCurrency 清除平台结算币种缓存（改设置后调用）。
func (s *StoreSource) InvalidatePlatformCurrency() {
	s.mu.Lock()
	s.platform = cacheEntry[string]{}
	s.mu.Unlock()
}
