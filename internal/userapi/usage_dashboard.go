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

package userapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// userUsageLogRow 是 /api/user/usage/logs 的用户安全行：只暴露服务端模型，不含任何供应商字段。
type userUsageLogRow struct {
	ID                     uint      `json:"id"`
	UserID                 uint      `json:"user_id"`
	GroupID                uint      `json:"group_id"`
	APIKeyID               uint      `json:"api_key_id"`
	ServiceModelID         uint      `json:"service_model_id"`
	ServiceModelName       string    `json:"service_model_name"`
	Agent                  string    `json:"agent"`
	PromptTokens           int       `json:"prompt_tokens"`
	CompletionTokens       int       `json:"completion_tokens"`
	TotalTokens            int       `json:"total_tokens"`
	PromptCacheReadTokens  int       `json:"prompt_cache_read_tokens"`
	PromptCacheWriteTokens int       `json:"prompt_cache_write_tokens"`
	StatusCode             int       `json:"status_code"`
	Latency                int       `json:"latency"`
	Currency               string    `json:"currency"`
	CostPlatformNanos      int64     `json:"cost_platform_nanos,string"`
	CreatedAt              time.Time `json:"created_at"`
}

// serviceModelNames 返回服务端模型 ID→名称映射（ListServiceModels 含停用但未删除的模型）；查不到给空名。
func serviceModelNames(ctx context.Context, store *model.Store) (map[uint]string, error) {
	models, err := store.ListServiceModels(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[uint]string, len(models))
	for i := range models {
		names[models[i].ID] = models[i].Name
	}
	return names, nil
}

// userUsageDashboardRow 是个人看板聚合行：维度字段用指针 + omitempty，
// 保证选中维度即使为空串/0 也序列化，未选维度不出现。
type userUsageDashboardRow struct {
	Agent             *string `json:"agent,omitempty"`
	APIKeyID          *uint   `json:"api_key_id,omitempty"`
	ServiceModelID    *uint   `json:"service_model_id,omitempty"`
	ServiceModelName  *string `json:"service_model_name,omitempty"`
	RequestCount      int64   `json:"request_count"`
	PromptTokens      int64   `json:"prompt_tokens"`
	CompletionTokens  int64   `json:"completion_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	CostPlatformNanos int64   `json:"cost_platform_nanos,string"`
}

// userUsageDashboardTotals 是个人看板的合计。
type userUsageDashboardTotals struct {
	RequestCount      int64 `json:"request_count"`
	PromptTokens      int64 `json:"prompt_tokens"`
	CompletionTokens  int64 `json:"completion_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
	CostPlatformNanos int64 `json:"cost_platform_nanos,string"`
}

// userUsageDashboardResponse 是个人看板接口的响应体。
type userUsageDashboardResponse struct {
	GroupBy          string                   `json:"group_by"`
	PlatformCurrency string                   `json:"platform_currency"`
	Rows             []userUsageDashboardRow  `json:"rows"`
	Totals           userUsageDashboardTotals `json:"totals"`
}

// handleUsageDashboard 个人看板维度聚合：固定计入配额的明细；group_by=agent|key|service_model。
func handleUsageDashboard(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, ok := currentUsageFilter(w, r, store)
		if !ok {
			return
		}
		// 看板不接收供应商侧过滤，尤其不暴露 provider 维度。
		f.ProviderModelID = 0
		groupBy := strings.TrimSpace(r.URL.Query().Get("group_by"))
		if groupBy == "" {
			groupBy = model.UsageBreakdownAgent
		}
		if groupBy != model.UsageBreakdownAgent && groupBy != model.UsageBreakdownKey &&
			groupBy != model.UsageBreakdownServiceModel {
			httpx.WriteError(w, http.StatusBadRequest, "group_by must be one of agent, key, service_model")
			return
		}
		result, err := store.QueryUserUsageBreakdown(r.Context(), f, groupBy)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		names, err := serviceModelNames(r.Context(), store)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		platform := model.DefaultPlatformCurrency
		if st, getErr := store.GetSettings(r.Context()); getErr == nil && st.PlatformCurrency != "" {
			platform = st.PlatformCurrency
		}
		rows := make([]userUsageDashboardRow, 0, len(result.Rows))
		for i := range result.Rows {
			src := result.Rows[i]
			row := userUsageDashboardRow{
				RequestCount:      src.RequestCount,
				PromptTokens:      src.PromptTokens,
				CompletionTokens:  src.CompletionTokens,
				TotalTokens:       src.TotalTokens,
				CostPlatformNanos: src.CostPlatformNanos,
			}
			switch groupBy {
			case model.UsageBreakdownAgent:
				agent := src.Agent
				row.Agent = &agent
			case model.UsageBreakdownKey:
				id := src.APIKeyID
				row.APIKeyID = &id
			case model.UsageBreakdownServiceModel:
				id := src.ServiceModelID
				row.ServiceModelID = &id
				name := names[id]
				row.ServiceModelName = &name
			}
			rows = append(rows, row)
		}
		totals := result.Totals
		httpx.WriteJSON(w, http.StatusOK, userUsageDashboardResponse{
			GroupBy:          groupBy,
			PlatformCurrency: platform,
			Rows:             rows,
			Totals: userUsageDashboardTotals{
				RequestCount:      totals.RequestCount,
				PromptTokens:      totals.PromptTokens,
				CompletionTokens:  totals.CompletionTokens,
				TotalTokens:       totals.TotalTokens,
				CostPlatformNanos: totals.CostPlatformNanos,
			},
		})
	}
}
