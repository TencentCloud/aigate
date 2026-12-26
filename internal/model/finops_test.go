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

package model_test

import (
	"testing"
	"time"

	"aigate/internal/model"
)

// GetSettings 首次创建默认设置行时填充 FinOps 成本告警默认值。
func TestGetSettingsFinOpsDefaults(t *testing.T) {
	store := newTestStore(t)
	st, err := store.GetSettings(testCtx())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !st.CostAlertEnabled {
		t.Errorf("CostAlertEnabled = %v, want true", st.CostAlertEnabled)
	}
	if st.CostBurnThresholdPercent != 90 {
		t.Errorf("CostBurnThresholdPercent = %d, want 90", st.CostBurnThresholdPercent)
	}
	if st.CostSpikeMultiplier != 2 {
		t.Errorf("CostSpikeMultiplier = %v, want 2", st.CostSpikeMultiplier)
	}
	if st.CostSpikeMinAmount != 1 {
		t.Errorf("CostSpikeMinAmount = %d, want 1", st.CostSpikeMinAmount)
	}
}

// 成本突增阈值覆盖：按作用域读写、单值清空、双值清空删行、group 与 project 互不串。
func TestFinOpsAlertOverrideCRUD(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	mult, min := 3.0, int64(10)
	if err := store.SetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 1, &mult, &min); err != nil {
		t.Fatalf("SetFinOpsAlertOverride(create): %v", err)
	}
	ov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 1)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride: %v", err)
	}
	if ov == nil || ov.SpikeMultiplier == nil || *ov.SpikeMultiplier != 3 || ov.SpikeMinAmount == nil || *ov.SpikeMinAmount != 10 {
		t.Fatalf("override = %+v, want multiplier=3 min=10", ov)
	}

	// 更新时把 multiplier 置空、只保留 min_amount。
	min2 := int64(10)
	if err := store.SetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 1, nil, &min2); err != nil {
		t.Fatalf("SetFinOpsAlertOverride(update): %v", err)
	}
	ov, err = store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 1)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride(after update): %v", err)
	}
	if ov == nil || ov.SpikeMultiplier != nil || ov.SpikeMinAmount == nil || *ov.SpikeMinAmount != 10 {
		t.Fatalf("override after update = %+v, want multiplier=nil min=10", ov)
	}

	list, err := store.ListFinOpsAlertOverrides(ctx, model.FinOpsScopeGroup)
	if err != nil {
		t.Fatalf("ListFinOpsAlertOverrides: %v", err)
	}
	if _, ok := list[1]; !ok || len(list) != 1 {
		t.Fatalf("group overrides = %+v, want only group 1", list)
	}

	// project 作用域不同 ID / 同 ID 都不与 group 串。
	if pov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 1); err != nil || pov != nil {
		t.Fatalf("GetFinOpsAlertOverride(project same id) = %+v, %v; want nil, nil", pov, err)
	}
	pm := 5.0
	if err := store.SetFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 2, &pm, nil); err != nil {
		t.Fatalf("SetFinOpsAlertOverride(project): %v", err)
	}
	pList, err := store.ListFinOpsAlertOverrides(ctx, model.FinOpsScopeProject)
	if err != nil {
		t.Fatalf("ListFinOpsAlertOverrides(project): %v", err)
	}
	if _, ok := pList[2]; !ok || len(pList) != 1 {
		t.Fatalf("project overrides = %+v, want only project 2", pList)
	}
	pov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 2)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride(project): %v", err)
	}
	if pov == nil || pov.SpikeMultiplier == nil || *pov.SpikeMultiplier != 5 || pov.SpikeMinAmount != nil {
		t.Fatalf("project override = %+v, want multiplier=5 min=nil", pov)
	}

	// 两值均 nil 删除行。
	if err := store.SetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 1, nil, nil); err != nil {
		t.Fatalf("SetFinOpsAlertOverride(delete): %v", err)
	}
	if ov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 1); err != nil || ov != nil {
		t.Fatalf("GetFinOpsAlertOverride(after delete) = %+v, %v; want nil, nil", ov, err)
	}
	list, err = store.ListFinOpsAlertOverrides(ctx, model.FinOpsScopeGroup)
	if err != nil {
		t.Fatalf("ListFinOpsAlertOverrides(after delete): %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("group overrides after delete = %+v, want empty", list)
	}
	// 删除不存在的行不报错。
	if err := store.SetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 99, nil, nil); err != nil {
		t.Fatalf("SetFinOpsAlertOverride(delete missing): %v", err)
	}
}

