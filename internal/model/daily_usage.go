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
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 用量看板派生日表：按维度预聚合，供报表查询，不替代配额账本 daily_usage_summaries。
//
// 五张实体用量表（daily_usage_models / daily_usage_keys / daily_usage_users /
// daily_usage_groups / daily_usage_agents）的指标列一致：请求数、成功数、失败数、四类 token 计数、
// 延迟合计与延迟样本数、平台结算币金额。成功口径为已记账请求中 HTTP 状态码 200–299
// 的请求，其余（含 0）计入失败。
// daily_usage_errors 只统计失败请求（非 2xx），仅含请求数，不含 token 与金额。
//
// 这些表只记录 CountsTowardQuota()==true 的已记账用量；明细表是权威账本，
// 派生表写入失败不回滚明细。禁止加 gorm.DeletedAt：保留期清理按物理删除。

// DailyUsageModel 按（日期，上游模型，下游模型，端点）聚合的日用量。
type DailyUsageModel struct {
	ID                     uint      `gorm:"primaryKey"`
	Date                   time.Time `gorm:"not null;uniqueIndex:uk_daily_usage_models,priority:1;index:idx_daily_usage_models_date;index:idx_daily_usage_models_model_date,priority:3"`
	ProviderModelID        uint      `gorm:"not null;default:0;uniqueIndex:uk_daily_usage_models,priority:2;index:idx_daily_usage_models_model_date,priority:1"`
	ServiceModelID         uint      `gorm:"not null;default:0;uniqueIndex:uk_daily_usage_models,priority:3;index:idx_daily_usage_models_model_date,priority:2"`
	Endpoint               string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_models,priority:4"`
	RequestCount           int64     `gorm:"not null;default:0"`
	SuccessCount           int64     `gorm:"not null;default:0"`
	FailureCount           int64     `gorm:"not null;default:0"`
	PromptTokens           int64     `gorm:"not null;default:0"`
	CompletionTokens       int64     `gorm:"not null;default:0"`
	TotalTokens            int64     `gorm:"not null;default:0"`
	PromptCacheReadTokens  int64     `gorm:"not null;default:0"`
	PromptCacheWriteTokens int64     `gorm:"not null;default:0"`
	LatencySumMS           int64     `gorm:"not null;default:0"`
	TimedRequests          int64     `gorm:"not null;default:0"`
	CostPlatformNanos      int64     `gorm:"not null;default:0"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (DailyUsageModel) TableName() string { return "daily_usage_models" }

// DailyUsageKey 按（日期，密钥，端点）聚合的日用量。
type DailyUsageKey struct {
	ID                     uint      `gorm:"primaryKey"`
	Date                   time.Time `gorm:"not null;uniqueIndex:uk_daily_usage_keys,priority:1;index:idx_daily_usage_keys_date;index:idx_daily_usage_keys_key_date,priority:2"`
	APIKeyID               uint      `gorm:"not null;default:0;uniqueIndex:uk_daily_usage_keys,priority:2;index:idx_daily_usage_keys_key_date,priority:1"`
	Endpoint               string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_keys,priority:3"`
	RequestCount           int64     `gorm:"not null;default:0"`
	SuccessCount           int64     `gorm:"not null;default:0"`
	FailureCount           int64     `gorm:"not null;default:0"`
	PromptTokens           int64     `gorm:"not null;default:0"`
	CompletionTokens       int64     `gorm:"not null;default:0"`
	TotalTokens            int64     `gorm:"not null;default:0"`
	PromptCacheReadTokens  int64     `gorm:"not null;default:0"`
	PromptCacheWriteTokens int64     `gorm:"not null;default:0"`
	LatencySumMS           int64     `gorm:"not null;default:0"`
	TimedRequests          int64     `gorm:"not null;default:0"`
	CostPlatformNanos      int64     `gorm:"not null;default:0"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (DailyUsageKey) TableName() string { return "daily_usage_keys" }

// DailyUsageUser 按（日期，用户，端点）聚合的日用量。
type DailyUsageUser struct {
	ID                     uint      `gorm:"primaryKey"`
	Date                   time.Time `gorm:"not null;uniqueIndex:uk_daily_usage_users,priority:1;index:idx_daily_usage_users_date;index:idx_daily_usage_users_user_date,priority:2"`
	UserID                 uint      `gorm:"not null;default:0;uniqueIndex:uk_daily_usage_users,priority:2;index:idx_daily_usage_users_user_date,priority:1"`
	Endpoint               string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_users,priority:3"`
	RequestCount           int64     `gorm:"not null;default:0"`
	SuccessCount           int64     `gorm:"not null;default:0"`
	FailureCount           int64     `gorm:"not null;default:0"`
	PromptTokens           int64     `gorm:"not null;default:0"`
	CompletionTokens       int64     `gorm:"not null;default:0"`
	TotalTokens            int64     `gorm:"not null;default:0"`
	PromptCacheReadTokens  int64     `gorm:"not null;default:0"`
	PromptCacheWriteTokens int64     `gorm:"not null;default:0"`
	LatencySumMS           int64     `gorm:"not null;default:0"`
	TimedRequests          int64     `gorm:"not null;default:0"`
	CostPlatformNanos      int64     `gorm:"not null;default:0"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (DailyUsageUser) TableName() string { return "daily_usage_users" }

// DailyUsageGroup 按（日期，分组，端点）聚合的日用量；GroupID=0 表示未分组。
type DailyUsageGroup struct {
	ID                     uint      `gorm:"primaryKey"`
	Date                   time.Time `gorm:"not null;uniqueIndex:uk_daily_usage_groups,priority:1;index:idx_daily_usage_groups_date;index:idx_daily_usage_groups_group_date,priority:2"`
	GroupID                uint      `gorm:"not null;default:0;uniqueIndex:uk_daily_usage_groups,priority:2;index:idx_daily_usage_groups_group_date,priority:1"`
	Endpoint               string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_groups,priority:3"`
	RequestCount           int64     `gorm:"not null;default:0"`
	SuccessCount           int64     `gorm:"not null;default:0"`
	FailureCount           int64     `gorm:"not null;default:0"`
	PromptTokens           int64     `gorm:"not null;default:0"`
	CompletionTokens       int64     `gorm:"not null;default:0"`
	TotalTokens            int64     `gorm:"not null;default:0"`
	PromptCacheReadTokens  int64     `gorm:"not null;default:0"`
	PromptCacheWriteTokens int64     `gorm:"not null;default:0"`
	LatencySumMS           int64     `gorm:"not null;default:0"`
	TimedRequests          int64     `gorm:"not null;default:0"`
	CostPlatformNanos      int64     `gorm:"not null;default:0"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (DailyUsageGroup) TableName() string { return "daily_usage_groups" }

// DailyUsageAgent 按（日期，客户端 Agent，端点）聚合的日用量。
type DailyUsageAgent struct {
	ID                     uint      `gorm:"primaryKey"`
	Date                   time.Time `gorm:"not null;uniqueIndex:uk_daily_usage_agents,priority:1;index:idx_daily_usage_agents_date;index:idx_daily_usage_agents_agent_date,priority:2"`
	Agent                  string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_agents,priority:2;index:idx_daily_usage_agents_agent_date,priority:1"`
	Endpoint               string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_agents,priority:3"`
	RequestCount           int64     `gorm:"not null;default:0"`
	SuccessCount           int64     `gorm:"not null;default:0"`
	FailureCount           int64     `gorm:"not null;default:0"`
	PromptTokens           int64     `gorm:"not null;default:0"`
	CompletionTokens       int64     `gorm:"not null;default:0"`
	TotalTokens            int64     `gorm:"not null;default:0"`
	PromptCacheReadTokens  int64     `gorm:"not null;default:0"`
	PromptCacheWriteTokens int64     `gorm:"not null;default:0"`
	LatencySumMS           int64     `gorm:"not null;default:0"`
	TimedRequests          int64     `gorm:"not null;default:0"`
	CostPlatformNanos      int64     `gorm:"not null;default:0"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (DailyUsageAgent) TableName() string { return "daily_usage_agents" }

// DailyUsageError 按（日期，端点，HTTP 状态码）聚合的失败请求数。
type DailyUsageError struct {
	ID           uint      `gorm:"primaryKey"`
	Date         time.Time `gorm:"not null;uniqueIndex:uk_daily_usage_errors,priority:1;index:idx_daily_usage_errors_date;index:idx_daily_usage_errors_endpoint_status_date,priority:3"`
	Endpoint     string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_daily_usage_errors,priority:2;index:idx_daily_usage_errors_endpoint_status_date,priority:1"`
	StatusCode   int       `gorm:"not null;default:0;uniqueIndex:uk_daily_usage_errors,priority:3;index:idx_daily_usage_errors_endpoint_status_date,priority:2"`
	RequestCount int64     `gorm:"not null;default:0"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (DailyUsageError) TableName() string { return "daily_usage_errors" }

// UpsertUsageDailyStats 累加派生日表：五张实体用量表按各自维度 + endpoint 累加全部指标，
// 非 2xx 请求额外按（日期, endpoint, status_code）累加 daily_usage_errors 的请求数。
//
// 仅记录计入配额的已记账用量（CountsTowardQuota()==false 的内部开销不进入派生表）。
// 旧日汇总表 daily_usage_summaries 不在本方法写入范围内，仍由 UpsertDailyUsage 负责。
func (s *Store) UpsertUsageDailyStats(ctx context.Context, entry *LLMUsageLog) error {
	if entry == nil || !entry.CountsTowardQuota() {
		return nil
	}
	date := entry.CreatedAt
	if date.IsZero() {
		date = time.Now()
	}
	date = localDate(date)

	successCount, failureCount := int64(0), int64(0)
	if entry.StatusCode >= 200 && entry.StatusCode <= 299 {
		successCount = 1
	} else {
		failureCount = 1
	}
	metricUpdates := func() map[string]any {
		return map[string]any{
			"request_count":             gorm.Expr("request_count + 1"),
			"success_count":             gorm.Expr("success_count + ?", successCount),
			"failure_count":             gorm.Expr("failure_count + ?", failureCount),
			"prompt_tokens":             gorm.Expr("prompt_tokens + ?", entry.PromptTokens),
			"completion_tokens":         gorm.Expr("completion_tokens + ?", entry.CompletionTokens),
			"total_tokens":              gorm.Expr("total_tokens + ?", entry.TotalTokens),
			"prompt_cache_read_tokens":  gorm.Expr("prompt_cache_read_tokens + ?", entry.PromptCacheReadTokens),
			"prompt_cache_write_tokens": gorm.Expr("prompt_cache_write_tokens + ?", entry.PromptCacheWriteTokens),
			// 当前每笔记账都记录延迟，timed_requests 与 request_count 同步累加。
			"latency_sum_ms":      gorm.Expr("latency_sum_ms + ?", entry.Latency),
			"timed_requests":      gorm.Expr("timed_requests + 1"),
			"cost_platform_nanos": gorm.Expr("cost_platform_nanos + ?", entry.CostPlatformNanos),
		}
	}
	upsert := func(db *gorm.DB, row any, columns []string, updates map[string]any, table string) error {
		cols := make([]clause.Column, 0, len(columns))
		for _, name := range columns {
			cols = append(cols, clause.Column{Name: name})
		}
		if err := db.
			Clauses(clause.OnConflict{Columns: cols, DoUpdates: clause.Assignments(updates)}).
			Create(row).Error; err != nil {
			return fmt.Errorf("upsert %s: %w", table, err)
		}
		return nil
	}

	return s.WithTx(ctx, func(tx *Store) error {
		db := tx.db.WithContext(ctx)
		if err := upsert(
			db,
			&DailyUsageModel{
				Date: date, ProviderModelID: entry.ProviderModelID, ServiceModelID: entry.ServiceModelID,
				Endpoint:     entry.Endpoint,
				RequestCount: 1, SuccessCount: successCount, FailureCount: failureCount,
				PromptTokens: int64(entry.PromptTokens), CompletionTokens: int64(entry.CompletionTokens),
				TotalTokens:           int64(entry.TotalTokens),
				PromptCacheReadTokens: int64(entry.PromptCacheReadTokens), PromptCacheWriteTokens: int64(entry.PromptCacheWriteTokens),
				LatencySumMS: int64(entry.Latency), TimedRequests: 1,
				CostPlatformNanos: entry.CostPlatformNanos,
			},
			[]string{"date", "provider_model_id", "service_model_id", "endpoint"},
			metricUpdates(), "daily_usage_models",
		); err != nil {
			return err
		}
		if err := upsert(
			db,
			&DailyUsageKey{
				Date: date, APIKeyID: entry.APIKeyID, Endpoint: entry.Endpoint,
				RequestCount: 1, SuccessCount: successCount, FailureCount: failureCount,
				PromptTokens: int64(entry.PromptTokens), CompletionTokens: int64(entry.CompletionTokens),
				TotalTokens:           int64(entry.TotalTokens),
				PromptCacheReadTokens: int64(entry.PromptCacheReadTokens), PromptCacheWriteTokens: int64(entry.PromptCacheWriteTokens),
				LatencySumMS: int64(entry.Latency), TimedRequests: 1,
				CostPlatformNanos: entry.CostPlatformNanos,
			},
			[]string{"date", "api_key_id", "endpoint"},
			metricUpdates(), "daily_usage_keys",
		); err != nil {
			return err
		}
		if err := upsert(
			db,
			&DailyUsageUser{
				Date: date, UserID: entry.UserID, Endpoint: entry.Endpoint,
				RequestCount: 1, SuccessCount: successCount, FailureCount: failureCount,
				PromptTokens: int64(entry.PromptTokens), CompletionTokens: int64(entry.CompletionTokens),
				TotalTokens:           int64(entry.TotalTokens),
				PromptCacheReadTokens: int64(entry.PromptCacheReadTokens), PromptCacheWriteTokens: int64(entry.PromptCacheWriteTokens),
				LatencySumMS: int64(entry.Latency), TimedRequests: 1,
				CostPlatformNanos: entry.CostPlatformNanos,
			},
			[]string{"date", "user_id", "endpoint"},
			metricUpdates(), "daily_usage_users",
		); err != nil {
			return err
		}
		if err := upsert(
			db,
			&DailyUsageGroup{
				Date: date, GroupID: entry.GroupID, Endpoint: entry.Endpoint,
				RequestCount: 1, SuccessCount: successCount, FailureCount: failureCount,
				PromptTokens: int64(entry.PromptTokens), CompletionTokens: int64(entry.CompletionTokens),
				TotalTokens:           int64(entry.TotalTokens),
				PromptCacheReadTokens: int64(entry.PromptCacheReadTokens), PromptCacheWriteTokens: int64(entry.PromptCacheWriteTokens),
				LatencySumMS: int64(entry.Latency), TimedRequests: 1,
				CostPlatformNanos: entry.CostPlatformNanos,
			},
			[]string{"date", "group_id", "endpoint"},
			metricUpdates(), "daily_usage_groups",
		); err != nil {
			return err
		}
		if err := upsert(
			db,
			&DailyUsageAgent{
				Date: date, Agent: entry.Agent, Endpoint: entry.Endpoint,
				RequestCount: 1, SuccessCount: successCount, FailureCount: failureCount,
				PromptTokens: int64(entry.PromptTokens), CompletionTokens: int64(entry.CompletionTokens),
				TotalTokens:           int64(entry.TotalTokens),
				PromptCacheReadTokens: int64(entry.PromptCacheReadTokens), PromptCacheWriteTokens: int64(entry.PromptCacheWriteTokens),
				LatencySumMS: int64(entry.Latency), TimedRequests: 1,
				CostPlatformNanos: entry.CostPlatformNanos,
			},
			[]string{"date", "agent", "endpoint"},
			metricUpdates(), "daily_usage_agents",
		); err != nil {
			return err
		}
		if failureCount > 0 {
			if err := upsert(
				db,
				&DailyUsageError{
					Date: date, Endpoint: entry.Endpoint, StatusCode: entry.StatusCode, RequestCount: 1,
				},
				[]string{"date", "endpoint", "status_code"},
				map[string]any{"request_count": gorm.Expr("request_count + 1")}, "daily_usage_errors",
			); err != nil {
				return err
			}
		}
		return nil
	})
}

// UsageDailyCostDelta 是价格纠错对五张实体用量表的一笔平台结算币成本增量。
// Table 取 "models" / "keys" / "users" / "groups" / "agents"，各自按该表唯一键定位已存在的日聚合行；
// 只累加 cost_platform_nanos，不插入新行（上线前历史明细没有派生行）。
type UsageDailyCostDelta struct {
	Table           string
	Date            time.Time
	ProviderModelID uint
	ServiceModelID  uint
	APIKeyID        uint
	UserID          uint
	GroupID         uint
	Endpoint        string
	Agent           string
	PlatformNanos   int64
}

// ApplyUsageDailyCostDeltas 按表名、日期、各维度 ID、Agent 与端点稳定排序后，逐条增量更新
// 五张实体用量表的 cost_platform_nanos。PlatformNanos 为 0 的项跳过；未命中行计入 skipped
// 并继续（不失败、不插入）；未知表名或 SQL 错误返回 error。
func (s *Store) ApplyUsageDailyCostDeltas(ctx context.Context, deltas []UsageDailyCostDelta) (int, error) {
	skipped := 0
	if len(deltas) == 0 {
		return skipped, nil
	}
	sorted := make([]UsageDailyCostDelta, len(deltas))
	copy(sorted, deltas)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := &sorted[i], &sorted[j]
		if a.Table != b.Table {
			return a.Table < b.Table
		}
		if !a.Date.Equal(b.Date) {
			return a.Date.Before(b.Date)
		}
		if a.ProviderModelID != b.ProviderModelID {
			return a.ProviderModelID < b.ProviderModelID
		}
		if a.ServiceModelID != b.ServiceModelID {
			return a.ServiceModelID < b.ServiceModelID
		}
		if a.APIKeyID != b.APIKeyID {
			return a.APIKeyID < b.APIKeyID
		}
		if a.UserID != b.UserID {
			return a.UserID < b.UserID
		}
		if a.GroupID != b.GroupID {
			return a.GroupID < b.GroupID
		}
		if a.Agent != b.Agent {
			return a.Agent < b.Agent
		}
		return a.Endpoint < b.Endpoint
	})
	for _, d := range sorted {
		if d.PlatformNanos == 0 {
			continue
		}
		var rowModel any
		var where string
		var args []any
		switch d.Table {
		case "models":
			rowModel = &DailyUsageModel{}
			where = "date = ? AND provider_model_id = ? AND service_model_id = ? AND endpoint = ?"
			args = []any{d.Date, d.ProviderModelID, d.ServiceModelID, d.Endpoint}
		case "keys":
			rowModel = &DailyUsageKey{}
			where = "date = ? AND api_key_id = ? AND endpoint = ?"
			args = []any{d.Date, d.APIKeyID, d.Endpoint}
		case "users":
			rowModel = &DailyUsageUser{}
			where = "date = ? AND user_id = ? AND endpoint = ?"
			args = []any{d.Date, d.UserID, d.Endpoint}
		case "groups":
			rowModel = &DailyUsageGroup{}
			where = "date = ? AND group_id = ? AND endpoint = ?"
			args = []any{d.Date, d.GroupID, d.Endpoint}
		case "agents":
			rowModel = &DailyUsageAgent{}
			where = "date = ? AND agent = ? AND endpoint = ?"
			args = []any{d.Date, d.Agent, d.Endpoint}
		default:
			return skipped, fmt.Errorf("apply usage daily cost delta: unknown table %q", d.Table)
		}
		res := s.db.WithContext(ctx).Model(rowModel).Where(where, args...).
			Update("cost_platform_nanos", gorm.Expr("cost_platform_nanos + ?", d.PlatformNanos))
		if res.Error != nil {
			return skipped, fmt.Errorf("apply usage daily cost delta (%s): %w", d.Table, res.Error)
		}
		if res.RowsAffected == 0 {
			skipped++
		}
	}
	return skipped, nil
}
