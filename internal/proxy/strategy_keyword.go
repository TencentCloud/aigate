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

// 本文件实现 keyword 策略（关键字路由）：按「关键字 → 候选」规则匹配最新人类输入，
// 纯本地计算，不调用模型。匹配文本只取 RequestShape.LatestAsk（chat / Anthropic /
// Responses 入口统一口径，嵌入/生图/重排入口为空）。候选顺序按 (priority, upstream_id)
// 定序：管理面保存的 keyword 路由以目标首次在规则中出现的顺序生成 priority，遗留/手工边
// 保留其手工 priority；Select 按候选顺序取首个有规则命中的候选，同 priority 时 upstream_id
// 小者优先。无命中或 LatestAsk 为空则返回候选序首个候选（正常结果，不报错、不打日志）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"aigate/internal/dto"
)

// strategyKeyword 是关键字路由策略的名字。
const strategyKeyword = "keyword"

func init() { registerStrategy(keywordStrategy{}) }

// keywordRule 是一条「关键字 → 候选」规则。
type keywordRule struct {
	Keywords        []string `json:"keywords"`
	ProviderModelID uint     `json:"provider_model_id"`
}

// keywordConfig 是 keyword 策略的配置（落库为 JSON）。
type keywordConfig struct {
	Rules []keywordRule `json:"rules"`
}

// keywordStrategy 是 Strategy 的 keyword 实现。
type keywordStrategy struct{}

// Name 实现 Strategy。
func (keywordStrategy) Name() string { return strategyKeyword }

// Describe 实现 Strategy：字段表驱动管理面与 WebUI 表单。
func (keywordStrategy) Describe() StrategyDescriptor {
	return StrategyDescriptor{
		Name:            strategyKeyword,
		Category:        StrategyCategoryAuto,
		Title:           "Keyword routing",
		CandidateSource: dto.CandidateSourceDerived,
		Fields: []StrategyConfigField{
			{Key: "rules", Type: "keyword_rules", Title: "Keyword rules",
				Description: "Rules mapping keywords to candidate upstreams; evaluated against the latest human message.",
				Required:    true},
		},
	}
}

// ValidateConfig 实现 Strategy：严格校验字段并写出规范化后的 JSON。
//
// 空串等价 "{}"；只接受严格的 JSON 对象（拒绝 null、非对象、尾随数据与未知字段，
// 规则层同样拒绝未知字段）。关键字去首尾空白、丢弃空串、大小写不敏感去重，
// 保留首见大小写与规则顺序。
func (keywordStrategy) ValidateConfig(_ context.Context, raw string) (json.RawMessage, error) {
	if raw == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var in map[string]any
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if in == nil {
		return nil, errors.New("invalid config: must be a JSON object")
	}
	// 拒绝对象之后的尾随数据（"{} {}" 之类）。
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("invalid config: unexpected data after JSON object")
	}
	// 未知字段一律拒绝：拼错的键静默失效比报错更难查。
	for k := range in {
		if k != "rules" {
			return nil, fmt.Errorf("invalid config: unknown field %q", k)
		}
	}
	// 规则层同样拒绝未知字段与非对象规则：把 rules 解析成原始数组逐个检查。
	var rawRules struct {
		Rules []json.RawMessage `json:"rules"`
	}
	if err := json.Unmarshal([]byte(raw), &rawRules); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	for i, rr := range rawRules.Rules {
		var rm map[string]any
		if err := json.Unmarshal(rr, &rm); err != nil || rm == nil {
			return nil, fmt.Errorf("invalid config: rules[%d] must be a JSON object", i)
		}
		for k := range rm {
			if k != "keywords" && k != "provider_model_id" {
				return nil, fmt.Errorf("invalid config: rules[%d] unknown field %q", i, k)
			}
		}
	}
	var cfg keywordConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if len(cfg.Rules) == 0 {
		return nil, errors.New("invalid config: rules is required")
	}
	for i := range cfg.Rules {
		r := &cfg.Rules[i]
		r.Keywords = normalizeKeywords(r.Keywords)
		if len(r.Keywords) == 0 {
			return nil, fmt.Errorf("invalid config: rules[%d].keywords is required", i)
		}
		if r.ProviderModelID == 0 {
			return nil, fmt.Errorf("invalid config: rules[%d].provider_model_id is required", i)
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return b, nil
}

// normalizeKeywords 去首尾空白、丢空串、大小写不敏感去重，保留首见原值与顺序。
func normalizeKeywords(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, k := range in {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		lower := strings.ToLower(k)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, k)
	}
	return out
}