// 阈值覆盖字段级补丁：只更新 set 标记为真的分量，插入时未指定列为 NULL，
// 连续覆盖/清除某一分量不丢失另一分量，双 NULL 后删除行。
func TestFinOpsAlertOverridePatch(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	// 行不存在时只设置倍率：插入行且最小金额为 NULL。
	mult := 2.0
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7, true, &mult, false, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(insert multiplier): %v", err)
	}
	ov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride: %v", err)
	}
	if ov == nil || ov.SpikeMultiplier == nil || *ov.SpikeMultiplier != 2 || ov.SpikeMinAmount != nil {
		t.Fatalf("override after insert multiplier = %+v, want multiplier=2 min=nil", ov)
	}

	// 只设置最小金额：既有倍率保持不变。
	min := int64(10)
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7, false, nil, true, &min); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(set min only): %v", err)
	}
	ov, err = store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride: %v", err)
	}
	if ov == nil || ov.SpikeMultiplier == nil || *ov.SpikeMultiplier != 2 || ov.SpikeMinAmount == nil || *ov.SpikeMinAmount != 10 {
		t.Fatalf("override after set min only = %+v, want multiplier=2 min=10", ov)
	}

	// 只覆盖倍率：不丢失最小金额。
	newMult := 4.5
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7, true, &newMult, false, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(overwrite multiplier): %v", err)
	}
	ov, err = store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride: %v", err)
	}
	if ov == nil || ov.SpikeMultiplier == nil || *ov.SpikeMultiplier != 4.5 || ov.SpikeMinAmount == nil || *ov.SpikeMinAmount != 10 {
		t.Fatalf("override after overwrite multiplier = %+v, want multiplier=4.5 min=10", ov)
	}

	// 只清除倍率（multiplier=nil）：最小金额保留。
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7, true, nil, false, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(clear multiplier): %v", err)
	}
	ov, err = store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride: %v", err)
	}
	if ov == nil || ov.SpikeMultiplier != nil || ov.SpikeMinAmount == nil || *ov.SpikeMinAmount != 10 {
		t.Fatalf("override after clear multiplier = %+v, want multiplier=nil min=10", ov)
	}

	// 只清除最小金额：两列均为 NULL 后条件删除行。
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7, false, nil, true, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(clear min): %v", err)
	}
	if ov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 7); err != nil || ov != nil {
		t.Fatalf("override after clear min = %+v, %v; want nil, nil", ov, err)
	}

	// 不存在行同时清除两列：插入后条件删除，不残留行。
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 8, true, nil, true, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(clear both missing): %v", err)
	}
	if ov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 8); err != nil || ov != nil {
		t.Fatalf("override for row 8 = %+v, %v; want nil, nil", ov, err)
	}

	// 既有行同时清除两列：直接删除。
	min2 := int64(20)
	if err := store.SetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 9, &newMult, &min2); err != nil {
		t.Fatalf("SetFinOpsAlertOverride(seed): %v", err)
	}
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 9, true, nil, true, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(clear both): %v", err)
	}
	if ov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeGroup, 9); err != nil || ov != nil {
		t.Fatalf("override for row 9 = %+v, %v; want nil, nil", ov, err)
	}

	// project 作用域隔离；两个 set 标记均为 false 时不改动任何列。
	projMin := int64(30)
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 9, false, nil, true, &projMin); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(project min): %v", err)
	}
	pov, err := store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 9)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride(project): %v", err)
	}
	if pov == nil || pov.SpikeMultiplier != nil || pov.SpikeMinAmount == nil || *pov.SpikeMinAmount != 30 {
		t.Fatalf("project override = %+v, want multiplier=nil min=30", pov)
	}
	if err := store.PatchFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 9, false, nil, false, nil); err != nil {
		t.Fatalf("PatchFinOpsAlertOverride(no-op): %v", err)
	}
	pov, err = store.GetFinOpsAlertOverride(ctx, model.FinOpsScopeProject, 9)
	if err != nil {
		t.Fatalf("GetFinOpsAlertOverride(project after no-op): %v", err)
	}
	if pov == nil || pov.SpikeMinAmount == nil || *pov.SpikeMinAmount != 30 {
		t.Fatalf("project override after no-op = %+v, want min=30", pov)
	}
}

