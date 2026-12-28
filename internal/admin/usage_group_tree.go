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

// usageGroupTreeResponse 是分组树用量接口的响应信封。
type usageGroupTreeResponse struct {
	PlatformCurrency string             `json:"platform_currency"`
	CoverageStart    *string            `json:"coverage_start"`
	Groups           []model.GroupUsage `json:"groups"`
}

// handleUsageGroupTree 实现 `GET /admin/usage/group-tree`：
// 读取日汇总按分组聚合，返回全部活跃分组及自身/子树用量。
func handleUsageGroupTree(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start, end, err := queryparams.ParseUsageDateRange(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		groups, coverageStart, err := store.QueryGroupTreeUsage(r.Context(), start, end)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		settings, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, usageGroupTreeResponse{
			PlatformCurrency: settings.PlatformCurrency,
			CoverageStart:    coverageStart,
			Groups:           groups,
		})
	}
}
