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

// 本文件钉住重排入口的 IngressKind 六分类：候选过滤、预览推断、non-chat 短路与同族 fallback。

import (
	"context"
	"reflect"
	"testing"

	"aigate/internal/model"
)

func TestCandidatesForKind_RerankOnly(t *testing.T) {
	pool := []model.Candidate{
		{ProviderModelID: 1, ModelID: "chat-up", Protocols: []string{model.ModelTypeOpenAI}},
		{ProviderModelID: 2, ModelID: "decider", Protocols: []string{model.ModelTypeDecisions}},
		{ProviderModelID: 3, ModelID: "embed-up", Protocols: []string{model.ModelTypeEmbeddings}},
		{ProviderModelID: 4, ModelID: "image-up", Protocols: []string{model.ModelTypeImages}},
		{ProviderModelID: 5, ModelID: "rerank-up", Protocols: []string{model.ModelTypeRerank}},
		{ProviderModelID: 6, DownstreamID: 6, IsDownstream: true},
	}
	cases := []struct {
		name string
		kind IngressKind
		want []uint
	}{
		{"chat", KindChat, []uint{1, 6}},
		{"decision", KindDecision, []uint{2, 6}},
		{"embedding", KindEmbedding, []uint{3, 6}},
		{"image", KindImage, []uint{4, 6}},
		{"rerank", KindRerank, []uint{5, 6}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidateIDs(candidatesForKind(pool, tc.kind)); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("candidatesForKind(kind=%v) ids = %v, want %v", tc.kind, got, tc.want)
			}
		})
	}
}

func TestCandidatesKind_RerankPool(t *testing.T) {
	pool := []model.Candidate{
		{ProviderModelID: 1, ModelID: "rerank-a", Protocols: []string{model.ModelTypeRerank}},
		{ProviderModelID: 2, ModelID: "rerank-b", Protocols: []string{model.ModelTypeRerank}},
	}
	if got := candidatesKind(pool); got != KindRerank {
		t.Fatalf("candidatesKind(rerank pool) = %v, want KindRerank", got)
	}
	if got := candidatesForKind(pool, candidatesKind(pool)); !reflect.DeepEqual(candidateIDs(got), []uint{1, 2}) {
		t.Fatalf("Preview 口径下候选 = %v, want the two rerank candidates", got)
	}
	mixed := append(pool, model.Candidate{ProviderModelID: 3, ModelID: "chat", Protocols: []string{model.ModelTypeOpenAI}})
	if got := candidatesKind(mixed); got != KindChat {
		t.Fatalf("candidatesKind(mixed pool) = %v, want KindChat", got)
	}
}

func TestRerankStrategy_NoDecisionCall(t *testing.T) {
	decider := &panickingDecider{}
	cands := []model.Candidate{
		{ProviderModelID: 1, ModelID: "rerank-a", Protocols: []string{model.ModelTypeRerank}},
		{ProviderModelID: 2, ModelID: "rerank-b", Protocols: []string{model.ModelTypeRerank}},
	}
	in := RouteInput{
		Candidates: cands,
		Request:    requestShape(map[string]any{"query": "q", "documents": []any{"d"}}),
		Now:        autoNow(),
	}
	got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0), in, StrategyDeps{Decide: decider})
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if decider.called {
		t.Fatal("decision model was called for a rerank request")
	}
	if got.ProviderModelID != 1 || got.Cause != "non-chat request" {
		t.Fatalf("result = %+v, want provider_model_id=1 cause=non-chat request", got)
	}
}

func TestBuildFallbackChainKeepsRerankFamily(t *testing.T) {
	primary := &model.Resolved{ProviderModelID: 1, ModelType: model.ModelTypeRerank}
	sameFamily := &model.Resolved{ProviderModelID: 2, ModelType: model.ModelTypeRerank}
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
