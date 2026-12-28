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

// groupQuotaResponse 是分组共享预算规则逐条视图的对外表示。
type groupQuotaResponse struct {
	GroupID uint              `json:"group_id"`
	Usages  []quota.RuleUsage `json:"usages"`
}

// handleGroupQuota 返回分组自身的共享预算规则实时用量视图。
// 规则来自 user_groups.global_token_quota_rules，用量按该分组子树实时统计。
func handleGroupQuota(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid group id")
			return
		}
		g, err := store.GetGroup(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "group")
			return
		}
		if !scope.allowsGroup(g.ID) {
			httpx.WriteError(w, http.StatusNotFound, "group not found")
			return
		}
		// 未配置或非法规则文本按「无规则」处理，返回空用量列表。
		rules, _ := quota.ParseRules(g.GlobalTokenQuotaRules)
		usages, err := quota.GroupRuleUsages(r.Context(), store, g.ID, rules, time.Now())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, groupQuotaResponse{GroupID: g.ID, Usages: usages})
	}
}
