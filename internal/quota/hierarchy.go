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

package quota

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"aigate/internal/model"
)

// SoftAlert 描述一次达到软预算阈值的告警快照。
//
// Scope 取被检查的实体层级（global=Org / group / user / key），而不是规则来源：
// 用户回退到组策略或站点默认规则时，仍按 scope=user、该用户 ID 记录。
// CheckRequest 仅在当前规则窗口首次成功写入去重记录时返回该结构。
type SoftAlert struct {
	Scope       string `json:"scope"`
	ScopeID     uint   `json:"scope_id"`
	RuleIndex   int    `json:"rule_index"`
	Mode        string `json:"mode"`
	Unit        string `json:"unit"`
	Used        int64  `json:"used"`
	SoftLimit   int    `json:"soft_limit"`
	Limit       int    `json:"limit"`
	WindowStart int64  `json:"window_start"`
	WindowEnd   *int64 `json:"window_end,omitempty"`
}

// GroupRuleLayer 描述活跃祖先链上单个分组的共享预算层。
// 该层的规则按整棵子树（含自身与所有后代）的用量判定。
type GroupRuleLayer struct {
	GroupID    uint
	SubtreeIDs []uint
	Rules      []Rule
}

// ResolveOrgRules 读取 Org 级（站点）配额规则 settings.global_token_quota_rules。
// 空串或非法 JSON 视为无规则；DB 读取失败返回 error，由调用方按 fail-open 处理。
func ResolveOrgRules(ctx context.Context, store *model.Store) ([]Rule, error) {
	st, err := store.GetSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("get settings: %w", err)
	}
	rules, _ := ParseRules(st.GlobalTokenQuotaRules)
	return rules, nil
}

// ResolveGroupRules 读取分组共享预算规则 user_groups.global_token_quota_rules。
// groupID 为 0、分组不存在、未配置或非法 JSON 时返回无规则；
// DB 读取失败返回 error，由调用方按 fail-open 处理。
//
// Deprecated: 仅为兼容与测试保留；它有意只检查单个分组、不沿祖先链解析。
// 生产路径使用 ResolveGroupRuleLayers 沿活跃祖先链逐层解析子树预算。
func ResolveGroupRules(ctx context.Context, store *model.Store, groupID uint) ([]Rule, error) {
	if groupID == 0 {
		return nil, nil
	}
	g, err := store.GetGroup(ctx, groupID)
	switch {
	case err == nil:
		rules, _ := ParseRules(g.GlobalTokenQuotaRules)
		return rules, nil
	case model.IsNotFound(err):
		return nil, nil
	default:
		return nil, fmt.Errorf("get group %d: %w", groupID, err)
	}
}

// ResolveGroupRuleLayers 解析请求归属分组的共享预算层：沿目标分组的活跃祖先链从根到叶，
// 每层合并 global_token_quota_rules 与 shared_token_quota_cap 解析出的规则
// （分配规则在前、上限规则在后），并附带该祖先的整棵子树 ID（含已软删除后代）。
// 两列均为空串、非法 JSON 或 "[]" 时该层无限制并跳过；
// groupID 为 0、分组不存在或已删除时返回空。DB 读取失败返回 error，由调用方按 fail-open 处理。
func ResolveGroupRuleLayers(ctx context.Context, store *model.Store, groupID uint) ([]GroupRuleLayer, error) {
	if groupID == 0 {
		return nil, nil
	}
	tree, err := store.LoadGroupTree(ctx)
	if err != nil {
		return nil, fmt.Errorf("load group tree: %w", err)
	}
	chain := tree.ChainFromRoot(groupID)
	if len(chain) == 0 {
		return nil, nil
	}
	layers := make([]GroupRuleLayer, 0, len(chain))
	for i := range chain {
		g := &chain[i]
		allocRules, _ := ParseRules(g.GlobalTokenQuotaRules)
		capRules, _ := ParseRules(g.SharedTokenQuotaCap)
		if len(allocRules) == 0 && len(capRules) == 0 {
			continue
		}
		rules := make([]Rule, 0, len(allocRules)+len(capRules))
		rules = append(rules, allocRules...)
		rules = append(rules, capRules...)
		layers = append(layers, GroupRuleLayer{
			GroupID:    g.ID,
			SubtreeIDs: tree.SubtreeIDs(g.ID),
			Rules:      rules,
		})
	}
	return layers, nil
}

