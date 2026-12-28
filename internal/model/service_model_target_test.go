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
	"errors"
	"testing"

	"aigate/internal/model"
)

// matchTargetsFixture 是候选选择语义测试的共享夹具：一个下游模型与一个带用户/分组的密钥。
type matchTargetsFixture struct {
	store *model.Store
	svc   *model.AIModel
	key   *model.APIKey
}

func newMatchTargetsFixture(t *testing.T) matchTargetsFixture {
	t.Helper()
	store := newTestStore(t)
	svc := &model.AIModel{Name: "routed", Enabled: true}
	if err := store.CreateServiceModel(testCtx(), svc); err != nil {
		t.Fatalf("create service model: %v", err)
	}
	key, _ := newAPIKey(t, 11)
	key.GroupID = 22
	if err := store.CreateAPIKeyWithServiceModels(testCtx(), key, nil); err != nil {
		t.Fatalf("create api key: %v", err)
	}
	return matchTargetsFixture{store: store, svc: svc, key: key}
}

// mustCreateRouteServiceModel 在同一 store 内再造一个下游模型，用于隔离第二个场景。
func mustCreateRouteServiceModel(t *testing.T, store *model.Store, name string) *model.AIModel {
	t.Helper()
	svc := &model.AIModel{Name: name, Enabled: true}
	if err := store.CreateServiceModel(testCtx(), svc); err != nil {
		t.Fatalf("create service model %q: %v", name, err)
	}
	return svc
}

// mustCreateRouteUpstream 入库一个上游模型；mutate 用于覆盖计价、能力声明等字段。
func mustCreateRouteUpstream(
	t *testing.T,
	store *model.Store,
	modelID string,
	mutate func(*model.AIModel),
) *model.AIModel {
	t.Helper()
	m := newTestProviderModel(modelID)
	if mutate != nil {
		mutate(m)
	}
	if err := store.CreateProviderModel(testCtx(), m); err != nil {
		t.Fatalf("create upstream %q: %v", modelID, err)
	}
	return m
}

// mustDisableRouteUpstream 停用上游模型（ProviderModel.Enabled 带 default 标签，创建时写不进 false）。
func mustDisableRouteUpstream(t *testing.T, store *model.Store, id uint) {
	t.Helper()
	if _, err := store.UpdateProviderModel(testCtx(), id, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable upstream %d: %v", id, err)
	}
}

// mustCreateRouteTarget 入库一条关联边。
func mustCreateRouteTarget(
	t *testing.T,
	store *model.Store,
	svcID, upstreamID uint,
	priority int,
	enabled bool,
) *model.AIModelTarget {
	t.Helper()
	target := &model.AIModelTarget{
		RouterID: svcID, UpstreamID: upstreamID,
		Priority: priority, Enabled: enabled,
	}
	if err := store.CreateAIModelTarget(testCtx(), target); err != nil {
		t.Fatalf("create target: %v", err)
	}
	return target
}

// candidateIDs 提取候选的上游 ID 顺序，便于断言定序。
func candidateIDs(got []model.Candidate) []uint {
	out := make([]uint, 0, len(got))
	for _, c := range got {
		out = append(out, c.ProviderModelID)
	}
	return out
}

