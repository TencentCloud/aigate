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

// AgentContextPolicy 是一条按 Agent（User-Agent 归一化后的名字）生效的系统提示词策略。
//
// Agent 为空串表示全局默认策略；同一 Agent 的活动行唯一，唯一键包含软删哨兵列，
// 软删后可重新创建。Config 是 JSON 文本，形状由上层解释，本层不做解析。
//
// Enabled 字段刻意不给 gorm default 标签：带 default 的零值会被 GORM 的 INSERT
// 替换成列默认值，显式 enabled=false 会被静默改回 true。
type AgentContextPolicy struct {
	ID        uint           `gorm:"primaryKey"`
	Agent     string         `gorm:"size:64;not null;default:'';uniqueIndex:uk_agent_context_policies_agent,priority:1"`
	Enabled   bool           `gorm:"not null"`
	Config    string         `gorm:"type:text;not null"`
	CreatedAt time.Time      `gorm:"not null"`
	UpdatedAt time.Time      `gorm:"not null"`
	DeletedAt gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_agent_context_policies_agent,priority:2"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (AgentContextPolicy) TableName() string { return "agent_context_policies" }

// CreateAgentContextPolicy 创建策略（同一 Agent 的活动行重复时返回唯一键冲突，调用方用 IsDuplicated 判定）。
func (s *Store) CreateAgentContextPolicy(ctx context.Context, row *AgentContextPolicy) error {
	if err := s.db.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("create agent context policy: %w", err)
	}
	return nil
}

// GetAgentContextPolicy 按 ID 查询策略（不存在时返回 gorm.ErrRecordNotFound，可用 IsNotFound 判定）。
func (s *Store) GetAgentContextPolicy(ctx context.Context, id uint) (*AgentContextPolicy, error) {
	var row AgentContextPolicy
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// ListAgentContextPolicies 列出全部未软删策略（按 ID 升序）；无数据时返回空切片。
func (s *Store) ListAgentContextPolicies(ctx context.Context) ([]AgentContextPolicy, error) {
	var rows []AgentContextPolicy
	if err := s.db.WithContext(ctx).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list agent context policies: %w", err)
	}
	return rows, nil
}

// UpdateAgentContextPolicy 按字段局部更新策略并返回更新后的实体。
// 走 map 更新，显式零值（enabled=false）不会被当作「未设置」。
func (s *Store) UpdateAgentContextPolicy(ctx context.Context, id uint, fields map[string]any) (*AgentContextPolicy, error) {
	if len(fields) > 0 {
		if err := s.db.WithContext(ctx).Model(&AgentContextPolicy{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("update agent context policy: %w", err)
		}
	}
	return s.GetAgentContextPolicy(ctx, id)
}

// DeleteAgentContextPolicy 软删策略（唯一键含 deleted_at，软删后可重新创建同一 Agent）。
func (s *Store) DeleteAgentContextPolicy(ctx context.Context, id uint) error {
	if err := s.db.WithContext(ctx).Delete(&AgentContextPolicy{}, id).Error; err != nil {
		return fmt.Errorf("delete agent context policy: %w", err)
	}
	return nil
}
