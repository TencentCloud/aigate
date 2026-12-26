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
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"time"

	"aigate/internal/billing"
	"aigate/internal/event"
	"aigate/internal/model"
)

// spikeTarget 是一条待评估的突增告警目标及其 8 个完整业务日（前 7 天 + 目标日）花费快照。
type spikeTarget struct {
	alertKey     string
	scopeType    string
	scopeID      uint
	scopeName    string
	targetStart  time.Time
	targetEnd    time.Time
	metricDay    time.Time // 目标日日期标签（业务时区当日 00:00 的 UTC 表示）
	metricDate   string    // 目标日 YYYY-MM-DD（业务时区）
	targetNanos  int64
	baseSumNanos int64 // 目标日前 7 个完整自然日的花费之和
	multiplier   float64
	minAmount    int64
}

// spikePayloadInput 是构造突增告警载荷所需的全部输入。
type spikePayloadInput struct {
	AlertKey     string
	ScopeType    string
	ScopeID      uint
	ScopeName    string
	Currency     string
	WindowStart  time.Time
	WindowEnd    time.Time
	MetricDate   string
	TriggeredAt  time.Time
	TargetNanos  int64
	BaseSumNanos int64
	Multiplier   float64
	MinAmount    int64
}

// spikeAlertKey 构造突增告警键。
func spikeAlertKey(scopeType string, scopeID uint) string {
	return fmt.Sprintf("cost_spike:%s:%d", scopeType, scopeID)
}

// evaluateSpike 枚举全部活跃组/项目并推进突增告警状态机；枚举读取失败时不做
// 任何状态迁移/清理，避免把临时读取失败误判为实体删除。
func (e *Evaluator) evaluateSpike(ctx context.Context, now time.Time, st *model.Setting) {
	targets, err := e.spikeTargets(ctx, now, st)
	if err != nil {
		slog.Warn("finops spike evaluation: enumerate targets failed", "error", err)
		return
	}

	valid := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		valid[t.alertKey] = struct{}{}
	}

	states, err := e.store.ListFinOpsAlertStates(ctx, model.FinOpsAlertTypeSpike)
	if err != nil {
		slog.Warn("finops spike evaluation: list alert states failed", "error", err)
	} else {
		for _, row := range states {
			if _, ok := valid[row.AlertKey]; ok {
				continue
			}
			e.cleanupSpikeState(ctx, row, now)
		}
	}

	for _, t := range targets {
		e.evaluateSpikeTarget(ctx, now, st, t)
	}
}

// spikeTargets 构造全部活跃组与项目（无论是否有预算）的突增目标：目标日为最近一个
// 已结束的业务时区自然日，基准取目标日前连续 7 个完整业务日的日均（分母固定 7）。
func (e *Evaluator) spikeTargets(ctx context.Context, now time.Time, st *model.Setting) ([]spikeTarget, error) {
	groups, err := e.store.ListGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	projects, err := e.store.ListUsersByType(ctx, model.UserTypeProject)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	groupOverrides, err := e.store.ListFinOpsAlertOverrides(ctx, model.FinOpsScopeGroup)
	if err != nil {
		return nil, fmt.Errorf("list group alert overrides: %w", err)
	}
	projectOverrides, err := e.store.ListFinOpsAlertOverrides(ctx, model.FinOpsScopeProject)
	if err != nil {
		return nil, fmt.Errorf("list project alert overrides: %w", err)
	}

	// 目标日 = 业务时区今天的前一个完整自然日；基线为其前 7 天。
	loc := model.BusinessLocation()
	localNow := now.In(loc)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	targetStart := todayStart.AddDate(0, 0, -1)
	targetEnd := todayStart
	targetDay := model.LocalDate(targetStart)

	// 8 个日窗（索引 0..6 为基线 7 天，索引 7 为目标日）逐日按计入配额口径聚合成本。
	groupDays := make([]map[uint]int64, 8)
	userDays := make([]map[uint]int64, 8)
	for i := 0; i < 8; i++ {
		dayStart := targetStart.AddDate(0, 0, i-7)
		dayEnd := dayStart.AddDate(0, 0, 1)
		groupCost, err := e.store.AggregateUsageCostByGroup(ctx, dayStart, dayEnd, true)
		if err != nil {
			return nil, fmt.Errorf("aggregate group cost for %s: %w", dayStart.UTC().Format("2006-01-02"), err)
		}
		userCost, err := e.store.AggregateUsageCostByUser(ctx, dayStart, dayEnd, true)
		if err != nil {
			return nil, fmt.Errorf("aggregate project cost for %s: %w", dayStart.UTC().Format("2006-01-02"), err)
		}
		groupDays[i] = groupCost
		userDays[i] = userCost
	}

	tree := model.NewGroupTree(groups)
	targets := make([]spikeTarget, 0, len(groups)+len(projects))
	for _, g := range groups {
		subtree := tree.SubtreeIDs(g.ID)
		var targetNanos, baseSumNanos int64
		for i := 0; i < 8; i++ {
			dayCost := sumGroupIDsCostNanos(groupDays[i], subtree)
			if i == 7 {
				targetNanos = dayCost
			} else {
				baseSumNanos += dayCost
			}
		}
		multiplier, minAmount := spikeThresholds(st, groupOverrides[g.ID])
		targets = append(targets, spikeTarget{
			alertKey:     spikeAlertKey(model.FinOpsScopeGroup, g.ID),
			scopeType:    model.FinOpsScopeGroup,
			scopeID:      g.ID,
			scopeName:    g.Name,
			targetStart:  targetStart,
			targetEnd:    targetEnd,
			metricDay:    targetDay,
			metricDate:   targetDay.Format("2006-01-02"),
			targetNanos:  targetNanos,
			baseSumNanos: baseSumNanos,
			multiplier:   multiplier,
			minAmount:    minAmount,
		})
	}
	for _, u := range projects {
		var baseSumNanos int64
		for i := 0; i < 7; i++ {
			baseSumNanos += userDays[i][u.ID]
		}
		multiplier, minAmount := spikeThresholds(st, projectOverrides[u.ID])
		targets = append(targets, spikeTarget{
			alertKey:     spikeAlertKey(model.FinOpsScopeProject, u.ID),
			scopeType:    model.FinOpsScopeProject,
			scopeID:      u.ID,
			scopeName:    u.Username,
			targetStart:  targetStart,
			targetEnd:    targetEnd,
			metricDay:    targetDay,
			metricDate:   targetDay.Format("2006-01-02"),
			targetNanos:  userDays[7][u.ID],
			baseSumNanos: baseSumNanos,
			multiplier:   multiplier,
			minAmount:    minAmount,
		})
	}
	return targets, nil
}

