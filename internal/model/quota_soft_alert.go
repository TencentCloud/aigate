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

	"gorm.io/gorm/clause"
)

// QuotaSoftAlert 配额软告警去重记录：同一 (scope, scope_id, rule_index, window_start)
// 只允许落一条，用于「每规则每窗口至多触发一次告警」。
type QuotaSoftAlert struct {
	ID          uint      `gorm:"primaryKey"`
	Scope       string    `gorm:"size:16;not null;uniqueIndex:uk_quota_soft_alerts,priority:1"` // 规则维度（global / group / user / key）
	ScopeID     uint      `gorm:"not null;uniqueIndex:uk_quota_soft_alerts,priority:2"`         // 维度对象 ID（global 为 0）
	RuleIndex   int       `gorm:"not null;uniqueIndex:uk_quota_soft_alerts,priority:3"`         // 规则在规则列表中的下标
	WindowStart int64     `gorm:"not null;uniqueIndex:uk_quota_soft_alerts,priority:4"`         // 窗口起点（Unix 秒）
	CreatedAt   time.Time `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (QuotaSoftAlert) TableName() string { return "quota_soft_alerts" }

// RecordQuotaSoftAlert 记录一次配额软告警窗口。
// 返回 true 表示本次为首次记录（调用方据此发送告警）；
// 命中唯一键说明同一窗口已记录过，返回 false, nil；其他错误返回 error。
func (s *Store) RecordQuotaSoftAlert(ctx context.Context, a *QuotaSoftAlert) (bool, error) {
	res := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(a)
	if res.Error != nil {
		return false, fmt.Errorf("record quota soft alert: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}
