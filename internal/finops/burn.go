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
	"time"

	"aigate/internal/billing"
	"aigate/internal/event"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// burnTarget 是一条待评估的 cost 预算规则及其窗口快照。
type burnTarget struct {
	alertKey    string
	scopeType   string
	scopeID     uint
	scopeName   string
	rule        quota.Rule
	windowStart time.Time
	windowEnd   time.Time
	groupIDs    []uint // 组目标为子树 ID 集合（含自身）；项目目标为空。
}

// burnAlertKey 构造燃烧率告警键（规则下标为原规则数组下标）。
func burnAlertKey(scopeType string, scopeID uint, ruleIndex int) string {
	return fmt.Sprintf("cost_burn:%s:%d:%d", scopeType, scopeID, ruleIndex)
}

// evaluateBurn 枚举当前有效的组/项目 cost 规则并逐条推进告警状态机。
func (e *Evaluator) evaluateBurn(ctx context.Context, now time.Time, st *model.Setting) {
	targets, err := e.burnTargets(ctx, now)
	if err != nil {
		// 枚举失败时不做任何状态迁移/清理，避免把临时读取失败误判为规则被删除。
		slog.Warn("finops burn evaluation: enumerate targets failed", "error", err)
		return
	}

	valid := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		valid[t.alertKey] = struct{}{}
	}

	states, err := e.store.ListFinOpsAlertStates(ctx, model.FinOpsAlertTypeBurn)
	if err != nil {
		slog.Warn("finops burn evaluation: list alert states failed", "error", err)
	} else {
		for _, row := range states {
			if _, ok := valid[row.AlertKey]; ok {
				continue
			}
			e.cleanupBurnState(ctx, row, now)
		}
	}

	for _, t := range targets {
		e.evaluateBurnTarget(ctx, now, st, t)
	}
}

// burnTargets 枚举所有有效的燃烧率目标：规则单位必须为 cost、limit > 0、
// 窗口当前生效且带结束时间；项目 monthly 规则按已批准提额抬升 limit。
func (e *Evaluator) burnTargets(ctx context.Context, now time.Time) ([]burnTarget, error) {
	groups, err := e.store.ListGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	tree := model.NewGroupTree(groups)
	targets := make([]burnTarget, 0)
	for _, g := range groups {
		rules, ok := quota.ParseRules(g.GlobalTokenQuotaRules)
		if !ok {
			continue
		}
		subtree := tree.SubtreeIDs(g.ID)
		for i, r := range rules {
			if r.EffectiveUnit() != quota.UnitCost || r.Limit <= 0 {
				continue
			}
			from, to, active := r.Window(now)
			if !active || to == nil {
				continue
			}
			targets = append(targets, burnTarget{
				alertKey:    burnAlertKey(model.FinOpsScopeGroup, g.ID, i),
				scopeType:   model.FinOpsScopeGroup,
				scopeID:     g.ID,
				scopeName:   g.Name,
				rule:        r,
				windowStart: from,
				windowEnd:   *to,
				groupIDs:    subtree,
			})
		}
	}

	projects, err := e.store.ListUsersByType(ctx, model.UserTypeProject)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	for _, u := range projects {
		rules, ok := quota.ParseRules(u.TokenQuotaRules)
		if !ok {
			continue
		}
		var inc quota.MonthlyIncrease
		incLoaded := false
		for i, r := range rules {
			if r.EffectiveUnit() != quota.UnitCost || r.Limit <= 0 {
				continue
			}
			if r.Mode == quota.ModeMonth {
				if !incLoaded {
					m, err := quota.MonthlyIncreaseEligibility(ctx, e.store, u.ID, u.GroupID, now)
					if err != nil {
						return nil, fmt.Errorf("monthly increase eligibility for project %d: %w", u.ID, err)
					}
					inc = m
					incLoaded = true
				}
				if inc.Eligible && inc.Unit == quota.UnitCost {
					r.Limit = inc.Limit
				}
			}
			from, to, active := r.Window(now)
			if !active || to == nil {
				continue
			}
			targets = append(targets, burnTarget{
				alertKey:    burnAlertKey(model.FinOpsScopeProject, u.ID, i),
				scopeType:   model.FinOpsScopeProject,
				scopeID:     u.ID,
				scopeName:   u.Username,
				rule:        r,
				windowStart: from,
				windowEnd:   *to,
			})
		}
	}
	return targets, nil
}