// resolveBaseUserRules 解析基础规则链（不含祖先 member_token_quota_cap）：
// 个人规则优先，未配置时从 key 所属分组沿活跃祖先链（叶→根）取第一个合法规则，
// 仍无配置时回退站点默认规则。每一层空串或非法 JSON 视为未配置继续回退；
// "[]" 表示显式不限并终止回退。userID 或 groupID 为 0 时跳过对应层；
// 分组已删除/缺失时跳过组链回退站点默认。
// 返回基础规则与已加载的分组祖先链（根→叶，供成员上限规则按根到叶顺序追加）。
// DB 读取失败返回 error，由调用方按 fail-open 处理。
func resolveBaseUserRules(
	ctx context.Context,
	store *model.Store,
	userID, groupID uint,
) ([]Rule, []model.Group, error) {
	var base []Rule
	resolved := false
	if userID > 0 {
		u, err := store.GetUserByID(ctx, userID)
		switch {
		case err == nil:
			if rules, ok := ParseRules(u.TokenQuotaRules); ok {
				base, resolved = rules, true
			}
		case !model.IsNotFound(err):
			return nil, nil, fmt.Errorf("get user %d: %w", userID, err)
		}
	}
	var chain []model.Group
	if groupID > 0 {
		tree, err := store.LoadGroupTree(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("load group tree: %w", err)
		}
		chain = tree.ChainFromRoot(groupID)
		if !resolved {
			for i := len(chain) - 1; i >= 0; i-- {
				if rules, ok := ParseRules(chain[i].TokenQuotaRules); ok {
					base, resolved = rules, true
					break
				}
			}
		}
	}
	if !resolved {
		rules, err := defaultUserRules(ctx, store)
		if err != nil {
			return nil, nil, err
		}
		base = rules
	}
	return base, chain, nil
}

// ResolveUserRules 解析用户/项目的生效规则：个人规则优先，未配置时从 key 所属分组沿
// 活跃祖先链（叶→根）取第一个合法规则，仍无配置时回退站点默认规则。
// 每一层空串或非法 JSON 视为未配置继续回退；"[]" 表示显式不限并终止回退。
// 随后把每个活跃祖先的 member_token_quota_cap 解析出的规则按根→叶顺序追加到结果尾部
// （基础规则为 "[]" 时同样追加）。userID 或 groupID 为 0 时跳过对应层；
// 分组已删除/缺失时跳过组链回退站点默认。DB 读取失败返回 error，由调用方按 fail-open 处理。
//
// 基础规则含月度规则且 limit >= 0 时，把该单位在 now 业务月已通过的提额申请追加金额
// 叠加到该条基础规则的 Limit 上（饱和到 math.MaxInt，不把高于上界的既有基础限额夹低）；
// 祖先 member_token_quota_cap 硬上限不叠加。加成只改本次解析出的内存规则副本，
// 不写回 store 中的规则 JSON。
func ResolveUserRules(
	ctx context.Context,
	store *model.Store,
	userID, groupID uint,
	now time.Time,
) ([]Rule, error) {
	base, chain, err := resolveBaseUserRules(ctx, store, userID, groupID)
	if err != nil {
		return nil, err
	}
	if idx := monthlyRuleIndex(base); idx >= 0 && base[idx].Limit >= 0 {
		approved, err := approvedIncreaseAmount(ctx, store, userID, now, base[idx].EffectiveUnit())
		if err != nil {
			return nil, err
		}
		base[idx].Limit = addLimitSaturating(base[idx].Limit, approved)
	}
	var capRules []Rule
	for i := range chain {
		if rules, ok := ParseRules(chain[i].MemberTokenQuotaCap); ok {
			capRules = append(capRules, rules...)
		}
	}
	if len(capRules) == 0 {
		return base, nil
	}
	out := make([]Rule, 0, len(base)+len(capRules))
	out = append(out, base...)
	out = append(out, capRules...)
	return out, nil
}

// defaultUserRules 返回站点默认用户规则（空串/非法 JSON → 无规则）。
func defaultUserRules(ctx context.Context, store *model.Store) ([]Rule, error) {
	st, err := store.GetSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("get settings: %w", err)
	}
	rules, _ := ParseRules(st.DefaultTokenQuotaRules)
	return rules, nil
}

// ruleUsage 按规则的生效计量单位读取窗口用量：token 规则读 token 总量，
// cost 规则读窗口内平台结算币种纳元金额。
func ruleUsage(
	ctx context.Context,
	rule Rule,
	from time.Time,
	to *time.Time,
	tokens func(ctx context.Context, from time.Time, to *time.Time) (int64, error),
	cost func(ctx context.Context, from time.Time, to *time.Time) (int64, error),
) (int64, error) {
	if rule.EffectiveUnit() == UnitCost {
		if cost == nil {
			return 0, errors.New("cost usage reader not available")
		}
		return cost(ctx, from, to)
	}
	if tokens == nil {
		return 0, errors.New("token usage reader not available")
	}
	return tokens(ctx, from, to)
}

