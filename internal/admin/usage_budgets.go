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

package admin

import (
	"net/http"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// groupBudgetUsages 是分组预算用量条目。
type groupBudgetUsages struct {
	GroupID uint              `json:"group_id"`
	Usages  []quota.RuleUsage `json:"usages"`
}

// userBudgetUsages 是用户预算用量条目。
type userBudgetUsages struct {
	UserID uint              `json:"user_id"`
	Usages []quota.RuleUsage `json:"usages"`
}

// keyBudgetUsages 是密钥预算用量条目。
type keyBudgetUsages struct {
	APIKeyID uint              `json:"api_key_id"`
	Usages   []quota.RuleUsage `json:"usages"`
}

// usageBudgetsResponse 是管理端预算用量接口的响应信封。
type usageBudgetsResponse struct {
	Global []quota.RuleUsage   `json:"global"`
	Groups []groupBudgetUsages `json:"groups"`
	Users  []userBudgetUsages  `json:"users"`
	Keys   []keyBudgetUsages   `json:"keys"`
}

// handleUsageBudgets 实现 `GET /admin/usage/budgets`：
// 返回管理端预算页所需的四层预算窗口已用量。
// 用量口径与配额判定一致：全局按全站、分组按整棵子树、用户按本人全部用量、密钥按单密钥。
// 规则为空、非法或空数组时该实体的 usages 返回空数组。
func handleUsageBudgets(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := model.WithGroupTreeCache(r.Context(), store)
		now := time.Now()
		resp := usageBudgetsResponse{
			Global: []quota.RuleUsage{},
			Groups: []groupBudgetUsages{},
			Users:  []userBudgetUsages{},
			Keys:   []keyBudgetUsages{},
		}
		settings, err := store.GetSettings(ctx)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if rules, ok := quota.ParseRules(settings.GlobalTokenQuotaRules); ok && len(rules) > 0 {
			if resp.Global, err = quota.GlobalRuleUsages(ctx, store, rules, now); err != nil {
				writeInternalError(w, err)
				return
			}
		}
		groups, err := store.ListGroups(ctx)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for _, g := range groups {
			item := groupBudgetUsages{GroupID: g.ID, Usages: []quota.RuleUsage{}}
			if rules, ok := quota.ParseRules(g.GlobalTokenQuotaRules); ok && len(rules) > 0 {
				if item.Usages, err = quota.GroupRuleUsages(ctx, store, g.ID, rules, now); err != nil {
					writeInternalError(w, err)
					return
				}
			}
			resp.Groups = append(resp.Groups, item)
		}
		users, err := store.ListUsersByType(ctx, model.UserTypeUser)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for _, u := range users {
			item := userBudgetUsages{UserID: u.ID, Usages: []quota.RuleUsage{}}
			if rules, ok := quota.ParseRules(u.TokenQuotaRules); ok && len(rules) > 0 {
				if item.Usages, err = quota.UserRuleUsages(ctx, store, u.ID, 0, rules, now); err != nil {
					writeInternalError(w, err)
					return
				}
			}
			resp.Users = append(resp.Users, item)
		}
		keys, err := store.ListAPIKeys(ctx)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for _, k := range keys {
			item := keyBudgetUsages{APIKeyID: k.ID, Usages: []quota.RuleUsage{}}
			if rules, ok := quota.ParseRules(k.TokenQuotaRules); ok && len(rules) > 0 {
				if item.Usages, err = quota.KeyRuleUsages(ctx, store, k.ID, rules, now); err != nil {
					writeInternalError(w, err)
					return
				}
			}
			resp.Keys = append(resp.Keys, item)
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	}
}