// TestMatchTargetsReturnsAllEnabledEdges 同一路由下返回全部启用边，按 priority 升序；
// 上游名称不参与候选筛选。
func TestMatchTargetsReturnsAllEnabledEdges(t *testing.T) {
	f := newMatchTargetsFixture(t)
	otherUp := mustCreateRouteUpstream(t, f.store, "other-up", nil)
	keyUp := mustCreateRouteUpstream(t, f.store, "key-up", nil)
	mustCreateRouteTarget(t, f.store, f.svc.ID, keyUp.ID, 9, true)
	mustCreateRouteTarget(t, f.store, f.svc.ID, otherUp.ID, 1, true)

	got, err := f.store.MatchTargets(testCtx(), f.svc.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	want := []uint{otherUp.ID, keyUp.ID}
	ids := candidateIDs(got)
	if len(ids) != len(want) {
		t.Fatalf("got %d candidates %v, want %v", len(ids), ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("candidate order = %v, want %v", ids, want)
			break
		}
	}
}

// TestMatchTargetsFiltersDisabledTarget 停用的边不进候选，两条启用边按 priority 升序全部返回；
// 只有停用边的路由返回 ErrNoUsableTarget。
func TestMatchTargetsFiltersDisabledTarget(t *testing.T) {
	f := newMatchTargetsFixture(t)
	disabledUp := mustCreateRouteUpstream(t, f.store, "disabled-target-up", nil)
	keyUp := mustCreateRouteUpstream(t, f.store, "key-up", nil)
	otherUp := mustCreateRouteUpstream(t, f.store, "other-up", nil)
	// 同路由一条停用边、两条启用边。
	mustCreateRouteTarget(t, f.store, f.svc.ID, disabledUp.ID, 1, false)
	mustCreateRouteTarget(t, f.store, f.svc.ID, keyUp.ID, 3, true)
	mustCreateRouteTarget(t, f.store, f.svc.ID, otherUp.ID, 2, true)

	got, err := f.store.MatchTargets(testCtx(), f.svc.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	want := []uint{otherUp.ID, keyUp.ID}
	ids := candidateIDs(got)
	if len(ids) != len(want) {
		t.Fatalf("got candidates %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("candidate order = %v, want %v", ids, want)
		}
	}

	// 只有停用边的路由返回 ErrNoUsableTarget。
	other := mustCreateRouteServiceModel(t, f.store, "disabled-only")
	mustCreateRouteTarget(t, f.store, other.ID, disabledUp.ID, 1, false)
	got, err = f.store.MatchTargets(testCtx(), other.ID)
	if !errors.Is(err, model.ErrNoUsableTarget) {
		t.Fatalf("disabled-only route: err = %v, want ErrNoUsableTarget", err)
	}
	if len(got) != 0 {
		t.Errorf("disabled-only route got candidates %v, want none", candidateIDs(got))
	}
}

// TestMatchTargetsStableOrder 按 (priority, provider_model_id) 稳定定序。
func TestMatchTargetsStableOrder(t *testing.T) {
	f := newMatchTargetsFixture(t)
	first := mustCreateRouteUpstream(t, f.store, "up-1", nil)
	second := mustCreateRouteUpstream(t, f.store, "up-2", nil)
	third := mustCreateRouteUpstream(t, f.store, "up-3", nil)
	// 插入顺序与期望顺序相反；两条边同 priority，按上游 ID 升序打破并列。
	mustCreateRouteTarget(t, f.store, f.svc.ID, second.ID, 5, true)
	mustCreateRouteTarget(t, f.store, f.svc.ID, third.ID, 1, true)
	mustCreateRouteTarget(t, f.store, f.svc.ID, first.ID, 5, true)

	got, err := f.store.MatchTargets(testCtx(), f.svc.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	want := []uint{third.ID, first.ID, second.ID}
	ids := candidateIDs(got)
	if len(ids) != len(want) {
		t.Fatalf("order = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("order = %v, want %v", ids, want)
		}
	}
}

// TestAIModelTargetRejectsSelfReference 校验候选边不能指向自身：
// 创建与更新都必须返回参数错误且不落库。
func TestAIModelTargetRejectsSelfReference(t *testing.T) {
	f := newMatchTargetsFixture(t)
	self := &model.AIModelTarget{
		RouterID: f.svc.ID, UpstreamID: f.svc.ID,
		Enabled: true,
	}
	err := f.store.CreateAIModelTarget(testCtx(), self)
	if err == nil {
		t.Fatal("CreateAIModelTarget with self reference succeeded, want validation error")
	}
	if !model.IsValidationError(err) {
		t.Fatalf("err = %v, want validation error", err)
	}
	if self.ID != 0 {
		t.Errorf("self target ID = %d, want 0 (not persisted)", self.ID)
	}

	up := mustCreateRouteUpstream(t, f.store, "target-up", nil)
	edge := mustCreateRouteTarget(t, f.store, f.svc.ID, up.ID, 0, true)
	_, err = f.store.UpdateAIModelTarget(testCtx(), edge.ID, map[string]any{"upstream_id": f.svc.ID})
	if err == nil {
		t.Fatal("UpdateAIModelTarget to self succeeded, want validation error")
	}
	if !model.IsValidationError(err) {
		t.Fatalf("update err = %v, want validation error", err)
	}
	got, lerr := f.store.GetAIModelTarget(testCtx(), edge.ID)
	if lerr != nil {
		t.Fatalf("GetAIModelTarget: %v", lerr)
	}
	if got.UpstreamID != up.ID {
		t.Fatalf("upstream_id = %d, want unchanged %d", got.UpstreamID, up.ID)
	}
}

// TestMatchTargetsJoinsUpstreamFields 候选必须带上游字段与边上的顺序元数据。
func TestMatchTargetsJoinsUpstreamFields(t *testing.T) {
	f := newMatchTargetsFixture(t)
	up := mustCreateRouteUpstream(t, f.store, "gpt-4o", func(m *model.AIModel) {
		m.ModelName = "GPT-4o"
		m.Provider = "openai"
		m.Protocols = []string{model.ModelTypeAnthropic}
		m.Currency = "USD"
		m.ContextWindow = 128000
	})
	mustCreateRouteTarget(t, f.store, f.svc.ID, up.ID, 3, true)

	got, err := f.store.MatchTargets(testCtx(), f.svc.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d candidates, want 1", len(got))
	}
	c := got[0]
	switch {
	case c.ProviderModelID != up.ID:
		t.Errorf("provider_model_id = %d, want %d", c.ProviderModelID, up.ID)
	case c.ModelID != "gpt-4o" || c.ModelName != "GPT-4o" || c.Provider != "openai":
		t.Errorf("upstream names = %q/%q/%q", c.ModelID, c.ModelName, c.Provider)
	case len(c.Protocols) != 1 || c.Protocols[0] != model.ModelTypeAnthropic || c.Currency != "USD":
		t.Errorf("protocols = %v, currency = %q", c.Protocols, c.Currency)
	case c.ContextWindow != 128000:
		t.Errorf("context_window = %d, want 128000", c.ContextWindow)
	case c.Priority != 3:
		t.Errorf("priority = %d, want 3", c.Priority)
	}
}

// TestAIModelTargetRequiresDownRouter 校验 router_id 必须指向一条 down 行：
// 用 up 行当 router 创建关联边必须在创建前被拒绝（invalid input），不落库。
func TestAIModelTargetRequiresDownRouter(t *testing.T) {
	f := newMatchTargetsFixture(t)
	up := mustCreateRouteUpstream(t, f.store, "up-as-router", nil)
	upstream := mustCreateRouteUpstream(t, f.store, "up-as-upstream", nil)

	target := &model.AIModelTarget{
		RouterID: up.ID, UpstreamID: upstream.ID,
		Enabled: true,
	}
	err := f.store.CreateAIModelTarget(testCtx(), target)
	if err == nil {
		t.Fatalf("CreateAIModelTarget with up router succeeded, want error")
	}
	if !model.IsValidationError(err) {
		t.Fatalf("err = %v, want validation error", err)
	}
	if target.ID != 0 {
		t.Errorf("target ID = %d, want 0 (must not be persisted)", target.ID)
	}
	if got, lerr := f.store.ListAIModelTargets(testCtx(), up.ID); lerr != nil {
		t.Fatalf("ListAIModelTargets: %v", lerr)
	} else if len(got) != 0 {
		t.Errorf("targets for up router = %d, want 0", len(got))
	}

	// down 行当 router 正常通过，边指向 up 行。
	edge := &model.AIModelTarget{
		RouterID: f.svc.ID, UpstreamID: upstream.ID,
		Enabled: true,
	}
	if err := f.store.CreateAIModelTarget(testCtx(), edge); err != nil {
		t.Fatalf("CreateAIModelTarget with down router: %v", err)
	}
	if edge.ID == 0 {
		t.Errorf("target ID = 0, want persisted")
	}
}

// TestAIModelTargetRejectsUnknownRouterAndUpstream 校验 router 与 upstream 都必须指向
// 存在的 ai_model 行：不存在或种类不对都在同一事务内被拒绝为参数错误，不落库。
func TestAIModelTargetRejectsUnknownRouterAndUpstream(t *testing.T) {
	f := newMatchTargetsFixture(t)
	up := mustCreateRouteUpstream(t, f.store, "existing-up", nil)

	// router 不存在。
	unknownRouter := &model.AIModelTarget{RouterID: 999999, UpstreamID: up.ID, Enabled: true}
	if err := f.store.CreateAIModelTarget(testCtx(), unknownRouter); err == nil {
		t.Fatal("CreateAIModelTarget with unknown router succeeded, want error")
	} else if !model.IsValidationError(err) {
		t.Fatalf("unknown router err = %v, want validation error", err)
	}
	if unknownRouter.ID != 0 {
		t.Errorf("unknown-router target ID = %d, want 0", unknownRouter.ID)
	}

	// upstream 不存在。
	unknownUpstream := &model.AIModelTarget{RouterID: f.svc.ID, UpstreamID: 999999, Enabled: true}
	if err := f.store.CreateAIModelTarget(testCtx(), unknownUpstream); err == nil {
		t.Fatal("CreateAIModelTarget with unknown upstream succeeded, want error")
	} else if !model.IsValidationError(err) {
		t.Fatalf("unknown upstream err = %v, want validation error", err)
	}
	if unknownUpstream.ID != 0 {
		t.Errorf("unknown-upstream target ID = %d, want 0", unknownUpstream.ID)
	}
	if got, err := f.store.ListAIModelTargets(testCtx(), f.svc.ID); err != nil {
		t.Fatalf("ListAIModelTargets: %v", err)
	} else if len(got) != 0 {
		t.Errorf("targets for down router = %+v, want none persisted", got)
	}
}

// TestMatchTargetsJoinsAIModel 候选边指向 up 行与 down 行时都能取到候选：
// up 行的 ModelType 是协议值、IsDownstream=false；down 行 ModelType 为空串、
// IsDownstream=true 且 DownstreamID 为该行 ID（递归解析据此区分）。
func TestMatchTargetsJoinsAIModel(t *testing.T) {
	f := newMatchTargetsFixture(t)
	up := mustCreateRouteUpstream(t, f.store, "gpt-4o", func(m *model.AIModel) {
		m.Protocols = []string{model.ModelTypeAnthropic}
	})
	down := mustCreateRouteServiceModel(t, f.store, "nested-downstream")

	// 一条边指向 up 行，一条边指向 down 行；priority 决定顺序。
	mustCreateRouteTarget(t, f.store, f.svc.ID, up.ID, 1, true)
	mustCreateRouteTarget(t, f.store, f.svc.ID, down.ID, 2, true)

	got, err := f.store.MatchTargets(testCtx(), f.svc.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d candidates, want 2", len(got))
	}
	upCand, downCand := got[0], got[1]
	switch {
	case upCand.ProviderModelID != up.ID || upCand.IsDownstream || upCand.DownstreamID != 0:
		t.Errorf("up candidate = %+v, want upstream %d / not downstream", upCand, up.ID)
	case len(upCand.Protocols) != 1 || upCand.Protocols[0] != model.ModelTypeAnthropic:
		t.Errorf("up candidate protocols = %v, want protocol %q", upCand.Protocols, model.ModelTypeAnthropic)
	case downCand.ProviderModelID != down.ID || !downCand.IsDownstream || downCand.DownstreamID != down.ID:
		t.Errorf("down candidate = %+v, want downstream %d", downCand, down.ID)
	case len(downCand.Protocols) != 0:
		t.Errorf("down candidate protocols = %v, want empty", downCand.Protocols)
	}
}

func TestSyncAIModelTargetsAlignsOrderAndDropsStale(t *testing.T) {
	store := newTestStore(t)
	svc := mustCreateRouteServiceModel(t, store, "sync-route")
	a := mustCreateRouteUpstream(t, store, "sync-a", nil)
	b := mustCreateRouteUpstream(t, store, "sync-b", nil)
	c := mustCreateRouteUpstream(t, store, "sync-c", nil)

	if err := store.SyncAIModelTargets(testCtx(), svc.ID, []uint{b.ID, a.ID}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	rows, err := store.ListAIModelTargets(testCtx(), svc.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 2 || rows[0].UpstreamID != b.ID || rows[1].UpstreamID != a.ID {
		t.Fatalf("rows = %+v, want order [%d %d]", rows, b.ID, a.ID)
	}
	if rows[0].Priority != 0 || rows[1].Priority != 1 || !rows[0].Enabled || !rows[1].Enabled ||
		rows[0].AutoCreated || rows[1].AutoCreated || rows[0].Tier != "" {
		t.Fatalf("edge fields = %+v, want priority 0/1 enabled manual edges", rows)
	}
	keptID := rows[1].ID
	removedID := rows[0].ID

	if err := store.SyncAIModelTargets(testCtx(), svc.ID, []uint{c.ID, a.ID}); err != nil {
		t.Fatalf("resync: %v", err)
	}
	rows, err = store.ListAIModelTargets(testCtx(), svc.ID)
	if err != nil {
		t.Fatalf("list after resync: %v", err)
	}
	if len(rows) != 2 || rows[0].UpstreamID != c.ID || rows[1].UpstreamID != a.ID || rows[1].ID != keptID {
		t.Fatalf("rows after resync = %+v, want [%d %d] keeping edge id %d", rows, c.ID, a.ID, keptID)
	}

	// 调换保留边的顺序：原地更新 priority，不新建行。
	if err := store.SyncAIModelTargets(testCtx(), svc.ID, []uint{a.ID, c.ID}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	rows, err = store.ListAIModelTargets(testCtx(), svc.ID)
	if err != nil {
		t.Fatalf("list after reorder: %v", err)
	}
	if len(rows) != 2 || rows[0].UpstreamID != a.ID || rows[0].Priority != 0 || rows[0].ID != keptID ||
		rows[1].UpstreamID != c.ID || rows[1].Priority != 1 {
		t.Fatalf("rows after reorder = %+v, want [%d(priority 0, id %d) %d(priority 1)]", rows, a.ID, keptID, c.ID)
	}

	// 被移除的边只做软删：普通查询不可见，Unscoped 仍能看到物理行。
	var all []model.AIModelTarget
	if err := store.UnscopedDB().Where("router_id = ?", svc.ID).Order("id ASC").Find(&all).Error; err != nil {
		t.Fatalf("unscoped list targets: %v", err)
	}
	foundRemoved := false
	for _, row := range all {
		if row.ID == removedID {
			foundRemoved = true
			if !row.DeletedAt.Valid {
				t.Fatalf("removed edge %d = %+v, want soft-deleted row", removedID, row)
			}
		}
	}
	if !foundRemoved {
		t.Fatalf("removed edge %d not found in unscoped rows %+v", removedID, all)
	}
}

func TestSyncAIModelTargetsDoesNotCascadeDeleteAutoServiceModel(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	rows := []model.AIModel{{
		Provider: "syncp", ModelID: "syncm", ModelName: "Sync M", URL: "https://upstream.test/v1",
		CredentialID: 1, Protocols: []string{model.ModelTypeOpenAI}, QuotaDay: -1, Enabled: true,
	}}
	if err := store.CreateProviderModelGroup(ctx, rows, nil); err != nil {
		t.Fatalf("create provider model group: %v", err)
	}
	svc, err := store.GetServiceModelByNameKey(ctx, "syncp-syncm")
	if err != nil {
		t.Fatalf("get auto service model: %v", err)
	}
	before, err := store.ListAIModelTargets(ctx, svc.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("auto edges = %+v err=%v, want 1", before, err)
	}

	if err := store.SyncAIModelTargets(ctx, svc.ID, []uint{}); err != nil {
		t.Fatalf("sync empty: %v", err)
	}
	if after, err := store.ListAIModelTargets(ctx, svc.ID); err != nil || len(after) != 0 {
		t.Fatalf("edges after sync = %+v err=%v, want none", after, err)
	}
	// 同步直接软删边，自动下游路由实例不应被级联删除。
	if _, err := store.GetServiceModel(ctx, svc.ID); err != nil {
		t.Fatalf("auto service model should remain: %v", err)
	}
	var all []model.AIModelTarget
	if err := store.UnscopedDB().Where("router_id = ?", svc.ID).Find(&all).Error; err != nil {
		t.Fatalf("unscoped edges: %v", err)
	}
	if len(all) != 1 || !all[0].DeletedAt.Valid {
		t.Fatalf("unscoped edges = %+v, want one soft-deleted row", all)
	}
}

func TestSyncAIModelTargetsRejectsInvalidTargets(t *testing.T) {
	store := newTestStore(t)
	svc := mustCreateRouteServiceModel(t, store, "sync-bad")
	// 未知上游、路由自身都应报错
	if err := store.SyncAIModelTargets(testCtx(), svc.ID, []uint{999999}); err == nil {
		t.Fatal("unknown upstream: want error")
	}
	if err := store.SyncAIModelTargets(testCtx(), svc.ID, []uint{svc.ID}); err == nil {
		t.Fatal("self target: want error")
	}
}
