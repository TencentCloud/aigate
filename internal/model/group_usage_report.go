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

// GroupUsage 是分组树用量报表的单个节点：direct 为分组自身用量，subtree 为自身加全部后代
// （含已软删除后代）之和。只出现在响应里的活跃分组，用量口径为异步日汇总的近似读数。
type GroupUsage struct {
	ID            uint                  `json:"id"`
	Name          string                `json:"name"`
	ParentGroupID uint                  `json:"parent_group_id"`
	Direct        UsageDashboardMetrics `json:"direct"`
	Subtree       UsageDashboardMetrics `json:"subtree"`
}

// plus 返回两份指标之和，用于把后代分组用量累加到祖先子树。
func (m UsageDashboardMetrics) plus(other UsageDashboardMetrics) UsageDashboardMetrics {
	return UsageDashboardMetrics{
		RequestCount:           m.RequestCount + other.RequestCount,
		SuccessCount:           m.SuccessCount + other.SuccessCount,
		FailureCount:           m.FailureCount + other.FailureCount,
		PromptTokens:           m.PromptTokens + other.PromptTokens,
		CompletionTokens:       m.CompletionTokens + other.CompletionTokens,
		TotalTokens:            m.TotalTokens + other.TotalTokens,
		PromptCacheReadTokens:  m.PromptCacheReadTokens + other.PromptCacheReadTokens,
		PromptCacheWriteTokens: m.PromptCacheWriteTokens + other.PromptCacheWriteTokens,
		LatencySumMS:           m.LatencySumMS + other.LatencySumMS,
		TimedRequests:          m.TimedRequests + other.TimedRequests,
		CostPlatformNanos:      m.CostPlatformNanos + other.CostPlatformNanos,
	}
}

// groupUsageAggRow 是 daily_usage_groups 按 group_id 聚合后的扫描目标。
type groupUsageAggRow struct {
	GroupID uint
	UsageDashboardMetrics
}

// groupTreeUsageWhere 组装日表的日期区间条件；end 含全天（半开区间 [start, end+1d)）。
func groupTreeUsageWhere(start, end *time.Time) (string, []any) {
	var clauses []string
	var args []any
	if start != nil {
		clauses = append(clauses, "date >= ?")
		args = append(args, *start)
	}
	if end != nil {
		clauses = append(clauses, "date < ?")
		args = append(args, end.AddDate(0, 0, 1))
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// QueryGroupTreeUsage 查询分组树用量报表（start/end 均可选，end 含全天）。
// 返回全部活跃分组（按 id 升序、零值补齐），Direct 为自身用量，Subtree 为自身加全部后代
// （含已软删除后代）之和；未分组 group_id=0 不进入结果。coverage_start 为过滤区间内
// daily_usage_groups 的最早日期，无数据时为 nil。
func (s *Store) QueryGroupTreeUsage(ctx context.Context, start, end *time.Time) ([]GroupUsage, *string, error) {
	db := s.db.WithContext(ctx)
	where, args := groupTreeUsageWhere(start, end)

	var rows []groupUsageAggRow
	aggSQL := "SELECT group_id, " + dashboardMetricsSelect + " FROM daily_usage_groups" +
		where + " GROUP BY group_id ORDER BY group_id ASC"
	if err := db.Raw(aggSQL, args...).Scan(&rows).Error; err != nil {
		return nil, nil, fmt.Errorf("query group tree usage: %w", err)
	}

	// 覆盖率起点：过滤区间内日表最早日期；用 ORDER BY + LIMIT 1 取原始 date 列，
	// 避免 MIN() 聚合在 SQLite 下退化为字符串。
	var coverageStart *string
	var minDate time.Time
	err := db.Raw("SELECT date FROM daily_usage_groups"+where+" ORDER BY date ASC LIMIT 1", args...).
		Row().Scan(&minDate)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("query group tree usage coverage: %w", err)
	}
	if err == nil {
		formatted := minDate.Format("2006-01-02")
		coverageStart = &formatted
	}

	active, err := s.ListGroups(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("query group tree usage: %w", err)
	}
	tree, err := s.LoadGroupTree(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("query group tree usage: %w", err)
	}
	direct := make(map[uint]UsageDashboardMetrics, len(rows))
	for i := range rows {
		direct[rows[i].GroupID] = rows[i].UsageDashboardMetrics
	}

	groups := make([]GroupUsage, 0, len(active))
	for i := range active {
		g := &active[i]
		var subtree UsageDashboardMetrics
		for _, id := range tree.SubtreeIDs(g.ID) {
			subtree = subtree.plus(direct[id])
		}
		groups = append(groups, GroupUsage{
			ID:            g.ID,
			Name:          g.Name,
			ParentGroupID: g.ParentGroupID,
			Direct:        direct[g.ID],
			Subtree:       subtree,
		})
	}
	return groups, coverageStart, nil
}
