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
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FinOps 成本告警的作用域、告警类型与状态取值。
const (
	FinOpsScopeGroup   = "group"
	FinOpsScopeProject = "project"

	FinOpsAlertTypeBurn  = "cost_burn_rate"
	FinOpsAlertTypeSpike = "cost_spike"

	FinOpsStateActive   = "active"
	FinOpsStateResolved = "resolved"
)

// FinOpsAlertOverride 分组/项目级成本突增阈值覆盖；未覆盖的分量继承全局设置。
// 同一 (scope_type, scope_id) 至多一行；两个分量均为空时删除该行（表示完全继承）。
type FinOpsAlertOverride struct {
	ID              uint      `gorm:"primaryKey"`
	ScopeType       string    `gorm:"size:16;not null;uniqueIndex:uk_finops_alert_overrides,priority:1"` // 作用域类型（group / project）
	ScopeID         uint      `gorm:"not null;uniqueIndex:uk_finops_alert_overrides,priority:2"`         // 作用域对象 ID（分组/项目）
	SpikeMultiplier *float64  `gorm:"column:spike_multiplier"`                                           // 成本突增倍率覆盖；NULL = 继承全局
	SpikeMinAmount  *int64    `gorm:"column:spike_min_amount"`                                           // 成本突增最小金额覆盖（整货币单位）；NULL = 继承全局
	UpdatedAt       time.Time `gorm:"not null"`                                                          // 更新时间（UTC）
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (FinOpsAlertOverride) TableName() string { return "finops_alert_overrides" }

// FinOpsAlertState 告警状态行：每个 alert_key 一行，承载重复触发去重与 active/resolved 条件迁移。
// 禁止加 gorm.DeletedAt：状态行由清理逻辑物理删除。
type FinOpsAlertState struct {
	ID             uint       `gorm:"primaryKey"`
	AlertKey       string     `gorm:"size:191;not null;uniqueIndex:uk_finops_alert_states_alert_key"` // 告警去重键
	AlertType      string     `gorm:"size:32;not null;index"`                                         // 告警类型（cost_burn_rate / cost_spike）
	ScopeType      string     `gorm:"size:16;not null"`                                               // 作用域类型（group / project）
	ScopeID        uint       `gorm:"not null;default:0"`                                             // 作用域对象 ID
	State          string     `gorm:"size:16;not null"`                                               // 状态（active / resolved）
	WindowStart    *time.Time // 窗口起点（UTC）；NULL = 无窗口
	WindowEnd      *time.Time // 窗口终点（UTC）；NULL = 无窗口
	MetricDate     *time.Time // 指标日期（突增告警）；NULL = 未设置
	TriggeredAt    time.Time  `gorm:"not null"` // 触发时间（UTC）
	ResolvedAt     *time.Time // 恢复时间（UTC）；NULL = 未恢复
	TriggerPayload string     `gorm:"type:text;not null"` // 触发载荷 JSON
	UpdatedAt      time.Time  `gorm:"not null"`           // 更新时间（UTC）
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (FinOpsAlertState) TableName() string { return "finops_alert_states" }

// GetFinOpsAlertOverride 读取指定作用域对象的阈值覆盖；无行返回 nil, nil。
func (s *Store) GetFinOpsAlertOverride(ctx context.Context, scopeType string, scopeID uint) (*FinOpsAlertOverride, error) {
	var row FinOpsAlertOverride
	err := s.db.WithContext(ctx).
		Where("scope_type = ? AND scope_id = ?", scopeType, scopeID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get finops alert override: %w", err)
	}
	return &row, nil
}

// ListFinOpsAlertOverrides 列出某作用域类型下的全部阈值覆盖，按作用域对象 ID 建索引。
func (s *Store) ListFinOpsAlertOverrides(ctx context.Context, scopeType string) (map[uint]FinOpsAlertOverride, error) {
	var rows []FinOpsAlertOverride
	if err := s.db.WithContext(ctx).
		Where("scope_type = ?", scopeType).
		Order("scope_id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list finops alert overrides: %w", err)
	}
	out := make(map[uint]FinOpsAlertOverride, len(rows))
	for _, row := range rows {
		out[row.ScopeID] = row
	}
	return out, nil
}

// SetFinOpsAlertOverride 写入/更新指定作用域对象的阈值覆盖；
// multiplier 与 minAmount 均为 nil 时删除该行（完全继承全局）。
func (s *Store) SetFinOpsAlertOverride(ctx context.Context, scopeType string, scopeID uint, multiplier *float64, minAmount *int64) error {
	if multiplier == nil && minAmount == nil {
		if err := s.db.WithContext(ctx).
			Where("scope_type = ? AND scope_id = ?", scopeType, scopeID).
			Delete(&FinOpsAlertOverride{}).Error; err != nil {
			return fmt.Errorf("delete finops alert override: %w", err)
		}
		return nil
	}
	row := FinOpsAlertOverride{
		ScopeType:       scopeType,
		ScopeID:         scopeID,
		SpikeMultiplier: multiplier,
		SpikeMinAmount:  minAmount,
		UpdatedAt:       time.Now().UTC(),
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope_type"}, {Name: "scope_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"spike_multiplier", "spike_min_amount", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("upsert finops alert override: %w", err)
	}
	return nil
}

// PatchFinOpsAlertOverride 按字段级补丁更新指定作用域对象的阈值覆盖：
// 只更新 set* 为真的列（其余列保持原值，从未指定列的新行插入为 NULL）；
// upsert 只回写本次涉及的列与 updated_at，避免并发更新互相覆盖另一分量；
// 更新后两列均为 NULL 时按条件 DELETE 删行（条件包含两列 IS NULL，不会误删并发写入的另一列）。
func (s *Store) PatchFinOpsAlertOverride(ctx context.Context, scopeType string, scopeID uint, setMultiplier bool, multiplier *float64, setMinAmount bool, minAmount *int64) error {
	if !setMultiplier && !setMinAmount {
		return nil
	}
	row := FinOpsAlertOverride{
		ScopeType: scopeType,
		ScopeID:   scopeID,
		UpdatedAt: time.Now().UTC(),
	}
	columns := []string{"updated_at"}
	if setMultiplier {
		row.SpikeMultiplier = multiplier
		columns = append(columns, "spike_multiplier")
	}
	if setMinAmount {
		row.SpikeMinAmount = minAmount
		columns = append(columns, "spike_min_amount")
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope_type"}, {Name: "scope_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("patch finops alert override: %w", err)
	}
	if err := s.db.WithContext(ctx).
		Where("scope_type = ? AND scope_id = ? AND spike_multiplier IS NULL AND spike_min_amount IS NULL", scopeType, scopeID).
		Delete(&FinOpsAlertOverride{}).Error; err != nil {
		return fmt.Errorf("prune finops alert override: %w", err)
	}
	return nil
}

// GetFinOpsAlertState 按告警键读取状态行；无行返回 nil, nil。
func (s *Store) GetFinOpsAlertState(ctx context.Context, alertKey string) (*FinOpsAlertState, error) {
	var row FinOpsAlertState
	err := s.db.WithContext(ctx).Where("alert_key = ?", alertKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get finops alert state: %w", err)
	}
	return &row, nil
}

// ListFinOpsAlertStates 按告警类型列出全部状态行。
func (s *Store) ListFinOpsAlertStates(ctx context.Context, alertType string) ([]FinOpsAlertState, error) {
	var rows []FinOpsAlertState
	if err := s.db.WithContext(ctx).
		Where("alert_type = ?", alertType).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list finops alert states: %w", err)
	}
	return rows, nil
}