// sumGroupIDsCostNanos 汇总单日成本中给定组 ID 集合（子树）的直系成本之和。
func sumGroupIDsCostNanos(dayCost map[uint]int64, ids []uint) int64 {
	var sum int64
	for _, id := range ids {
		sum += dayCost[id]
	}
	return sum
}

// spikeThresholds 解析实体突增阈值：覆盖值非空用覆盖值，否则继承当前全局设置。
func spikeThresholds(st *model.Setting, ov model.FinOpsAlertOverride) (float64, int64) {
	multiplier := st.CostSpikeMultiplier
	if ov.SpikeMultiplier != nil {
		multiplier = *ov.SpikeMultiplier
	}
	minAmount := st.CostSpikeMinAmount
	if ov.SpikeMinAmount != nil {
		minAmount = *ov.SpikeMinAmount
	}
	return multiplier, minAmount
}

// evaluateSpikeTarget 对单个实体执行突增命中判定与状态迁移。
func (e *Evaluator) evaluateSpikeTarget(ctx context.Context, now time.Time, st *model.Setting, t spikeTarget) {
	hit := spikeHit(t.targetNanos, t.baseSumNanos, t.multiplier, t.minAmount)
	state, err := e.store.GetFinOpsAlertState(ctx, t.alertKey)
	if err != nil {
		slog.Warn("finops spike evaluation: get alert state failed", "alert_key", t.alertKey, "error", err)
		return
	}

	switch {
	case state == nil:
		if !hit {
			return
		}
		payload := t.payload(now, st.PlatformCurrency)
		encoded, err := json.Marshal(payload)
		if err != nil {
			slog.Warn("finops spike evaluation: marshal trigger payload failed", "alert_key", t.alertKey, "error", err)
			return
		}
		metricDay := t.metricDay
		inserted, err := e.store.InsertFinOpsAlertState(ctx, &model.FinOpsAlertState{
			AlertKey:       t.alertKey,
			AlertType:      model.FinOpsAlertTypeSpike,
			ScopeType:      t.scopeType,
			ScopeID:        t.scopeID,
			State:          model.FinOpsStateActive,
			MetricDate:     &metricDay,
			TriggeredAt:    now.UTC(),
			TriggerPayload: string(encoded),
		})
		if err != nil {
			slog.Warn("finops spike evaluation: insert alert state failed", "alert_key", t.alertKey, "error", err)
			return
		}
		if !inserted {
			return
		}
		e.emitAlert(ctx, event.TypeAlertTriggered, payload)

	case state.State == model.FinOpsStateActive:
		if hit {
			// 连续目标日仍命中：保持 active，只把状态行指标日期前移到新目标日，不重复通知。
			if state.MetricDate == nil || !sameSpikeDate(*state.MetricDate, t.metricDay) {
				if err := e.store.UpdateFinOpsAlertState(ctx, t.alertKey, map[string]any{
					"metric_date": t.metricDay,
				}); err != nil {
					slog.Warn("finops spike evaluation: advance metric date failed", "alert_key", t.alertKey, "error", err)
				}
			}
			return
		}
		ok, err := e.store.UpdateFinOpsAlertStateIfState(ctx, t.alertKey, model.FinOpsStateActive, map[string]any{
			"state":       model.FinOpsStateResolved,
			"resolved_at": now.UTC(),
			"metric_date": t.metricDay,
		})
		if err != nil {
			slog.Warn("finops spike evaluation: resolve alert failed", "alert_key", t.alertKey, "error", err)
			return
		}
		if !ok {
			return
		}
		e.emitResolvedFromSnapshot(ctx, state.TriggerPayload, now, t.currentFields())

	case state.State == model.FinOpsStateResolved:
		// 同一目标日（或更早）已 resolved：不做任何迁移，避免同日重复触发。
		if state.MetricDate != nil && !spikeDateBefore(*state.MetricDate, t.metricDay) {
			return
		}
		if !hit {
			if err := e.store.UpdateFinOpsAlertState(ctx, t.alertKey, map[string]any{
				"metric_date": t.metricDay,
			}); err != nil {
				slog.Warn("finops spike evaluation: advance resolved metric date failed", "alert_key", t.alertKey, "error", err)
			}
			return
		}
		payload := t.payload(now, st.PlatformCurrency)
		encoded, err := json.Marshal(payload)
		if err != nil {
			slog.Warn("finops spike evaluation: marshal trigger payload failed", "alert_key", t.alertKey, "error", err)
			return
		}
		ok, err := e.store.UpdateFinOpsAlertStateIfState(ctx, t.alertKey, model.FinOpsStateResolved, map[string]any{
			"state":           model.FinOpsStateActive,
			"metric_date":     t.metricDay,
			"triggered_at":    now.UTC(),
			"trigger_payload": string(encoded),
			"resolved_at":     nil,
		})
		if err != nil {
			slog.Warn("finops spike evaluation: reopen alert failed", "alert_key", t.alertKey, "error", err)
			return
		}
		if !ok {
			return
		}
		e.emitAlert(ctx, event.TypeAlertTriggered, payload)

	default:
		// 未知状态不迁移。
		return
	}
}

