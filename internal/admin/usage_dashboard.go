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

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// usageDashboardResponse 是用量看板接口的响应信封。
// rows 与 totals 按 group_by 选择非 status_code 或 status_code 两种形状。
type usageDashboardResponse struct {
	GroupBy          string  `json:"group_by"`
	PlatformCurrency string  `json:"platform_currency"`
	RowCount         int     `json:"row_count"`
	CoverageStart    *string `json:"coverage_start"`
	Rows             any     `json:"rows"`
	Totals           any     `json:"totals"`
}

// usageDashboardStatusCodeTotals 是 status_code 分组的汇总：失败日表只有请求数。
type usageDashboardStatusCodeTotals struct {
	RequestCount int64 `json:"request_count"`
}

// handleUsageDashboard 实现 `GET /admin/usage/dashboard`：
// 解析查询参数后读取派生日表，按分组维度组装响应信封。
func handleUsageDashboard(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := queryparams.ParseUsageDashboardFilter(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		result, err := store.QueryUsageDashboard(r.Context(), f)
		if err != nil {
			if model.IsValidationError(err) {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeInternalError(w, err)
			return
		}
		settings, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		groupBy := f.GroupBy
		if groupBy == "" {
			groupBy = "date"
		}
		resp := usageDashboardResponse{
			GroupBy:          groupBy,
			PlatformCurrency: settings.PlatformCurrency,
			RowCount:         result.RowCount,
			CoverageStart:    result.CoverageStart,
		}
		if groupBy == "status_code" {
			resp.Rows = result.StatusCodeRows
			resp.Totals = usageDashboardStatusCodeTotals{RequestCount: result.Totals.RequestCount}
		} else {
			resp.Rows = result.Rows
			resp.Totals = result.Totals
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	}
}