// 告警状态行：插入去重、条件迁移只成功一次、窗口删除、按类型列表。
func TestFinOpsAlertStateTransitions(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	ws := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	we := ws.Add(24 * time.Hour)
	triggeredAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	const burnKey = "cost_burn:group:1:0"
	st := &model.FinOpsAlertState{
		AlertKey:       burnKey,
		AlertType:      model.FinOpsAlertTypeBurn,
		ScopeType:      model.FinOpsScopeGroup,
		ScopeID:        1,
		State:          model.FinOpsStateActive,
		WindowStart:    &ws,
		WindowEnd:      &we,
		TriggeredAt:    triggeredAt,
		TriggerPayload: `{"kind":"cost_burn_rate"}`,
	}
	created, err := store.InsertFinOpsAlertState(ctx, st)
	if err != nil || !created {
		t.Fatalf("InsertFinOpsAlertState = %v, %v; want true, nil", created, err)
	}

	dup := &model.FinOpsAlertState{
		AlertKey:    burnKey,
		AlertType:   model.FinOpsAlertTypeBurn,
		ScopeType:   model.FinOpsScopeGroup,
		ScopeID:     1,
		State:       model.FinOpsStateActive,
		TriggeredAt: triggeredAt,
		UpdatedAt:   triggeredAt,
	}
	created, err = store.InsertFinOpsAlertState(ctx, dup)
	if err != nil || created {
		t.Fatalf("duplicate InsertFinOpsAlertState = %v, %v; want false, nil", created, err)
	}

	got, err := store.GetFinOpsAlertState(ctx, burnKey)
	if err != nil || got == nil {
		t.Fatalf("GetFinOpsAlertState = %+v, %v; want row", got, err)
	}
	if got.State != model.FinOpsStateActive {
		t.Fatalf("State = %q, want active", got.State)
	}
	if got.WindowStart == nil || !got.WindowStart.Equal(ws) {
		t.Fatalf("WindowStart = %v, want %v", got.WindowStart, ws)
	}

	// expect 不匹配时条件迁移失败且不改行。
	ok, err := store.UpdateFinOpsAlertStateIfState(ctx, burnKey, model.FinOpsStateResolved, map[string]any{
		"state":      model.FinOpsStateResolved,
		"updated_at": triggeredAt.Add(time.Minute),
	})
	if err != nil || ok {
		t.Fatalf("UpdateIfState(expect resolved) = %v, %v; want false, nil", ok, err)
	}
	got, err = store.GetFinOpsAlertState(ctx, burnKey)
	if err != nil || got == nil || got.State != model.FinOpsStateActive {
		t.Fatalf("state after failed CAS = %+v, %v; want active", got, err)
	}

	// expect 匹配时迁移成功。
	resolvedAt := triggeredAt.Add(time.Hour)
	ok, err = store.UpdateFinOpsAlertStateIfState(ctx, burnKey, model.FinOpsStateActive, map[string]any{
		"state":       model.FinOpsStateResolved,
		"resolved_at": resolvedAt,
	})
	if err != nil || !ok {
		t.Fatalf("UpdateIfState(expect active) = %v, %v; want true, nil", ok, err)
	}
	got, err = store.GetFinOpsAlertState(ctx, burnKey)
	if err != nil || got == nil {
		t.Fatalf("GetFinOpsAlertState(after CAS) = %+v, %v", got, err)
	}
	if got.State != model.FinOpsStateResolved || got.ResolvedAt == nil || !got.ResolvedAt.Equal(resolvedAt) {
		t.Fatalf("state after CAS = %+v, want resolved with resolved_at %v", got, resolvedAt)
	}

	// 同一状态行连续两次以 active 为 expect：第一次成功迁走，第二次失败（条件迁移只成功一次）。
	if err := store.UpdateFinOpsAlertState(ctx, burnKey, map[string]any{"state": model.FinOpsStateActive}); err != nil {
		t.Fatalf("UpdateFinOpsAlertState(reset active): %v", err)
	}
	first, err := store.UpdateFinOpsAlertStateIfState(ctx, burnKey, model.FinOpsStateActive, map[string]any{
		"state": model.FinOpsStateResolved,
	})
	if err != nil || !first {
		t.Fatalf("first UpdateIfState(expect active) = %v, %v; want true, nil", first, err)
	}
	second, err := store.UpdateFinOpsAlertStateIfState(ctx, burnKey, model.FinOpsStateActive, map[string]any{
		"state": model.FinOpsStateResolved,
	})
	if err != nil || second {
		t.Fatalf("second UpdateIfState(expect active) = %v, %v; want false, nil", second, err)
	}

	// 按类型列表只含匹配类型。
	spikeKey := "cost_spike:group:2"
	spike := &model.FinOpsAlertState{
		AlertKey:    spikeKey,
		AlertType:   model.FinOpsAlertTypeSpike,
		ScopeType:   model.FinOpsScopeGroup,
		ScopeID:     2,
		State:       model.FinOpsStateActive,
		TriggeredAt: triggeredAt,
		UpdatedAt:   triggeredAt,
	}
	if created, err := store.InsertFinOpsAlertState(ctx, spike); err != nil || !created {
		t.Fatalf("InsertFinOpsAlertState(spike) = %v, %v; want true, nil", created, err)
	}
	burnList, err := store.ListFinOpsAlertStates(ctx, model.FinOpsAlertTypeBurn)
	if err != nil {
		t.Fatalf("ListFinOpsAlertStates(burn): %v", err)
	}
	if len(burnList) != 1 || burnList[0].AlertKey != burnKey {
		t.Fatalf("burn states = %+v, want only %q", burnList, burnKey)
	}
	spikeList, err := store.ListFinOpsAlertStates(ctx, model.FinOpsAlertTypeSpike)
	if err != nil {
		t.Fatalf("ListFinOpsAlertStates(spike): %v", err)
	}
	if len(spikeList) != 1 || spikeList[0].AlertKey != spikeKey {
		t.Fatalf("spike states = %+v, want only %q", spikeList, spikeKey)
	}

	// 窗口删除：window_start 不匹配返回 false，匹配返回 true。
	ok, err = store.DeleteFinOpsAlertStateInWindow(ctx, burnKey, ws.Add(time.Hour))
	if err != nil || ok {
		t.Fatalf("DeleteFinOpsAlertStateInWindow(wrong) = %v, %v; want false, nil", ok, err)
	}
	if got, err := store.GetFinOpsAlertState(ctx, burnKey); err != nil || got == nil {
		t.Fatalf("state should remain after wrong window delete: %+v, %v", got, err)
	}
	ok, err = store.DeleteFinOpsAlertStateInWindow(ctx, burnKey, ws)
	if err != nil || !ok {
		t.Fatalf("DeleteFinOpsAlertStateInWindow(correct) = %v, %v; want true, nil", ok, err)
	}
	if got, err := store.GetFinOpsAlertState(ctx, burnKey); err != nil || got != nil {
		t.Fatalf("GetFinOpsAlertState(after window delete) = %+v, %v; want nil, nil", got, err)
	}

	// 无条件更新与按 key 删除。
	if err := store.UpdateFinOpsAlertState(ctx, spikeKey, map[string]any{"state": model.FinOpsStateResolved}); err != nil {
		t.Fatalf("UpdateFinOpsAlertState: %v", err)
	}
	if got, err := store.GetFinOpsAlertState(ctx, spikeKey); err != nil || got == nil || got.State != model.FinOpsStateResolved {
		t.Fatalf("spike state after UpdateFinOpsAlertState = %+v, %v; want resolved", got, err)
	}
	if err := store.DeleteFinOpsAlertState(ctx, spikeKey); err != nil {
		t.Fatalf("DeleteFinOpsAlertState: %v", err)
	}
	if got, err := store.GetFinOpsAlertState(ctx, spikeKey); err != nil || got != nil {
		t.Fatalf("GetFinOpsAlertState(after delete) = %+v, %v; want nil, nil", got, err)
	}
	// 删除不存在的行不报错。
	if err := store.DeleteFinOpsAlertState(ctx, spikeKey); err != nil {
		t.Fatalf("DeleteFinOpsAlertState(missing): %v", err)
	}
}