// cleanupSpikeState 清理不再存在的实体对应的状态行：active 先补发 resolved
// （失败则保留行等待下次重试），resolved 直接删除。
func (e *Evaluator) cleanupSpikeState(ctx context.Context, row model.FinOpsAlertState, now time.Time) {
	switch row.State {
	case model.FinOpsStateActive:
		ok, err := e.store.UpdateFinOpsAlertStateIfState(ctx, row.AlertKey, model.FinOpsStateActive, map[string]any{
			"state":       model.FinOpsStateResolved,
			"resolved_at": now.UTC(),
		})
		if err != nil {
			slog.Warn("finops spike cleanup: resolve state failed", "alert_key", row.AlertKey, "error", err)
			return
		}
		if !ok {
			return
		}
		e.emitResolvedFromSnapshot(ctx, row.TriggerPayload, now, nil)
	case model.FinOpsStateResolved:
	default:
		return
	}
	if err := e.store.DeleteFinOpsAlertState(ctx, row.AlertKey); err != nil {
		slog.Warn("finops spike cleanup: delete state failed", "alert_key", row.AlertKey, "error", err)
	}
}

// payload 用当前目标日快照构造突增触发载荷。
func (t spikeTarget) payload(now time.Time, currency string) map[string]any {
	return spikePayload(spikePayloadInput{
		AlertKey:     t.alertKey,
		ScopeType:    t.scopeType,
		ScopeID:      t.scopeID,
		ScopeName:    t.scopeName,
		Currency:     currency,
		WindowStart:  t.targetStart,
		WindowEnd:    t.targetEnd,
		MetricDate:   t.metricDate,
		TriggeredAt:  now,
		TargetNanos:  t.targetNanos,
		BaseSumNanos: t.baseSumNanos,
		Multiplier:   t.multiplier,
		MinAmount:    t.minAmount,
	})
}

