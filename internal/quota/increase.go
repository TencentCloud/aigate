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

package quota

import (
	"context"
	"fmt"
	"math"
	"time"

	"aigate/internal/model"
)

// 月度提额相关的额度上界与不可提额原因。
const (
	// MaxTokenIncreaseLimit token 单位月度限额/追加额度的上界（2^53-1，JS 安全整数上限）。
	MaxTokenIncreaseLimit int64 = 9007199254740991
	// IncreaseReasonNoMonthlyRule 基础规则链中没有月度规则，不可提额。
	IncreaseReasonNoMonthlyRule = "no_monthly_rule"
	// IncreaseReasonUnlimited 基础月度规则为不限量（limit < 0），无需提额。
	IncreaseReasonUnlimited = "unlimited"
)

// MonthKey 返回业务时区（model.BusinessLocation）下 now 所在业务月的键（YYYY-MM），
// 与月度配额窗口按业务时区自然月切分的口径一致。
func MonthKey(now time.Time) string {
	return now.In(model.BusinessLocation()).Format("2006-01")
}

// IncreaseLimitCap 返回单位对应的月度限额/追加额度上界：
// cost 受「limit × billing.NanosPerUnit 不溢出 int64」约束取 MaxCostLimit，
// 其余（token）取 MaxTokenIncreaseLimit。
func IncreaseLimitCap(unit string) int64 {
	if unit == UnitCost {
		return int64(MaxCostLimit)
	}
	return MaxTokenIncreaseLimit
}

// IncreaseLimitFits 判断在当前限额 currentLimit 上追加 amount 后是否仍不超过单位上界。
// currentLimit 必须非负、amount 必须为正；比较全程在 int64 内进行，避免整型溢出回绕。
func IncreaseLimitFits(currentLimit int, amount int64, unit string) bool {
	if amount <= 0 || currentLimit < 0 {
		return false
	}
	maxLimit := IncreaseLimitCap(unit)
	current := int64(currentLimit)
	if current > maxLimit {
		return false
	}
	return amount <= maxLimit-current
}

// MonthlyIncrease 描述目标用户当前业务月的可提额资格与当前档位。
// Eligible=false 时 Reason 说明不可提额的原因（no_monthly_rule / unlimited）。
type MonthlyIncrease struct {
	Eligible       bool
	Unit           string
	Limit          int
	ApprovedAmount int64
	Reason         string
}

// MonthlyIncreaseEligibility 计算目标用户当前业务月的提额资格：
// 仅解析基础规则链（个人 → 组默认策略沿祖先叶→根第一个合法 → 站点默认），
// 不纳入祖先 member_token_quota_cap 硬上限。
//   - 无月度规则 → {Eligible:false, Reason:IncreaseReasonNoMonthlyRule}；
//   - 月度规则不限量（limit < 0）→ {Eligible:false, Reason:IncreaseReasonUnlimited}；
//   - 否则 Limit 为「基础限额 + 本月该单位已通过追加金额」（饱和到 math.MaxInt），
//     ApprovedAmount 为已通过追加金额，Unit 为月度规则的生效单位。
//
// DB 读取失败返回 error。
func MonthlyIncreaseEligibility(
	ctx context.Context,
	store *model.Store,
	userID, groupID uint,
	now time.Time,
) (MonthlyIncrease, error) {
	base, _, err := resolveBaseUserRules(ctx, store, userID, groupID)
	if err != nil {
		return MonthlyIncrease{}, err
	}
	idx := monthlyRuleIndex(base)
	if idx < 0 {
		return MonthlyIncrease{Eligible: false, Reason: IncreaseReasonNoMonthlyRule}, nil
	}
	rule := base[idx]
	if rule.Limit < 0 {
		return MonthlyIncrease{Eligible: false, Reason: IncreaseReasonUnlimited}, nil
	}
	unit := rule.EffectiveUnit()
	approved, err := approvedIncreaseAmount(ctx, store, userID, now, unit)
	if err != nil {
		return MonthlyIncrease{}, err
	}
	return MonthlyIncrease{
		Eligible:       true,
		Unit:           unit,
		Limit:          addLimitSaturating(rule.Limit, approved),
		ApprovedAmount: approved,
	}, nil
}

// approvedIncreaseAmount 读取目标用户当前业务月、指定单位下已通过提额申请的总金额。
func approvedIncreaseAmount(
	ctx context.Context,
	store *model.Store,
	userID uint,
	now time.Time,
	unit string,
) (int64, error) {
	approved, err := store.SumApprovedQuotaRequestAmount(ctx, userID, MonthKey(now), unit)
	if err != nil {
		return 0, fmt.Errorf("sum approved quota requests: %w", err)
	}
	return approved, nil
}

// monthlyRuleIndex 返回规则集合中第一条月度规则的索引；无月度规则返回 -1。
func monthlyRuleIndex(rules []Rule) int {
	for i := range rules {
		if rules[i].Mode == ModeMonth {
			return i
		}
	}
	return -1
}

// addLimitSaturating 返回 base + amount 饱和到 math.MaxInt 的结果（base 必须 >= 0）。
// amount <= 0 时原样返回 base；加法使用 int64 且先做上界判定，避免溢出回绕。
func addLimitSaturating(base int, amount int64) int {
	if amount <= 0 {
		return base
	}
	limit := int64(base)
	maxLimit := int64(math.MaxInt)
	if limit >= maxLimit {
		return math.MaxInt
	}
	if amount > maxLimit-limit {
		return math.MaxInt
	}
	return int(limit + amount)
}
