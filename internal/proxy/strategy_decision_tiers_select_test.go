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

// 本文件覆盖 decision 策略的层级选路：判定模型只选择层级，系统在该层级模型池内比价选模型；
// 层级无法解析或池为空时走回退层级，仍不可用则走默认模型，最后交由 selectCandidate 兜底。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// tierSelectTestConfig 返回一份合法的三级层级配置；defaultModelID 为 0 表示未配置默认模型。
func tierSelectTestConfig(defaultModelID uint) json.RawMessage {
	cfg := map[string]any{
		"decision_model_id": 7,
		"tiers": []map[string]any{
			{"id": "simple", "name": "Simple", "description": "cheap requests"},
			{"id": "medium", "name": "Medium"},
			{"id": "complex", "name": "Complex", "description": "hard requests"},
		},
		"fallback_tier":    "medium",
		"default_model_id": defaultModelID,
	}
	b, _ := json.Marshal(cfg)
	return b
}

// tierSelectDecider 是记录下发选项的 fake decider。
type tierSelectDecider struct {
	choice  string
	err     error
	calls   int
	options []DecisionOption
	state   string
}

func (d *tierSelectDecider) Decide(
	_ context.Context, _, _ uint, state string, options []DecisionOption, _ time.Duration,
) (string, error) {
	d.calls++
	d.state = state
	d.options = append([]DecisionOption(nil), options...)
	return d.choice, d.err
}

func tierSelectRequest() RequestShape {
	return RequestShape{LastUser: "please reason about this distributed system", MessageCount: 2}
}

// TestDecisionTierSelectOptionsAndChoice 断言下发给判定模型的选项（id、名称+说明、顺序）
// 以及判定选 complex 时在 complex 池内比价，未分配层级的候选不进入模型池。
func TestDecisionTierSelectOptionsAndChoice(t *testing.T) {
	decider := &tierSelectDecider{choice: "complex"}
	cands := []model.Candidate{
		{ProviderModelID: 1, Tier: "simple"},
		{ProviderModelID: 2, Tier: "complex"},
		{ProviderModelID: 3, Tier: "complex"},
		{ProviderModelID: 4, Tier: ""},
	}
	in := RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}
	deps := StrategyDeps{
		Decide: decider,
		Prices: staticPrices{nanos: map[uint]int64{
			1: 1_000_000,
			2: 3_000_000,
			3: 2_000_000,
			4: 100,
		}},
	}
	got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0), in, deps)
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if got.ProviderModelID != 3 {
		t.Fatalf("ProviderModelID = %d, want 3 (cheapest in complex pool)", got.ProviderModelID)
	}
	if got.Cause != string(causeLLMClassifier) {
		t.Fatalf("Cause = %q, want llm_classifier", got.Cause)
	}
	if got.Detail["tier"] != "complex" {
		t.Fatalf("Detail.tier = %v, want complex", got.Detail["tier"])
	}
	if decider.calls != 1 {
		t.Fatalf("decider calls = %d, want 1", decider.calls)
	}
	wantOptions := []DecisionOption{
		{Value: "simple", Description: "Simple — cheap requests"},
		{Value: "medium", Description: "Medium"},
		{Value: "complex", Description: "Complex — hard requests"},
	}
	if len(decider.options) != len(wantOptions) {
		t.Fatalf("options = %+v, want %+v", decider.options, wantOptions)
	}
	for i := range wantOptions {
		if decider.options[i] != wantOptions[i] {
			t.Fatalf("options[%d] = %+v, want %+v", i, decider.options[i], wantOptions[i])
		}
	}
	if !strings.Contains(decider.state, "please reason about this distributed system") {
		t.Fatalf("state = %q, want it to carry request text", decider.state)
	}
}

