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

import "time"

// outbox 行状态：pending 待处理、done 已应用派生投影、dead 超过重试上限的死信。
const (
	UsageOutboxPending = "pending"
	UsageOutboxDone    = "done"
	UsageOutboxDead    = "dead"
)

// UsageOutbox 承载记账后的派生投影（日汇总与 Agent UA 采样）投递：
// 账本行与 outbox 行在同一事务写入，worker 消费成功后才置 done。
type UsageOutbox struct {
	ID            uint      `gorm:"primaryKey"`
	UsageID       string    `gorm:"size:64;not null;default:'';uniqueIndex:uk_usage_outbox_usage_id"`
	Status        string    `gorm:"size:16;not null;default:'';index:idx_usage_outbox_status_next_attempt_at,priority:1"`
	Attempts      int       `gorm:"not null;default:0"`
	NextAttemptAt time.Time `gorm:"not null;index:idx_usage_outbox_status_next_attempt_at,priority:2"`
	LastError     string    `gorm:"type:text;not null"`
	Payload       string    `gorm:"type:text;not null"`
	CreatedAt     time.Time `gorm:"not null"`
	UpdatedAt     time.Time `gorm:"not null"`
}

// TableName 显式指定表名：GORM 默认会把 UsageOutbox 复数化为 usage_outboxes。
func (UsageOutbox) TableName() string { return "usage_outbox" }
