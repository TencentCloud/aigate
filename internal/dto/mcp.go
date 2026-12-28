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

// MCP 服务器的对外结构：响应只给 credential_id，绝不回显凭据明文。

package dto

import (
	"encoding/json"
	"fmt"
	"time"

	"aigate/internal/model"
)

// MCPServerResponse 是一台 MCP 服务器的对外表示。
type MCPServerResponse struct {
	ID             uint              `json:"id"`
	Name           string            `json:"name"`
	Alias          string            `json:"alias"`
	Prefix         string            `json:"prefix"`
	Description    string            `json:"description"`
	Transport      string            `json:"transport"`
	URL            string            `json:"url"`
	AuthMode       string            `json:"auth_mode"`
	CredentialID   uint              `json:"credential_id"`
	CustomHeaders  map[string]string `json:"custom_headers"`
	ToolAllowlist  []string          `json:"tool_allowlist"`
	ToolDenylist   []string          `json:"tool_denylist"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Enabled        bool              `json:"enabled"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// MCPServerInput 是创建、局部更新与「未保存表单探测」共用的入参。
// 指针字段用于区分「未传」与「零值」；缺省值由 handler 按列默认值补齐。
type MCPServerInput struct {
	Name           *string            `json:"name"`
	Alias          *string            `json:"alias"`
	Description    *string            `json:"description"`
	Transport      *string            `json:"transport"`
	URL            *string            `json:"url"`
	AuthMode       *string            `json:"auth_mode"`
	CredentialID   *uint              `json:"credential_id"`
	CustomHeaders  *map[string]string `json:"custom_headers"`
	ToolAllowlist  *[]string          `json:"tool_allowlist"`
	ToolDenylist   *[]string          `json:"tool_denylist"`
	TimeoutSeconds *int               `json:"timeout_seconds"`
	Enabled        *bool              `json:"enabled"`
}

// MCPToolPreview 是连通性探测结果里的工具摘要。
type MCPToolPreview struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// MCPConnectionTest 是连通性探测结果：成功/失败都体现在 OK，HTTP 状态一律 200。
type MCPConnectionTest struct {
	OK            bool             `json:"ok"`
	LatencyMS     int64            `json:"latency_ms"`
	ServerName    string           `json:"server_name"`
	ServerVersion string           `json:"server_version"`
	ToolCount     int              `json:"tool_count"`
	ToolsPreview  []MCPToolPreview `json:"tools_preview"`
	ErrorKind     string           `json:"error_kind"`
	Message       string           `json:"message"`
}

// MCPTool 是完整工具目录的一项；Allowed 表示服务器级白/黑名单是否放行该工具。
type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Allowed     bool   `json:"allowed"`
}

// MCPProbeHealth 是最近一次探测结果的对外表示；从未探测时整个字段为 null。
type MCPProbeHealth struct {
	ProbedAt  time.Time `json:"probed_at"`
	OK        bool      `json:"ok"`
	LatencyMS int64     `json:"latency_ms"`
	ToolCount int       `json:"tool_count"`
	ErrorKind string    `json:"error_kind"`
}

// MCPServerCallSummary 是一台 MCP 服务器在区间内的调用汇总。
type MCPServerCallSummary struct {
	TotalCalls     int64              `json:"total_calls"`
	ErrorCalls     int64              `json:"error_calls"`
	AvgLatencyMS   int64              `json:"avg_latency_ms"`
	ByTool         []MCPToolStat      `json:"by_tool"`
	ByErrorKind    []MCPErrorKindStat `json:"by_error_kind"`
	RecentFailures []MCPRecentFailure `json:"recent_failures"`
}

// MCPToolStat 是按工具分组的调用统计。
type MCPToolStat struct {
	ToolName     string `json:"tool_name"`
	Calls        int64  `json:"calls"`
	Errors       int64  `json:"errors"`
	AvgLatencyMS int64  `json:"avg_latency_ms"`
}

// MCPErrorKindStat 是按错误类型分组的失败统计。
type MCPErrorKindStat struct {
	ErrorKind string `json:"error_kind"`
	Calls     int64  `json:"calls"`
}

// MCPRecentFailure 是一条最近失败明细；error_kind 为空串表示上游工具返回错误。
type MCPRecentFailure struct {
	CreatedAt          time.Time `json:"created_at"`
	ToolName           string    `json:"tool_name"`
	NamespacedToolName string    `json:"namespaced_tool_name"`
	ErrorKind          string    `json:"error_kind"`
	APIKeyID           uint      `json:"api_key_id"`
	APIKeyName         string    `json:"api_key_name"`
	UserID             uint      `json:"user_id"`
	UserName           string    `json:"user_name"`
	UserType           string    `json:"user_type"`
	LatencyMS          int       `json:"latency_ms"`
	RequestID          string    `json:"request_id"`
}

// MCPKeyAuthorizationGrant 是一条当前有效的密钥授权及其所有者信息。
type MCPKeyAuthorizationGrant struct {
	APIKeyID      uint     `json:"api_key_id"`
	APIKeyName    string   `json:"api_key_name"`
	APIKeyPrefix  string   `json:"api_key_prefix"`
	APIKeyEnabled bool     `json:"api_key_enabled"`
	UserID        uint     `json:"user_id"`
	UserName      string   `json:"user_name"`
	UserType      string   `json:"user_type"`
	AllowedTools  []string `json:"allowed_tools"`
}