// currentFields 返回恢复事件需要覆盖快照的当前数值与目标日字段。
func (t spikeTarget) currentFields() map[string]any {
	fields := spikeNumericFields(t.targetNanos, t.baseSumNanos, t.multiplier, t.minAmount)
	fields["metric_date"] = t.metricDate
	fields["window_start"] = t.targetStart.UTC().Format(time.RFC3339)
	fields["window_end"] = t.targetEnd.UTC().Format(time.RFC3339)
	return fields
}

// spikePayload 构造突增告警载荷：身份字段与窗口字段来自目标日，数值字段在
// spikeNumericFields 中统一生成。
func spikePayload(in spikePayloadInput) map[string]any {
	payload := map[string]any{
		"kind":         model.FinOpsAlertTypeSpike,
		"rule":         in.AlertKey,
		"scope_type":   in.ScopeType,
		"scope_id":     in.ScopeID,
		"scope_name":   in.ScopeName,
		"currency":     in.Currency,
		"window":       "day",
		"window_start": in.WindowStart.UTC().Format(time.RFC3339),
		"window_end":   in.WindowEnd.UTC().Format(time.RFC3339),
		"metric_date":  in.MetricDate,
		"triggered_at": in.TriggeredAt.UTC().Format(time.RFC3339),
	}
	for k, v := range spikeNumericFields(in.TargetNanos, in.BaseSumNanos, in.Multiplier, in.MinAmount) {
		payload[k] = v
	}
	return payload
}

// spikeNumericFields 生成突增的数值与精确字符串字段：baseSumNanos 为前 7 个完整日
// 花费之和，baseline_nanos 按整纳元截断（除以 7 整除）。
func spikeNumericFields(targetNanos, baseSumNanos int64, multiplier float64, minAmount int64) map[string]any {
	baselineNanos := new(big.Int).Quo(big.NewInt(baseSumNanos), big.NewInt(7))
	return map[string]any{
		"value":          bigNanosAmount(big.NewInt(targetNanos)),
		"threshold":      spikeThresholdAmount(baseSumNanos, multiplier),
		"baseline":       spikeBaselineAmount(baseSumNanos),
		"cost_nanos":     strconv.FormatInt(targetNanos, 10),
		"baseline_nanos": baselineNanos.String(),
		"multiplier":     multiplier,
		"min_amount":     minAmount,
	}
}

// spikeBaselineAmount 计算基准（7 天日均，平台币单位），用有理数精确换算后取最接近浮点数。
func spikeBaselineAmount(baseSumNanos int64) float64 {
	r := new(big.Rat).SetFrac(big.NewInt(baseSumNanos), big.NewInt(7*billing.NanosPerUnit))
	v, _ := r.Float64()
	return v
}

// spikeThresholdAmount 计算阈值（基准 × 倍率，平台币单位），倍率按 float64 精确值
// 转为有理数后运算，避免浮点误差影响临界值。
func spikeThresholdAmount(baseSumNanos int64, multiplier float64) float64 {
	mult := new(big.Rat).SetFloat64(multiplier)
	if mult == nil {
		return 0
	}
	r := new(big.Rat).SetFrac(big.NewInt(baseSumNanos), big.NewInt(7*billing.NanosPerUnit))
	r.Mul(r, mult)
	v, _ := r.Float64()
	return v
}

// spikeHit 判断是否命中突增：baseSum > 0 且 target > baseSum/7 * multiplier
// （big.Rat 精确比较）且 target >= minAmount * NanosPerUnit（0 门槛时恒真）。
func spikeHit(targetNanos, baseSumNanos int64, multiplier float64, minAmount int64) bool {
	if baseSumNanos <= 0 {
		return false
	}
	mult := new(big.Rat).SetFloat64(multiplier)
	if mult == nil {
		return false
	}
	target := new(big.Rat).SetInt64(targetNanos)
	threshold := new(big.Rat).SetFrac(big.NewInt(baseSumNanos), big.NewInt(7))
	threshold.Mul(threshold, mult)
	if target.Cmp(threshold) <= 0 {
		return false
	}
	if minAmount > 0 {
		minNanos := new(big.Int).Mul(big.NewInt(minAmount), big.NewInt(billing.NanosPerUnit))
		if big.NewInt(targetNanos).Cmp(minNanos) < 0 {
			return false
		}
	}
	return true
}

// sameSpikeDate 比较两个日期标签是否表示同一自然日（统一按 UTC 日期比较）。
func sameSpikeDate(a, b time.Time) bool {
	return spikeDateKey(a) == spikeDateKey(b)
}

// spikeDateBefore 判断日期 a 是否早于日期 b（按自然日比较）。
func spikeDateBefore(a, b time.Time) bool {
	return spikeDateKey(a) < spikeDateKey(b)
}

// spikeDateKey 把时间归一为可比较的自然日键（UTC 日期）。
func spikeDateKey(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}
