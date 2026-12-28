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
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// legacyUsageTurnPrefix 是历史空 turn_key 行回退轮次键（r:<用量行 id>）的前缀。
const legacyUsageTurnPrefix = "r:"

// UsageTurnRow 是轮次级聚合行：一轮 = 一次用户提问触发的全部 LLM 调用。
// Key 为轮次键（历史空 turn_key 行回退为 r:<用量行 id>）；Calls 为组内调用（时间升序）。
type UsageTurnRow struct {
	Key                                           string
	Source                                        string
	TurnID                                        string
	StartedAt, EndedAt                            time.Time
	DurationMS                                    int
	APIKeyID, UserID, GroupID                     uint
	CallCount, SuccessCount, FailureCount         int
	PromptTokens, CompletionTokens, TotalTokens   int64
	PromptCacheReadTokens, PromptCacheWriteTokens int64
	CostPlatformNanos                             int64
	Calls                                         []LLMUsageLog
}

// usageTurnPageRow 是选轮次页的内部扫描目标。
type usageTurnPageRow struct {
	RoundKey string `gorm:"column:round_key"`
}

// usageTurnKeyExprFor 返回带可选表别名（如 "o."）的轮次分组键方言表达式：新行取 turn_key，
// 历史空 turn_key 行回退为 r:<id>。
func (s *Store) usageTurnKeyExprFor(alias string) string {
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	if s.db.Dialector.Name() == "mysql" {
		return "CASE WHEN " + prefix + "turn_key <> '' THEN " + prefix + "turn_key ELSE CONCAT('r:', " + prefix + "id) END"
	}
	return "CASE WHEN " + prefix + "turn_key <> '' THEN " + prefix + "turn_key ELSE 'r:' || " + prefix + "id END"
}

// usageTurnKeyExpr 是 usageTurnKeyExprFor 的无别名形式。
func (s *Store) usageTurnKeyExpr() string { return s.usageTurnKeyExprFor("") }

// legacyUsageTurnKey 构造历史空 turn_key 行的回退轮次键。
func legacyUsageTurnKey(id uint) string {
	return legacyUsageTurnPrefix + strconv.FormatUint(uint64(id), 10)
}

// usageTurnCallFilter 返回只含调用级条件的筛选（模型、时间段）：轮级归属条件
// （key/user/group）不参与调用筛选，由 usageTurnOwnerKeys 在轮级判定。
func usageTurnCallFilter(f UsageFilter) UsageFilter {
	f.UserID = 0
	f.GroupID = 0
	f.GroupIDs = nil
	f.APIKeyID = 0
	return f
}

// hasUsageTurnOwnershipFilter 报告筛选是否包含轮级归属条件。
func hasUsageTurnOwnershipFilter(f UsageFilter) bool {
	return f.APIKeyID > 0 || f.UserID > 0 || f.GroupID > 0 || len(f.GroupIDs) > 0
}

// usageTurnOwnerKeys 返回按轮级归属筛选命中的轮次键子查询。
//
// 轮次归属调用是「轮内最早一条 api_key_id != 0 的调用；全为 0 时取最早调用」
// （同时间按用量 id 升序）。查询先用归属字段筛候选行，再只保留其中恰为所属轮次归属调用的
// 行：相关子查询按（api_key_id 非零优先，created_at，id）取该轮最早一条。该子查询只看整轮
// 调用，不套用调用级筛选，两类条件互不干扰。
func (s *Store) usageTurnOwnerKeys(ctx context.Context, f UsageFilter) *gorm.DB {
	ownerTurnExpr := s.usageTurnKeyExprFor("o")
	q := s.db.WithContext(ctx).
		Table("llm_usage_logs AS o").
		Select(ownerTurnExpr + " AS round_key").
		Where("o.id = (SELECT o2.id FROM llm_usage_logs AS o2 WHERE " + s.usageTurnKeyExprFor("o2") + " = " +
			ownerTurnExpr + " ORDER BY CASE WHEN o2.api_key_id <> 0 THEN 0 ELSE 1 END, o2.created_at ASC, o2.id ASC LIMIT 1)")
	if f.UserID > 0 {
		q = q.Where("o.user_id = ?", f.UserID)
	}
	if len(f.GroupIDs) > 0 {
		q = q.Where("o.group_id IN ?", f.GroupIDs)
	} else if f.GroupID > 0 {
		q = q.Where("o.group_id = ?", f.GroupID)
	}
	if f.APIKeyID > 0 {
		q = q.Where("o.api_key_id = ?", f.APIKeyID)
	}
	return q
}

