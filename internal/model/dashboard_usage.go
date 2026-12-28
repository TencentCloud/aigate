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
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 用量看板聚合查询：读取 daily_usage_* 派生日表，按维度返回区间聚合行、总计、
// 覆盖起点与失败状态码分布。表名与列名均来自白名单 switch，不拼接外部输入。

// UsageDashboardFilter 是用量看板查询条件。
// 实体过滤与端点过滤均以指针区分「未传」与显式 0/空串。
type UsageDashboardFilter struct {
	GroupBy         string
	StartDate       *time.Time
	EndDate         *time.Time
	ProviderModelID *uint
	ServiceModelID  *uint
	APIKeyID        *uint
	UserID          *uint
	GroupID         *uint
	Endpoint        *string
	Agent           *string
	Sort            string
	Order           string
	Limit           int
	Offset          int
}

// UsageDashboardMetrics 是看板行与总计共用的指标集合。
type UsageDashboardMetrics struct {
	RequestCount           int64 `json:"request_count"`
	SuccessCount           int64 `json:"success_count"`
	FailureCount           int64 `json:"failure_count"`
	PromptTokens           int64 `json:"prompt_tokens"`
	CompletionTokens       int64 `json:"completion_tokens"`
	TotalTokens            int64 `json:"total_tokens"`
	PromptCacheReadTokens  int64 `json:"prompt_cache_read_tokens"`
	PromptCacheWriteTokens int64 `json:"prompt_cache_write_tokens"`
	LatencySumMS           int64 `json:"latency_sum_ms"`
	TimedRequests          int64 `json:"timed_requests"`
	CostPlatformNanos      int64 `json:"cost_platform_nanos,string"`
}

// UsageDashboardRow 是看板的一行：指标加上可空维度指针。
// 维度指针仅在当前分组维度上非 nil；0 与空串也要输出，故用指针 + omitempty。
type UsageDashboardRow struct {
	Date            *string `json:"date,omitempty"`
	ProviderModelID *uint   `json:"provider_model_id,omitempty"`
	ServiceModelID  *uint   `json:"service_model_id,omitempty"`
	APIKeyID        *uint   `json:"api_key_id,omitempty"`
	UserID          *uint   `json:"user_id,omitempty"`
	GroupID         *uint   `json:"group_id,omitempty"`
	Endpoint        *string `json:"endpoint,omitempty"`
	Agent           *string `json:"agent,omitempty"`
	UsageDashboardMetrics
}

// UsageStatusCodeRow 是地址端点维度展开后的失败状态码分布行。
type UsageStatusCodeRow struct {
	Date         *string `json:"date,omitempty"`
	Endpoint     *string `json:"endpoint,omitempty"`
	StatusCode   int     `json:"status_code"`
	RequestCount int64   `json:"request_count"`
}

// UsageDashboardResult 是看板查询结果；Rows 与 StatusCodeRows 无数据时为空切片。
type UsageDashboardResult struct {
	RowCount       int
	Totals         UsageDashboardMetrics
	CoverageStart  *string
	Rows           []UsageDashboardRow
	StatusCodeRows []UsageStatusCodeRow
}

type dashboardQuerySpec struct {
	table      string
	dims       []string
	isErrors   bool
	allowAPI   bool
	allowUser  bool
	allowGrp   bool
	allowMod   bool
	allowAgent bool
}

// dashboardMetricsSelect 是四张实体用量表的聚合列，别名与 UsageDashboardMetrics 字段对应。
const dashboardMetricsSelect = "COALESCE(SUM(request_count), 0) AS request_count, " +
	"COALESCE(SUM(success_count), 0) AS success_count, " +
	"COALESCE(SUM(failure_count), 0) AS failure_count, " +
	"COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, " +
	"COALESCE(SUM(completion_tokens), 0) AS completion_tokens, " +
	"COALESCE(SUM(total_tokens), 0) AS total_tokens, " +
	"COALESCE(SUM(prompt_cache_read_tokens), 0) AS prompt_cache_read_tokens, " +
	"COALESCE(SUM(prompt_cache_write_tokens), 0) AS prompt_cache_write_tokens, " +
	"COALESCE(SUM(latency_sum_ms), 0) AS latency_sum_ms, " +
	"COALESCE(SUM(timed_requests), 0) AS timed_requests, " +
	"COALESCE(SUM(cost_platform_nanos), 0) AS cost_platform_nanos"

const dashboardErrorsSelect = "COALESCE(SUM(request_count), 0) AS request_count"