// 用量成本聚合：按用户/分组 SUM，[from,to) 半开区间，quotaOnly 过滤，键 0 也返回。
func TestAggregateUsageCost(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	seed := []*model.LLMUsageLog{
		// from 起点含：配额内 100。
		{UserID: 7, GroupID: 3, CostPlatformNanos: 100, CreatedAt: from},
		// 区间内、配额不计：200（quotaOnly=false 才计入）。
		{UserID: 7, GroupID: 3, CostPlatformNanos: 200, CreatedAt: from.Add(time.Hour)},
		// 区间内、分组 0：配额内 50（键 0 也要返回）。
		{UserID: 8, GroupID: 0, CostPlatformNanos: 50, CreatedAt: from.Add(2 * time.Hour)},
		// to 终点不含：70 不计入。
		{UserID: 9, GroupID: 9, CostPlatformNanos: 70, CreatedAt: to},
	}
	for i, entry := range seed {
		entry.SetCountTowardQuota(i != 1)
		if err := store.InsertUsageLog(ctx, entry); err != nil {
			t.Fatalf("InsertUsageLog(%d): %v", i, err)
		}
	}

	byUserQuota, err := store.AggregateUsageCostByUser(ctx, from, to, true)
	if err != nil {
		t.Fatalf("AggregateUsageCostByUser(quotaOnly): %v", err)
	}
	assertCostMap(t, "ByUser quotaOnly=true", byUserQuota, map[uint]int64{7: 100, 8: 50})

	byUserAll, err := store.AggregateUsageCostByUser(ctx, from, to, false)
	if err != nil {
		t.Fatalf("AggregateUsageCostByUser(all): %v", err)
	}
	assertCostMap(t, "ByUser quotaOnly=false", byUserAll, map[uint]int64{7: 300, 8: 50})

	byGroupQuota, err := store.AggregateUsageCostByGroup(ctx, from, to, true)
	if err != nil {
		t.Fatalf("AggregateUsageCostByGroup(quotaOnly): %v", err)
	}
	assertCostMap(t, "ByGroup quotaOnly=true", byGroupQuota, map[uint]int64{3: 100, 0: 50})

	byGroupAll, err := store.AggregateUsageCostByGroup(ctx, from, to, false)
	if err != nil {
		t.Fatalf("AggregateUsageCostByGroup(all): %v", err)
	}
	assertCostMap(t, "ByGroup quotaOnly=false", byGroupAll, map[uint]int64{3: 300, 0: 50})

	// 无数据的窗口返回空 map 而非报错。
	empty, err := store.AggregateUsageCostByUser(ctx, to.Add(time.Hour), to.Add(2*time.Hour), true)
	if err != nil {
		t.Fatalf("AggregateUsageCostByUser(empty): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty window = %v, want empty map", empty)
	}
}

// assertCostMap 断言聚合结果与期望完全相等。
func assertCostMap(t *testing.T, label string, got, want map[uint]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for k, w := range want {
		if got[k] != w {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}
