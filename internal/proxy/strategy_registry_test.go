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

// 本文件用同包白盒测试钉住内置策略目录：注册表恰好是 8 个内置策略，
// 5 个运行态策略声明 RuntimeAware、decision / llm / keyword 不声明，
// 各策略的分类（simple / auto）、decision 层级配置字段与 llm 模型字段的 model_mode，
// 以及 simple-shuffle 权重字段的对外类型契约（weights=json、default_weight=int）。

import (
	"testing"

	"aigate/internal/dto"
)

func TestAllBuiltInStrategiesRegistered(t *testing.T) {
	want := map[string]string{
		"decision": StrategyCategoryAuto, "llm": StrategyCategoryAuto, "keyword": StrategyCategoryAuto,
		"simple-shuffle": StrategyCategorySimple,
		"least-busy":     StrategyCategorySimple, "latency-based": StrategyCategorySimple,
		"usage-based": StrategyCategorySimple, "cost-based": StrategyCategorySimple,
	}
	got := ListStrategies()
	if len(got) != len(want) {
		t.Fatalf("strategies = %+v", got)
	}
	for _, d := range got {
		category, ok := want[d.Name]
		if !ok {
			t.Fatalf("unexpected strategy %q", d.Name)
		}
		if d.Category != category {
			t.Errorf("strategy %q category = %q, want %q", d.Name, d.Category, category)
		}
		if d.Name == "keyword" {
			if d.CandidateSource != "derived" {
				t.Errorf("keyword candidate_source = %q, want derived", d.CandidateSource)
			}
		} else if d.CandidateSource != "" && d.CandidateSource != "manual" {
			t.Errorf("strategy %q candidate_source = %q, want empty or manual", d.Name, d.CandidateSource)
		}
		delete(want, d.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing strategies: %v", want)
	}
}

// TestHandlerListCarriesCategoryAndModelMode 钉住管理面策略目录下发的分类与字段 model_mode：
// decision 归自动路由（auto），其 decision_model_id 字段声明 model_mode=decisions；
// simple-shuffle 归简单路由（simple）。
func TestHandlerListCarriesCategoryAndModelMode(t *testing.T) {
	h := &Handler{}
	got := make(map[string]dto.RouterStrategy)
	for _, s := range h.List() {
		got[s.Name] = s
	}
	decision, ok := got["decision"]
	if !ok {
		t.Fatalf("decision strategy not listed: %+v", got)
	}
	if decision.Category != StrategyCategoryAuto {
		t.Errorf("decision category = %q, want %q", decision.Category, StrategyCategoryAuto)
	}
	var decisionModelField *dto.RouterStrategyField
	for i := range decision.Fields {
		if decision.Fields[i].Key == "decision_model_id" {
			decisionModelField = &decision.Fields[i]
		}
	}
	if decisionModelField == nil || decisionModelField.ModelMode != "decisions" {
		t.Errorf("decision_model_id field = %+v, want model_mode decisions", decisionModelField)
	}
	shuffle, ok := got["simple-shuffle"]
	if !ok {
		t.Fatalf("simple-shuffle strategy not listed: %+v", got)
	}
	if shuffle.Category != StrategyCategorySimple {
		t.Errorf("simple-shuffle category = %q, want %q", shuffle.Category, StrategyCategorySimple)
	}
}

// TestDecisionDescriptorFields 钉住 decision 策略的新字段集合：
// 层级配置 tiers / fallback_tier / default_model_id 存在且类型正确，旧的 max_candidates 已移除。
func TestDecisionDescriptorFields(t *testing.T) {
	s, err := StrategyByName("decision")
	if err != nil {
		t.Fatalf("decision is not registered: %v", err)
	}
	d := s.Describe()
	fields := make(map[string]StrategyConfigField, len(d.Fields))
	for _, f := range d.Fields {
		fields[f.Key] = f
	}
	wantKeys := []string{
		"decision_model_id", "tiers", "fallback_tier", "default_model_id",
		"max_chars", "timeout_ms", "cooldown_seconds",
	}
	for _, k := range wantKeys {
		if _, ok := fields[k]; !ok {
			t.Errorf("decision descriptor missing field %q", k)
		}
	}
	if len(fields) != len(wantKeys) {
		t.Errorf("decision descriptor fields = %+v, want keys %v", fields, wantKeys)
	}
	if _, ok := fields["max_candidates"]; ok {
		t.Error("decision descriptor must not carry max_candidates")
	}
	if f := fields["tiers"]; f.Type != "json" || f.Title != "Tiers" || !f.Required {
		t.Errorf("tiers field = %+v, want type=json title=Tiers required=true", f)
	}
	if f := fields["fallback_tier"]; f.Type != "string" || f.Title != "Fallback tier" || !f.Required {
		t.Errorf("fallback_tier field = %+v, want type=string title=Fallback tier required=true", f)
	}
	if f := fields["default_model_id"]; f.Type != "model" || f.ModelMode != "chat" || f.Title != "Default model" {
		t.Errorf("default_model_id field = %+v, want type=model model_mode=chat title=Default model", f)
	}
}

func TestBuiltInStrategyRuntimeAwareness(t *testing.T) {
	for _, tc := range []struct {
		name         string
		runtimeAware bool
	}{
		{"decision", false},
		{"llm", false},
		{"keyword", false},
		{"simple-shuffle", true},
		{"least-busy", true},
		{"latency-based", true},
		{"usage-based", true},
		{"cost-based", true},
	} {
		s, err := StrategyByName(tc.name)
		if err != nil {
			t.Fatalf("%s is not registered: %v", tc.name, err)
		}
		if got := strategyUsesRuntime(s); got != tc.runtimeAware {
			t.Errorf("strategyUsesRuntime(%q) = %v, want %v", tc.name, got, tc.runtimeAware)
		}
	}
}

func TestSimpleShuffleDescriptorFieldTypes(t *testing.T) {
	s, err := StrategyByName("simple-shuffle")
	if err != nil {
		t.Fatalf("simple-shuffle is not registered: %v", err)
	}
	d := s.Describe()
	fields := make(map[string]StrategyConfigField, len(d.Fields))
	for _, f := range d.Fields {
		fields[f.Key] = f
	}
	if f, ok := fields["weights"]; !ok || f.Type != "json" {
		t.Errorf("weights field = %+v, want type json", f)
	}
	if f, ok := fields["default_weight"]; !ok || f.Type != "int" {
		t.Errorf("default_weight field = %+v, want type int", f)
	}
}