// cleanupBurnState 清理不再存在的目标对应的状态行：active 先补发 resolved
// （失败则保留行等待下次重试），resolved 直接删除。
func (e *Evaluator) cleanupBurnState(ctx context.Context, row model.FinOpsAlertState, now time.Time) {
	switch row.State {
	case model.FinOpsStateActive:
		ok, err := e.store.UpdateFinOpsAlertStateIfState(ctx, row.AlertKey, model.FinOpsStateActive, map[string]any{
			"state":       model.FinOpsStateResolved,
			"resolved_at": now.UTC(),
		})
		if err != nil {
			slog.Warn("finops burn cleanup: resolve state failed", "alert_key", row.AlertKey, "error", err)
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
		slog.Warn("finops burn cleanup: delete state failed", "alert_key", row.AlertKey, "error", err)
	}
}

// evaluateBurnTarget 对单条规则执行窗口切换、门槛判定与状态迁移。
func (e *Evaluator) evaluateBurnTarget(ctx context.Context, now time.Time, st *model.Setting, t burnTarget) {
	state, err := e.store.GetFinOpsAlertState(ctx, t.alertKey)
	if err != nil {
		slog.Warn("finops burn evaluation: get alert state failed", "alert_key", t.alertKey, "error", err)
		return
	}

	// 状态行属于旧窗口：active 先按旧快照补发 resolved，再删除旧行继续新窗口逻辑。
	if state != nil && !sameBurnWindow(state.WindowStart, t.windowStart) {
		if state.State == model.FinOpsStateActive {
			ok, err := e.store.UpdateFinOpsAlertStateIfState(ctx, t.alertKey, model.FinOpsStateActive, map[string]any{
				"state":       model.FinOpsStateResolved,
				"resolved_at": now.UTC(),
			})
			if err != nil {
				slog.Warn("finops burn evaluation: resolve old window failed", "alert_key", t.alertKey, "error", err)
				return
			}
			if ok {
				e.emitResolvedFromSnapshot(ctx, state.TriggerPayload, now, nil)
			}
		}
		if err := e.deleteBurnStateInOldWindow(ctx, t.alertKey, state.WindowStart); err != nil {
			slog.Warn("finops burn evaluation: delete old window state failed", "alert_key", t.alertKey, "error", err)
			return
		}
		state = nil
	}

	elapsed := now.Sub(t.windowStart)
	total := t.windowEnd.Sub(t.windowStart)
	if elapsed <= 0 || total <= 0 {
		return
	}
	elapsedNanos := elapsed.Nanoseconds()
	totalNanos := total.Nanoseconds()
	// 10% 时间门槛：elapsed*10 < total 时跳过（big.Int 避免溢出）。
	if new(big.Int).Mul(big.NewInt(elapsedNanos), big.NewInt(10)).Cmp(big.NewInt(totalNanos)) < 0 {
		return
	}

	spent, err := e.burnSpent(ctx, t)
	if err != nil {
		slog.Warn("finops burn evaluation: sum spent failed", "alert_key", t.alertKey, "error", err)
		return
	}
	// 规则写入时已按 MaxCostLimit 校验；异常数据直接跳过，避免预算纳元溢出。
	if t.rule.Limit > quota.MaxCostLimit {
		slog.Warn("finops burn evaluation: cost limit out of range",
			"alert_key", t.alertKey, "limit", t.rule.Limit)
		return
	}
	budgetNanos := int64(t.rule.Limit) * billing.NanosPerUnit
	thresholdPercent := st.CostBurnThresholdPercent

	// 命中：spent*total*100 >= budget*elapsed*thresholdPercent（精确整数比较）。
	left := new(big.Int).Mul(big.NewInt(spent), big.NewInt(totalNanos))
	left.Mul(left, big.NewInt(100))
	right := new(big.Int).Mul(big.NewInt(budgetNanos), big.NewInt(elapsedNanos))
	right.Mul(right, big.NewInt(int64(thresholdPercent)))
	hit := left.Cmp(right) >= 0

	// 预测期末：spent * total / elapsed，按整纳元截断。
	projected := new(big.Int).Mul(big.NewInt(spent), big.NewInt(totalNanos))
	projected.Quo(projected, big.NewInt(elapsedNanos))

	switch {
	case state == nil:
		if !hit {
			return
		}
		payload := burnPayload(burnPayloadInput{
			AlertKey:         t.alertKey,
			ScopeType:        t.scopeType,
			ScopeID:          t.scopeID,
			ScopeName:        t.scopeName,
			Currency:         st.PlatformCurrency,
			Window:           t.rule.Mode,
			WindowStart:      t.windowStart,
			WindowEnd:        t.windowEnd,
			TriggeredAt:      now,
			SpentNanos:       spent,
			ProjectedNanos:   projected,
			BudgetNanos:      budgetNanos,
			ThresholdPercent: thresholdPercent,
		})
		encoded, err := json.Marshal(payload)
		if err != nil {
			slog.Warn("finops burn evaluation: marshal trigger payload failed", "alert_key", t.alertKey, "error", err)
			return
		}
		windowStart := t.windowStart
		windowEnd := t.windowEnd
		inserted, err := e.store.InsertFinOpsAlertState(ctx, &model.FinOpsAlertState{
			AlertKey:       t.alertKey,
			AlertType:      model.FinOpsAlertTypeBurn,
			ScopeType:      t.scopeType,
			ScopeID:        t.scopeID,
			State:          model.FinOpsStateActive,
			WindowStart:    &windowStart,
			WindowEnd:      &windowEnd,
			TriggeredAt:    now.UTC(),
			TriggerPayload: string(encoded),
		})
		if err != nil {
			slog.Warn("finops burn evaluation: insert alert state failed", "alert_key", t.alertKey, "error", err)
			return
		}
		if !inserted {
			return
		}
		e.emitAlert(ctx, event.TypeAlertTriggered, payload)

	case state.State == model.FinOpsStateActive:
		if hit {
			return
		}
		ok, err := e.store.UpdateFinOpsAlertStateIfState(ctx, t.alertKey, model.FinOpsStateActive, map[string]any{
			"state":       model.FinOpsStateResolved,
			"resolved_at": now.UTC(),
		})
		if err != nil {
			slog.Warn("finops burn evaluation: resolve alert failed", "alert_key", t.alertKey, "error", err)
			return
		}
		if !ok {
			return
		}
		current := burnNumericFields(spent, projected, budgetNanos, thresholdPercent)
		e.emitResolvedFromSnapshot(ctx, state.TriggerPayload, now, current)
	default:
		// resolved 或未知状态在本窗口内不再迁移。
		return
	}
}

// burnSpent 按配额口径求和目标在规则窗口内的已花平台币纳元。
func (e *Evaluator) burnSpent(ctx context.Context, t burnTarget) (int64, error) {
	if t.scopeType == model.FinOpsScopeGroup {
		return e.store.SumGroupIDsCostNanosInWindow(ctx, t.groupIDs, t.windowStart, &t.windowEnd)
	}
	return e.store.SumUsageCostNanosInWindow(ctx, model.UsageFilter{UserID: t.scopeID}, t.windowStart, &t.windowEnd)
}

// sameBurnWindow 比较状态行窗口起点与当前窗口起点（统一到毫秒以对齐 DATETIME(3)）。
func sameBurnWindow(stored *time.Time, current time.Time) bool {
	if stored == nil {
		return false
	}
	return stored.UTC().Truncate(time.Millisecond).Equal(current.UTC().Truncate(time.Millisecond))
}

// deleteBurnStateInOldWindow 删除旧窗口状态行；窗口起点截断到毫秒以匹配 DATETIME(3)。
func (e *Evaluator) deleteBurnStateInOldWindow(ctx context.Context, alertKey string, windowStart *time.Time) error {
	if windowStart == nil {
		return e.store.DeleteFinOpsAlertState(ctx, alertKey)
	}
	_, err := e.store.DeleteFinOpsAlertStateInWindow(ctx, alertKey, windowStart.UTC().Truncate(time.Millisecond))
	return err
}