// ListUsageTurns 按轮聚合分页查询用量：先按轮次键分页取当前页轮次，再取这些轮次的调用。
//
// 筛选语义（两类条件独立组合）：
//   - key/user/group 是轮级归属：按轮次归属调用命中轮次，命中后调用不再按归属过滤，
//     因此归属筛选单独使用时会返回该轮全部调用（含归属字段为 0 的内部路由调用）；
//   - 模型与日期是调用级条件：轮内至少有一条匹配调用才入选，轮次汇总与 Calls 只含匹配调用，
//     排序用的最大 created_at 也取匹配调用；归属判定不受调用级条件影响。
func (s *Store) ListUsageTurns(ctx context.Context, f UsageFilter, page, pageSize int) ([]UsageTurnRow, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 50
	}
	turnExpr := s.usageTurnKeyExpr()
	callFilter := usageTurnCallFilter(f)
	// 轮次入选范围 = 调用级条件（轮内至少一条匹配调用）∩ 归属条件（按整轮归属调用）：
	// 两个条件分别求值后组合，互不嵌套。
	turnScope := func() *gorm.DB {
		q := s.applyUsageFilter(s.db.WithContext(ctx).Model(&LLMUsageLog{}), callFilter, "created_at")
		if hasUsageTurnOwnershipFilter(f) {
			q = q.Where(turnExpr+" IN (?)", s.usageTurnOwnerKeys(ctx, f))
		}
		return q
	}

	var total int64
	if err := turnScope().
		Select("COUNT(DISTINCT " + turnExpr + ")").
		Scan(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count usage turns: %w", err)
	}
	if total == 0 {
		return []UsageTurnRow{}, 0, nil
	}

	var pageRows []usageTurnPageRow
	if err := turnScope().
		Select(turnExpr + " AS round_key").
		Group(turnExpr).
		Order("MAX(created_at) DESC, round_key DESC").
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		Scan(&pageRows).Error; err != nil {
		return nil, 0, fmt.Errorf("select usage turn page: %w", err)
	}
	if len(pageRows) == 0 {
		return []UsageTurnRow{}, total, nil
	}

	keys := make([]string, 0, len(pageRows))
	var turnKeys []string
	var legacyIDs []uint
	for _, row := range pageRows {
		keys = append(keys, row.RoundKey)
		if !strings.HasPrefix(row.RoundKey, legacyUsageTurnPrefix) {
			turnKeys = append(turnKeys, row.RoundKey)
			continue
		}
		id, err := strconv.ParseUint(strings.TrimPrefix(row.RoundKey, legacyUsageTurnPrefix), 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("parse legacy usage turn key %q: %w", row.RoundKey, err)
		}
		legacyIDs = append(legacyIDs, uint(id))
	}

	// 取调用时只保留调用级条件：归属条件已在轮级命中，命中轮的调用（含内部调用）要完整取出。
	callsQuery := s.applyUsageFilter(s.db.WithContext(ctx).Model(&LLMUsageLog{}), callFilter, "created_at")
	switch {
	case len(turnKeys) > 0 && len(legacyIDs) > 0:
		callsQuery = callsQuery.Where("(turn_key IN ? OR (turn_key = '' AND id IN ?))", turnKeys, legacyIDs)
	case len(turnKeys) > 0:
		callsQuery = callsQuery.Where("turn_key IN ?", turnKeys)
	default:
		callsQuery = callsQuery.Where("turn_key = '' AND id IN ?", legacyIDs)
	}
	var calls []LLMUsageLog
	if err := callsQuery.Order("created_at ASC, id ASC").Find(&calls).Error; err != nil {
		return nil, 0, fmt.Errorf("list usage turn calls: %w", err)
	}

	byKey := make(map[string][]LLMUsageLog, len(keys))
	for i := range calls {
		key := calls[i].TurnKey
		if key == "" {
			key = legacyUsageTurnKey(calls[i].ID)
		}
		byKey[key] = append(byKey[key], calls[i])
	}
	turns := make([]UsageTurnRow, 0, len(keys))
	for _, key := range keys {
		group := byKey[key]
		if len(group) == 0 {
			continue
		}
		turns = append(turns, aggregateUsageTurn(key, group))
	}
	return turns, total, nil
}

// aggregateUsageTurn 汇总一轮调用：2xx 计成功；tokens/cost 求和；
// started=min(created_at-latency)、ended=max(created_at)、duration>=0；
// 轮级归属取最早一条 api_key_id!=0 的调用，全 0 时回到最早调用。
func aggregateUsageTurn(key string, calls []LLMUsageLog) UsageTurnRow {
	row := UsageTurnRow{
		Key:       key,
		CallCount: len(calls),
	}
	row.StartedAt = calls[0].CreatedAt.Add(-time.Duration(calls[0].Latency) * time.Millisecond)
	row.EndedAt = calls[0].CreatedAt
	for _, c := range calls {
		started := c.CreatedAt.Add(-time.Duration(c.Latency) * time.Millisecond)
		if started.Before(row.StartedAt) {
			row.StartedAt = started
		}
		if c.CreatedAt.After(row.EndedAt) {
			row.EndedAt = c.CreatedAt
		}
		if c.StatusCode >= 200 && c.StatusCode < 300 {
			row.SuccessCount++
		} else {
			row.FailureCount++
		}
		row.PromptTokens += int64(c.PromptTokens)
		row.CompletionTokens += int64(c.CompletionTokens)
		row.TotalTokens += int64(c.TotalTokens)
		row.PromptCacheReadTokens += int64(c.PromptCacheReadTokens)
		row.PromptCacheWriteTokens += int64(c.PromptCacheWriteTokens)
		row.CostPlatformNanos += c.CostPlatformNanos
	}
	row.DurationMS = int(row.EndedAt.Sub(row.StartedAt).Milliseconds())
	if row.DurationMS < 0 {
		row.DurationMS = 0
	}
	owner := calls[0]
	for _, c := range calls {
		if c.APIKeyID != 0 {
			owner = c
			break
		}
	}
	row.APIKeyID, row.UserID, row.GroupID = owner.APIKeyID, owner.UserID, owner.GroupID
	for _, c := range calls {
		if row.Source == "" && c.TurnSource != "" {
			row.Source = c.TurnSource
		}
		if row.TurnID == "" && c.TurnID != "" {
			row.TurnID = c.TurnID
		}
	}
	row.Calls = calls
	return row
}
