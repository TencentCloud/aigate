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

// Agent 调用汇总与密钥授权查询：供管理面 Summary 页只读使用。
//
// 汇总只读取当前保留期内的 agent_calls；失败口径为 is_error = true 或 error_kind 非空。
// 最近失败的密钥/用户名称与授权查询的所有者名称有意不过滤软删除，保留历史归属显示。

package model

import (
	"context"
	"fmt"
	"math"
	"time"

	"gorm.io/gorm"
)

// AgentCallSummaryFilter 是 Agent 调用汇总的筛选条件。
type AgentCallSummaryFilter struct {
	AgentID    uint
	Start, End *time.Time // [Start, End) UTC，nil 表示该侧不限
}

// AgentCallSummary 是一台 Agent 在筛选区间内的调用汇总。
type AgentCallSummary struct {
	TotalCalls     int64
	ErrorCalls     int64
	AvgLatencyMS   int64
	ByMethod       []AgentMethodCallStat
	ByErrorKind    []AgentErrorKindStat
	RecentFailures []AgentRecentFailure
}

// AgentMethodCallStat 是按 JSON-RPC 方法分组的调用统计。
type AgentMethodCallStat struct {
	Method       string
	Calls        int64
	Errors       int64
	AvgLatencyMS int64
}

// AgentErrorKindStat 是按错误类型分组的失败统计。
type AgentErrorKindStat struct {
	ErrorKind string
	Calls     int64
}

// AgentRecentFailure 是一条最近失败明细，名称在物理行缺失时为空串。
type AgentRecentFailure struct {
	CreatedAt  time.Time
	Method     string
	ErrorKind  string
	StatusCode int
	APIKeyID   uint
	APIKeyName string
	UserID     uint
	UserName   string
	UserType   string
	LatencyMS  int
	RequestID  string
}

// AgentKeyAuthorization 是一条当前有效的密钥授权及其所有者信息。
type AgentKeyAuthorization struct {
	APIKeyID      uint
	APIKeyName    string
	APIKeyPrefix  string
	APIKeyEnabled bool
	UserID        uint
	UserName      string
	UserType      string
}

// agentCallAggregate 是区间总计的扫描目标。
type agentCallAggregate struct {
	TotalCalls int64
	ErrorCalls int64
	AvgLatency float64
}

// agentMethodAggregate 是按方法分组的扫描目标。
type agentMethodAggregate struct {
	Method     string
	Calls      int64
	Errors     int64
	AvgLatency float64
}

// agentErrorKindAggregate 是按错误类型分组的扫描目标。
type agentErrorKindAggregate struct {
	ErrorKind string
	Calls     int64
}

// agentFailureRow 是最近失败明细的扫描目标（只取展示字段）。
type agentFailureRow struct {
	CreatedAt  time.Time
	Method     string
	ErrorKind  string
	StatusCode int
	APIKeyID   uint
	UserID     uint
	LatencyMS  int
	RequestID  string
}

// agentKeyNameRow 是挂载密钥名称所需的键值行。
type agentKeyNameRow struct {
	ID   uint
	Name string
}

// agentUserNameRow 是挂载用户展示信息所需的键值行。
type agentUserNameRow struct {
	ID       uint
	Username string
	Type     string
}

// agentAuthKeyRow 是授权列表所需的密钥展示字段（不含 token 哈希）。
type agentAuthKeyRow struct {
	ID               uint
	Name             string
	UserID           uint
	ProxyTokenPrefix string
	Enabled          bool
}

// agentAuthGrantRow 是一条密钥授权的扫描目标。
type agentAuthGrantRow struct {
	APIKeyID uint
}

// agentCallScope 返回按 Agent 与时间区间限定的 agent_calls 查询。
func (s *Store) agentCallScope(ctx context.Context, filter AgentCallSummaryFilter) *gorm.DB {
	q := s.db.WithContext(ctx).Model(&AgentCall{}).Where("agent_id = ?", filter.AgentID)
	if filter.Start != nil {
		q = q.Where("created_at >= ?", *filter.Start)
	}
	if filter.End != nil {
		q = q.Where("created_at < ?", *filter.End)
	}
	return q
}

// agentFailureCond 是失败口径：上游调用返回错误或网关侧错误类型非空。
const agentFailureCond = "is_error = ? OR error_kind <> ?"

