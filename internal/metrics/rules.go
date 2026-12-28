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

package metrics

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// 内置阈值规则的种类。
const (
	KindErrorRate           = "error_rate"
	KindSlowRequest         = "slow_request"
	KindLatency             = "latency"
	KindUpstreamFailureRate = "upstream_failure_rate"
)

// Rule 是单条阈值规则：Threshold 对 latency / slow_request 是秒，
// 对 error_rate / upstream_failure_rate 是比例；Window 是窗口跨度（评估器只提供
// 固定 5m 快照，故配置必须为 5m），MinSamples 是触发所需的最小样本数，
// Cooldown 是冷却时长。
// Model / ProviderModel 为空表示不过滤，用于按模型限定规则。
type Rule struct {
	Name          string
	Kind          string
	Threshold     float64
	Window        time.Duration
	MinSamples    int64
	Cooldown      time.Duration
	Model         string
	ProviderModel string
}

// ruleSpec 是规则的 JSON 线格式：duration 用字符串（如 5m / 30s），
// 指针字段用于区分「未配置」与「零值」，从而拒绝无效字段而不静默归一。
type ruleSpec struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Threshold     *float64 `json:"threshold"`
	Window        *string  `json:"window"`
	MinSamples    *int64   `json:"min_samples"`
	Cooldown      *string  `json:"cooldown"`
	Model         string   `json:"model"`
	ProviderModel string   `json:"provider_model"`
}

type rulesConfig struct {
	Rules []ruleSpec `json:"rules"`
}

// DefaultRules 返回四条保守的默认规则；每次调用返回独立副本。
// slow_request 是即时判定规则，不带 window / min_samples。
func DefaultRules() []Rule {
	return []Rule{
		{Name: KindErrorRate, Kind: KindErrorRate, Threshold: 0.05, Window: windowSpan, MinSamples: 20, Cooldown: 10 * time.Minute},
		{Name: KindLatency, Kind: KindLatency, Threshold: 10, Window: windowSpan, MinSamples: 20, Cooldown: 10 * time.Minute},
		{Name: KindUpstreamFailureRate, Kind: KindUpstreamFailureRate, Threshold: 0.10, Window: windowSpan, MinSamples: 20, Cooldown: 10 * time.Minute},
		{Name: KindSlowRequest, Kind: KindSlowRequest, Threshold: 30, Cooldown: 5 * time.Minute},
	}
}

// LoadRules 装载规则：file > inline > DefaultRules()，与 requestlog.LoadRawConfig 同口径。
// 两者都为空时启用默认规则；显式 {"rules":[]} 返回空切片以关闭内置告警评估。
func LoadRules(inline, file string) ([]Rule, error) {
	switch {
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read alert rules config file %q: %w", file, err)
		}
		rules, err := ParseRules(string(b))
		if err != nil {
			return nil, fmt.Errorf("parse alert rules config file %q: %w", file, err)
		}
		return rules, nil
	case inline != "":
		rules, err := ParseRules(inline)
		if err != nil {
			return nil, fmt.Errorf("parse inline alert rules: %w", err)
		}
		return rules, nil
	default:
		return DefaultRules(), nil
	}
}

// ParseRules 解析并校验 {"rules":[...]} 配置对象；非法字段一律返回 error。
func ParseRules(raw string) ([]Rule, error) {
	if !isRulesJSONObject([]byte(raw)) {
		return nil, errors.New("alert rules config must be a valid JSON object")
	}
	var cfg rulesConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("decode alert rules: %w", err)
	}
	rules := make([]Rule, 0, len(cfg.Rules))
	seen := make(map[string]struct{}, len(cfg.Rules))
	for i, spec := range cfg.Rules {
		r, err := parseRule(spec)
		if err != nil {
			return nil, fmt.Errorf("invalid alert rule at index %d: %w", i, err)
		}
		if _, dup := seen[r.Name]; dup {
			return nil, fmt.Errorf("duplicate alert rule name %q", r.Name)
		}
		seen[r.Name] = struct{}{}
		rules = append(rules, r)
	}
	return rules, nil
}

func parseRule(spec ruleSpec) (Rule, error) {
	if strings.TrimSpace(spec.Name) == "" {
		return Rule{}, errors.New("name must not be empty")
	}
	switch spec.Kind {
	case KindErrorRate, KindSlowRequest, KindLatency, KindUpstreamFailureRate:
	default:
		return Rule{}, fmt.Errorf("unknown kind %q", spec.Kind)
	}
	if spec.Threshold == nil {
		return Rule{}, errors.New("threshold is required")
	}
	if *spec.Threshold <= 0 {
		return Rule{}, errors.New("threshold must be positive")
	}
	if spec.MinSamples != nil && *spec.MinSamples < 0 {
		return Rule{}, errors.New("min_samples must be >= 0")
	}
	// 本期只提供全站 5m 窗口快照，没有模型归属维度；按模型过滤的规则
	// 无法正确评估，因此在配置加载期就明确拒绝而非静默跳过。
	if spec.Model != "" || spec.ProviderModel != "" {
		return Rule{}, errors.New("model filter is not supported")
	}
	cooldown, err := parseRuleDuration("cooldown", spec.Cooldown)
	if err != nil {
		return Rule{}, err
	}
	r := Rule{
		Name: spec.Name, Kind: spec.Kind, Threshold: *spec.Threshold,
		Cooldown: cooldown, Model: spec.Model, ProviderModel: spec.ProviderModel,
	}
	if spec.Kind == KindSlowRequest {
		if spec.Window != nil {
			return Rule{}, errors.New("window is not allowed for slow_request")
		}
		if spec.MinSamples != nil {
			return Rule{}, errors.New("min_samples is not allowed for slow_request")
		}
		return r, nil
	}
	if spec.MinSamples != nil {
		r.MinSamples = *spec.MinSamples
	}
	window, err := parseRuleDuration("window", spec.Window)
	if err != nil {
		return Rule{}, err
	}
	// 窗口快照固定为 5m；短窗口会被 5m 数据稀释，长窗口则无数据可用，
	// 一律在配置加载期拒绝，避免评估器拿到与规则声明不符的样本。
	if window != windowSpan {
		return Rule{}, fmt.Errorf("window must be 5m, got %s", window)
	}
	r.Window = window
	return r, nil
}

// parseRuleDuration 用 time.ParseDuration 校验字符串时长，要求存在且为正数。
func parseRuleDuration(field string, s *string) (time.Duration, error) {
	if s == nil {
		return 0, fmt.Errorf("%s is required", field)
	}
	d, err := time.ParseDuration(*s)
	if err != nil {
		return 0, fmt.Errorf("invalid %s duration %q: %w", field, *s, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be positive", field)
	}
	return d, nil
}

// isRulesJSONObject 判断 b 是否为合法 JSON 对象：首个非空字符为 '{' 且整体为合法 JSON，
// 与 internal/config 与 internal/requestlog 的同名口径一致。
func isRulesJSONObject(b []byte) bool {
	trimmed := bytes.TrimSpace(b)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(b)
}