// dashboardSpec 按白名单把分组维度映射到数据表、分组列与允许的实体过滤。
func dashboardSpec(groupBy string, f UsageDashboardFilter) (dashboardQuerySpec, error) {
	switch groupBy {
	case "", "date":
		if f.Agent != nil {
			return dashboardQuerySpec{table: "daily_usage_agents", dims: []string{"date"}, allowAgent: true}, nil
		}
		spec := dashboardQuerySpec{dims: []string{"date"}, table: "daily_usage_keys"}
		switch {
		case f.ProviderModelID != nil || f.ServiceModelID != nil:
			spec.table = "daily_usage_models"
			spec.allowMod = true
		case f.APIKeyID != nil:
			spec.allowAPI = true
		case f.UserID != nil:
			spec.table = "daily_usage_users"
			spec.allowUser = true
		case f.GroupID != nil:
			spec.table = "daily_usage_groups"
			spec.allowGrp = true
		}
		return spec, nil
	case "model":
		return dashboardQuerySpec{table: "daily_usage_models", dims: []string{"provider_model_id", "service_model_id"}, allowMod: true}, nil
	case "key":
		return dashboardQuerySpec{table: "daily_usage_keys", dims: []string{"api_key_id"}, allowAPI: true}, nil
	case "user":
		return dashboardQuerySpec{table: "daily_usage_users", dims: []string{"user_id"}, allowUser: true}, nil
	case "group":
		return dashboardQuerySpec{table: "daily_usage_groups", dims: []string{"group_id"}, allowGrp: true}, nil
	case "endpoint":
		return dashboardQuerySpec{table: "daily_usage_keys", dims: []string{"endpoint"}}, nil
	case "agent":
		return dashboardQuerySpec{table: "daily_usage_agents", dims: []string{"agent"}, allowAgent: true}, nil
	case "status_code":
		return dashboardQuerySpec{table: "daily_usage_errors", dims: []string{"date", "endpoint", "status_code"}, isErrors: true}, nil
	default:
		return dashboardQuerySpec{}, invalidInput("invalid group_by %q", groupBy)
	}
}

// dashboardSortClause 生成 ORDER BY：date 与 status_code 固定按维度升序；
// 其余维度支持 cost/requests/tokens/success_rate/dimension 与 asc/desc。
func dashboardSortClause(spec dashboardQuerySpec, groupBy, sortField, order string) (string, error) {
	dir := "DESC"
	if strings.EqualFold(order, "asc") {
		dir = "ASC"
	} else if order != "" && !strings.EqualFold(order, "desc") {
		return "", invalidInput("invalid order %q", order)
	}
	switch groupBy {
	case "", "date":
		return " ORDER BY date ASC", nil
	case "status_code":
		return " ORDER BY status_code ASC, date ASC, endpoint ASC", nil
	}
	dimsAsc := strings.Join(spec.dims, " ASC, ") + " ASC"
	switch sortField {
	case "", "cost":
		return " ORDER BY SUM(cost_platform_nanos) " + dir + ", " + dimsAsc, nil
	case "requests":
		return " ORDER BY SUM(request_count) " + dir + ", " + dimsAsc, nil
	case "tokens":
		return " ORDER BY SUM(total_tokens) " + dir + ", " + dimsAsc, nil
	case "success_rate":
		expr := "CASE WHEN SUM(request_count) > 0 THEN SUM(success_count) * 1.0 / SUM(request_count) ELSE 0 END"
		return " ORDER BY " + expr + " " + dir + ", " + dimsAsc, nil
	case "dimension":
		cols := make([]string, len(spec.dims))
		for i, d := range spec.dims {
			cols[i] = d + " " + dir
		}
		return " ORDER BY " + strings.Join(cols, ", "), nil
	default:
		return "", invalidInput("invalid sort %q", sortField)
	}
}

