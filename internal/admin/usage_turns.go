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
	"strconv"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// usageTurnCallRow 是轮次内单条调用的对外表示：复用明细行全部字段并补端点与请求日志关联 id。
type usageTurnCallRow struct {
	queryparams.UsageLogRow
	Endpoint  string `json:"endpoint"`
	RequestID string `json:"request_id"`
}

// usageTurnRow 是轮次聚合的对外表示；Key 为轮次键（历史空 turn_key 行为 r:<行 id>）。
type usageTurnRow struct {
	Key                    string             `json:"key"`
	Source                 string             `json:"source"`
	TurnID                 string             `json:"turn_id"`
	StartedAt              time.Time          `json:"started_at"`
	EndedAt                time.Time          `json:"ended_at"`
	DurationMS             int                `json:"duration_ms"`
	APIKeyID               uint               `json:"api_key_id"`
	UserID                 uint               `json:"user_id"`
	GroupID                uint               `json:"group_id"`
	CallCount              int                `json:"call_count"`
	SuccessCount           int                `json:"success_count"`
	FailureCount           int                `json:"failure_count"`
	PromptTokens           int64              `json:"prompt_tokens"`
	CompletionTokens       int64              `json:"completion_tokens"`
	TotalTokens            int64              `json:"total_tokens"`
	PromptCacheReadTokens  int64              `json:"prompt_cache_read_tokens"`
	PromptCacheWriteTokens int64              `json:"prompt_cache_write_tokens"`
	CostPlatformNanos      string             `json:"cost_platform_nanos"`
	Calls                  []usageTurnCallRow `json:"calls"`
}

// usageTurnsResponse 是轮次列表响应体；Turns 恒为非 nil 切片，空结果序列化为 []。
type usageTurnsResponse struct {
	Turns    []usageTurnRow `json:"turns"`
	Total    int64          `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"page_size"`
	Currency string         `json:"currency"`
}

// handleUsageTurns 实现 `GET /admin/usage/turns`：按轮聚合分页查询用量。
// 筛选口径与 `/admin/usage/logs` 同源；key/user/group 命中轮次后返回该轮全部调用，
// 模型与日期作用在调用上。历史空 turn_key 行按单条轮（r:<行 id>）回退。
func handleUsageTurns(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := queryparams.ParseUsageFilter(r, 0)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		page, pageSize, err := queryparams.ParsePagination(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		turns, total, err := store.ListUsageTurns(r.Context(), f, page, pageSize)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		settings, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		rows := make([]usageTurnRow, 0, len(turns))
		for i := range turns {
			t := &turns[i]
			calls := make([]usageTurnCallRow, 0, len(t.Calls))
			for j := range t.Calls {
				c := &t.Calls[j]
				calls = append(calls, usageTurnCallRow{
					UsageLogRow: queryparams.ToUsageLogRow(c, settings.PlatformCurrency),
					Endpoint:    c.Endpoint,
					RequestID:   c.RequestID,
				})
			}
			source := t.Source
			if source == "" {
				source = "single"
			}
			rows = append(rows, usageTurnRow{
				Key:                    t.Key,
				Source:                 source,
				TurnID:                 t.TurnID,
				StartedAt:              t.StartedAt,
				EndedAt:                t.EndedAt,
				DurationMS:             t.DurationMS,
				APIKeyID:               t.APIKeyID,
				UserID:                 t.UserID,
				GroupID:                t.GroupID,
				CallCount:              t.CallCount,
				SuccessCount:           t.SuccessCount,
				FailureCount:           t.FailureCount,
				PromptTokens:           t.PromptTokens,
				CompletionTokens:       t.CompletionTokens,
				TotalTokens:            t.TotalTokens,
				PromptCacheReadTokens:  t.PromptCacheReadTokens,
				PromptCacheWriteTokens: t.PromptCacheWriteTokens,
				CostPlatformNanos:      strconv.FormatInt(t.CostPlatformNanos, 10),
				Calls:                  calls,
			})
		}
		httpx.WriteJSON(w, http.StatusOK, usageTurnsResponse{
			Turns:    rows,
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Currency: settings.PlatformCurrency,
		})
	}
}
