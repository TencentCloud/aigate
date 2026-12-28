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

// Agent 网关数据层：三张表（Agent 配置、密钥级授权、调用审计）与对应 Store 方法。

package model

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"gorm.io/gorm"
)

// Agent 鉴权模式：一期只支持 none 与 credential。
const (
	AgentAuthModeNone       = "none"
	AgentAuthModeCredential = "credential"
)

// agentNameRE 是 Agent 名的合法字符集：小写字母数字开头，仅含小写字母数字与连字符，最长 64。
var agentNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ValidateAgentName 校验 Agent 名（同时用作网关 URL 段）；校验失败返回 ValidationError（映射 400）。
func ValidateAgentName(name string) error {
	if name == "" {
		return invalidInput("agent name is required")
	}
	if !agentNameRE.MatchString(name) {
		return invalidInput("agent name must match ^[a-z0-9][a-z0-9-]{0,63}$")
	}
	return nil
}

// Agent 是一个上游 A2A Agent 的网关登记项。
//
// CardJSON 保存上游卡片原始快照，JSONRPCURL 与 ProtocolVersion 是登记/刷新时算出的运行时视图；
// AuthMode 的 CredentialID 约束与 MCP server 一致：credential 模式必须非零，其它模式必须为 0。
type Agent struct {
	ID                  uint           `gorm:"primaryKey"`
	Name                string         `gorm:"size:64;not null;default:'';uniqueIndex:uk_agents_name,priority:1"`
	Description         string         `gorm:"size:1024;not null;default:''"`
	CardURL             string         `gorm:"column:card_url;size:512;not null;default:''"`
	CardJSON            string         `gorm:"column:card_json;type:mediumtext;not null"`
	CardFetchedAt       time.Time      `gorm:"not null"`
	JSONRPCURL          string         `gorm:"column:jsonrpc_url;size:512;not null;default:''"`
	ProtocolVersion     string         `gorm:"size:64;not null;default:''"`
	AuthMode            string         `gorm:"size:32;not null;default:'none'"`
	CredentialID        uint           `gorm:"not null;default:0;index"`
	TimeoutSeconds      int            `gorm:"not null;default:60"`
	Enabled             bool           `gorm:"not null;default:true"`
	LastProbeAt         *time.Time     `gorm:"column:last_probe_at"` // 最近一次探测完成时间（UTC）；NULL 表示从未探测
	LastProbeOK         bool           `gorm:"column:last_probe_ok;not null;default:false"`
	LastProbeLatencyMS  int64          `gorm:"column:last_probe_latency_ms;not null;default:0"`
	LastProbeSkillCount int            `gorm:"column:last_probe_skill_count;not null;default:0"`
	LastProbeErrorKind  string         `gorm:"column:last_probe_error_kind;size:32;not null;default:''"`
	DeletedAt           gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_agents_name,priority:2"`
	CreatedAt           time.Time      `gorm:"not null"`
	UpdatedAt           time.Time      `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (Agent) TableName() string { return "agents" }

// APIKeyAgent 是一条密钥级 Agent 授权。
type APIKeyAgent struct {
	ID        uint           `gorm:"primaryKey"`
	APIKeyID  uint           `gorm:"not null;uniqueIndex:uk_api_key_agent,priority:1"`
	AgentID   uint           `gorm:"not null;uniqueIndex:uk_api_key_agent,priority:2;index:idx_api_key_agents_agent_id"`
	DeletedAt gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_api_key_agent,priority:3"`
	CreatedAt time.Time      `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (APIKeyAgent) TableName() string { return "api_key_agents" }

// AgentCall 是一条 append-only 的 Agent 调用审计行。
// 禁止加 gorm.DeletedAt：保留期清理循环依赖物理删（软删会让清理永远扫不到旧行）。
type AgentCall struct {
	ID         uint      `gorm:"primaryKey"`
	RequestID  string    `gorm:"size:64;not null;default:'';index"` // 复用 X-AIGate-Request-Id
	APIKeyID   uint      `gorm:"not null;default:0;index"`
	UserID     uint      `gorm:"not null;default:0;index"`
	GroupID    uint      `gorm:"not null;default:0;index"`
	AgentID    uint      `gorm:"not null;default:0;index;index:idx_agent_calls_agent_created_at,priority:1"`
	AgentName  string    `gorm:"size:128;not null;default:''"`
	Method     string    `gorm:"size:64;not null;default:''"` // JSON-RPC method 原文（超长截断到 64）
	IsError    bool      `gorm:"not null;default:false"`
	StatusCode int       `gorm:"not null;default:0"`
	ErrorKind  string    `gorm:"size:32;not null;default:''"` // 封闭枚举，见设计文档 §6.1
	LatencyMS  int       `gorm:"not null;default:0"`
	CreatedAt  time.Time `gorm:"not null;index;index:idx_agent_calls_agent_created_at,priority:2"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (AgentCall) TableName() string { return "agent_calls" }

// validateAgent 归一化并校验 Agent：名称正则、鉴权模式与凭据引用、超时区间。
// defaultTimeout=true 时零值超时回落为 60（创建路径）；更新路径零值视为非法。
func validateAgent(a *Agent, defaultTimeout bool) error {
	if err := ValidateAgentName(a.Name); err != nil {
		return err
	}
	if a.AuthMode == "" {
		a.AuthMode = AgentAuthModeNone
	}
	switch a.AuthMode {
	case AgentAuthModeNone:
		if a.CredentialID != 0 {
			return invalidInput("credential id must be 0 when auth mode is %q", a.AuthMode)
		}
	case AgentAuthModeCredential:
		if a.CredentialID == 0 {
			return invalidInput("credential id is required when auth mode is credential")
		}
	default:
		return invalidInput("auth mode must be %q or %q", AgentAuthModeNone, AgentAuthModeCredential)
	}
	if a.TimeoutSeconds == 0 && defaultTimeout {
		a.TimeoutSeconds = 60
	}
	if a.TimeoutSeconds < 1 || a.TimeoutSeconds > 3600 {
		return invalidInput("timeout_seconds must be between 1 and 3600")
	}
	return nil
}

// CreateAgent 创建 Agent。
func (s *Store) CreateAgent(ctx context.Context, a *Agent) error {
	// GORM 会把带 default 标签的零值字段在 INSERT 前改写成列默认值，
	// 因此先记下调用方期望的 Enabled，创建后再按需定向补写。
	wantEnabled := a.Enabled
	if err := validateAgent(a, true); err != nil {
		return err
	}
	if err := s.db.WithContext(ctx).Create(a).Error; err != nil {
		return fmt.Errorf("create agent: %w", err)
	}
	// enabled 列带 default:true，GORM 在 INSERT 前会把显式 false 零值替换成列默认值；
	// 创建后补一次定向更新，保证 Enabled=false 真正落库。
	if !wantEnabled {
		if err := s.db.WithContext(ctx).Model(&Agent{}).
			Where("id = ?", a.ID).Update("enabled", false).Error; err != nil {
			return fmt.Errorf("persist agent disabled: %w", err)
		}
		a.Enabled = false
	}
	return nil
}

// GetAgent 按 ID 读取 Agent。
func (s *Store) GetAgent(ctx context.Context, id uint) (*Agent, error) {
	var a Agent
	if err := s.db.WithContext(ctx).First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// GetAgentByName 按 Name 读取 Agent。
func (s *Store) GetAgentByName(ctx context.Context, name string) (*Agent, error) {
	var a Agent
	if err := s.db.WithContext(ctx).Where("name = ?", name).First(&a).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

// ListAgents 列出 Agent（按 ID 升序）；enabledOnly=true 时只返回启用的。
func (s *Store) ListAgents(ctx context.Context, enabledOnly bool) ([]Agent, error) {
	q := s.db.WithContext(ctx)
	if enabledOnly {
		q = q.Where("enabled = ?", true)
	}
	var rows []Agent
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	return rows, nil
}

// UpdateAgent 按字段更新 Agent 并返回更新后的实体；字段缺失或类型不符时回落现有值做校验。
func (s *Store) UpdateAgent(ctx context.Context, id uint, fields map[string]any) (*Agent, error) {
	existing, err := s.GetAgent(ctx, id)
	if err != nil {
		return nil, err
	}
	merged := *existing
	merged.Name = agentStringField(fields, "name", merged.Name)
	merged.Description = agentStringField(fields, "description", merged.Description)
	merged.CardURL = agentStringField(fields, "card_url", merged.CardURL)
	merged.CardJSON = agentStringField(fields, "card_json", merged.CardJSON)
	merged.JSONRPCURL = agentStringField(fields, "jsonrpc_url", merged.JSONRPCURL)
	merged.ProtocolVersion = agentStringField(fields, "protocol_version", merged.ProtocolVersion)
	merged.AuthMode = agentStringField(fields, "auth_mode", merged.AuthMode)
	merged.CredentialID = agentUintField(fields, "credential_id", merged.CredentialID)
	merged.TimeoutSeconds = agentIntField(fields, "timeout_seconds", merged.TimeoutSeconds)
	merged.Enabled = agentBoolField(fields, "enabled", merged.Enabled)
	if v, ok := fields["card_fetched_at"].(time.Time); ok {
		merged.CardFetchedAt = v
	}
	if err := validateAgent(&merged, false); err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		// 连接字段实际变化时，旧配置下的探测结果不再可信，同一次更新里清回未探测状态。
		if existing.CardURL != merged.CardURL || existing.AuthMode != merged.AuthMode ||
			existing.CredentialID != merged.CredentialID || existing.TimeoutSeconds != merged.TimeoutSeconds {
			fields["last_probe_at"] = nil
			fields["last_probe_ok"] = false
			fields["last_probe_latency_ms"] = int64(0)
			fields["last_probe_skill_count"] = 0
			fields["last_probe_error_kind"] = ""
		}
		if err := s.db.WithContext(ctx).Model(&Agent{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("update agent: %w", err)
		}
	}
	return s.GetAgent(ctx, id)
}

// AgentProbeStatus 是一次探测的结果快照，用于写回 Agent 最近探测健康缓存。
type AgentProbeStatus struct {
	ProbedAt   time.Time
	OK         bool
	LatencyMS  int64
	SkillCount int
	ErrorKind  string
}

// UpdateAgentProbe 仅在 Agent 未被软删除且快照中的四个连接字段仍与库里一致时，
// 写入最近一次探测结果并返回是否写入；不触碰 updated_at。条件不满足返回 (false, nil)。
// MySQL 驱动默认 clientFoundRows=false 时，写入值与库中完全一致也会使 RowsAffected 为 0，
// 故 false 可能表示条件不满足或值未变化，调用方不可仅凭 false 判定快照已失效。
func (s *Store) UpdateAgentProbe(ctx context.Context, id uint, snapshot *Agent, probe AgentProbeStatus) (bool, error) {
	if snapshot == nil {
		return false, nil
	}
	res := s.db.WithContext(ctx).Model(&Agent{}).
		Where("id = ? AND card_url = ? AND auth_mode = ? AND credential_id = ? AND timeout_seconds = ?",
			id, snapshot.CardURL, snapshot.AuthMode, snapshot.CredentialID, snapshot.TimeoutSeconds).
		UpdateColumns(map[string]any{
			"last_probe_at":          probe.ProbedAt.UTC(),
			"last_probe_ok":          probe.OK,
			"last_probe_latency_ms":  probe.LatencyMS,
			"last_probe_skill_count": probe.SkillCount,
			"last_probe_error_kind":  probe.ErrorKind,
		})
	if res.Error != nil {
		return false, fmt.Errorf("update agent probe: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// agentStringField 读取字符串类型的待更新字段，缺失或类型不符时回落现有值。
func agentStringField(fields map[string]any, key, fallback string) string {
	if v, ok := fields[key].(string); ok {
		return v
	}
	return fallback
}

// agentUintField 读取无符号整数类型的待更新字段，缺失或类型不符时回落现有值。
func agentUintField(fields map[string]any, key string, fallback uint) uint {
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

// agentIntField 读取整数类型的待更新字段，缺失或类型不符时回落现有值。
func agentIntField(fields map[string]any, key string, fallback int) int {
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

// agentBoolField 读取布尔类型的待更新字段，缺失或类型不符时回落现有值。
func agentBoolField(fields map[string]any, key string, fallback bool) bool {
	if v, ok := fields[key].(bool); ok {
		return v
	}
	return fallback
}

// DeleteAgent 删除 Agent，并在同一事务内清理引用它的密钥授权行。
func (s *Store) DeleteAgent(ctx context.Context, id uint) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("agent_id = ?", id).Delete(&APIKeyAgent{}).Error; err != nil {
			return fmt.Errorf("delete key agent grants: %w", err)
		}
		if err := tx.Delete(&Agent{}, id).Error; err != nil {
			return fmt.Errorf("delete agent: %w", err)
		}
		return nil
	})
}

// ListKeyAgents 返回密钥的全部 Agent 授权（按 ID 升序）。
func (s *Store) ListKeyAgents(ctx context.Context, keyID uint) ([]APIKeyAgent, error) {
	var rows []APIKeyAgent
	if err := s.db.WithContext(ctx).Where("api_key_id = ?", keyID).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list key agents: %w", err)
	}
	return rows, nil
}

// ReplaceKeyAgents 整体替换密钥的 Agent 授权（单事务；重复或零值 AgentID 直接拒绝）。
func (s *Store) ReplaceKeyAgents(ctx context.Context, keyID uint, grants []APIKeyAgent) error {
	seen := make(map[uint]struct{}, len(grants))
	for i := range grants {
		agentID := grants[i].AgentID
		if agentID == 0 {
			return invalidInput("agent id must be > 0")
		}
		if _, dup := seen[agentID]; dup {
			return invalidInput("duplicate agent id %d", agentID)
		}
		seen[agentID] = struct{}{}
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("api_key_id = ?", keyID).Delete(&APIKeyAgent{}).Error; err != nil {
			return fmt.Errorf("clear key agent grants: %w", err)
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
				return fmt.Errorf("create key agent grant: %w", err)
			}
		}
		return nil
	})
}

// HasKeyAgent 判断密钥是否持有指定 Agent 的授权。
func (s *Store) HasKeyAgent(ctx context.Context, keyID, agentID uint) (bool, error) {
	var n int64
	if err := s.db.WithContext(ctx).Model(&APIKeyAgent{}).
		Where("api_key_id = ? AND agent_id = ?", keyID, agentID).Count(&n).Error; err != nil {
		return false, fmt.Errorf("check key agent grant: %w", err)
	}
	return n > 0, nil
}

// InsertAgentCall 追加一条 Agent 调用审计行。
func (s *Store) InsertAgentCall(ctx context.Context, call *AgentCall) error {
	if err := s.db.WithContext(ctx).Create(call).Error; err != nil {
		return fmt.Errorf("insert agent call: %w", err)
	}
	return nil
}

// DeleteAgentCallsBefore 按保留期清理审计行，返回删除行数。
func (s *Store) DeleteAgentCallsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Where("created_at < ?", cutoff).Delete(&AgentCall{})
	if res.Error != nil {
		return 0, fmt.Errorf("delete agent calls before cutoff: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// CountAgentCredentialRefs 统计引用该凭据的 Agent 数量（409 文案据此区分引用来源）。
func (s *Store) CountAgentCredentialRefs(ctx context.Context, credID uint) (int64, error) {
	var n int64
	if err := s.db.WithContext(ctx).Model(&Agent{}).Where("credential_id = ?", credID).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count agent credential refs: %w", err)
	}
	return n, nil
}

// AgentCredentialRefCounts 批量返回每个凭据被 agents 引用的行数。
func (s *Store) AgentCredentialRefCounts(ctx context.Context) (map[uint]int64, error) {
	out := make(map[uint]int64)
	var rows []struct {
		CredentialID uint
		Count        int64
	}
	if err := s.db.WithContext(ctx).Model(&Agent{}).
		Select("credential_id, COUNT(*) AS count").
		Where("credential_id > 0").
		Group("credential_id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count agent credential refs: %w", err)
	}
	for _, r := range rows {
		out[r.CredentialID] = r.Count
	}
	return out, nil
}
