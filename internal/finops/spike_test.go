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
	"fmt"
	"testing"
	"time"

	"aigate/internal/event"
	"aigate/internal/model"
)

// seedSpikeBaseline 为项目在 12-19..12-25 每日写入 1e9 基线花费，并在 12-26 写入目标花费。
func seedSpikeBaseline(t *testing.T, store *model.Store, projectID uint, targetNanos int64) {
	t.Helper()
	for day := 19; day <= 25; day++ {
		seedSpend(t, store, projectID, 0, 1_000_000_000, time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC))
	}
	if targetNanos > 0 {
		seedSpend(t, store, projectID, 0, targetNanos, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	}
}

// TestSpikeTriggersConsecutiveAndResolves 覆盖触发载荷、同目标日重复 tick 幂等。
func TestSpikeTriggersConsecutiveAndResolves(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Alpha", "", 0)
	seedSpikeBaseline(t, store, p.ID, 2_000_000_001)

	h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)

	notifies := h.notifies.all()
	if len(notifies) != 1 {
		t.Fatalf("notifies = %d, want 1", len(notifies))
	}
	trig := notifies[0]
	if trig.eventType != event.TypeAlertTriggered {
		t.Fatalf("event_type = %q, want %q", trig.eventType, event.TypeAlertTriggered)
	}
	ruleKey := fmt.Sprintf("cost_spike:project:%d", p.ID)
	assertPayloadString(t, trig.payload, "kind", model.FinOpsAlertTypeSpike)
	assertPayloadString(t, trig.payload, "rule", ruleKey)
	assertPayloadString(t, trig.payload, "scope_type", model.FinOpsScopeProject)
	assertPayloadNumber(t, trig.payload, "scope_id", float64(p.ID))
	assertPayloadString(t, trig.payload, "scope_name", "Alpha")
	assertPayloadString(t, trig.payload, "currency", "CNY")
	assertPayloadString(t, trig.payload, "window", "day")
	assertPayloadString(t, trig.payload, "window_start", "2026-12-26T00:00:00Z")
	assertPayloadString(t, trig.payload, "window_end", "2026-12-27T00:00:00Z")
	assertPayloadString(t, trig.payload, "metric_date", "2026-12-26")
	assertPayloadString(t, trig.payload, "triggered_at", "2026-12-27T00:05:00Z")
	assertPayloadNumber(t, trig.payload, "value", 2.000000001)
	assertPayloadNumber(t, trig.payload, "threshold", 2.0)
	assertPayloadNumber(t, trig.payload, "baseline", 1.0)
	assertPayloadString(t, trig.payload, "cost_nanos", "2000000001")
	assertPayloadString(t, trig.payload, "baseline_nanos", "1000000000")
	assertPayloadNumber(t, trig.payload, "multiplier", 2)
	assertPayloadNumber(t, trig.payload, "min_amount", 1)

	events := h.events.all()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].eventType != event.TypeAlertTriggered {
		t.Fatalf("event_type = %q, want %q", events[0].eventType, event.TypeAlertTriggered)
	}
	assertPayloadString(t, events[0].payload, "rule", ruleKey)

	state, err := store.GetFinOpsAlertState(context.Background(), ruleKey)
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if state == nil {
		t.Fatal("state row missing after trigger")
	}
	if state.State != model.FinOpsStateActive || state.MetricDate == nil ||
		state.MetricDate.UTC().Format("2006-01-02") != "2026-12-26" {
		t.Fatalf("state = %+v, want active on 2026-12-26", state)
	}

	// 同 now 再评估、6 分钟后评估：仍只 1 次。
	h.evaluate(t)
	h.setNow(time.Date(2026, 12, 27, 0, 6, 0, 0, time.UTC))
	h.evaluate(t)
	if got := len(h.notifies.all()); got != 1 {
		t.Fatalf("re-evaluate notifies = %d, want 1", got)
	}
	if got := len(h.events.all()); got != 1 {
		t.Fatalf("re-evaluate events = %d, want 1", got)
	}
}

