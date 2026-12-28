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
	"crypto/sha256"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// MaxAgentUASamples 是原始 User-Agent 观察列表的容量上限：达到后不再接纳新的 UA。
	MaxAgentUASamples = 2000
	// maxAgentUASampleBytes 与 user_agent 列宽一致，截断按 UTF-8 rune 边界进行。
	maxAgentUASampleBytes = 512
)

// AgentUASample 一条原始 User-Agent 观察记录，按 UA 原文（字节精确、大小写敏感）去重。
type AgentUASample struct {
	ID           uint      `gorm:"primaryKey"`
	UserAgent    string    `gorm:"size:512;not null;uniqueIndex:uk_agent_ua_samples_user_agent"`
	RequestCount int64     `gorm:"not null;default:0"`
	FirstSeenAt  time.Time `gorm:"not null"`
	LastSeenAt   time.Time `gorm:"not null;index:idx_agent_ua_samples_last_seen_at"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (AgentUASample) TableName() string { return "agent_ua_samples" }

// truncateUTF8Bytes 把字符串截到不超过 limit 字节，且不在多字节 rune 中间断开。
func truncateUTF8Bytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// RecordAgentUASample 记录一次原始 User-Agent 观察：同一 UA 累加计数并推进末见时间。
// 空白 UA 直接忽略；达到容量上限后只更新已有行，新 UA 仅告警不落行。
func (s *Store) RecordAgentUASample(ctx context.Context, userAgent string, at time.Time) error {
	ua := truncateUTF8Bytes(strings.TrimSpace(userAgent), maxAgentUASampleBytes)
	if ua == "" {
		return nil
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}

	var count int64
	if err := s.db.WithContext(ctx).Model(&AgentUASample{}).Count(&count).Error; err != nil {
		return fmt.Errorf("count agent ua samples: %w", err)
	}
	if count >= MaxAgentUASamples {
		// 容量已满：只累加已有行，不插入新行（避免观察列表被新 UA 无限撑大）。
		res := s.db.WithContext(ctx).Model(&AgentUASample{}).
			Where("user_agent = ?", ua).
			Updates(map[string]any{
				"request_count": gorm.Expr("request_count + 1"),
				"last_seen_at":  at,
			})
		if res.Error != nil {
			return fmt.Errorf("update agent ua sample: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			// 上限告警只写有界摘要：完整 UA 由客户端控制，可能含控制字符或敏感数据，直接落日志会放大日志并伪造日志行。
			digest := sha256.Sum256([]byte(ua))
			slog.Warn("agent ua sample dropped: capacity reached",
				"cap", MaxAgentUASamples, "ua_digest", fmt.Sprintf("%x", digest)[:16])
		}
		return nil
	}

	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_agent"}},
		DoUpdates: clause.Assignments(map[string]any{
			"request_count": gorm.Expr("request_count + 1"),
			"last_seen_at":  at,
		}),
	}).Create(&AgentUASample{
		UserAgent:    ua,
		RequestCount: 1,
		FirstSeenAt:  at,
		LastSeenAt:   at,
	}).Error
	if err != nil {
		return fmt.Errorf("upsert agent ua sample: %w", err)
	}
	return nil
}

// ListAgentUASamples 返回观察列表，按请求数降序、末见时间降序、ID 升序排列。
func (s *Store) ListAgentUASamples(ctx context.Context) ([]AgentUASample, error) {
	rows := make([]AgentUASample, 0)
	err := s.db.WithContext(ctx).
		Order("request_count DESC, last_seen_at DESC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list agent ua samples: %w", err)
	}
	return rows, nil
}
