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

// MCP 调用汇总与密钥授权查询：供管理面 Summary 页只读使用。
//
// 汇总只读取当前保留期内的 mcp_tool_calls；失败口径为 is_error = true 或 error_kind 非空。
// 最近失败的密钥/用户名称查询有意不过滤软删除，保留审计行的历史归属显示。

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
)

// MCPCallSummaryFilter 是调用汇总的筛选条件。
type MCPCallSummaryFilter struct {
	ServerID   uint
	Start, End *time.Time // [Start, End) UTC，nil 表示该侧不限
}

// MCPCallSummary 是一台 MCP 服务器在筛选区间内的调用汇总。
type MCPCallSummary struct {
	TotalCalls     int64
	ErrorCalls     int64
	AvgLatencyMS   int64
	ByTool         []MCPToolCallStat
	ByErrorKind    []MCPErrorKindStat
	RecentFailures []MCPRecentFailure
}

// MCPToolCallStat 是按工具分组的调用统计。
type MCPToolCallStat struct {
	ToolName     string
	Calls        int64
	Errors       int64
	AvgLatencyMS int64
}

// MCPErrorKindStat 是按错误类型分组的失败统计。
type MCPErrorKindStat struct {
	ErrorKind string
	Calls     int64
}

// MCPRecentFailure 是一条最近失败明细，名称在物理行缺失时为空串。
type MCPRecentFailure struct {
	CreatedAt          time.Time
	ToolName           string
	NamespacedToolName string
	ErrorKind          string
	APIKeyID           uint
	APIKeyName         string
	UserID             uint
	UserName           string
	UserType           string
	LatencyMS          int
	RequestID          string
}

// MCPKeyAuthorization 是一条当前有效的密钥授权及其所有者信息。
type MCPKeyAuthorization struct {
	APIKeyID      uint
	APIKeyName    string
	APIKeyPrefix  string
	APIKeyEnabled bool
	UserID        uint
	UserName      string
	UserType      string
	AllowedTools  []string
}

// mcpCallAggregate 是区间总计的扫描目标。
type mcpCallAggregate struct {
	TotalCalls int64
	ErrorCalls int64
	AvgLatency float64
}

// mcpToolAggregate 是按工具分组的扫描目标。
type mcpToolAggregate struct {
	ToolName   string
	Calls      int64
	Errors     int64
	AvgLatency float64
}

// mcpErrorKindAggregate 是按错误类型分组的扫描目标。
type mcpErrorKindAggregate struct {
	ErrorKind string
	Calls     int64
}

// mcpFailureRow 是最近失败明细的扫描目标（只取展示字段）。
type mcpFailureRow struct {
	CreatedAt          time.Time
	ToolName           string
	NamespacedToolName string
	ErrorKind          string
	APIKeyID           uint
	UserID             uint
	LatencyMS          int
	RequestID          string
}

// mcpNameRow 是挂载名称所需的键值行。
type mcpNameRow struct {
	ID   uint
	Name string
}

// mcpUserNameRow 是挂载用户展示信息所需的键值行。
type mcpUserNameRow struct {
	ID       uint
	Username string
	Type     string
}

// mcpAuthKeyRow 是授权列表所需的密钥展示字段（不含 token 哈希）。
type mcpAuthKeyRow struct {
	ID               uint
	Name             string
	UserID           uint
	ProxyTokenPrefix string
	Enabled          bool
}

// mcpAuthGrantRow 是一条密钥授权的扫描目标。
type mcpAuthGrantRow struct {
	APIKeyID     uint
	AllowedTools string
}

// mcpCallScope 返回按服务器与时间区间限定的 mcp_tool_calls 查询。
func (s *Store) mcpCallScope(ctx context.Context, filter MCPCallSummaryFilter) *gorm.DB {
	q := s.db.WithContext(ctx).Model(&MCPToolCall{}).Where("mcp_server_id = ?", filter.ServerID)
	if filter.Start != nil {
		q = q.Where("created_at >= ?", *filter.Start)
	}
	if filter.End != nil {
		q = q.Where("created_at < ?", *filter.End)
	}
	return q
}