// SummarizeAgentCalls 汇总一台 Agent 在筛选区间内的调用情况。
// 平均耗时四舍五入到整数毫秒；所有返回切片至少是空切片。
func (s *Store) SummarizeAgentCalls(ctx context.Context, filter AgentCallSummaryFilter) (AgentCallSummary, error) {
	summary := AgentCallSummary{
		ByMethod:       make([]AgentMethodCallStat, 0),
		ByErrorKind:    make([]AgentErrorKindStat, 0),
		RecentFailures: make([]AgentRecentFailure, 0),
	}

	var agg agentCallAggregate
	if err := s.agentCallScope(ctx, filter).
		Select("COUNT(*) AS total_calls, "+
			"COALESCE(SUM(CASE WHEN "+agentFailureCond+" THEN 1 ELSE 0 END), 0) AS error_calls, "+
			"COALESCE(AVG(latency_ms), 0) AS avg_latency", true, "").
		Scan(&agg).Error; err != nil {
		return AgentCallSummary{}, fmt.Errorf("summarize agent calls: %w", err)
	}
	summary.TotalCalls = agg.TotalCalls
	summary.ErrorCalls = agg.ErrorCalls
	summary.AvgLatencyMS = int64(math.Round(agg.AvgLatency))

	var methodRows []agentMethodAggregate
	if err := s.agentCallScope(ctx, filter).
		Select("method AS method, COUNT(*) AS calls, "+
			"COALESCE(SUM(CASE WHEN "+agentFailureCond+" THEN 1 ELSE 0 END), 0) AS errors, "+
			"COALESCE(AVG(latency_ms), 0) AS avg_latency", true, "").
		Group("method").
		Order("calls DESC, method ASC").
		Scan(&methodRows).Error; err != nil {
		return AgentCallSummary{}, fmt.Errorf("summarize agent calls by method: %w", err)
	}
	for _, row := range methodRows {
		summary.ByMethod = append(summary.ByMethod, AgentMethodCallStat{
			Method:       row.Method,
			Calls:        row.Calls,
			Errors:       row.Errors,
			AvgLatencyMS: int64(math.Round(row.AvgLatency)),
		})
	}

	var errorRows []agentErrorKindAggregate
	if err := s.agentCallScope(ctx, filter).
		Where(agentFailureCond, true, "").
		Select("error_kind AS error_kind, COUNT(*) AS calls").
		Group("error_kind").
		Order("calls DESC, error_kind ASC").
		Scan(&errorRows).Error; err != nil {
		return AgentCallSummary{}, fmt.Errorf("summarize agent calls by error kind: %w", err)
	}
	for _, row := range errorRows {
		summary.ByErrorKind = append(summary.ByErrorKind, AgentErrorKindStat{
			ErrorKind: row.ErrorKind,
			Calls:     row.Calls,
		})
	}

	var failureRows []agentFailureRow
	if err := s.agentCallScope(ctx, filter).
		Where(agentFailureCond, true, "").
		Select("created_at, method, error_kind, status_code, api_key_id, user_id, latency_ms, request_id").
		Order("created_at DESC, id DESC").
		Limit(50).
		Scan(&failureRows).Error; err != nil {
		return AgentCallSummary{}, fmt.Errorf("list recent agent failures: %w", err)
	}
	if len(failureRows) == 0 {
		return summary, nil
	}

	keyIDs := make([]uint, 0, len(failureRows))
	userIDs := make([]uint, 0, len(failureRows))
	seenKeys := make(map[uint]bool, len(failureRows))
	seenUsers := make(map[uint]bool, len(failureRows))
	for _, row := range failureRows {
		if row.APIKeyID != 0 && !seenKeys[row.APIKeyID] {
			seenKeys[row.APIKeyID] = true
			keyIDs = append(keyIDs, row.APIKeyID)
		}
		if row.UserID != 0 && !seenUsers[row.UserID] {
			seenUsers[row.UserID] = true
			userIDs = append(userIDs, row.UserID)
		}
	}

	keyNames := make(map[uint]string, len(keyIDs))
	if len(keyIDs) > 0 {
		// 名称查询不过滤软删除：审计明细保留已删除密钥/用户的最后名称。
		var rows []agentKeyNameRow
		if err := s.db.WithContext(ctx).Unscoped().Model(&APIKey{}).
			Select("id, name").
			Where("id IN ?", keyIDs).
			Scan(&rows).Error; err != nil {
			return AgentCallSummary{}, fmt.Errorf("resolve agent failure api key names: %w", err)
		}
		for _, row := range rows {
			keyNames[row.ID] = row.Name
		}
	}

	users := make(map[uint]agentUserNameRow, len(userIDs))
	if len(userIDs) > 0 {
		var rows []agentUserNameRow
		if err := s.db.WithContext(ctx).Unscoped().Model(&User{}).
			Select("id, username, type").
			Where("id IN ?", userIDs).
			Scan(&rows).Error; err != nil {
			return AgentCallSummary{}, fmt.Errorf("resolve agent failure user names: %w", err)
		}
		for _, row := range rows {
			users[row.ID] = row
		}
	}

	for _, row := range failureRows {
		user := users[row.UserID]
		summary.RecentFailures = append(summary.RecentFailures, AgentRecentFailure{
			CreatedAt:  row.CreatedAt,
			Method:     row.Method,
			ErrorKind:  row.ErrorKind,
			StatusCode: row.StatusCode,
			APIKeyID:   row.APIKeyID,
			APIKeyName: keyNames[row.APIKeyID],
			UserID:     row.UserID,
			UserName:   user.Username,
			UserType:   user.Type,
			LatencyMS:  row.LatencyMS,
			RequestID:  row.RequestID,
		})
	}
	return summary, nil
}

