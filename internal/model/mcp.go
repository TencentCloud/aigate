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

// MCP 网关数据层：三张表（服务器、密钥级授权、工具调用审计）与对应 Store 方法。

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
)

// 当前支持这三种鉴权模式；其余模式（passthrough / oauth2_*）由后续里程碑接入。
const (
	mcpAuthModeNone       = "none"
	mcpAuthModeCredential = "credential"
	mcpAuthModeBearer     = "bearer"
)

// MCP 上游传输类型白名单。
const (
	mcpTransportHTTP = "http"
	mcpTransportSSE  = "sse"
)

// mcpPrefixRE 是工具名前缀的合法字符集：不允许 -，它是工具名分隔符。
var mcpPrefixRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$`)

// mcpReservedPrefixes 是 /mcp/{name} 下被更具体静态路由占用的名字。
var mcpReservedPrefixes = map[string]bool{
	"enabled":  true,
	"sse":      true,
	"toolsets": true,
}

// MCPServer 是一台上游 MCP 服务器配置。
//
// Prefix 是工具名前缀，写入时由 Alias（空则 Name）计算并落库，唯一索引落在这一列。
// 不在 Alias 上做唯一索引：MySQL/SQLite 都会把空串当值，两台不填 alias 的服务器会插不进去；
// 而 Alias 与别的行的 Name 相同时该索引也不报错，前缀却会真冲突。
type MCPServer struct {
	ID                 uint           `gorm:"primaryKey"`
	Name               string         `gorm:"size:128;not null;default:'';uniqueIndex:uk_mcp_servers_name,priority:1"`
	Alias              string         `gorm:"size:128;not null;default:''"` // 可选展示名；空则用 Name
	Prefix             string         `gorm:"size:128;not null;default:'';uniqueIndex:uk_mcp_servers_prefix,priority:1"`
	Description        string         `gorm:"size:1024;not null;default:''"`
	Transport          string         `gorm:"size:16;not null;default:'http'"` // http | sse
	URL                string         `gorm:"size:512;not null;default:''"`
	AuthMode           string         `gorm:"size:32;not null;default:'none'"` // none | credential | bearer | passthrough | oauth2_m2m | oauth2_user
	CredentialID       uint           `gorm:"not null;default:0;index"`
	CustomHeaders      string         `gorm:"type:text;not null"` // JSON 对象；不含密钥
	ToolAllowlist      string         `gorm:"type:text;not null"` // JSON 数组；空 = 不启用白名单
	ToolDenylist       string         `gorm:"type:text;not null"` // JSON 数组；优先于白名单
	TimeoutSeconds     int            `gorm:"not null;default:60"`
	Enabled            bool           `gorm:"not null;default:true"`
	LastProbeAt        *time.Time     `gorm:"column:last_probe_at"` // 最近一次探测完成时间（UTC）；NULL 表示从未探测
	LastProbeOK        bool           `gorm:"column:last_probe_ok;not null;default:false"`
	LastProbeLatencyMS int64          `gorm:"column:last_probe_latency_ms;not null;default:0"`
	LastProbeToolCount int            `gorm:"column:last_probe_tool_count;not null;default:0"`
	LastProbeErrorKind string         `gorm:"column:last_probe_error_kind;size:32;not null;default:''"`
	DeletedAt          gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_mcp_servers_name,priority:2;uniqueIndex:uk_mcp_servers_prefix,priority:2"`
	CreatedAt          time.Time      `gorm:"not null"`
	UpdatedAt          time.Time      `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (MCPServer) TableName() string { return "mcp_servers" }

// APIKeyMCPServer 是一条密钥级服务器授权。
type APIKeyMCPServer struct {
	ID           uint           `gorm:"primaryKey"`
	APIKeyID     uint           `gorm:"not null;uniqueIndex:uk_api_key_mcp_server,priority:1"`
	MCPServerID  uint           `gorm:"not null;uniqueIndex:uk_api_key_mcp_server,priority:2;index:idx_api_key_mcp_servers_mcp_server_id"`
	AllowedTools string         `gorm:"type:text;not null"` // JSON 数组；空 = 该服务器全部工具（仍受服务器级白黑名单约束）
	DeletedAt    gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_api_key_mcp_server,priority:3"`
	CreatedAt    time.Time      `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (APIKeyMCPServer) TableName() string { return "api_key_mcp_servers" }

// MCPToolCall 是一条 append-only 的工具调用审计行。
// 禁止加 gorm.DeletedAt：保留期清理循环依赖物理删（软删会让清理永远扫不到旧行）。
type MCPToolCall struct {
	ID                 uint      `gorm:"primaryKey"`
	RequestID          string    `gorm:"size:64;not null;default:'';index"` // 复用 X-AIGate-Request-Id
	SessionID          string    `gorm:"size:128;not null;default:''"`      // MCP 会话 id
	APIKeyID           uint      `gorm:"not null;default:0;index"`
	UserID             uint      `gorm:"not null;default:0;index"`
	GroupID            uint      `gorm:"not null;default:0;index"`
	MCPServerID        uint      `gorm:"not null;default:0;index;index:idx_mcp_tool_calls_mcp_server_created_at,priority:1"`
	MCPServerName      string    `gorm:"size:128;not null;default:''"`
	ToolName           string    `gorm:"size:191;not null;default:''"` // 上游原始名
	NamespacedToolName string    `gorm:"size:255;not null;default:''"` // {prefix}-{tool}
	ArgumentsBytes     int       `gorm:"not null;default:0"`
	ResultBytes        int       `gorm:"not null;default:0"`
	IsError            bool      `gorm:"not null;default:false"`
	ErrorKind          string    `gorm:"size:32;not null;default:''"` // 封闭枚举，见设计文档 §8.10
	LatencyMS          int       `gorm:"not null;default:0"`
	CostNanos          int64     `gorm:"not null;default:0"` // M2
	CreatedAt          time.Time `gorm:"not null;index;index:idx_mcp_tool_calls_mcp_server_created_at,priority:2"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (MCPToolCall) TableName() string { return "mcp_tool_calls" }

