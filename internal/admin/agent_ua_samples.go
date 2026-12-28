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

// 本文件实现 `GET /admin/settings/agent-ua-samples`：读取原始 User-Agent 观察列表，
// 并按当前规则引擎快照逐行给出实时分类（分类结果不落库）。

import (
	"net/http"
	"time"

	"aigate/internal/agentua"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// agentUASampleItem 是一条观察样本及其现场分类结果。
type agentUASampleItem struct {
	UserAgent        string    `json:"user_agent"`
	RequestCount     int64     `json:"request_count"`
	FirstSeenAt      time.Time `json:"first_seen_at"`
	LastSeenAt       time.Time `json:"last_seen_at"`
	Agent            string    `json:"agent"`
	MatchedRuleIndex int       `json:"matched_rule_index"`
	MatchKind        string    `json:"match_kind"`
}

// agentUASamplesResponse 是观察列表响应；samples 恒为数组，不返回 null。
type agentUASamplesResponse struct {
	Samples   []agentUASampleItem `json:"samples"`
	RuleCount int                 `json:"rule_count"`
	Limit     int                 `json:"limit"`
}

// handleListAgentUASamples 实现 `GET /admin/settings/agent-ua-samples`。
func handleListAgentUASamples(store *model.Store, agentUA *agentua.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := store.ListAgentUASamples(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		// 空列表也要回显当前快照的规则条数，故先取一次基准值。
		_, ruleCount := agentUA.Classify("")
		items := make([]agentUASampleItem, 0, len(rows))
		for i := range rows {
			result, count := agentUA.Classify(rows[i].UserAgent)
			ruleCount = count
			kind := "rule"
			switch {
			case result.RuleIndex == -1:
				kind = "none"
			case result.Pattern == agentua.DefaultCatchAllPattern:
				kind = "prefix"
			}
			items = append(items, agentUASampleItem{
				UserAgent:        rows[i].UserAgent,
				RequestCount:     rows[i].RequestCount,
				FirstSeenAt:      rows[i].FirstSeenAt,
				LastSeenAt:       rows[i].LastSeenAt,
				Agent:            result.Name,
				MatchedRuleIndex: result.RuleIndex,
				MatchKind:        kind,
			})
		}
		httpx.WriteJSON(w, http.StatusOK, agentUASamplesResponse{
			Samples:   items,
			RuleCount: ruleCount,
			Limit:     model.MaxAgentUASamples,
		})
	}
}