// MCPServerSummaryResponse 是 Summary 接口的完整响应；只有 health 可以为 null。
type MCPServerSummaryResponse struct {
	Health         *MCPProbeHealth            `json:"health"`
	Calls          MCPServerCallSummary       `json:"calls"`
	Authorizations []MCPKeyAuthorizationGrant `json:"authorizations"`
}

// NewMCPServerResponse 把实体解码成对外表示；坏 JSON 视为内部数据错误。
func NewMCPServerResponse(row *model.MCPServer) (MCPServerResponse, error) {
	headers, err := decodeMCPHeaders(row.CustomHeaders)
	if err != nil {
		return MCPServerResponse{}, fmt.Errorf("decode custom headers: %w", err)
	}
	allowlist, err := decodeMCPStrings(row.ToolAllowlist)
	if err != nil {
		return MCPServerResponse{}, fmt.Errorf("decode tool allowlist: %w", err)
	}
	denylist, err := decodeMCPStrings(row.ToolDenylist)
	if err != nil {
		return MCPServerResponse{}, fmt.Errorf("decode tool denylist: %w", err)
	}
	return MCPServerResponse{
		ID:             row.ID,
		Name:           row.Name,
		Alias:          row.Alias,
		Prefix:         row.Prefix,
		Description:    row.Description,
		Transport:      row.Transport,
		URL:            row.URL,
		AuthMode:       row.AuthMode,
		CredentialID:   row.CredentialID,
		CustomHeaders:  headers,
		ToolAllowlist:  allowlist,
		ToolDenylist:   denylist,
		TimeoutSeconds: row.TimeoutSeconds,
		Enabled:        row.Enabled,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}, nil
}

// NewMCPServerSummaryResponse 把健康缓存、调用汇总与授权列表映射成对外表示。
// 所有数组至少初始化为空切片（JSON 输出 [] 而不是 null）；health 仅在曾探测过时非 nil。
func NewMCPServerSummaryResponse(
	row *model.MCPServer,
	calls model.MCPCallSummary,
	auths []model.MCPKeyAuthorization,
) MCPServerSummaryResponse {
	var health *MCPProbeHealth
	if row.LastProbeAt != nil {
		health = &MCPProbeHealth{
			ProbedAt:  row.LastProbeAt.UTC(),
			OK:        row.LastProbeOK,
			LatencyMS: row.LastProbeLatencyMS,
			ToolCount: row.LastProbeToolCount,
			ErrorKind: row.LastProbeErrorKind,
		}
	}
	byTool := make([]MCPToolStat, 0, len(calls.ByTool))
	for _, stat := range calls.ByTool {
		byTool = append(byTool, MCPToolStat{
			ToolName:     stat.ToolName,
			Calls:        stat.Calls,
			Errors:       stat.Errors,
			AvgLatencyMS: stat.AvgLatencyMS,
		})
	}
	byErrorKind := make([]MCPErrorKindStat, 0, len(calls.ByErrorKind))
	for _, stat := range calls.ByErrorKind {
		byErrorKind = append(byErrorKind, MCPErrorKindStat{
			ErrorKind: stat.ErrorKind,
			Calls:     stat.Calls,
		})
	}
	recentFailures := make([]MCPRecentFailure, 0, len(calls.RecentFailures))
	for _, failure := range calls.RecentFailures {
		recentFailures = append(recentFailures, MCPRecentFailure{
			CreatedAt:          failure.CreatedAt,
			ToolName:           failure.ToolName,
			NamespacedToolName: failure.NamespacedToolName,
			ErrorKind:          failure.ErrorKind,
			APIKeyID:           failure.APIKeyID,
			APIKeyName:         failure.APIKeyName,
			UserID:             failure.UserID,
			UserName:           failure.UserName,
			UserType:           failure.UserType,
			LatencyMS:          failure.LatencyMS,
			RequestID:          failure.RequestID,
		})
	}
	authorizations := make([]MCPKeyAuthorizationGrant, 0, len(auths))
	for _, auth := range auths {
		authorizations = append(authorizations, MCPKeyAuthorizationGrant{
			APIKeyID:      auth.APIKeyID,
			APIKeyName:    auth.APIKeyName,
			APIKeyPrefix:  auth.APIKeyPrefix,
			APIKeyEnabled: auth.APIKeyEnabled,
			UserID:        auth.UserID,
			UserName:      auth.UserName,
			UserType:      auth.UserType,
			AllowedTools:  append([]string{}, auth.AllowedTools...),
		})
	}
	return MCPServerSummaryResponse{
		Health: health,
		Calls: MCPServerCallSummary{
			TotalCalls:     calls.TotalCalls,
			ErrorCalls:     calls.ErrorCalls,
			AvgLatencyMS:   calls.AvgLatencyMS,
			ByTool:         byTool,
			ByErrorKind:    byErrorKind,
			RecentFailures: recentFailures,
		},
		Authorizations: authorizations,
	}
}

// decodeMCPHeaders 把存储列的 JSON 对象解码成空对象（不是 null）。
func decodeMCPHeaders(raw string) (map[string]string, error) {
	if raw == "" {
		return map[string]string{}, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

// decodeMCPStrings 把存储列的 JSON 数组解码成空数组（不是 null）。
func decodeMCPStrings(raw string) ([]string, error) {
	if raw == "" {
		return []string{}, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}