// dashboardWhere 组装参数化 WHERE 子句；过滤列由 spec 白名单控制。
func dashboardWhere(spec dashboardQuerySpec, f UsageDashboardFilter) (string, []any, error) {
	var clauses []string
	var args []any
	add := func(col string, v any) {
		clauses = append(clauses, col+" = ?")
		args = append(args, v)
	}
	if f.StartDate != nil {
		clauses = append(clauses, "date >= ?")
		args = append(args, *f.StartDate)
	}
	if f.EndDate != nil {
		clauses = append(clauses, "date < ?")
		args = append(args, f.EndDate.AddDate(0, 0, 1))
	}
	if f.ProviderModelID != nil {
		if !spec.allowMod {
			return "", nil, invalidInput("provider_model_id filter is not allowed for this group_by")
		}
		add("provider_model_id", *f.ProviderModelID)
	}
	if f.ServiceModelID != nil {
		if !spec.allowMod {
			return "", nil, invalidInput("service_model_id filter is not allowed for this group_by")
		}
		add("service_model_id", *f.ServiceModelID)
	}
	if f.APIKeyID != nil {
		if !spec.allowAPI {
			return "", nil, invalidInput("api_key_id filter is not allowed for this group_by")
		}
		add("api_key_id", *f.APIKeyID)
	}
	if f.UserID != nil {
		if !spec.allowUser {
			return "", nil, invalidInput("user_id filter is not allowed for this group_by")
		}
		add("user_id", *f.UserID)
	}
	if f.GroupID != nil {
		if !spec.allowGrp {
			return "", nil, invalidInput("group_id filter is not allowed for this group_by")
		}
		add("group_id", *f.GroupID)
	}
	if f.Endpoint != nil {
		add("endpoint", *f.Endpoint)
	}
	if f.Agent != nil {
		if !spec.allowAgent {
			return "", nil, invalidInput("agent filter is not allowed for this group_by")
		}
		add("agent", *f.Agent)
	}
	if len(clauses) == 0 {
		return "", nil, nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args, nil
}

// dashboardAggRow 是内部扫描目标：维度用非指针，避免驱动扫描空值问题。
type dashboardAggRow struct {
	Date            *time.Time
	ProviderModelID uint
	ServiceModelID  uint
	APIKeyID        uint
	UserID          uint
	GroupID         uint
	Endpoint        string
	Agent           string
	StatusCode      int
	UsageDashboardMetrics
}

// QueryUsageDashboard 按维度聚合派生日表；limit/offset 只影响返回行，
// RowCount 与 Totals 始终按完整过滤集合计算。
func (s *Store) QueryUsageDashboard(ctx context.Context, f UsageDashboardFilter) (UsageDashboardResult, error) {
	result := UsageDashboardResult{
		Rows:           []UsageDashboardRow{},
		StatusCodeRows: []UsageStatusCodeRow{},
	}
	groupBy := f.GroupBy
	if groupBy == "" {
		groupBy = "date"
	}
	spec, err := dashboardSpec(groupBy, f)
	if err != nil {
		return result, err
	}
	where, whereArgs, err := dashboardWhere(spec, f)
	if err != nil {
		return result, err
	}
	order, err := dashboardSortClause(spec, groupBy, f.Sort, f.Order)
	if err != nil {
		return result, err
	}
	limit := f.Limit
	if limit < 1 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	db := s.db.WithContext(ctx)
	sumSelect := dashboardMetricsSelect
	if spec.isErrors {
		sumSelect = dashboardErrorsSelect
	}

	// 完整集合的指标总和，不受 limit/offset 影响。
	if err := db.Raw("SELECT "+sumSelect+" FROM "+spec.table+where, whereArgs...).Scan(&result.Totals).Error; err != nil {
		return result, fmt.Errorf("query usage dashboard totals: %w", err)
	}
	// 分组行数同样按完整过滤集合统计。
	countSQL := "SELECT COUNT(*) FROM (SELECT 1 FROM " + spec.table + where +
		" GROUP BY " + strings.Join(spec.dims, ", ") + ") AS dashboard_groups"
	if err := db.Raw(countSQL, whereArgs...).Scan(&result.RowCount).Error; err != nil {
		return result, fmt.Errorf("query usage dashboard row count: %w", err)
	}
	// 覆盖率起点：当前过滤集合内数据表的最早日期。
	// 用 ORDER BY + LIMIT 1 取原始 date 列，避免 MIN() 聚合在 SQLite 下退化为字符串。
	var minDate time.Time
	err = db.Raw("SELECT date FROM "+spec.table+where+" ORDER BY date ASC LIMIT 1", whereArgs...).Row().Scan(&minDate)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, fmt.Errorf("query usage dashboard coverage: %w", err)
	}
	if err == nil {
		start := minDate.Format("2006-01-02")
		result.CoverageStart = &start
	}

	cols := strings.Join(spec.dims, ", ")
	rowsSQL := "SELECT " + cols + ", " + sumSelect + " FROM " + spec.table + where +
		" GROUP BY " + cols + order + " LIMIT ? OFFSET ?"
	rowsArgs := append(append([]any{}, whereArgs...), limit, offset)
	var aggRows []dashboardAggRow
	if err := db.Raw(rowsSQL, rowsArgs...).Scan(&aggRows).Error; err != nil {
		return result, fmt.Errorf("query usage dashboard rows: %w", err)
	}

	if spec.isErrors {
		for _, a := range aggRows {
			result.StatusCodeRows = append(result.StatusCodeRows, UsageStatusCodeRow{
				Date:         stringPtr(formatDashboardDate(a.Date)),
				Endpoint:     stringPtr(a.Endpoint),
				StatusCode:   a.StatusCode,
				RequestCount: a.RequestCount,
			})
		}
		return result, nil
	}

	for _, a := range aggRows {
		row := UsageDashboardRow{UsageDashboardMetrics: a.UsageDashboardMetrics}
		switch groupBy {
		case "date":
			row.Date = stringPtr(formatDashboardDate(a.Date))
		case "model":
			row.ProviderModelID = uintPtr(a.ProviderModelID)
			row.ServiceModelID = uintPtr(a.ServiceModelID)
		case "key":
			row.APIKeyID = uintPtr(a.APIKeyID)
		case "user":
			row.UserID = uintPtr(a.UserID)
		case "group":
			row.GroupID = uintPtr(a.GroupID)
		case "endpoint":
			row.Endpoint = stringPtr(a.Endpoint)
		case "agent":
			row.Agent = stringPtr(a.Agent)
		}
		result.Rows = append(result.Rows, row)
	}
	return result, nil
}

func formatDashboardDate(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func stringPtr(s string) *string { return &s }
func uintPtr(v uint) *uint       { return &v }
