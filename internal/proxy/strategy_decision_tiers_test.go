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

// 本文件覆盖 decision 策略的层级配置（tiers / fallback_tier / default_model_id）校验与规范化：
// 合法三级配置保留层级顺序并裁剪首尾空白，非法配置一律返回包含 invalid config: 的错误。

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// decisionTiersJSON 生成 n 个 id 与 name 均唯一的层级 JSON 数组。
func decisionTiersJSON(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"t%d","name":"T%d"}`, i, i)
	}
	return b.String()
}

func TestDecisionTierConfig(t *testing.T) {
	s := decisionStrategy{}
	ctx := context.Background()

	t.Run("合法三级配置规范化", func(t *testing.T) {
		raw := `{"decision_model_id":7,` +
			`"tiers":[` +
			`{"id":" simple ","name":" Simple ","description":" 简单任务 "},` +
			`{"id":"medium","name":"Medium","description":"   "},` +
			`{"id":"complex","name":"Complex","description":"复杂任务"}],` +
			`"fallback_tier":" medium ","default_model_id":42}`
		got, err := s.ValidateConfig(ctx, raw)
		if err != nil {
			t.Fatalf("ValidateConfig err = %v, want nil", err)
		}
		var norm struct {
			DecisionModelID uint         `json:"decision_model_id"`
			Tiers           []RouterTier `json:"tiers"`
			FallbackTier    string       `json:"fallback_tier"`
			DefaultModelID  uint         `json:"default_model_id"`
			MaxChars        int          `json:"max_chars"`
			TimeoutMs       int          `json:"timeout_ms"`
			CooldownSeconds int          `json:"cooldown_seconds"`
		}
		if err := json.Unmarshal(got, &norm); err != nil {
			t.Fatalf("unmarshal normalized config: %v", err)
		}
		if norm.DecisionModelID != 7 {
			t.Errorf("decision_model_id = %d, want 7", norm.DecisionModelID)
		}
		if norm.FallbackTier != "medium" {
			t.Errorf("fallback_tier = %q, want medium", norm.FallbackTier)
		}
		if norm.DefaultModelID != 42 {
			t.Errorf("default_model_id = %d, want 42", norm.DefaultModelID)
		}
		wantTiers := []RouterTier{
			{ID: "simple", Name: "Simple", Description: "简单任务"},
			{ID: "medium", Name: "Medium"},
			{ID: "complex", Name: "Complex", Description: "复杂任务"},
		}
		if !reflect.DeepEqual(norm.Tiers, wantTiers) {
			t.Errorf("tiers = %+v, want %+v", norm.Tiers, wantTiers)
		}
		if strings.Contains(string(got), `"description":""`) {
			t.Errorf("normalized config should omit empty description: %s", got)
		}
		if norm.MaxChars != decisionDefaults.MaxChars ||
			norm.TimeoutMs != decisionDefaults.TimeoutMs ||
			norm.CooldownSeconds != decisionDefaults.CooldownSeconds {
			t.Errorf("numeric defaults not filled: %s", got)
		}
	})

	validTiers := `"tiers":[{"id":"simple","name":"Simple"}],"fallback_tier":"simple"`
	invalid := []struct {
		name string
		raw  string
	}{
		{"缺少 decision_model_id", `{` + validTiers + `}`},
		{"缺少 tiers", `{"decision_model_id":1,"fallback_tier":"simple"}`},
		{"tiers 为空数组", `{"decision_model_id":1,"tiers":[],"fallback_tier":"simple"}`},
		{"tiers 超过 32 个", `{"decision_model_id":1,"tiers":[` + decisionTiersJSON(33) + `],"fallback_tier":"t0"}`},
		{"tiers id 重复", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"A"},{"id":"simple","name":"B"}],"fallback_tier":"simple"}`},
		{"tiers id 忽略大小写重复", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"A"},{"id":"SIMPLE","name":"B"}],"fallback_tier":"simple"}`},
		{"tiers id 仅空白", `{"decision_model_id":1,"tiers":[{"id":"  ","name":"A"}],"fallback_tier":"simple"}`},
		{"tiers id 超过 64 字符", `{"decision_model_id":1,"tiers":[{"id":"` + strings.Repeat("a", 65) + `","name":"A"}],"fallback_tier":"` + strings.Repeat("a", 65) + `"}`},
		{"tiers name 忽略大小写重复", `{"decision_model_id":1,"tiers":[{"id":"a","name":"Simple"},{"id":"b","name":"simple"}],"fallback_tier":"a"}`},
		{"tiers name 仅空白", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"   "}],"fallback_tier":"simple"}`},
		{"tiers name 超过 64 字符", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"` + strings.Repeat("名", 65) + `"}],"fallback_tier":"simple"}`},
		{"tiers description 超过 500 字符", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"Simple","description":"` + strings.Repeat("述", 501) + `"}],"fallback_tier":"simple"}`},
		{"缺少 fallback_tier", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"Simple"}]}`},
		{"fallback_tier 引用不存在", `{"decision_model_id":1,"tiers":[{"id":"simple","name":"Simple"}],"fallback_tier":"missing"}`},
		{"default_model_id 为负", `{"decision_model_id":1,` + validTiers + `,"default_model_id":-1}`},
		{"未知字段 max_candidates", `{"decision_model_id":1,` + validTiers + `,"max_candidates":5}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.ValidateConfig(ctx, tc.raw)
			if err == nil {
				t.Fatalf("ValidateConfig(%s) err = nil, want invalid config error", tc.raw)
			}
			if !strings.Contains(err.Error(), "invalid config:") {
				t.Fatalf("ValidateConfig(%s) err = %q, want to contain %q", tc.raw, err.Error(), "invalid config:")
			}
		})
	}
}
