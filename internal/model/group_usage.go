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

	"gorm.io/gorm"
)

// groupIDsUsageWindowQuery 构造按分组 ID 集合与半开窗口 [from, to) 过滤的用量明细查询。
// 只统计 count_toward_quota=true 的用量；to=nil 表示无上界。
func (s *Store) groupIDsUsageWindowQuery(
	ctx context.Context,
	groupIDs []uint,
	from time.Time,
	to *time.Time,
) *gorm.DB {
	q := s.db.WithContext(ctx).Model(&LLMUsageLog{}).
		Where("group_id IN ? AND created_at >= ?", groupIDs, from).
		Where("count_toward_quota = ?", true)
	if to != nil {
		q = q.Where("created_at < ?", *to)
	}
	return q
}

// SumGroupIDsTokensInWindow 统计一组分组在 [from, to) 的 token 总量（祖先预算向上汇总用）。
// groupIDs 为空时直接返回 0。
func (s *Store) SumGroupIDsTokensInWindow(
	ctx context.Context,
	groupIDs []uint,
	from time.Time,
	to *time.Time,
) (int64, error) {
	if len(groupIDs) == 0 {
		return 0, nil
	}
	var total int64
	if err := s.groupIDsUsageWindowQuery(ctx, groupIDs, from, to).
		Select("COALESCE(SUM(total_tokens), 0)").Scan(&total).Error; err != nil {
		return 0, fmt.Errorf("sum group ids tokens: %w", err)
	}
	return total, nil
}

// SumGroupIDsCostNanosInWindow 统计一组分组在 [from, to) 的平台结算币种金额（纳元）。
// groupIDs 为空时直接返回 0。
func (s *Store) SumGroupIDsCostNanosInWindow(
	ctx context.Context,
	groupIDs []uint,
	from time.Time,
	to *time.Time,
) (int64, error) {
	if len(groupIDs) == 0 {
		return 0, nil
	}
	var total int64
	if err := s.groupIDsUsageWindowQuery(ctx, groupIDs, from, to).
		Select("COALESCE(SUM(cost_platform_nanos), 0)").Scan(&total).Error; err != nil {
		return 0, fmt.Errorf("sum group ids cost nanos: %w", err)
	}
	return total, nil
}
