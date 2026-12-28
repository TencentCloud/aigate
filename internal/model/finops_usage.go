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
	"fmt"
	"time"
)

// AggregateUsageCostByUser 按 user_id 聚合 [from, to) 内用量明细的平台结算币种金额（纳元）。
// quotaOnly=true 时只统计 count_toward_quota = true 的行；键 0 也会返回。
func (s *Store) AggregateUsageCostByUser(ctx context.Context, from, to time.Time, quotaOnly bool) (map[uint]int64, error) {
	return s.aggregateUsageCost(ctx, "user_id", from, to, quotaOnly)
}

// AggregateUsageCostByGroup 按 group_id 聚合 [from, to) 内用量明细的平台结算币种金额（纳元）。
// quotaOnly=true 时只统计 count_toward_quota = true 的行；键 0 也会返回。
func (s *Store) AggregateUsageCostByGroup(ctx context.Context, from, to time.Time, quotaOnly bool) (map[uint]int64, error) {
	return s.aggregateUsageCost(ctx, "group_id", from, to, quotaOnly)
}

// aggregateUsageCost 是两条聚合查询的公共实现：column 只由本文件传入固定列名。
func (s *Store) aggregateUsageCost(ctx context.Context, column string, from, to time.Time, quotaOnly bool) (map[uint]int64, error) {
	var rows []struct {
		EntityID  uint
		CostNanos int64
	}
	q := s.db.WithContext(ctx).Model(&LLMUsageLog{}).
		Select(column+" AS entity_id, COALESCE(SUM(cost_platform_nanos), 0) AS cost_nanos").
		Where("created_at >= ? AND created_at < ?", from.UTC(), to.UTC())
	if quotaOnly {
		q = q.Where("count_toward_quota = ?", true)
	}
	if err := q.Group(column).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("aggregate usage cost by %s: %w", column, err)
	}
	out := make(map[uint]int64, len(rows))
	for _, row := range rows {
		out[row.EntityID] = row.CostNanos
	}
	return out, nil
}