// TestSpikeSameTargetDayConditionLossResolves 覆盖同一目标日条件不再满足时立即恢复，
// 且恢复后同目标日再次命中不重复触发。
func TestSpikeSameTargetDayConditionLossResolves(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Alpha", "", 0)
	seedSpikeBaseline(t, store, p.ID, 2_000_000_001)

	h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	if got := len(h.notifies.all()); got != 1 {
		t.Fatalf("trigger notifies = %d, want 1", got)
	}

	if _, err := store.UpdateSettings(context.Background(), map[string]any{"cost_spike_multiplier": 10.0}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	h.evaluate(t)

	notifies := h.notifies.all()
	if len(notifies) != 2 {
		t.Fatalf("resolve notifies = %d, want 2", len(notifies))
	}
	res := notifies[1]
	if res.eventType != event.TypeAlertResolved {
		t.Fatalf("event_type = %q, want %q", res.eventType, event.TypeAlertResolved)
	}
	ruleKey := fmt.Sprintf("cost_spike:project:%d", p.ID)
	assertPayloadString(t, res.payload, "kind", model.FinOpsAlertTypeSpike)
	assertPayloadString(t, res.payload, "rule", ruleKey)
	assertPayloadString(t, res.payload, "metric_date", "2026-12-26")
	assertPayloadString(t, res.payload, "triggered_at", "2026-12-27T00:05:00Z")
	assertPayloadString(t, res.payload, "resolved_at", "2026-12-27T00:05:00Z")

	state, err := store.GetFinOpsAlertState(context.Background(), ruleKey)
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if state == nil || state.State != model.FinOpsStateResolved || state.MetricDate == nil ||
		state.MetricDate.UTC().Format("2006-01-02") != "2026-12-26" {
		t.Fatalf("state = %+v, want resolved on 2026-12-26", state)
	}

	// 乘数改回 2：同目标日已 resolved，不再触发。
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"cost_spike_multiplier": 2.0}); err != nil {
		t.Fatalf("restore settings: %v", err)
	}
	h.evaluate(t)
	if got := len(h.notifies.all()); got != 2 {
		t.Fatalf("same-day re-hit notifies = %d, want 2", got)
	}
	if got := h.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("triggers total = %d, want 1", got)
	}
}

// TestSpikeConsecutiveDaysAndRecovery 覆盖连续两日命中不重复通知、指标日期前移，
// 以及后续目标日不命中时恢复。
func TestSpikeConsecutiveDaysAndRecovery(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Alpha", "", 0)
	for day := 19; day <= 25; day++ {
		seedSpend(t, store, p.ID, 0, 1_000_000_000, time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC))
	}
	seedSpend(t, store, p.ID, 0, 5_000_000_000, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))

	h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	if got := h.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("triggers = %d, want 1", got)
	}

	// 12-27 又大幅超基线：次日在 active 状态下仍命中，不新增 trigger。
	seedSpend(t, store, p.ID, 0, 50_000_000_000, time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	h.setNow(time.Date(2026, 12, 28, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	if got := len(h.notifies.all()); got != 1 {
		t.Fatalf("consecutive active notifies = %d, want 1", got)
	}
	ruleKey := fmt.Sprintf("cost_spike:project:%d", p.ID)
	state, err := store.GetFinOpsAlertState(context.Background(), ruleKey)
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if state == nil || state.State != model.FinOpsStateActive || state.MetricDate == nil ||
		state.MetricDate.UTC().Format("2006-01-02") != "2026-12-27" {
		t.Fatalf("state = %+v, want active on 2026-12-27", state)
	}

	// 12-28 无花费：12-29 评估不命中 -> 恢复 1 次。
	h.setNow(time.Date(2026, 12, 29, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	notifies := h.notifies.all()
	if len(notifies) != 2 {
		t.Fatalf("resolve notifies = %d, want 2", len(notifies))
	}
	res := notifies[1]
	if res.eventType != event.TypeAlertResolved {
		t.Fatalf("event_type = %q, want %q", res.eventType, event.TypeAlertResolved)
	}
	assertPayloadString(t, res.payload, "rule", ruleKey)
	assertPayloadString(t, res.payload, "triggered_at", "2026-12-27T00:05:00Z")
	assertPayloadString(t, res.payload, "resolved_at", "2026-12-29T00:05:00Z")
	// 恢复载荷保留触发快照的身份/日期/窗口字段，只覆盖当前数值与 resolved_at。
	assertPayloadString(t, res.payload, "metric_date", "2026-12-26")
	assertPayloadString(t, res.payload, "window_start", "2026-12-26T00:00:00Z")
	assertPayloadString(t, res.payload, "window_end", "2026-12-27T00:00:00Z")
	assertPayloadNumber(t, res.payload, "value", 0)
	assertPayloadNumber(t, res.payload, "baseline", 60.0/7.0)
	assertPayloadNumber(t, res.payload, "threshold", 120.0/7.0)
}

// TestSpikeBaselineZeroMinAmountAndOverrides 覆盖基准为 0 不报、最小金额门槛覆盖
// 与倍率覆盖（严格大于边界）。
func TestSpikeBaselineZeroMinAmountAndOverrides(t *testing.T) {
	t.Run("baseline zero", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		p := seedProject(t, store, "New", "", 0)
		seedSpend(t, store, p.ID, 0, 5_000_000_000, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))

		h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
		h.evaluate(t)
		if got := len(h.notifies.all()); got != 0 {
			t.Fatalf("baseline zero notifies = %d, want 0", got)
		}
		if got := len(h.events.all()); got != 0 {
			t.Fatalf("baseline zero events = %d, want 0", got)
		}
	})

	t.Run("min amount override", func(t *testing.T) {
		// 默认门槛：3e9 > 1e9*2 且 >= 1 单位 -> 触发。
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		p := seedProject(t, store, "Beta", "", 0)
		seedSpikeBaseline(t, store, p.ID, 3_000_000_000)
		h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
		h.evaluate(t)
		if got := h.events.count(event.TypeAlertTriggered); got != 1 {
			t.Fatalf("default triggers = %d, want 1", got)
		}

		// 另库同数据 + 覆盖最小金额 10 单位（> 3 单位）-> 不触发。
		store2 := newFinopsStore(t)
		h2 := newFinopsEvaluator(t, store2)
		p2 := seedProject(t, store2, "Beta", "", 0)
		seedSpikeBaseline(t, store2, p2.ID, 3_000_000_000)
		minAmount := int64(10)
		if err := store2.SetFinOpsAlertOverride(context.Background(), model.FinOpsScopeProject, p2.ID, nil, &minAmount); err != nil {
			t.Fatalf("set override: %v", err)
		}
		h2.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
		h2.evaluate(t)
		if got := len(h2.events.all()); got != 0 {
			t.Fatalf("min amount override events = %d, want 0", got)
		}
	})

	t.Run("multiplier override", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		p := seedProject(t, store, "Gamma", "", 0)
		seedSpikeBaseline(t, store, p.ID, 3_000_000_000)
		multiplier := 3.0
		if err := store.SetFinOpsAlertOverride(context.Background(), model.FinOpsScopeProject, p.ID, &multiplier, nil); err != nil {
			t.Fatalf("set override: %v", err)
		}
		h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
		h.evaluate(t)
		// target 3e9 > baseSum/7*3 = 3e9 不成立（严格大于）。
		if got := len(h.events.all()); got != 0 {
			t.Fatalf("multiplier override events = %d, want 0", got)
		}
	})
}

// TestSpikeTwoEvaluatorsEmitOnce 覆盖多实例并发去重：只由成功写入状态行的一方触发并通知一次。
func TestSpikeTwoEvaluatorsEmitOnce(t *testing.T) {
	store := newFinopsStore(t)
	h1 := newFinopsEvaluator(t, store)
	h2 := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Alpha", "", 0)
	seedSpikeBaseline(t, store, p.ID, 3_000_000_000)

	now := time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC)
	h1.setNow(now)
	h2.setNow(now)
	h1.evaluate(t)
	h2.evaluate(t)

	triggers := h1.events.count(event.TypeAlertTriggered) + h2.events.count(event.TypeAlertTriggered)
	if triggers != 1 {
		t.Fatalf("triggers across evaluators = %d, want 1", triggers)
	}
	notifies := h1.notifies.count(event.TypeAlertTriggered) + h2.notifies.count(event.TypeAlertTriggered)
	if notifies != 1 {
		t.Fatalf("notifies across evaluators = %d, want 1", notifies)
	}
}

