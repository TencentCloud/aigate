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

package finops

import (
	"encoding/json"
	"log/slog"
	"math/big"
	"strconv"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
)

// burnPayloadInput 是构造燃烧率告警载荷所需的全部输入。
type burnPayloadInput struct {
	AlertKey         string
	ScopeType        string
	ScopeID          uint
	ScopeName        string
	Currency         string
	Window           string
	WindowStart      time.Time
	WindowEnd        time.Time
	TriggeredAt      time.Time
	SpentNanos       int64
	ProjectedNanos   *big.Int
	BudgetNanos      int64
	ThresholdPercent int
}

// burnPayload 构造燃烧率告警载荷：身份字段取自规则与作用域，数值字段在
// burnNumericFields 中统一生成，恢复事件可复用数值字段覆盖快照中的旧值。
func burnPayload(in burnPayloadInput) map[string]any {
	payload := map[string]any{
		"kind":         model.FinOpsAlertTypeBurn,
		"rule":         in.AlertKey,
		"scope_type":   in.ScopeType,
		"scope_id":     in.ScopeID,
		"scope_name":   in.ScopeName,
		"currency":     in.Currency,
		"window":       in.Window,
		"window_start": in.WindowStart.UTC().Format(time.RFC3339),
		"window_end":   in.WindowEnd.UTC().Format(time.RFC3339),
		"triggered_at": in.TriggeredAt.UTC().Format(time.RFC3339),
	}
	for k, v := range burnNumericFields(in.SpentNanos, in.ProjectedNanos, in.BudgetNanos, in.ThresholdPercent) {
		payload[k] = v
	}
	return payload
}

// burnNumericFields 生成燃烧率的数值与精确字符串字段；projected_nanos 用 big.Int
// 整除截断，避免溢出与浮点误差。
func burnNumericFields(
	spentNanos int64,
	projectedNanos *big.Int,
	budgetNanos int64,
	thresholdPercent int,
) map[string]any {
	projected := "0"
	value := 0.0
	if projectedNanos != nil {
		projected = projectedNanos.String()
		value = bigNanosAmount(projectedNanos)
	}
	return map[string]any{
		"value":             value,
		"threshold":         thresholdAmount(budgetNanos, thresholdPercent),
		"spent":             nanosAmount(spentNanos),
		"threshold_percent": thresholdPercent,
		"spent_nanos":       strconv.FormatInt(spentNanos, 10),
		"projected_nanos":   projected,
		"budget_nanos":      strconv.FormatInt(budgetNanos, 10),
	}
}

// nanosAmount 把平台币纳元整数转换为平台币单位浮点数。
func nanosAmount(n int64) float64 {
	return float64(n) / float64(billing.NanosPerUnit)
}

// bigNanosAmount 把大整数纳元精确转换为平台币单位浮点数（避免 int64 溢出）。
func bigNanosAmount(n *big.Int) float64 {
	if n == nil {
		return 0
	}
	v, _ := new(big.Rat).SetFrac(n, big.NewInt(billing.NanosPerUnit)).Float64()
	return v
}

// thresholdAmount 计算阈值金额（平台币单位）：预算 × 阈值百分比，按有理数精确
// 换算后取最接近的浮点数，避免中间乘法溢出。
func thresholdAmount(budgetNanos int64, thresholdPercent int) float64 {
	num := new(big.Int).Mul(big.NewInt(budgetNanos), big.NewInt(int64(thresholdPercent)))
	den := big.NewInt(100 * billing.NanosPerUnit)
	v, _ := new(big.Rat).SetFrac(num, den).Float64()
	return v
}

// mergeResolvedPayload 把触发快照 JSON 与本次当前字段合并为恢复载荷：
// 保留快照的身份字段与原 triggered_at，覆盖当前数值与 resolved_at。
// 快照 JSON 解析失败时告警并返回 false（调用方不发恢复事件）。
func mergeResolvedPayload(snapshotJSON string, current map[string]any) (map[string]any, bool) {
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(snapshotJSON), &snapshot); err != nil {
		slog.Warn("finops alert resolved payload: decode trigger payload failed", "error", err)
		return nil, false
	}
	if snapshot == nil {
		snapshot = map[string]any{}
	}
	for k, v := range current {
		snapshot[k] = v
	}
	return snapshot, true
}
