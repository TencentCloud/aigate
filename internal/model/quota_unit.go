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

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 全局预算计量单位取值。
const (
	// QuotaUnitToken 预算按 token 总量计量（缺省）。
	QuotaUnitToken = "token"
	// QuotaUnitCost 预算按平台结算币种金额计量。
	QuotaUnitCost = "cost"
)

// 预算规则字段名（字段名里的 token 是历史命名，语义由 quota_unit 决定）。
const (
	QuotaRuleFieldSettingsDefault = "settings.default_token_quota_rules"
	QuotaRuleFieldSettingsGlobal  = "settings.global_token_quota_rules"
	QuotaRuleFieldGroupMembers    = "user_groups.token_quota_rules"
	QuotaRuleFieldGroupShared     = "user_groups.global_token_quota_rules"
	QuotaRuleFieldGroupMemberCap  = "user_groups.member_token_quota_cap"
	QuotaRuleFieldGroupSharedCap  = "user_groups.shared_token_quota_cap"
	QuotaRuleFieldUser            = "users.token_quota_rules"
	QuotaRuleFieldProject         = "projects.token_quota_rules"
	QuotaRuleFieldAPIKey          = "api_keys.token_quota_rules"
)

// QuotaRuleScope 描述一个预算规则字段的实际配置。
// Rules 为该字段解析出的规则条数（含 limit=-1 的规则）；Units 为去重升序的有效单位。
type QuotaRuleScope struct {
	Field string
	Rules int
	Units []string
}

// quotaRuleAccumulator 汇总各预算规则字段的规则条数与有效单位。
type quotaRuleAccumulator struct {
	rules map[string]int
	units map[string]map[string]struct{}
}

func newQuotaRuleAccumulator() *quotaRuleAccumulator {
	return &quotaRuleAccumulator{
		rules: make(map[string]int),
		units: make(map[string]map[string]struct{}),
	}
}

// add 累加一个规则字段；空串、非法 JSON、[] 与 null 均视为没有规则。
func (a *quotaRuleAccumulator) add(field, raw string) {
	n, units := parseQuotaRuleUnits(raw)
	if n == 0 {
		return
	}
	a.rules[field] += n
	if a.units[field] == nil {
		a.units[field] = make(map[string]struct{}, len(units))
	}
	for _, unit := range units {
		a.units[field][unit] = struct{}{}
	}
}

// scopes 只返回有规则的作用域，按 Field 升序，每个作用域的 Units 去重升序。
func (a *quotaRuleAccumulator) scopes() []QuotaRuleScope {
	scopes := make([]QuotaRuleScope, 0, len(a.rules))
	for field, rules := range a.rules {
		units := make([]string, 0, len(a.units[field]))
		for unit := range a.units[field] {
			units = append(units, unit)
		}
		sort.Strings(units)
		scopes = append(scopes, QuotaRuleScope{Field: field, Rules: rules, Units: units})
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].Field < scopes[j].Field })
	return scopes
}

// parseQuotaRuleUnits 解析规则 JSON 文本，返回规则条数与每条规则的有效单位。
// 本地解析避免依赖配额引擎的内部结构；空串、非法 JSON、[] 与 null 均返回 0。
func parseQuotaRuleUnits(raw string) (int, []string) {
	if raw == "" {
		return 0, nil
	}
	var rules []struct {
		Unit string `json:"unit"`
	}
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return 0, nil
	}
	if len(rules) == 0 {
		return 0, nil
	}
	units := make([]string, 0, len(rules))
	for _, rule := range rules {
		unit := rule.Unit
		if unit == "" {
			unit = QuotaUnitToken
		}
		units = append(units, unit)
	}
	return len(rules), units
}

