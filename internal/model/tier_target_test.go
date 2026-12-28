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

package model

// 白盒单测：候选边的 tier 标签透传到 MatchTargets 返回的候选。
//
// tier 是路由候选的层级标签（如 simple/complex），由匹配阶段按边上的标签分组；
// 因此数据层必须保证 ai_model_targets.tier 原样落库并原样出现在 Candidate.Tier 上。

import (
	"context"
	"testing"
	"time"
)

// newTierUpstream 入库一个上游模型并返回其 ID。
func newTierUpstream(t *testing.T, store *Store, modelID string) uint {
	t.Helper()
	now := time.Now()
	m := &AIModel{
		ModelType: AIModelKindUp, Provider: "p", ModelID: modelID, ModelName: modelID,
		URL: "https://upstream.test/v1", Enabled: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreateProviderModel(context.Background(), m); err != nil {
		t.Fatalf("create upstream %q: %v", modelID, err)
	}
	return m.ID
}

func TestMatchTargetsCarriesTier(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	router := &AIModel{Name: "routed", Enabled: true}
	if err := store.CreateServiceModel(ctx, router); err != nil {
		t.Fatalf("create service model: %v", err)
	}

	simpleUp := newTierUpstream(t, store, "simple-up")
	complexUp := newTierUpstream(t, store, "complex-up")

	simpleEdge := &AIModelTarget{
		RouterID: router.ID, UpstreamID: simpleUp, Priority: 1, Enabled: true,
		Tier: "simple",
	}
	if err := store.CreateAIModelTarget(ctx, simpleEdge); err != nil {
		t.Fatalf("create simple edge: %v", err)
	}
	complexEdge := &AIModelTarget{
		RouterID: router.ID, UpstreamID: complexUp, Priority: 2, Enabled: true,
		Tier: "complex",
	}
	if err := store.CreateAIModelTarget(ctx, complexEdge); err != nil {
		t.Fatalf("create complex edge: %v", err)
	}

	got, err := store.MatchTargets(ctx, router.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(candidates) = %d, want 2", len(got))
	}
	if got[0].ProviderModelID != simpleUp || got[0].Priority != 1 || got[0].Tier != "simple" {
		t.Errorf("got[0] = %+v, want provider=%d priority=1 tier=simple", got[0], simpleUp)
	}
	if got[1].ProviderModelID != complexUp || got[1].Priority != 2 || got[1].Tier != "complex" {
		t.Errorf("got[1] = %+v, want provider=%d priority=2 tier=complex", got[1], complexUp)
	}
}

func TestMatchTargetsDefaultTierIsEmpty(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	router := &AIModel{Name: "routed-default", Enabled: true}
	if err := store.CreateServiceModel(ctx, router); err != nil {
		t.Fatalf("create service model: %v", err)
	}
	up := newTierUpstream(t, store, "default-tier-up")
	edge := &AIModelTarget{RouterID: router.ID, UpstreamID: up, Priority: 1, Enabled: true}
	if err := store.CreateAIModelTarget(ctx, edge); err != nil {
		t.Fatalf("create edge: %v", err)
	}

	got, err := store.MatchTargets(ctx, router.ID)
	if err != nil {
		t.Fatalf("MatchTargets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(got))
	}
	if got[0].Tier != "" {
		t.Errorf("got[0].Tier = %q, want empty string", got[0].Tier)
	}
}