// mcpFailureCond 是失败口径：上游工具返回错误或网关侧错误类型非空。
const (
	mcpFailureCond = "is_error = ? OR error_kind <> ?"
)

// SummarizeMCPToolCalls 汇总一台服务器在筛选区间内的调用情况。
// 平均耗时四舍五入到整数毫秒；所有返回切片至少是空切片。
func (s *Store) SummarizeMCPToolCalls(ctx context.Context, filter MCPCallSummaryFilter) (MCPCallSummary, error) {
	summary := MCPCallSummary{
		ByTool:         make([]MCPToolCallStat, 0),
		ByErrorKind:    make([]MCPErrorKindStat, 0),
		RecentFailures: make([]MCPRecentFailure, 0),
	}

	var agg mcpCallAggregate
	if err := s.mcpCallScope(ctx, filter).
		Select("COUNT(*) AS total_calls, "+
			"COALESCE(SUM(CASE WHEN "+mcpFailureCond+" THEN 1 ELSE 0 END), 0) AS error_calls, "+
			"COALESCE(AVG(latency_ms), 0) AS avg_latency", true, "").
		Scan(&agg).Error; err != nil {
		return MCPCallSummary{}, fmt.Errorf("summarize mcp tool calls: %w", err)
	}
	summary.TotalCalls = agg.TotalCalls
	summary.ErrorCalls = agg.ErrorCalls
	summary.AvgLatencyMS = int64(math.Round(agg.AvgLatency))

	var toolRows []mcpToolAggregate
	if err := s.mcpCallScope(ctx, filter).
		Select("tool_name AS tool_name, COUNT(*) AS calls, "+
			"COALESCE(SUM(CASE WHEN "+mcpFailureCond+" THEN 1 ELSE 0 END), 0) AS errors, "+
			"COALESCE(AVG(latency_ms), 0) AS avg_latency", true, "").
		Group("tool_name").
		Order("calls DESC, tool_name ASC").
		Scan(&toolRows).Error; err != nil {
		return MCPCallSummary{}, fmt.Errorf("summarize mcp tool calls by tool: %w", err)
	}
	for _, row := range toolRows {
		summary.ByTool = append(summary.ByTool, MCPToolCallStat{
			ToolName:     row.ToolName,
			Calls:        row.Calls,
			Errors:       row.Errors,
			AvgLatencyMS: int64(math.Round(row.AvgLatency)),
		})
	}

	var errorRows []mcpErrorKindAggregate
	if err := s.mcpCallScope(ctx, filter).
		Where(mcpFailureCond, true, "").
		Select("error_kind AS error_kind, COUNT(*) AS calls").
		Group("error_kind").
		Order("calls DESC, error_kind ASC").
		Scan(&errorRows).Error; err != nil {
		return MCPCallSummary{}, fmt.Errorf("summarize mcp tool calls by error kind: %w", err)
	}
	for _, row := range errorRows {
		summary.ByErrorKind = append(summary.ByErrorKind, MCPErrorKindStat{
			ErrorKind: row.ErrorKind,
			Calls:     row.Calls,
		})
	}

	var failureRows []mcpFailureRow
	if err := s.mcpCallScope(ctx, filter).
		Where(mcpFailureCond, true, "").
		Select("created_at, tool_name, namespaced_tool_name, error_kind, api_key_id, user_id, latency_ms, request_id").
		Order("created_at DESC, id DESC").
		Limit(50).
		Scan(&failureRows).Error; err != nil {
		return MCPCallSummary{}, fmt.Errorf("list recent mcp failures: %w", err)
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
		var rows []mcpNameRow
		if err := s.db.WithContext(ctx).Unscoped().Model(&APIKey{}).
			Select("id, name").
			Where("id IN ?", keyIDs).
			Scan(&rows).Error; err != nil {
			return MCPCallSummary{}, fmt.Errorf("resolve mcp failure api key names: %w", err)
		}
		for _, row := range rows {
			keyNames[row.ID] = row.Name
		}
	}

	users := make(map[uint]mcpUserNameRow, len(userIDs))
	if len(userIDs) > 0 {
		var rows []mcpUserNameRow
		if err := s.db.WithContext(ctx).Unscoped().Model(&User{}).
			Select("id, username, type").
			Where("id IN ?", userIDs).
			Scan(&rows).Error; err != nil {
			return MCPCallSummary{}, fmt.Errorf("resolve mcp failure user names: %w", err)
		}
		for _, row := range rows {
			users[row.ID] = row
		}
	}

	for _, row := range failureRows {
		user := users[row.UserID]
		summary.RecentFailures = append(summary.RecentFailures, MCPRecentFailure{
			CreatedAt:          row.CreatedAt,
			ToolName:           row.ToolName,
			NamespacedToolName: row.NamespacedToolName,
			ErrorKind:          row.ErrorKind,
			APIKeyID:           row.APIKeyID,
			APIKeyName:         keyNames[row.APIKeyID],
			UserID:             row.UserID,
			UserName:           user.Username,
			UserType:           user.Type,
			LatencyMS:          row.LatencyMS,
			RequestID:          row.RequestID,
		})
	}
	return summary, nil
}