// collectRequestSoftAlerts 在所有硬检查通过后，按 Org → Group 祖先链 → User → Key 逐层
// 检查生效规则的软预算阈值。祖先组每层按该组子树用量判定，告警归属对应祖先组。
// 仅在规则窗口生效、未达硬上限、用量达到阈值且去重记录首次插入成功时返回告警；
// 读取/写入错误只记录警告，不影响请求。
func collectRequestSoftAlerts(
	ctx context.Context,
	store *model.Store,
	key *model.APIKey,
	orgRules []Rule,
	groupLayers []GroupRuleLayer,
	userRules, keyRules []Rule,
	now time.Time,
) []SoftAlert {
	var alerts []SoftAlert
	alerts = append(alerts, collectSoftAlerts(ctx, store, kindGlobal, 0, orgRules, now,
		store.SumGlobalTokensInWindow,
		func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
			return store.SumUsageCostNanosInWindow(ctx, model.UsageFilter{}, from, to)
		})...)
	// 祖先组共享预算逐层判定：每条软预算落到对应祖先组，按该组子树用量求和。
	for _, layer := range groupLayers {
		alerts = append(alerts, collectSoftAlerts(ctx, store, kindGroup, layer.GroupID, layer.Rules, now,
			func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
				return store.SumGroupIDsTokensInWindow(ctx, layer.SubtreeIDs, from, to)
			},
			func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
				return store.SumGroupIDsCostNanosInWindow(ctx, layer.SubtreeIDs, from, to)
			})...)
	}
	userID := key.UserID
	alerts = append(alerts, collectSoftAlerts(ctx, store, kindUser, userID, userRules, now,
		func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
			return store.SumUserTokensInWindow(ctx, userID, 0, from, to)
		},
		func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
			return store.SumUsageCostNanosInWindow(ctx, model.UsageFilter{UserID: userID}, from, to)
		})...)
	alerts = append(alerts, collectSoftAlerts(ctx, store, kindKey, key.ID, keyRules, now,
		func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
			return store.SumKeyTokensInWindow(ctx, key.ID, from, to)
		},
		func(ctx context.Context, from time.Time, to *time.Time) (int64, error) {
			return store.SumUsageCostNanosInWindow(ctx, model.UsageFilter{APIKeyID: key.ID}, from, to)
		})...)
	return alerts
}

// collectSoftAlerts 检查单个层级生效规则的软预算阈值。规则软阈值必须 > 0，
// 窗口不生效则跳过；cost 规则的阈值按 SoftLimit × billing.NanosPerUnit 纳秒比较。
func collectSoftAlerts(
	ctx context.Context,
	store *model.Store,
	scope string,
	scopeID uint,
	rules []Rule,
	now time.Time,
	tokens func(ctx context.Context, from time.Time, to *time.Time) (int64, error),
	cost func(ctx context.Context, from time.Time, to *time.Time) (int64, error),
) []SoftAlert {
	var alerts []SoftAlert
	for i, rule := range rules {
		if rule.SoftLimit <= 0 {
			continue
		}
		from, to, active := rule.Window(now)
		if !active {
			continue
		}
		used, err := ruleUsage(ctx, rule, from, to, tokens, cost)
		if err != nil {
			slog.Warn("soft quota usage read failed, skipping alert",
				"error", err, "scope", scope, "scope_id", scopeID, "rule_index", i)
			continue
		}
		unit := rule.EffectiveUnit()
		if rule.Limit >= 0 {
			limit := int64(rule.Limit)
			if unit == UnitCost {
				limit = mulNanosSaturating(limit)
			}
			if used >= limit {
				continue
			}
		}
		threshold := int64(rule.SoftLimit)
		if unit == UnitCost {
			threshold = mulNanosSaturating(threshold)
		}
		if used < threshold {
			continue
		}
		created, err := store.RecordQuotaSoftAlert(ctx, &model.QuotaSoftAlert{
			Scope:       scope,
			ScopeID:     scopeID,
			RuleIndex:   i,
			WindowStart: from.Unix(),
		})
		if err != nil {
			slog.Warn("record soft quota alert failed",
				"error", err, "scope", scope, "scope_id", scopeID, "rule_index", i)
			continue
		}
		if !created {
			continue
		}
		alert := SoftAlert{
			Scope:       scope,
			ScopeID:     scopeID,
			RuleIndex:   i,
			Mode:        rule.Mode,
			Unit:        unit,
			Used:        used,
			SoftLimit:   rule.SoftLimit,
			Limit:       rule.Limit,
			WindowStart: from.Unix(),
		}
		if to != nil {
			windowEnd := to.Unix()
			alert.WindowEnd = &windowEnd
		}
		alerts = append(alerts, alert)
	}
	return alerts
}
