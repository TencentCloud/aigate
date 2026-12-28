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
	"errors"
	"net/http"
	"strconv"
	"strings"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// handleUsageSummary 聚合查询：按 group_by（date 默认 | model | key | user | group）细分。
func handleUsageSummary(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, ok := currentUsageFilter(w, r, store)
		if !ok {
			return
		}
		groupBy := strings.TrimSpace(r.URL.Query().Get("group_by"))
		if groupBy == "" {
			groupBy = "date"
		}
		if !queryparams.ValidGroupBy(groupBy) {
			httpx.WriteError(w, http.StatusBadRequest, "group_by must be one of date, model, key, user, group")
			return
		}
		writeUsageSummary(w, r, store, f, groupBy)
	}
}

// handleUsageByModel 与 summary 同源，固定按模型聚合（忽略请求中的 group_by）。
func handleUsageByModel(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, ok := currentUsageFilter(w, r, store)
		if !ok {
			return
		}
		writeUsageSummary(w, r, store, f, "model")
	}
}

// handleUsageLogs 明细查询：按时间倒序分页。
func handleUsageLogs(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, ok := currentUsageFilter(w, r, store)
		if !ok {
			return
		}
		// 个人明细只返回计入配额的请求，口径与额度/看板一致。
		f.QuotaCounted = true
		page, pageSize, err := queryparams.ParsePagination(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		logs, total, err := store.ListUsageLogs(r.Context(), f, page, pageSize)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		settings, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		names, err := serviceModelNames(r.Context(), store)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		rows := make([]userUsageLogRow, 0, len(logs))
		for i := range logs {
			log := logs[i]
			rows = append(rows, userUsageLogRow{
				ID:                     log.ID,
				UserID:                 log.UserID,
				GroupID:                log.GroupID,
				APIKeyID:               log.APIKeyID,
				ServiceModelID:         log.ServiceModelID,
				ServiceModelName:       names[log.ServiceModelID],
				Agent:                  log.Agent,
				PromptTokens:           log.PromptTokens,
				CompletionTokens:       log.CompletionTokens,
				TotalTokens:            log.TotalTokens,
				PromptCacheReadTokens:  log.PromptCacheReadTokens,
				PromptCacheWriteTokens: log.PromptCacheWriteTokens,
				StatusCode:             log.StatusCode,
				Latency:                log.Latency,
				Currency:               settings.PlatformCurrency,
				CostPlatformNanos:      log.CostPlatformNanos,
				CreatedAt:              log.CreatedAt,
			})
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"logs":      rows,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		})
	}
}

// currentUsageFilter 取当前用户并构造带行级隔离的用量过滤；失败时已写响应，返回 ok=false。
func currentUsageFilter(w http.ResponseWriter, r *http.Request, store *model.Store) (model.UsageFilter, bool) {
	self, ok := currentUser(w, r)
	if !ok {
		return model.UsageFilter{}, false
	}
	f, err := usageFilterForRequest(r, store, self)
	if err != nil {
		if writeResolveError(w, err) {
			return model.UsageFilter{}, false
		}
		var queryErr invalidUsageQueryError
		if errors.As(err, &queryErr) {
			httpx.WriteError(w, http.StatusBadRequest, queryErr.Error())
			return model.UsageFilter{}, false
		}
		// 目标解析的存储故障等内部错误：记日志并返回通用 500 文案，不按客户端参数错误处理。
		writeInternalError(w, err)
		return model.UsageFilter{}, false
	}
	return f, true
}

// writeUsageSummary 执行聚合并写响应（rows 为空时返回空数组而非 null）。
func writeUsageSummary(
	w http.ResponseWriter,
	r *http.Request,
	store *model.Store,
	f model.UsageFilter,
	groupBy string,
) {
	rows, err := store.QueryUsageSummary(r.Context(), f, groupBy)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if groupBy == "date" {
		rows = model.FillMissingUsageSummaryDates(rows, f)
	}
	if rows == nil {
		rows = []model.UsageSummaryRow{}
	}
	// 金额合计与管理面同口径：行内 cost_platform_nanos 已统一到平台结算币种，
	// 跨模型相加有意义；total 由此处按行求和得出，避免多一次聚合查询。
	var total int64
	for i := range rows {
		total += rows[i].CostPlatformNanos
	}
	platform := model.DefaultPlatformCurrency
	if st, getErr := store.GetSettings(r.Context()); getErr == nil && st.PlatformCurrency != "" {
		platform = st.PlatformCurrency
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"group_by":                  groupBy,
		"rows":                      rows,
		"total_cost_platform_nanos": strconv.FormatInt(total, 10),
		"platform_currency":         platform,
	})
}

// invalidUsageQueryError 标记用量查询参数的客户端错误（400），Error 保留 queryparams 的英文提示；
// 项目目标解析失败（含存储故障）不包装，由调用方映射为 4xx 或 500。
type invalidUsageQueryError struct{ err error }

func (e invalidUsageQueryError) Error() string { return e.err.Error() }

func (e invalidUsageQueryError) Unwrap() error { return e.err }

// parseUsageQuery 解析用量过滤参数，把参数校验错误包装为客户端错误。
func parseUsageQuery(r *http.Request, forcedUserID uint) (model.UsageFilter, error) {
	f, err := queryparams.ParseUsageFilter(r, forcedUserID)
	if err != nil {
		return model.UsageFilter{}, invalidUsageQueryError{err: err}
	}
	return f, nil
}

// usageFilterForRequest 解析用量查询过滤并施加行级隔离：
//   - project_admin 带 project_id：按项目 id 过滤（忽略请求中的 user_id）；
//   - user 角色：强制 user_id = self，请求中的 user_id 一律忽略；
//   - admin 角色：`?user_id=` 可指定任意用户，缺省为自己。
func usageFilterForRequest(r *http.Request, store *model.Store, self *model.User) (model.UsageFilter, error) {
	target, err := resolveProjectTarget(r, store, self)
	if err != nil {
		return model.UsageFilter{}, err
	}
	if target != nil {
		return parseUsageQuery(r, target.ID)
	}
	if self.Role == model.RoleAdmin {
		f, err := parseUsageQuery(r, 0)
		if err != nil {
			return f, err
		}
		if f.UserID == 0 {
			f.UserID = self.ID
		}
		return f, nil
	}
	return parseUsageQuery(r, self.ID)
}
