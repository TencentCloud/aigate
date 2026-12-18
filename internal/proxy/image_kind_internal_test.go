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

// 本文件钉住生图入口的 IngressKind 四分类：候选过滤与预览推断按协议族互斥，
// 生图请求复用决策策略的既有 non-chat 短路，fallback 链沿用同族过滤。

import (
	"context"
	"reflect"
	"testing"

	"aigate/internal/model"
)

// TestCandidatesForKind_ImageOnly：生图协议候选只在生图入口出现；
// down 候选仍只在 chat 入口保留（既有语义，不随新增族改变）。
func TestCandidatesForKind_ImageOnly(t *testing.T) {
	pool := []model.Candidate{
		{ProviderModelID: 1, ModelID: "chat-up", ModelType: model.ModelTypeOpenAI},
		{ProviderModelID: 2, ModelID: "decider", ModelType: model.ModelTypeDecisions},
		{ProviderModelID: 3, ModelID: "embed-up", ModelType: model.ModelTypeEmbeddings},
		{ProviderModelID: 4, ModelID: "image-up", ModelType: model.ModelTypeImages},
		{ProviderModelID: 5, DownstreamID: 5, IsDownstream: true},
	}
	cases := []struct {
		name string
		kind IngressKind
		want []uint
	}{
		{"chat", KindChat, []uint{1, 5}},
		{"decision", KindDecision, []uint{2}},
		{"embedding", KindEmbedding, []uint{3}},
		{"image", KindImage, []uint{4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidateIDs(candidatesForKind(pool, tc.kind)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("candidatesForKind(kind=%v) ids = %v, want %v", tc.kind, got, tc.want)
			}
		})
	}
}

// TestCandidatesKind_ImagePool：预览契约没有 kind 参数，全生图候选池要推断成生图入口。
func TestCandidatesKind_ImagePool(t *testing.T) {
	pool := []model.Candidate{
		{ProviderModelID: 1, ModelID: "image-a", ModelType: model.ModelTypeImages},
		{ProviderModelID: 2, ModelID: "image-b", ModelType: model.ModelTypeImages},
	}
	if got := candidatesKind(pool); got != KindImage {
		t.Fatalf("candidatesKind(image pool) = %v, want KindImage", got)
	}
	if got := candidatesForKind(pool, candidatesKind(pool)); !reflect.DeepEqual(candidateIDs(got), []uint{1, 2}) {
		t.Fatalf("Preview 口径下候选 = %v, want the two image candidates", got)
	}
}

// TestCandidatesKind_MixedPool：混合池（含其它族或 down 行）本期不承诺，仍按 chat 入口。
func TestCandidatesKind_MixedPool(t *testing.T) {
	cases := []struct {
		name string
		pool []model.Candidate
	}{
		{"image plus chat", []model.Candidate{
			{ProviderModelID: 1, ModelType: model.ModelTypeImages},
			{ProviderModelID: 2, ModelType: model.ModelTypeOpenAI},
		}},
		{"image plus downstream", []model.Candidate{
			{ProviderModelID: 1, ModelType: model.ModelTypeImages},
			{ProviderModelID: 2, DownstreamID: 2, IsDownstream: true},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidatesKind(tc.pool); got != KindChat {
				t.Fatalf("candidatesKind(%s) = %v, want KindChat", tc.name, got)
			}
		})
	}
}

// TestImageStrategy_NoDecisionCall：生图请求没有 messages，复用策略里既有的
// LastUser == "" && MessageCount == 0 短路，不调用决策模型。
func TestImageStrategy_NoDecisionCall(t *testing.T) {
	decider := &panickingDecider{}
	cands := []model.Candidate{
		{ProviderModelID: 1, ModelID: "image-a", ModelType: model.ModelTypeImages},
		{ProviderModelID: 2, ModelID: "image-b", ModelType: model.ModelTypeImages},
	}
	in := RouteInput{
		Candidates: cands,
		Request:    requestShape(map[string]any{"prompt": "a cat"}),
		Now:        autoNow(),
	}
	got, err := decisionStrategy{}.Select(context.Background(), []byte(`{}`), in, StrategyDeps{Decide: decider})
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if decider.called {
		t.Fatal("decision model was called for an image request")
	}
	if got.ProviderModelID != 1 || got.Cause != "non-chat request" {
		t.Fatalf("result = %+v, want provider_model_id=1 cause=non-chat request", got)
	}
}

// TestBuildFallbackChainKeepsImageFamily：确认 resilience.go 的同族过滤对生图协议
// 同样成立（生图候选保留、chat 候选记为协议族不匹配），无需改动其逻辑。
func TestBuildFallbackChainKeepsImageFamily(t *testing.T) {
	primary := &model.Resolved{ProviderModelID: 1, ModelType: model.ModelTypeImages}
	sameFamily := &model.Resolved{ProviderModelID: 2, ModelType: model.ModelTypeImages}
	otherFamily := &model.Resolved{ProviderModelID: 3, ModelType: model.ModelTypeOpenAI}
	chain := buildFallbackChain(primary, []*model.Resolved{sameFamily, otherFamily}, 0)
	got := make([]uint, 0, len(chain.targets))
	for _, target := range chain.targets {
		got = append(got, target.ProviderModelID)
	}
	if !reflect.DeepEqual(got, []uint{1, 2}) {
		t.Fatalf("fallback targets = %v, want [1 2]", got)
	}
	if len(chain.skipped) != 1 || chain.skipped[0].resolved.ProviderModelID != 3 ||
		chain.skipped[0].reason != "protocol family mismatch" {
		t.Fatalf("skipped = %+v, want the chat candidate with protocol family mismatch", chain.skipped)
	}
}
