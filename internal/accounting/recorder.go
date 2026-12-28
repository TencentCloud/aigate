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

// Package accounting 承载用量的同步记账入口（Recorder）与派生投影 worker：
// 计价、账本、配额结算与 outbox 在同一事务内完成，派生投影由后台异步投递。
package accounting

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	"aigate/internal/billing"
	"aigate/internal/metrics"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// usageIDFallbackSeq 是 crypto/rand 不可用时的回退序号，保证回退 ID 仍唯一且非空。
var usageIDFallbackSeq atomic.Uint64

// Recorder 同步记账入口：先估值写入 entry，再在同一事务里写用量账本、outbox 与结算预占。
type Recorder struct {
	store  *model.Store
	biller *billing.Engine
	// observer 是可选的指标观测器；装配阶段由 SetObserver 设置，运行期只读，故不需要加锁。
	observer metrics.Observer
}

// NewRecorder 构造记账入口；biller 为 nil 时跳过计价（金额列保持 0，行照常落库）。
func NewRecorder(store *model.Store, biller *billing.Engine) *Recorder {
	return &Recorder{store: store, biller: biller}
}

// SetObserver 装配指标观测器；传入 nil 表示不观测 token / 成本指标。
func (r *Recorder) SetObserver(observer metrics.Observer) {
	r.observer = observer
}

// Record 完成一次同步记账：生成/复用 UsageID、按准入时刻计价、事务内写账本与 outbox
// 并结算预占；提交成功后才调用 observer。重复 UsageID 命中幂等：账本与 outbox 不重复写，
// 预占不重复结算，也不重复观测。
func (r *Recorder) Record(ctx context.Context, entry *model.LLMUsageLog, reservations []*quota.Reservation) error {
	if r.store == nil {
		return errors.New("record usage: store is nil")
	}
	if entry == nil {
		return errors.New("record usage: entry is nil")
	}
	now := time.Now().UTC()
	if entry.UsageID == nil || *entry.UsageID == "" {
		id := newUsageID()
		entry.UsageID = &id
	}
	usageID := *entry.UsageID
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	} else {
		entry.CreatedAt = entry.CreatedAt.UTC()
	}
	if r.biller != nil {
		r.bill(ctx, entry)
	}
	payload, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("record usage: marshal outbox payload: %w", err)
	}
	outbox := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        model.UsageOutboxPending,
		Attempts:      0,
		NextAttemptAt: now,
		Payload:       string(payload),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	inserted := false
	var insertedID uint
	err = r.store.WithTxRetry(ctx, 3, func(tx *model.Store) error {
		inserted = false
		insertedID = 0
		// 每次重试重新取主键：上一轮回滚事务遗留的自增 ID 不能显式再写。
		outbox.ID = 0
		insertEntry := *entry
		insertEntry.ID = 0
		ok, err := tx.InsertUsageLogIdempotent(ctx, &insertEntry)
		if err != nil {
			return fmt.Errorf("insert usage ledger: %w", err)
		}
		if !ok {
			return nil
		}
		if err := tx.InsertUsageOutbox(ctx, outbox); err != nil {
			return fmt.Errorf("insert usage outbox: %w", err)
		}
		if len(reservations) > 0 {
			if err := quota.SettleReservations(
				ctx, tx, reservations, usageID, int64(entry.TotalTokens), entry.CostPlatformNanos, now,
			); err != nil {
				return fmt.Errorf("settle quota reservations: %w", err)
			}
		}
		inserted = true
		insertedID = insertEntry.ID
		return nil
	})
	if err != nil {
		return fmt.Errorf("record usage: %w", err)
	}
	if !inserted {
		return nil
	}
	if insertedID != 0 {
		entry.ID = insertedID
	}
	r.observe(entry)
	return nil
}

// observe 在提交成功后把 token 与平台金额交给指标 observer；Counter 不接受负值，
// 而价目纠错可能产出负的 token 或金额，因此观测前统一夹到 0。
func (r *Recorder) observe(entry *model.LLMUsageLog) {
	if r.observer == nil {
		return
	}
	r.observer.ObserveTokens(entry.Endpoint, entry.ServiceModelName,
		clampNonNegative(int64(entry.PromptTokens)), clampNonNegative(int64(entry.CompletionTokens)))
	r.observer.ObserveCost(entry.Endpoint, entry.ServiceModelName, clampNonNegative(entry.CostPlatformNanos))
}

func clampNonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

// newUsageID 生成 32 字节随机数的 64 位十六进制 UsageID；crypto/rand 失败时回退为
// 时间戳 + 原子序号（仍为 64 位十六进制），确保永远非空且不重复。
func newUsageID() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		slog.Warn("generate usage id with crypto/rand failed, using timestamp fallback", "error", err)
		seq := usageIDFallbackSeq.Add(1)
		return fmt.Sprintf("%032x%032x", uint64(time.Now().UTC().UnixNano()), seq)
	}
	return hex.EncodeToString(buf[:])
}

// bill 就地补齐 entry 的全部计价元数据：两个金额列（CostVendorNanos、CostPlatformNanos）、
// Currency、PriceID、PricingPeriod、FXRateMicros 与 PricingSource。
//
// 记账完整性：计价失败也绝不丢行——引擎在仅缺汇率时仍返回模型币种金额，
// 原样落库后只告警平台金额记 0；完全没有生效价目时才两列都记 0。
// 金额溢出饱和到 MaxInt64 时仅告警，落库保留饱和值。
func (r *Recorder) bill(ctx context.Context, entry *model.LLMUsageLog) {
	res, err := r.biller.Compute(ctx, entry.ProviderModelID, billing.Input{
		At:           entry.CreatedAt,
		Tokens:       billing.ToTokens(entry.PromptCacheReadTokens, entry.PromptCacheWriteTokens, entry.PromptTokens, entry.CompletionTokens),
		ReportedCost: entry.ReportedCost,
	})
	if err != nil {
		slog.Warn("usage billing failed, storing zero cost",
			"error", err, "provider_model_id", entry.ProviderModelID, "api_key_id", entry.APIKeyID)
	}
	// 失败时 Result 可能部分有效：保留引擎已算出的模型币种金额，平台金额按结果取值。
	entry.CostVendorNanos = res.VendorNanos
	entry.CostPlatformNanos = res.PlatformNanos
	entry.Currency = res.ModelCurrency
	entry.PriceID = res.PriceID
	entry.PricingPeriod = res.PricingPeriod
	entry.FXRateMicros = res.FXRateMicros
	switch {
	case res.PriceID == 0:
		entry.PricingSource = ""
	case res.FromUpstream:
		entry.PricingSource = model.PricingSourceUpstream
	default:
		entry.PricingSource = model.PricingSourceComputed
	}
	if res.VendorNanos == math.MaxInt64 || res.PlatformNanos == math.MaxInt64 {
		slog.Warn("usage billing saturated",
			"vendor_nanos", res.VendorNanos, "platform_nanos", res.PlatformNanos,
			"provider_model_id", entry.ProviderModelID, "api_key_id", entry.APIKeyID)
	}
}