// TestDecisionTierSelectFallsBackToFallbackTier 断言层级未知或所选层级无候选时回退到 fallback_tier。
func TestDecisionTierSelectFallsBackToFallbackTier(t *testing.T) {
	cases := []struct {
		name   string
		choice string
	}{
		{name: "unknown tier", choice: "does-not-exist"},
		{name: "chosen tier pool empty", choice: "complex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decider := &tierSelectDecider{choice: tc.choice}
			cands := []model.Candidate{
				{ProviderModelID: 1, Tier: "simple"},
				{ProviderModelID: 2, Tier: "medium"},
				{ProviderModelID: 3, Tier: "medium"},
			}
			in := RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}
			deps := StrategyDeps{
				Decide: decider,
				Prices: staticPrices{nanos: map[uint]int64{
					1: 500,
					2: 5_000_000,
					3: 2_000_000,
				}},
			}
			got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0), in, deps)
			if err != nil {
				t.Fatalf("Select err = %v", err)
			}
			if got.ProviderModelID != 3 {
				t.Fatalf("ProviderModelID = %d, want 3 (cheapest in fallback pool)", got.ProviderModelID)
			}
			if got.Cause != string(causeTierFallback) {
				t.Fatalf("Cause = %q, want tier_fallback", got.Cause)
			}
			if got.Detail["tier"] != "medium" {
				t.Fatalf("Detail.tier = %v, want medium", got.Detail["tier"])
			}
		})
	}
}

// TestDecisionTierSelectMatchesTierName 断言判定回答按层级 Name 大小写不敏感匹配（去首尾空白）。
func TestDecisionTierSelectMatchesTierName(t *testing.T) {
	cfg := json.RawMessage(`{"decision_model_id":7,"tiers":[` +
		`{"id":"s","name":"Simple Name"},{"id":"m","name":"Medium Name"}],` +
		`"fallback_tier":"m"}`)
	decider := &tierSelectDecider{choice: "  MEDIUM NAME  "}
	cands := []model.Candidate{
		{ProviderModelID: 1, Tier: "s"},
		{ProviderModelID: 2, Tier: "m"},
	}
	deps := StrategyDeps{
		Decide: decider,
		Prices: staticPrices{nanos: map[uint]int64{1: 1_000_000, 2: 9_000_000}},
	}
	got, err := decisionStrategy{}.Select(context.Background(), cfg,
		RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}, deps)
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if got.ProviderModelID != 2 || got.Cause != string(causeLLMClassifier) {
		t.Fatalf("result = %+v, want id=2 cause=llm_classifier", got)
	}
	if got.Detail["tier"] != "m" {
		t.Fatalf("Detail.tier = %v, want m", got.Detail["tier"])
	}
}

// TestDecisionTierSelectMatchesTierIDCaseInsensitive 断言判定回答按层级 ID 大小写不敏感匹配（去首尾空白）。
func TestDecisionTierSelectMatchesTierIDCaseInsensitive(t *testing.T) {
	cfg := json.RawMessage(`{"decision_model_id":7,"tiers":[` +
		`{"id":"rank-low","name":"Low"},{"id":"rank-high","name":"High"}],` +
		`"fallback_tier":"rank-low"}`)
	decider := &tierSelectDecider{choice: "  RANK-HIGH  "}
	cands := []model.Candidate{
		{ProviderModelID: 1, Tier: "rank-low"},
		{ProviderModelID: 2, Tier: "rank-high"},
	}
	deps := StrategyDeps{
		Decide: decider,
		Prices: staticPrices{nanos: map[uint]int64{1: 1_000_000, 2: 9_000_000}},
	}
	got, err := decisionStrategy{}.Select(context.Background(), cfg,
		RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}, deps)
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if got.ProviderModelID != 2 || got.Cause != string(causeLLMClassifier) {
		t.Fatalf("result = %+v, want id=2 cause=llm_classifier", got)
	}
	if got.Detail["tier"] != "rank-high" {
		t.Fatalf("Detail.tier = %v, want rank-high", got.Detail["tier"])
	}
}