// ListMCPKeyAuthorizations 返回一台服务器当前有效的密钥授权（未软删除），按 api_key_id 升序。
// allowed_tools 为空串、空白或 "[]" 时返回非 nil 空切片；非空非法 JSON 返回错误。
func (s *Store) ListMCPKeyAuthorizations(ctx context.Context, serverID uint) ([]MCPKeyAuthorization, error) {
	grants := make([]mcpAuthGrantRow, 0)
	if err := s.db.WithContext(ctx).Model(&APIKeyMCPServer{}).
		Select("api_key_id, allowed_tools").
		Where("mcp_server_id = ?", serverID).
		Order("api_key_id ASC").
		Scan(&grants).Error; err != nil {
		return nil, fmt.Errorf("list mcp key authorizations: %w", err)
	}
	authorizations := make([]MCPKeyAuthorization, 0)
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

	keys := make(map[uint]mcpAuthKeyRow, len(keyIDs))
	if len(keyIDs) > 0 {
		var rows []mcpAuthKeyRow
		if err := s.db.WithContext(ctx).Model(&APIKey{}).
			Select("id, name, user_id, proxy_token_prefix, enabled").
			Where("id IN ?", keyIDs).
			Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load api keys for mcp authorizations: %w", err)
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
	users := make(map[uint]mcpUserNameRow, len(userIDs))
	if len(userIDs) > 0 {
		var rows []mcpUserNameRow
		if err := s.db.WithContext(ctx).Model(&User{}).
			Select("id, username, type").
			Where("id IN ?", userIDs).
			Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("load users for mcp authorizations: %w", err)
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
		allowedTools, err := decodeMCPAllowedTools(grant.AllowedTools)
		if err != nil {
			return nil, fmt.Errorf("decode allowed tools for api key %d: %w", grant.APIKeyID, err)
		}
		user := users[key.UserID]
		authorizations = append(authorizations, MCPKeyAuthorization{
			APIKeyID:      key.ID,
			APIKeyName:    key.Name,
			APIKeyPrefix:  key.ProxyTokenPrefix,
			APIKeyEnabled: key.Enabled,
			UserID:        key.UserID,
			UserName:      user.Username,
			UserType:      user.Type,
			AllowedTools:  allowedTools,
		})
	}
	return authorizations, nil
}

// decodeMCPAllowedTools 解码密钥授权的允许工具列表。
// 空串/空白或 "[]" 都按不限制返回非 nil 空切片；非空非法 JSON 返回错误。
func decodeMCPAllowedTools(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return make([]string, 0), nil
	}
	var tools []string
	if err := json.Unmarshal([]byte(raw), &tools); err != nil {
		return nil, fmt.Errorf("allowed tools must be a json array of strings: %w", err)
	}
	if tools == nil {
		tools = make([]string, 0)
	}
	return tools, nil
}