// ListAgentKeyAuthorizations 返回一台 Agent 当前有效的密钥授权（未软删除），按 api_key_id 升序。
// 只保留未软删除的密钥（被禁用的密钥仍返回）；密钥与所有者的名称允许软删除行，物理缺失留空。
func (s *Store) ListAgentKeyAuthorizations(ctx context.Context, agentID uint) ([]AgentKeyAuthorization, error) {
	grants := make([]agentAuthGrantRow, 0)
	if err := s.db.WithContext(ctx).Model(&APIKeyAgent{}).
		Select("api_key_id").
		Where("agent_id = ?", agentID).
		Order("api_key_id ASC").
		Scan(&grants).Error; err != nil {
		return nil, fmt.Errorf("list agent key authorizations: %w", err)
	}
	authorizations := make([]AgentKeyAuthorization, 0)
	if len(grants) == 0 {
		return authorizations, nil
	}

	keyIDs := make([]uint, 0, len(grants))
	seenKeys := make(map[uint]bool, len(grants))
	for _, grant := range grants {
		if grant.APIKeyID == 0 || seenKeys[grant.APIKeyID] {
			continue
		}
		seenKeys[grant.APIKeyID] = true
		keyIDs = append(keyIDs, grant.APIKeyID)
	}

	keys := make(map[uint]agentAuthKeyRow, len(keyIDs))
	if len(keyIDs) > 0 {
		// 密钥本身按软删过滤：已删除密钥的授权不再生效。
		var rows []agentAuthKeyRow
		if err := s.db.WithContext(ctx).Model(&APIKey{}).
			Select("id, name, user_id, proxy_token_prefix, enabled").
			Where("id IN ?", keyIDs).
			Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load api keys for agent authorizations: %w", err)
		}
		for _, row := range rows {
			keys[row.ID] = row
		}
	}

	userIDs := make([]uint, 0, len(keys))
	seenUsers := make(map[uint]bool, len(keys))
	for _, key := range keys {
		if key.UserID != 0 && !seenUsers[key.UserID] {
			seenUsers[key.UserID] = true
			userIDs = append(userIDs, key.UserID)
		}
	}
	users := make(map[uint]agentUserNameRow, len(userIDs))
	if len(userIDs) > 0 {
		// 所有者名称允许软删除行：被删用户的历史授权仍显示最后名称。
		var rows []agentUserNameRow
		if err := s.db.WithContext(ctx).Unscoped().Model(&User{}).
			Select("id, username, type").
			Where("id IN ?", userIDs).
			Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load users for agent authorizations: %w", err)
		}
		for _, row := range rows {
			users[row.ID] = row
		}
	}

	for _, grant := range grants {
		key, ok := keys[grant.APIKeyID]
		if !ok {
			// 密钥已软删除或物理缺失：授权不再生效。
			continue
		}
		user := users[key.UserID]
		authorizations = append(authorizations, AgentKeyAuthorization{
			APIKeyID:      key.ID,
			APIKeyName:    key.Name,
			APIKeyPrefix:  key.ProxyTokenPrefix,
			APIKeyEnabled: key.Enabled,
			UserID:        key.UserID,
			UserName:      user.Username,
			UserType:      user.Type,
		})
	}
	return authorizations, nil
}