// TestSpikeResolvedLaterTargetReopens 覆盖 resolved 状态在更晚目标日不命中时仅前移
// metric_date，以及更晚目标日再次命中时通过 CAS 重新触发。
func TestSpikeResolvedLaterTargetReopens(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Alpha", "", 0)
	seedSpikeBaseline(t, store, p.ID, 2_000_000_001)
	ruleKey := fmt.Sprintf("cost_spike:project:%d", p.ID)

	h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	if got := h.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("triggers = %d, want 1", got)
	}

	// 提高倍率使同一目标日不命中 -> resolved。
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"cost_spike_multiplier": 10.0}); err != nil {
		t.Fatalf("raise multiplier: %v", err)
	}
	h.evaluate(t)
	if got := h.events.count(event.TypeAlertResolved); got != 1 {
		t.Fatalf("resolves = %d, want 1", got)
	}

	// 更晚目标日 12-27 无花费：resolved 仅前移 metric_date，不产生事件。
	h.setNow(time.Date(2026, 12, 28, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	if got := len(h.events.all()); got != 2 {
		t.Fatalf("events after resolved advance = %d, want 2", got)
	}
	state, err := store.GetFinOpsAlertState(context.Background(), ruleKey)
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if state == nil || state.State != model.FinOpsStateResolved || state.MetricDate == nil ||
		state.MetricDate.UTC().Format("2006-01-02") != "2026-12-27" {
		t.Fatalf("state = %+v, want resolved on 2026-12-27", state)
	}

	// 12-28 花费 50e9，倍率恢复 2：更晚目标日命中 -> 重新触发。
	seedSpend(t, store, p.ID, 0, 50_000_000_000, time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"cost_spike_multiplier": 2.0}); err != nil {
		t.Fatalf("restore multiplier: %v", err)
	}
	h.setNow(time.Date(2026, 12, 29, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	if got := h.events.count(event.TypeAlertTriggered); got != 2 {
		t.Fatalf("triggers after reopen = %d, want 2", got)
	}
	notifies := h.notifies.all()
	last := notifies[len(notifies)-1]
	if last.eventType != event.TypeAlertTriggered {
		t.Fatalf("last event_type = %q, want %q", last.eventType, event.TypeAlertTriggered)
	}
	assertPayloadString(t, last.payload, "metric_date", "2026-12-28")
	assertPayloadString(t, last.payload, "triggered_at", "2026-12-29T00:05:00Z")
	assertPayloadString(t, last.payload, "window_start", "2026-12-28T00:00:00Z")
	assertPayloadString(t, last.payload, "window_end", "2026-12-29T00:00:00Z")

	state, err = store.GetFinOpsAlertState(context.Background(), ruleKey)
	if err != nil {
		t.Fatalf("get state after reopen: %v", err)
	}
	if state == nil || state.State != model.FinOpsStateActive || state.ResolvedAt != nil ||
		state.MetricDate == nil || state.MetricDate.UTC().Format("2006-01-02") != "2026-12-28" {
		t.Fatalf("state after reopen = %+v, want active on 2026-12-28", state)
	}
}

// TestSpikeGroupSubtreeAndBusinessTimezone 覆盖组子树汇总、业务时区日切，
// 以及实体删除后对 active 状态补发恢复并清理状态行。
func TestSpikeGroupSubtreeAndBusinessTimezone(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	prev := model.BusinessLocation()
	model.SetLocation(shanghai)
	t.Cleanup(func() { model.SetLocation(prev) })

	g1 := seedGroup(t, store, &model.Group{Name: "Parent"})
	g2 := seedGroup(t, store, &model.Group{Name: "Child", ParentGroupID: g1.ID})

	// 本地 12-19..12-25 基线每日 1e9；02:00 UTC 落在本地同一天。
	for day := 19; day <= 25; day++ {
		seedSpend(t, store, 0, g2.ID, 1_000_000_000, time.Date(2026, 12, day, 2, 0, 0, 0, time.UTC))
	}
	// 16:30 UTC 12-25 属于本地 12-26 00:30，应计入目标日 12-26。
	seedSpend(t, store, 0, g2.ID, 5_000_000_000, time.Date(2026, 12, 25, 16, 30, 0, 0, time.UTC))

	h.setNow(time.Date(2026, 12, 27, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)

	events := h.events.all()
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	byRule := make(map[string]map[string]any, 2)
	for _, ev := range events {
		if ev.eventType != event.TypeAlertTriggered {
			t.Fatalf("event_type = %q, want %q", ev.eventType, event.TypeAlertTriggered)
		}
		rule, _ := ev.payload["rule"].(string)
		byRule[rule] = ev.payload
	}
	parentRule := fmt.Sprintf("cost_spike:group:%d", g1.ID)
	childRule := fmt.Sprintf("cost_spike:group:%d", g2.ID)
	for _, rule := range []string{parentRule, childRule} {
		payload := byRule[rule]
		if payload == nil {
			t.Fatalf("missing event for rule %s", rule)
		}
		assertPayloadString(t, payload, "metric_date", "2026-12-26")
		assertPayloadString(t, payload, "window_start", "2026-12-25T16:00:00Z")
		assertPayloadString(t, payload, "window_end", "2026-12-26T16:00:00Z")
		assertPayloadNumber(t, payload, "value", 5.0)
		assertPayloadNumber(t, payload, "baseline", 1.0)
	}
	if got := h.notifies.count(event.TypeAlertTriggered); got != 2 {
		t.Fatalf("trigger notifies = %d, want 2", got)
	}

	// 删除实体后仍有 active 状态：下次评估补发 resolved 并清理状态行。
	if err := store.DeleteGroup(context.Background(), g2.ID); err != nil {
		t.Fatalf("delete child group: %v", err)
	}
	if err := store.DeleteGroup(context.Background(), g1.ID); err != nil {
		t.Fatalf("delete parent group: %v", err)
	}
	h.evaluate(t)
	if got := h.events.count(event.TypeAlertResolved); got != 2 {
		t.Fatalf("resolved events = %d, want 2", got)
	}
	if got := h.notifies.count(event.TypeAlertResolved); got != 2 {
		t.Fatalf("resolved notifies = %d, want 2", got)
	}
	if got := h.events.count(event.TypeAlertTriggered); got != 2 {
		t.Fatalf("triggers after cleanup = %d, want 2", got)
	}
	states, err := store.ListFinOpsAlertStates(context.Background(), model.FinOpsAlertTypeSpike)
	if err != nil {
		t.Fatalf("list states: %v", err)
	}
	if len(states) != 0 {
		t.Fatalf("states after cleanup = %+v, want empty", states)
	}
}