// effectivePrefix 返回工具名前缀：Alias 非空取 Alias，否则取 Name。
func effectivePrefix(alias, name string) string {
	if alias != "" {
		return alias
	}
	return name
}

// validateMCPServer 校验前缀、鉴权模式与自定义头；校验失败返回 ValidationError（映射 400）。
func validateMCPServer(srv *MCPServer) error {
	if strings.TrimSpace(srv.Name) == "" {
		return invalidInput("mcp server name is required")
	}
	if err := validateMCPPrefix(srv.Name); err != nil {
		return err
	}
	if srv.Alias != "" {
		if err := validateMCPPrefix(srv.Alias); err != nil {
			return err
		}
	}
	// auth_mode / transport 是封闭枚举：非法值不能静默按 none/http 处理。
	if srv.AuthMode == "" {
		srv.AuthMode = mcpAuthModeNone
	}
	switch srv.AuthMode {
	case mcpAuthModeNone:
		if srv.CredentialID != 0 {
			return invalidInput("credential id must be 0 when auth mode is %q", srv.AuthMode)
		}
	case mcpAuthModeCredential, mcpAuthModeBearer:
		if srv.CredentialID == 0 {
			return invalidInput("credential id is required when auth mode is %s", srv.AuthMode)
		}
	default:
		return invalidInput("auth mode must be %q, %q or %q", mcpAuthModeNone, mcpAuthModeCredential, mcpAuthModeBearer)
	}
	if srv.Transport == "" {
		srv.Transport = mcpTransportHTTP
	}
	switch srv.Transport {
	case mcpTransportHTTP, mcpTransportSSE:
	default:
		return invalidInput("transport must be %q or %q", mcpTransportHTTP, mcpTransportSSE)
	}
	if strings.TrimSpace(srv.CustomHeaders) != "" {
		// value 只允许字符串：注册表把该列解码成 map[string]string，
		// 非字符串值会让合法配置在加载时被整台跳过。null 同样不是对象。
		var headers map[string]any
		if err := json.Unmarshal([]byte(srv.CustomHeaders), &headers); err != nil || headers == nil {
			return invalidInput("custom headers must be a json object")
		}
		for key, value := range headers {
			lower := strings.ToLower(key)
			if lower == "authorization" || lower == "x-api-key" {
				return invalidInput("custom headers must not set credential header %q", key)
			}
			if _, ok := value.(string); !ok {
				return invalidInput("custom headers value for %q must be a string", key)
			}
		}
	}
	return nil
}

// validateMCPPrefix 校验前缀正则与路由保留字。
func validateMCPPrefix(prefix string) error {
	if !mcpPrefixRE.MatchString(prefix) {
		return invalidInput("prefix must match ^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$ (hyphen is the tool-name separator)")
	}
	if mcpReservedPrefixes[prefix] {
		return invalidInput("prefix %q is a reserved route word", prefix)
	}
	return nil
}