// parseKeywordConfig 读取落库配置（落库前已校验过，这里只做容错读取）。
func parseKeywordConfig(raw json.RawMessage) keywordConfig {
	var cfg keywordConfig
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}

// Select 实现 Strategy：单候选短路 → 按候选顺序找首个有规则命中的候选 → 命中或回退首个候选。
//
// 不读 SystemPrompt / LastUser，不调用模型，不实现 RuntimeAware；无命中不报错、不打日志。
func (keywordStrategy) Select(_ context.Context, cfg json.RawMessage, in RouteInput, _ StrategyDeps) (RouteResult, error) {
	if len(in.Candidates) == 1 {
		return RouteResult{ProviderModelID: in.Candidates[0].ProviderModelID, Cause: string(causeSingleCandidate)}, nil
	}
	c := parseKeywordConfig(cfg)
	textLower := strings.ToLower(in.Request.LatestAsk)
	for _, cand := range in.Candidates {
		if in.Request.LatestAsk == "" {
			break
		}
		if kw, ok := matchKeywordForTarget(c.Rules, cand.ProviderModelID, textLower); ok {
			return RouteResult{
				ProviderModelID: cand.ProviderModelID,
				Cause:           "keyword_match",
				Detail:          map[string]any{"keyword": kw},
			}, nil
		}
	}
	return RouteResult{
		ProviderModelID: in.Candidates[0].ProviderModelID,
		Cause:           "keyword_no_match",
	}, nil
}

// DeriveTargets 按规则顺序返回去重后的目标上游 ID（首次出现为准）。
func (keywordStrategy) DeriveTargets(cfg json.RawMessage) []uint {
	c := parseKeywordConfig(cfg)
	var out []uint
	seen := make(map[uint]struct{}, len(c.Rules))
	for _, r := range c.Rules {
		if r.ProviderModelID == 0 {
			continue
		}
		if _, dup := seen[r.ProviderModelID]; dup {
			continue
		}
		seen[r.ProviderModelID] = struct{}{}
		out = append(out, r.ProviderModelID)
	}
	return out
}

// matchKeywordForTarget 在规则里找指向 targetID 且命中的第一条规则的关键字（规则顺序靠前者优先）。
func matchKeywordForTarget(rules []keywordRule, targetID uint, textLower string) (string, bool) {
	for _, r := range rules {
		if r.ProviderModelID != targetID {
			continue
		}
		for _, kw := range r.Keywords {
			if keywordMatches(kw, textLower) {
				return kw, true
			}
		}
	}
	return "", false
}

// keywordMatches 判断关键字是否命中已小写的文本。
//
// 关键字 trim 后小写；空关键字不匹配。含空白或任何非 ASCII 字符时按子串匹配；
// 否则（纯 ASCII 且无空白）按 Unicode 词边界匹配：关键字首/尾是词字符时才要求对应边界，
// 中间用字面量匹配（c++、.net 等以标点起止也能匹配）。
func keywordMatches(keyword, textLower string) bool {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return false
	}
	kwLower := strings.ToLower(kw)
	if containsWhitespace(kw) || !isASCII(kw) {
		return strings.Contains(textLower, kwLower)
	}
	// 词边界按 Unicode 字母/数字/下划线判定（Go 的 \b 只认 ASCII）；只有首/尾是词字符的
	// 那一侧才要求边界，因此 c++、.net 这类以标点起止的关键字也能匹配。
	var re strings.Builder
	if isWordRune(rune(kwLower[0])) {
		re.WriteString(`(?:\A|[^\p{L}\p{N}_])`)
	}
	re.WriteString(regexp.QuoteMeta(kwLower))
	if isWordRune(rune(kwLower[len(kwLower)-1])) {
		re.WriteString(`(?:\z|[^\p{L}\p{N}_])`)
	}
	ok, err := regexp.MatchString(re.String(), textLower)
	return err == nil && ok
}

// isWordRune 报告 rune 是否算词字符（Unicode 字母、数字或下划线）。
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// isASCII 报告字符串是否只含 ASCII 字节。
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// containsWhitespace 报告字符串是否含空白（空格/制表/换行等）。
func containsWhitespace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}
