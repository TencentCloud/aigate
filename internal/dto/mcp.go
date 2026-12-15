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