// CreateMCPServer 创建服务器；Prefix 由 Alias（空则 Name）算出并落库。
func (s *Store) CreateMCPServer(ctx context.Context, srv *MCPServer) error {
	if err := validateMCPServer(srv); err != nil {
		return err
	}
	srv.Prefix = effectivePrefix(srv.Alias, srv.Name)
	if err := s.db.WithContext(ctx).Create(srv).Error; err != nil {
		return fmt.Errorf("create mcp server: %w", err)
	}
	return nil
}

// GetMCPServer 按 ID 读取服务器。
func (s *Store) GetMCPServer(ctx context.Context, id uint) (*MCPServer, error) {
	var srv MCPServer
	if err := s.db.WithContext(ctx).First(&srv, id).Error; err != nil {
		return nil, err
	}
	return &srv, nil
}

// GetMCPServerByName 按 Name 读取服务器。
func (s *Store) GetMCPServerByName(ctx context.Context, name string) (*MCPServer, error) {
	var srv MCPServer
	if err := s.db.WithContext(ctx).Where("name = ?", name).First(&srv).Error; err != nil {
		return nil, err
	}
	return &srv, nil
}

// ListMCPServers 列出服务器（按 ID 升序）；enabledOnly=true 时只返回启用的。
func (s *Store) ListMCPServers(ctx context.Context, enabledOnly bool) ([]MCPServer, error) {
	q := s.db.WithContext(ctx)
	if enabledOnly {
		q = q.Where("enabled = ?", true)
	}
	var rows []MCPServer
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list mcp servers: %w", err)
	}
	return rows, nil
}

// UpdateMCPServer 按字段更新服务器并返回更新后的实体；改 Name/Alias 时同步重算 Prefix。
func (s *Store) UpdateMCPServer(ctx context.Context, id uint, fields map[string]any) (*MCPServer, error) {
	existing, err := s.GetMCPServer(ctx, id)
	if err != nil {
		return nil, err
	}
	merged := *existing
	merged.Name = mcpStringField(fields, "name", merged.Name)
	merged.Alias = mcpStringField(fields, "alias", merged.Alias)
	merged.AuthMode = mcpStringField(fields, "auth_mode", merged.AuthMode)
	merged.Transport = mcpStringField(fields, "transport", merged.Transport)
	merged.CredentialID = mcpUintField(fields, "credential_id", merged.CredentialID)
	merged.CustomHeaders = mcpStringField(fields, "custom_headers", merged.CustomHeaders)
	merged.URL = mcpStringField(fields, "url", merged.URL)
	merged.TimeoutSeconds = mcpIntField(fields, "timeout_seconds", merged.TimeoutSeconds)
	if err := validateMCPServer(&merged); err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		if _, ok := fields["auth_mode"]; ok {
			fields["auth_mode"] = merged.AuthMode
		}
		if _, ok := fields["transport"]; ok {
			fields["transport"] = merged.Transport
		}
		fields["prefix"] = effectivePrefix(merged.Alias, merged.Name)
		// 连接字段实际变化时，旧配置下的探测结果不再可信，同一次更新里清回未探测状态。
		if existing.Transport != merged.Transport || existing.URL != merged.URL ||
			existing.AuthMode != merged.AuthMode || existing.CredentialID != merged.CredentialID ||
			existing.CustomHeaders != merged.CustomHeaders || existing.TimeoutSeconds != merged.TimeoutSeconds {
			fields["last_probe_at"] = nil
			fields["last_probe_ok"] = false
			fields["last_probe_latency_ms"] = int64(0)
			fields["last_probe_tool_count"] = 0
			fields["last_probe_error_kind"] = ""
		}
		if err := s.db.WithContext(ctx).Model(&MCPServer{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("update mcp server: %w", err)
		}
	}
	return s.GetMCPServer(ctx, id)
}

// MCPProbeStatus 是一次探测的结果快照，用于写回服务器最近探测健康缓存。
type MCPProbeStatus struct {
	ProbedAt  time.Time
	OK        bool
	LatencyMS int64
	ToolCount int
	ErrorKind string
}

