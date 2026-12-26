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

package proxy

// 本文件钉住 fallback 的 down 候选解析会收到入口的 IngressKind（而不是写死 KindChat）：
// down 候选的候选集按该 kind 过滤，所以决策入口下只认决策协议候选、chat 入口下不认。

import (
	"context"
	"path/filepath"
	"testing"

	"aigate/internal/accounting"
	"aigate/internal/model"
)

func newFallbackKindStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "fallback-kind.db"))
	if err != nil {
		t.Fatalf("open fallback kind store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate fallback kind store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestResolveFallbacksThreadsIngressKind：同一个 down 候选（唯一候选是决策协议模型），
// KindDecision 能解析出来、KindChat 被 candidatesForKind 过滤成不可解析（候选集为空 → 跳过）。
func TestResolveFallbacksThreadsIngressKind(t *testing.T) {
	store := newFallbackKindStore(t)
	ctx := context.Background()

	decider := &model.AIModel{
		Provider: "mock-provider", ModelID: "decider-up", ModelName: "decider-up",
		URL: "http://127.0.0.1:1/v1", Protocols: []string{model.ModelTypeDecisions},
		QuotaDay: -1, Enabled: true,
	}
	if err := store.CreateProviderModel(ctx, decider); err != nil {
		t.Fatalf("create decision model: %v", err)
	}
	down := &model.AIModel{Name: "down-kind", Enabled: true, RoutingStrategy: "simple-shuffle", RoutingStrategyArgs: "{}"}
	if err := store.CreateServiceModel(ctx, down); err != nil {
		t.Fatalf("create down model: %v", err)
	}
	if err := store.CreateAIModelTarget(ctx, &model.AIModelTarget{
		RouterID: down.ID, UpstreamID: decider.ID, Enabled: true,
	}); err != nil {
		t.Fatalf("create target: %v", err)
	}
	key := &model.APIKey{Name: "fallback-kind-key", UserID: 1, Enabled: true}
	if err := store.CreateAPIKeyWithServiceModels(ctx, key, nil); err != nil {
		t.Fatalf("create api key: %v", err)
	}

	h := &Handler{store: store, usage: accounting.NewRecorder(store, nil)}
	primary := &model.Resolved{
		ProviderModelID: 999, ModelID: "primary", ModelType: model.ModelTypeOpenAI,
		ServiceModelID: down.ID + 100, ServiceModelName: "outer-svc",
		Candidates: []model.Candidate{
			{ProviderModelID: 999, ModelID: "primary", Protocols: []string{model.ModelTypeOpenAI}},
			{ProviderModelID: down.ID, DownstreamID: down.ID, IsDownstream: true},
		},
	}
	body := map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}}

	chat, err := h.resolveFallbacks(ctx, key, primary, body, KindChat, "")
	if err != nil {
		t.Fatalf("resolveFallbacks(KindChat): %v", err)
	}
	if len(chat) != 0 {
		t.Fatalf("KindChat fallbacks = %+v, want none (decision-protocol candidate filtered out)", chat)
	}
	decision, err := h.resolveFallbacks(ctx, key, primary, body, KindDecision, "")
	if err != nil {
		t.Fatalf("resolveFallbacks(KindDecision): %v", err)
	}
	if len(decision) != 1 || decision[0].ModelID != "decider-up" {
		t.Fatalf("KindDecision fallbacks = %+v, want the decision model resolved through the down candidate", decision)
	}
}

// TestResolveFallbacksThreadsImageKind：同一个 down 候选（唯一候选是生图协议模型），
// KindImage 能经 down 候选解析到生图上游、KindChat 被 candidatesForKind 过滤成不可解析。
func TestResolveFallbacksThreadsImageKind(t *testing.T) {
	store := newFallbackKindStore(t)
	ctx := context.Background()

	imageUp := &model.AIModel{
		Provider: "mock-provider", ModelID: "image-up", ModelName: "image-up",
		URL: "http://127.0.0.1:1/v1", Protocols: []string{model.ModelTypeImages},
		QuotaDay: -1, Enabled: true,
	}
	if err := store.CreateProviderModel(ctx, imageUp); err != nil {
		t.Fatalf("create image model: %v", err)
	}
	down := &model.AIModel{Name: "down-image", Enabled: true, RoutingStrategy: "simple-shuffle", RoutingStrategyArgs: "{}"}
	if err := store.CreateServiceModel(ctx, down); err != nil {
		t.Fatalf("create down model: %v", err)
	}
	if err := store.CreateAIModelTarget(ctx, &model.AIModelTarget{
		RouterID: down.ID, UpstreamID: imageUp.ID, Enabled: true,
	}); err != nil {
		t.Fatalf("create target: %v", err)
	}
	key := &model.APIKey{Name: "fallback-image-key", UserID: 1, Enabled: true}
	if err := store.CreateAPIKeyWithServiceModels(ctx, key, nil); err != nil {
		t.Fatalf("create api key: %v", err)
	}

	h := &Handler{store: store, usage: accounting.NewRecorder(store, nil)}
	primary := &model.Resolved{
		ProviderModelID: 999, ModelID: "primary", ModelType: model.ModelTypeImages,
		ServiceModelID: down.ID + 100, ServiceModelName: "outer-image",
		Candidates: []model.Candidate{
			{ProviderModelID: 999, ModelID: "primary", Protocols: []string{model.ModelTypeImages}},
			{ProviderModelID: down.ID, DownstreamID: down.ID, IsDownstream: true},
		},
	}
	body := map[string]any{"prompt": "a cat"}

	chat, err := h.resolveFallbacks(ctx, key, primary, body, KindChat, "")
	if err != nil {
		t.Fatalf("resolveFallbacks(KindChat): %v", err)
	}
	if len(chat) != 0 {
		t.Fatalf("KindChat fallbacks = %+v, want none (image-protocol candidate filtered out)", chat)
	}
	image, err := h.resolveFallbacks(ctx, key, primary, body, KindImage, "")
	if err != nil {
		t.Fatalf("resolveFallbacks(KindImage): %v", err)
	}
	if len(image) != 1 || image[0].ModelID != "image-up" {
		t.Fatalf("KindImage fallbacks = %+v, want the image model resolved through the down candidate", image)
	}
}
