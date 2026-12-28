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

// 通知邮件投递状态。
const (
	NotificationEmailPending = "pending"
	NotificationEmailSent    = "sent"
	NotificationEmailFailed  = "failed"
	NotificationEmailSkipped = "skipped"
)

// notificationEmailErrorMaxRunes 是 email_error 的写入上限（列宽 VARCHAR(512)，按字符截断）。
const notificationEmailErrorMaxRunes = 500

// Notification 站内通知（每人一行；邮件通道状态记录在同一行，不另建投递表）。
// Body 纯文本（换行原样保留），写入侧限制 32 KiB 字节；ReadAt 为空表示未读。
// 禁止加 gorm.DeletedAt：保留期清理循环依赖物理删（软删会让清理永远扫不到旧行）。
type Notification struct {
	ID            uint       `gorm:"primaryKey"`
	UserID        uint       `gorm:"not null;default:0;index:idx_notifications_user,priority:1"`
	Type          string     `gorm:"size:64;not null;default:''"`
	Title         string     `gorm:"size:255;not null;default:''"`
	Body          string     `gorm:"type:text;not null"`
	Link          string     `gorm:"size:512;not null;default:''"`
	ReadAt        *time.Time `gorm:"default:null"`
	EmailStatus   string     `gorm:"size:16;not null;default:'pending'"`
	EmailError    string     `gorm:"size:512;not null;default:''"`
	EmailAttempts int        `gorm:"not null;default:0"`
	CreatedAt     time.Time  `gorm:"not null;index:idx_notifications_user,priority:2;index:idx_notifications_created_at"`
	UpdatedAt     time.Time  `gorm:"not null"`
}

// TableName 指定通知表名。
func (Notification) TableName() string { return "notifications" }

// CreateNotifications 批量写入通知行（单事务）；回填每行的 ID 与时间戳，供调用方入队邮件。
func (s *Store) CreateNotifications(ctx context.Context, rows []Notification) error {
	if len(rows) == 0 {
		return nil
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Create(&rows).Error
	})
	if err != nil {
		return fmt.Errorf("create notifications: %w", err)
	}
	return nil
}

// ListNotifications 按 created_at DESC, id DESC 分页列出某用户的通知。
// unreadOnly 为 true 时只返回 read_at IS NULL 的行；limit <= 0 按 50，offset < 0 按 0。
func (s *Store) ListNotifications(ctx context.Context, userID uint, unreadOnly bool, limit, offset int) ([]Notification, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	q := s.db.WithContext(ctx).Where("user_id = ?", userID)
	if unreadOnly {
		q = q.Where("read_at IS NULL")
	}
	var rows []Notification
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	return rows, nil
}

// CountNotifications 统计某用户的通知数（unreadOnly 为 true 时仅未读）。
func (s *Store) CountNotifications(ctx context.Context, userID uint, unreadOnly bool) (int64, error) {
	q := s.db.WithContext(ctx).Model(&Notification{}).Where("user_id = ?", userID)
	if unreadOnly {
		q = q.Where("read_at IS NULL")
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count notifications: %w", err)
	}
	return n, nil
}

// CountUnreadNotifications 统计某用户的未读通知数。
func (s *Store) CountUnreadNotifications(ctx context.Context, userID uint) (int64, error) {
	return s.CountNotifications(ctx, userID, true)
}

// GetNotificationByID 按 ID 查询通知（不存在时返回可由 IsNotFound 判定的错误）。
func (s *Store) GetNotificationByID(ctx context.Context, id uint) (*Notification, error) {
	var n Notification
	if err := s.db.WithContext(ctx).First(&n, id).Error; err != nil {
		return nil, err
	}
	return &n, nil
}

// MarkNotificationRead 把某用户的一条通知标记为已读：已读行保持原 read_at 幂等返回；
// 通知不存在或不属于该用户时返回可由 IsNotFound 判定的错误。
func (s *Store) MarkNotificationRead(ctx context.Context, userID, id uint, now time.Time) (*Notification, error) {
	var n Notification
	if err := s.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&n).Error; err != nil {
		return nil, err
	}
	if n.ReadAt != nil {
		return &n, nil
	}
	if err := s.db.WithContext(ctx).Model(&Notification{}).
		Where("id = ? AND user_id = ? AND read_at IS NULL", id, userID).
		Update("read_at", now).Error; err != nil {
		return nil, fmt.Errorf("mark notification read: %w", err)
	}
	// 并发标记时条件更新可能影响 0 行：始终回读最新行，保证返回的 read_at/updated_at 与库一致。
	var fresh Notification
	if err := s.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&fresh).Error; err != nil {
		return nil, err
	}
	return &fresh, nil
}

// MarkAllNotificationsRead 把某用户的全部未读通知标记为已读，返回受影响行数。
func (s *Store) MarkAllNotificationsRead(ctx context.Context, userID uint, now time.Time) (int64, error) {
	res := s.db.WithContext(ctx).Model(&Notification{}).
		Where("user_id = ? AND read_at IS NULL", userID).
		Update("read_at", now)
	if res.Error != nil {
		return 0, fmt.Errorf("mark all notifications read: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// UpdateNotificationEmail 更新通知的邮件状态、错误摘要与尝试次数。
// errMsg 按 rune 截断到 500 后写入；空串会写入空值（清除旧错误）。
func (s *Store) UpdateNotificationEmail(ctx context.Context, id uint, status, errMsg string, attempts int) error {
	if err := s.db.WithContext(ctx).Model(&Notification{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"email_status":   status,
			"email_error":    truncateNotificationRunes(errMsg, notificationEmailErrorMaxRunes),
			"email_attempts": attempts,
		}).Error; err != nil {
		return fmt.Errorf("update notification email: %w", err)
	}
	return nil
}

// DeleteNotificationsBefore 物理删除 created_at 早于 cutoff 的通知，返回删除行数。
func (s *Store) DeleteNotificationsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	// 不转换时区：与写入侧 CreatedAt = time.Now() 保持同一时区表示，避免 SQLite 文本比较错位。
	res := s.db.WithContext(ctx).Where("created_at < ?", cutoff).Delete(&Notification{})
	if res.Error != nil {
		return 0, fmt.Errorf("delete notifications before cutoff: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// ListEnabledUsersByRole 列出指定角色且处于启用状态的用户（按 id 升序；软删用户自动排除）。
func (s *Store) ListEnabledUsersByRole(ctx context.Context, role string) ([]User, error) {
	var users []User
	if err := s.db.WithContext(ctx).
		Where("role = ? AND enabled = ?", role, true).
		Order("id ASC").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("list enabled users by role: %w", err)
	}
	return users, nil
}

// ListEnabledUsersByIDs 按 ID 集合列出处于启用状态的用户（按 id 升序；禁用与软删用户被过滤）。
func (s *Store) ListEnabledUsersByIDs(ctx context.Context, ids []uint) ([]User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var users []User
	if err := s.db.WithContext(ctx).
		Where("id IN ? AND enabled = ?", ids, true).
		Order("id ASC").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("list enabled users by ids: %w", err)
	}
	return users, nil
}

// truncateNotificationRunes 按字符（rune）截断字符串到 limit，超出时保留前 limit 个字符。
func truncateNotificationRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}