// UpdateMCPServerProbe 仅在服务器未被软删除且快照中的六个连接字段仍与库里一致时，
// 写入最近一次探测结果并返回是否写入；不触碰 updated_at。条件不满足返回 (false, nil)。
func (s *Store) UpdateMCPServerProbe(ctx context.Context, id uint, snapshot *MCPServer, probe MCPProbeStatus) (bool, error) {
	if snapshot == nil {
		return false, nil
	}
	res := s.db.WithContext(ctx).Model(&MCPServer{}).
		Where("id = ? AND transport = ? AND url = ? AND auth_mode = ? AND credential_id = ? AND custom_headers = ? AND timeout_seconds = ?",
			id, snapshot.Transport, snapshot.URL, snapshot.AuthMode, snapshot.CredentialID, snapshot.CustomHeaders, snapshot.TimeoutSeconds).
		UpdateColumns(map[string]any{
			"last_probe_at":         probe.ProbedAt.UTC(),
			"last_probe_ok":         probe.OK,
			"last_probe_latency_ms": probe.LatencyMS,
			"last_probe_tool_count": probe.ToolCount,
			"last_probe_error_kind": probe.ErrorKind,
		})
	if res.Error != nil {
		return false, fmt.Errorf("update mcp server probe: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// mcpStringField 读取字符串类型的待更新字段，缺失或类型不符时回落现有值。
func mcpStringField(fields map[string]any, key, fallback string) string {
	if v, ok := fields[key].(string); ok {
		return v
	}
	return fallback
}

// mcpUintField 读取无符号整数类型的待更新字段，缺失或类型不符时回落现有值。
func mcpUintField(fields map[string]any, key string, fallback uint) uint {
	switch v := fields[key].(type) {
	case uint:
		return v
	case uint64:
		return uint(v)
	case int:
		if v >= 0 {
			return uint(v)
		}
	case int64:
		if v >= 0 {
			return uint(v)
		}
	}
	return fallback
}

// mcpIntField 读取整数类型的待更新字段，缺失或类型不符时回落现有值。
func mcpIntField(fields map[string]any, key string, fallback int) int {
	switch v := fields[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case uint:
		return int(v)
	case uint64:
		return int(v)
	}
	return fallback
}

// DeleteMCPServer 删除服务器，并在同一事务内清理引用它的密钥授权行。
func (s *Store) DeleteMCPServer(ctx context.Context, id uint) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("mcp_server_id = ?", id).Delete(&APIKeyMCPServer{}).Error; err != nil {
			return fmt.Errorf("delete key mcp server grants: %w", err)
		}
		if err := tx.Delete(&MCPServer{}, id).Error; err != nil {
			return fmt.Errorf("delete mcp server: %w", err)
		}
		return nil
	})
}

// ReplaceKeyMCPServers 整体替换密钥的服务器授权（单事务；失败不留部分写入）。
func (s *Store) ReplaceKeyMCPServers(ctx context.Context, keyID uint, grants []APIKeyMCPServer) error {
	for i := range grants {
		if grants[i].MCPServerID == 0 {
			return invalidInput("mcp server id must be > 0")
		}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("api_key_id = ?", keyID).Delete(&APIKeyMCPServer{}).Error; err != nil {
			return fmt.Errorf("clear key mcp server grants: %w", err)
		}
		for i := range grants {
			grants[i].ID = 0
			grants[i].APIKeyID = keyID
			// 入参也可能来自从库里扫描出来的行（带哨兵 DeletedAt 时间值）：直接 Create 会让
			// GORM 把该时间显式绑进 INSERT，SQLite 序列化成带时区偏移的文本
			// "1970-01-01 00:00:00+00:00"，与软删查询条件的哨兵文本不再相等，新行随即不可见。
			// 清零后 GORM 省略该列，由列 DEFAULT 写入同为哨兵文本的值。
			grants[i].DeletedAt = gorm.DeletedAt{}
			if err := tx.Create(&grants[i]).Error; err != nil {
				return fmt.Errorf("create key mcp server grant: %w", err)
			}
		}
		return nil
	})
}

// ListKeyMCPServers 返回密钥的全部服务器授权（按 ID 升序）。
func (s *Store) ListKeyMCPServers(ctx context.Context, keyID uint) ([]APIKeyMCPServer, error) {
	var rows []APIKeyMCPServer
	if err := s.db.WithContext(ctx).Where("api_key_id = ?", keyID).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list key mcp servers: %w", err)
	}
	return rows, nil
}

// InsertMCPToolCall 追加一条工具调用审计行。
func (s *Store) InsertMCPToolCall(ctx context.Context, call *MCPToolCall) error {
	if err := s.db.WithContext(ctx).Create(call).Error; err != nil {
		return fmt.Errorf("insert mcp tool call: %w", err)
	}
	return nil
}

// DeleteMCPToolCallsBefore 按保留期清理审计行，返回删除行数。
func (s *Store) DeleteMCPToolCallsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Where("created_at < ?", cutoff).Delete(&MCPToolCall{})
	if res.Error != nil {
		return 0, fmt.Errorf("delete mcp tool calls before cutoff: %w", res.Error)
	}
	return res.RowsAffected, nil
}
