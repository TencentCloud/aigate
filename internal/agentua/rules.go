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

package agentua

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Rule 是单条 User-Agent 识别规则。
// Pattern 为正则表达式；Name 为空时规则必须恰好包含一个捕获组，
// 捕获文本经 CanonicalName 规范化后作为 Agent 标识；
// Name 非空时规则不得包含捕获组，命中后直接返回该固定名称。
type Rule struct {
	Pattern string `json:"pattern"`
	Name    string `json:"name,omitempty"`
}

// DefaultCatchAllPattern 是兜底规则：捕获 User-Agent 的首个产品 token。
const DefaultCatchAllPattern = "^([^/;(\\s]+)"

// MatchResult 是一次 User-Agent 匹配的分类结果。
// RuleIndex 为命中的规则下标，Pattern 为该规则的原始正则；
// 未命中时 RuleIndex 为 -1，其余字段为空串。
type MatchResult struct {
	Name      string
	RuleIndex int
	Pattern   string
}

// compiledRule 是编译后的规则：已编译正则、原始正则与可选固定名称。
type compiledRule struct {
	re      *regexp.Regexp
	pattern string
	name    string
}

// Rules 是按配置顺序匹配的已编译规则集合。
type Rules struct {
	rules []compiledRule
}

// CanonicalName 返回规范化的 Agent 标识：ASCII 小写、只保留 RFC 9110
// 产品 token 字符，超过 64 字节时截断。
func CanonicalName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if !isTokenChar(c) {
			continue
		}
		b.WriteByte(c)
		if b.Len() == maxAgentLen {
			break
		}
	}
	return b.String()
}

// DecodeRules 解析并校验 JSON 数组形式的规则配置。
func DecodeRules(raw []byte) ([]Rule, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || items == nil {
		return nil, errors.New("agent_ua_rules must be a JSON array")
	}
	rules := make([]Rule, 0, len(items))
	for i, item := range items {
		var rule Rule
		dec := json.NewDecoder(bytes.NewReader(item))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rule); err != nil {
			return nil, fmt.Errorf("agent_ua_rules[%d]: %w", i, err)
		}
		if _, err := compileRule(i, rule); err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// MarshalRules 把规则序列化为 JSON 字符串；nil 规则输出空数组。
func MarshalRules(rules []Rule) string {
	if rules == nil {
		rules = []Rule{}
	}
	b, _ := json.Marshal(rules)
	return string(b)
}

// CompileRules 校验并编译规则集合，供按 User-Agent 匹配使用。
func CompileRules(rules []Rule) (*Rules, error) {
	compiled := make([]compiledRule, 0, len(rules))
	for i, rule := range rules {
		cr, err := compileRule(i, rule)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, cr)
	}
	return &Rules{rules: compiled}, nil
}

// compileRule 按索引校验单条规则并编译其正则，错误信息带规则下标。
func compileRule(idx int, rule Rule) (compiledRule, error) {
	if strings.TrimSpace(rule.Pattern) == "" {
		return compiledRule{}, fmt.Errorf("agent_ua_rules[%d].pattern must not be empty", idx)
	}
	re, err := regexp.Compile(rule.Pattern)
	if err != nil {
		return compiledRule{}, fmt.Errorf("agent_ua_rules[%d].pattern is not a valid regular expression: %w", idx, err)
	}
	if rule.Name == "" {
		if re.NumSubexp() != 1 {
			return compiledRule{}, fmt.Errorf("agent_ua_rules[%d]: a rule without name must contain exactly one capture group", idx)
		}
	} else {
		if re.NumSubexp() != 0 {
			return compiledRule{}, fmt.Errorf("agent_ua_rules[%d]: a rule with a fixed name must not contain capture groups", idx)
		}
		if CanonicalName(rule.Name) != rule.Name {
			return compiledRule{}, fmt.Errorf("agent_ua_rules[%d].name must be a canonical agent name", idx)
		}
	}
	return compiledRule{re: re, pattern: rule.Pattern, name: rule.Name}, nil
}

// Match 按配置顺序匹配 User-Agent，返回分类结果与命中的规则信息。
// 捕获规则的捕获文本为空时继续匹配后续规则；未命中或无法解析时
// RuleIndex 为 -1，其余字段为空串。
func (r *Rules) Match(userAgent string) MatchResult {
	if r == nil {
		return MatchResult{RuleIndex: -1}
	}
	s := strings.TrimSpace(userAgent)
	if s == "" {
		return MatchResult{RuleIndex: -1}
	}
	for idx, rule := range r.rules {
		m := rule.re.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		if rule.name != "" {
			return MatchResult{Name: rule.name, RuleIndex: idx, Pattern: rule.pattern}
		}
		if name := CanonicalName(m[1]); name != "" {
			return MatchResult{Name: name, RuleIndex: idx, Pattern: rule.pattern}
		}
	}
	return MatchResult{RuleIndex: -1}
}

// Parse 从 User-Agent 解析规范化的 Agent 标识，等价于 Match 结果的 Name。
func (r *Rules) Parse(userAgent string) string {
	return r.Match(userAgent).Name
}