// TestDecisionTierSelectDefaultModelFallback 断言回退层级无候选或判定调用失败时使用默认模型；
// 默认模型不在候选池或未配置时返回 error。
func TestDecisionTierSelectDefaultModelFallback(t *testing.T) {
	baseCands := []model.Candidate{
		{ProviderModelID: 1, Tier: "simple"},
		{ProviderModelID: 5, Tier: "simple"},
	}
	cases := []struct {
		name      string
		defaultID uint
		choice    string
		err       error
		cands     []model.Candidate
		wantID    uint
		wantErr   bool
	}{
		{
			name:      "unknown tier and empty fallback uses default",
			defaultID: 5,
			choice:    "bogus",
			cands:     baseCands,
			wantID:    5,
		},
		{
			name:      "decider error uses default",
			defaultID: 5,
			err:       errors.New("decision timeout"),
			cands:     baseCands,
			wantID:    5,
		},
		{
			name:      "empty answer uses default",
			defaultID: 5,
			choice:    "   ",
			cands:     baseCands,
			wantID:    5,
		},
		{
			name:   "decider error without default returns error",
			choice: "simple",
			err:    errors.New("decision timeout"),
			cands: []model.Candidate{
				{ProviderModelID: 1, Tier: "simple"},
				{ProviderModelID: 2, Tier: "medium"},
			},
			wantErr: true,
		},
		{
			name:      "default model not in candidates returns error",
			defaultID: 99,
			choice:    "bogus",
			cands:     baseCands,
			wantErr:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decider := &tierSelectDecider{choice: tc.choice, err: tc.err}
			deps := StrategyDeps{
				Decide: decider,
				Prices: staticPrices{nanos: map[uint]int64{1: 500, 5: 1_000_000, 2: 2_000_000}},
			}
			got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(tc.defaultID),
				RouteInput{Candidates: tc.cands, Request: tierSelectRequest(), Now: costNow}, deps)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Select err = nil, want error (result=%+v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Select err = %v", err)
			}
			if got.ProviderModelID != tc.wantID {
				t.Fatalf("ProviderModelID = %d, want %d", got.ProviderModelID, tc.wantID)
			}
			if got.Cause != string(causeDefaultModel) {
				t.Fatalf("Cause = %q, want default_model", got.Cause)
			}
		})
	}
}

// TestDecisionTierSelectFallbackErrorToSelectCandidate 断言策略返回 error 时由 selectCandidate
// 取 (priority, provider_model_id) 首个候选，原因为 first_candidate。
func TestDecisionTierSelectFallbackErrorToSelectCandidate(t *testing.T) {
	decider := &tierSelectDecider{err: errors.New("decider down")}
	cands := []model.Candidate{
		{ProviderModelID: 1, Tier: "simple", Priority: 2},
		{ProviderModelID: 2, Tier: "simple", Priority: 0},
		{ProviderModelID: 3, Tier: "medium", Priority: 1},
	}
	in := RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}
	deps := StrategyDeps{
		Decide: decider,
		Prices: staticPrices{nanos: map[uint]int64{1: 1, 2: 2, 3: 3}},
	}
	chosen, res := selectCandidate(context.Background(), decisionStrategy{}, tierSelectTestConfig(0), in, deps)
	if chosen.ProviderModelID != 2 {
		t.Fatalf("chosen = %d, want 2 (first by priority)", chosen.ProviderModelID)
	}
	if res.Cause != string(causeFirstCandidate) {
		t.Fatalf("Cause = %q, want first_candidate", res.Cause)
	}
}

// TestDecisionTierSelectUnassignedExcludedFromPools 断言未分配层级的候选不会进入任何模型池。
func TestDecisionTierSelectUnassignedExcludedFromPools(t *testing.T) {
	t.Run("decision path", func(t *testing.T) {
		decider := &tierSelectDecider{choice: "simple"}
		cands := []model.Candidate{
			{ProviderModelID: 1, Tier: ""},
			{ProviderModelID: 2, Tier: ""},
		}
		deps := StrategyDeps{
			Decide: decider,
			Prices: staticPrices{nanos: map[uint]int64{1: 100, 2: 2_000_000}},
		}
		got, err := (decisionStrategy{}).Select(context.Background(), tierSelectTestConfig(0),
			RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}, deps)
		if err == nil {
			t.Fatal("Select error = nil, want error when no candidate belongs to any tier")
		}
		if got.ProviderModelID != 0 || got.Cause != "" {
			t.Fatalf("result = %+v, want zero result when no candidate belongs to any tier", got)
		}
	})

	t.Run("decision path ignores cheaper unassigned candidate", func(t *testing.T) {
		decider := &tierSelectDecider{choice: "simple"}
		cands := []model.Candidate{
			{ProviderModelID: 1, Tier: ""},
			{ProviderModelID: 2, Tier: "simple"},
		}
		deps := StrategyDeps{
			Decide: decider,
			Prices: staticPrices{nanos: map[uint]int64{1: 100, 2: 9_000_000}},
		}
		got, err := (decisionStrategy{}).Select(context.Background(), tierSelectTestConfig(0),
			RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}, deps)
		if err != nil {
			t.Fatalf("Select err = %v", err)
		}
		if got.ProviderModelID != 2 || got.Cause != string(causeLLMClassifier) {
			t.Fatalf("result = %+v, want id=2 cause=llm_classifier", got)
		}
		if got.Detail["tier"] != "simple" {
			t.Fatalf("Detail.tier = %v, want simple", got.Detail["tier"])
		}
	})

}