// ListQuotaRuleScopes 扫描全部预算规则字段，只返回已配置规则的作用域，按 Field 升序。
// 软删除的行不参与扫描（各 List 方法自带默认作用域）。
func (s *Store) ListQuotaRuleScopes(ctx context.Context) ([]QuotaRuleScope, error) {
	acc := newQuotaRuleAccumulator()

	settings, err := s.GetSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("list quota rule scopes: %w", err)
	}
	acc.add(QuotaRuleFieldSettingsDefault, settings.DefaultTokenQuotaRules)
	acc.add(QuotaRuleFieldSettingsGlobal, settings.GlobalTokenQuotaRules)

	groups, err := s.ListGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("list quota rule scopes: %w", err)
	}
	for i := range groups {
		acc.add(QuotaRuleFieldGroupMembers, groups[i].TokenQuotaRules)
		acc.add(QuotaRuleFieldGroupShared, groups[i].GlobalTokenQuotaRules)
		acc.add(QuotaRuleFieldGroupMemberCap, groups[i].MemberTokenQuotaCap)
		acc.add(QuotaRuleFieldGroupSharedCap, groups[i].SharedTokenQuotaCap)
	}

	users, err := s.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list quota rule scopes: %w", err)
	}
	for i := range users {
		field := QuotaRuleFieldUser
		if users[i].Type == UserTypeProject {
			field = QuotaRuleFieldProject
		}
		acc.add(field, users[i].TokenQuotaRules)
	}

	keys, err := s.ListAPIKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list quota rule scopes: %w", err)
	}
	for i := range keys {
		acc.add(QuotaRuleFieldAPIKey, keys[i].TokenQuotaRules)
	}

	return acc.scopes(), nil
}

// ResolveQuotaUnit 启动时解析并校验全局预算计量单位。
// 设置为空时按存量规则推断并写回；设置非空时只校验，规则单位冲突即报错且不改写任何配置。
func (s *Store) ResolveQuotaUnit(ctx context.Context) (string, error) {
	settings, err := s.GetSettings(ctx)
	if err != nil {
		return "", err
	}
	configured := settings.QuotaUnit
	if configured != "" && configured != QuotaUnitToken && configured != QuotaUnitCost {
		return "", fmt.Errorf("invalid quota_unit %q: must be %q or %q", configured, QuotaUnitToken, QuotaUnitCost)
	}

	scopes, err := s.ListQuotaRuleScopes(ctx)
	if err != nil {
		return "", err
	}

	fieldsByUnit := make(map[string][]string)
	for _, scope := range scopes {
		for _, unit := range scope.Units {
			fieldsByUnit[unit] = append(fieldsByUnit[unit], scope.Field)
		}
	}

	if configured != "" {
		conflicting := make([]string, 0, len(fieldsByUnit))
		for unit := range fieldsByUnit {
			if unit != configured {
				conflicting = append(conflicting, unit)
			}
		}
		if len(conflicting) > 0 {
			sort.Strings(conflicting)
			return "", fmt.Errorf(
				"quota_unit %q conflicts with quota rules: %s",
				configured,
				formatQuotaUnitFields(fieldsByUnit, conflicting),
			)
		}
		return configured, nil
	}

	units := make([]string, 0, len(fieldsByUnit))
	for unit := range fieldsByUnit {
		units = append(units, unit)
	}
	sort.Strings(units)

	var resolved string
	switch len(units) {
	case 0:
		resolved = QuotaUnitToken
	case 1:
		if units[0] != QuotaUnitToken && units[0] != QuotaUnitCost {
			return "", fmt.Errorf(
				"quota rules use unsupported unit %q: %s",
				units[0],
				formatQuotaUnitFields(fieldsByUnit, units),
			)
		}
		resolved = units[0]
	default:
		return "", fmt.Errorf("quota rules use mixed units: %s", formatQuotaUnitFields(fieldsByUnit, units))
	}

	if _, err := s.UpdateSettings(ctx, map[string]any{"quota_unit": resolved}); err != nil {
		return "", fmt.Errorf("write quota unit: %w", err)
	}
	return resolved, nil
}

// formatQuotaUnitFields 把「单位 → 字段」渲染为 "field(unit), ..."（按字符串排序，输出稳定）。
func formatQuotaUnitFields(fieldsByUnit map[string][]string, units []string) string {
	entries := make([]string, 0)
	for _, unit := range units {
		for _, field := range fieldsByUnit[unit] {
			entries = append(entries, fmt.Sprintf("%s(%s)", field, unit))
		}
	}
	sort.Strings(entries)
	return strings.Join(entries, ", ")
}