// InsertFinOpsAlertState 插入状态行（唯一键冲突时静默跳过），返回本次是否真的新增。
// 所有时间统一归一到 UTC 后落库。
func (s *Store) InsertFinOpsAlertState(ctx context.Context, st *FinOpsAlertState) (bool, error) {
	st.WindowStart = utcTimePtr(st.WindowStart)
	st.WindowEnd = utcTimePtr(st.WindowEnd)
	st.MetricDate = utcTimePtr(st.MetricDate)
	st.ResolvedAt = utcTimePtr(st.ResolvedAt)
	st.TriggeredAt = st.TriggeredAt.UTC()
	st.UpdatedAt = time.Now().UTC()
	res := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(st)
	if res.Error != nil {
		return false, fmt.Errorf("insert finops alert state: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// UpdateFinOpsAlertStateIfState 条件迁移状态行：仅当当前 state = expectState 时应用 fields。
// fields 原样写入（要变更状态就必须在 fields 里包含 "state"）；updated_at 统一覆盖为当前 UTC 时间。
// 返回是否命中了行。
func (s *Store) UpdateFinOpsAlertStateIfState(ctx context.Context, alertKey, expectState string, fields map[string]any) (bool, error) {
	res := s.db.WithContext(ctx).Model(&FinOpsAlertState{}).
		Where("alert_key = ? AND state = ?", alertKey, expectState).
		Updates(withFinOpsUpdatedAt(fields))
	if res.Error != nil {
		return false, fmt.Errorf("update finops alert state if state: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// UpdateFinOpsAlertState 无条件更新告警键对应的状态行（行不存在时不报错）。
// fields 原样写入；updated_at 统一覆盖为当前 UTC 时间。
func (s *Store) UpdateFinOpsAlertState(ctx context.Context, alertKey string, fields map[string]any) error {
	if err := s.db.WithContext(ctx).Model(&FinOpsAlertState{}).
		Where("alert_key = ?", alertKey).
		Updates(withFinOpsUpdatedAt(fields)).Error; err != nil {
		return fmt.Errorf("update finops alert state: %w", err)
	}
	return nil
}

// DeleteFinOpsAlertStateInWindow 仅删除窗口起点匹配告警键的状态行，返回是否删除。
func (s *Store) DeleteFinOpsAlertStateInWindow(ctx context.Context, alertKey string, windowStart time.Time) (bool, error) {
	res := s.db.WithContext(ctx).
		Where("alert_key = ? AND window_start = ?", alertKey, windowStart.UTC()).
		Delete(&FinOpsAlertState{})
	if res.Error != nil {
		return false, fmt.Errorf("delete finops alert state in window: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// DeleteFinOpsAlertState 按告警键删除状态行（行不存在时不报错）。
func (s *Store) DeleteFinOpsAlertState(ctx context.Context, alertKey string) error {
	if err := s.db.WithContext(ctx).
		Where("alert_key = ?", alertKey).
		Delete(&FinOpsAlertState{}).Error; err != nil {
		return fmt.Errorf("delete finops alert state: %w", err)
	}
	return nil
}

// utcTimePtr 把可空时间归一到 UTC（nil 保持 nil）。
func utcTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// withFinOpsUpdatedAt 复制更新字段并写入当前 UTC 的 updated_at（不修改调用方传入的 map）。
func withFinOpsUpdatedAt(fields map[string]any) map[string]any {
	out := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		out[k] = v
	}
	out["updated_at"] = time.Now().UTC()
	return out
}