// TestDecisionTierSelectSingleCandidateSkipsDecider 断言单候选早于层级逻辑直接返回。
func TestDecisionTierSelectSingleCandidateSkipsDecider(t *testing.T) {
	decider := &tierSelectDecider{choice: "simple"}
	cands := []model.Candidate{{ProviderModelID: 9, Tier: ""}}
	in := RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}
	got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0), in,
		StrategyDeps{Decide: decider})
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if got.ProviderModelID != 9 || got.Cause != string(causeSingleCandidate) {
		t.Fatalf("result = %+v, want id=9 cause=single_candidate", got)
	}
	if decider.calls != 0 {
		t.Fatalf("decider calls = %d, want 0", decider.calls)
	}
}

// TestDecisionTierSelectNonChatSkipsDecider 断言非 chat 请求按现有规则取已定价升序首个，不调用判定模型。
func TestDecisionTierSelectNonChatSkipsDecider(t *testing.T) {
	decider := &tierSelectDecider{err: errors.New("must not be called")}
	cands := []model.Candidate{
		{ProviderModelID: 1, Tier: "simple"},
		{ProviderModelID: 2, Tier: "complex"},
	}
	deps := StrategyDeps{
		Decide: decider,
		Prices: staticPrices{nanos: map[uint]int64{1: 3_000_000, 2: 1_000_000}},
	}
	got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0),
		RouteInput{Candidates: cands, Request: RequestShape{}, Now: costNow}, deps)
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if got.ProviderModelID != 2 || got.Cause != "non-chat request" {
		t.Fatalf("result = %+v, want id=2 cause=non-chat request", got)
	}
	if decider.calls != 0 {
		t.Fatalf("decider calls = %d, want 0", decider.calls)
	}
}

// TestDecisionSelectRejectsIncompleteTierConfig 断言旧版只有 decision_model_id（缺 tiers / 回退层级未定义）
// 的配置在调用判定模型前被拒绝：返回 error 且不发起付费判定调用。
func TestDecisionSelectRejectsIncompleteTierConfig(t *testing.T) {
	cases := []struct {
		name string
		cfg  string
	}{
		{name: "legacy config without tiers", cfg: `{"decision_model_id":1}`},
		{name: "undefined fallback tier", cfg: `{"decision_model_id":1,"tiers":[{"id":"simple","name":"Simple"}],"fallback_tier":"missing"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decider := &tierSelectDecider{choice: "simple"}
			cands := []model.Candidate{
				{ProviderModelID: 1, Tier: "simple"},
				{ProviderModelID: 2, Tier: "simple"},
			}
			in := RouteInput{Candidates: cands, Request: tierSelectRequest(), Now: costNow}
			deps := StrategyDeps{
				Decide: decider,
				Prices: staticPrices{nanos: map[uint]int64{1: 1_000_000, 2: 2_000_000}},
			}
			if _, err := (decisionStrategy{}).Select(context.Background(), json.RawMessage(tc.cfg), in, deps); err == nil {
				t.Fatalf("Select err = nil, want error for config %s", tc.cfg)
			}
			if decider.calls != 0 {
				t.Fatalf("decider calls = %d, want 0", decider.calls)
			}
		})
	}
}
