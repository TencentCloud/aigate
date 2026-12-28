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
)

// UserSession 登录会话：只保存会话 token 的哈希，CSRF token 明文入库供回显。
type UserSession struct {
	ID        uint      `gorm:"primaryKey"`
	UserID    uint      `gorm:"not null;index"`
	TokenHash string    `gorm:"column:token_hash;size:64;not null;uniqueIndex:uk_user_sessions_token_hash"`
	CSRF      string    `gorm:"column:csrf_token;size:64;not null;default:''"`
	ExpiresAt time.Time `gorm:"not null;index"`
	CreatedAt time.Time `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (UserSession) TableName() string { return "user_sessions" }

// CreateUserSession 创建登录会话。
func (s *Store) CreateUserSession(ctx context.Context, session *UserSession) error {
	if err := s.db.WithContext(ctx).Create(session).Error; err != nil {
		return fmt.Errorf("create user session: %w", err)
	}
	return nil
}

// GetUserSessionByTokenHash 按 token 哈希查询会话（不过滤过期，过期判定由认证层负责）。
func (s *Store) GetUserSessionByTokenHash(ctx context.Context, hash string) (*UserSession, error) {
	var session UserSession
	if err := s.db.WithContext(ctx).Where("token_hash = ?", hash).First(&session).Error; err != nil {
		return nil, err
	}
	return &session, nil
}

// DeleteUserSession 按 ID 删除单个会话（登出）。
func (s *Store) DeleteUserSession(ctx context.Context, id uint) error {
	if err := s.db.WithContext(ctx).Where("id = ?", id).Delete(&UserSession{}).Error; err != nil {
		return fmt.Errorf("delete user session: %w", err)
	}
	return nil
}

// DeleteUserSessionsByUserID 删除某用户的全部会话（改密、禁用账号）。
func (s *Store) DeleteUserSessionsByUserID(ctx context.Context, userID uint) error {
	if err := s.db.WithContext(ctx).Where("user_id = ?", userID).Delete(&UserSession{}).Error; err != nil {
		return fmt.Errorf("delete user sessions: %w", err)
	}
	return nil
}

// DeleteUserSessionsExcept 删除某用户除 keepID 外的全部会话（改密后保留当前会话）。
func (s *Store) DeleteUserSessionsExcept(ctx context.Context, userID, keepID uint) error {
	if err := s.db.WithContext(ctx).Where("user_id = ? AND id <> ?", userID, keepID).Delete(&UserSession{}).Error; err != nil {
		return fmt.Errorf("delete other user sessions: %w", err)
	}
	return nil
}

// DeleteExpiredUserSessions 清理 expires_at 不晚于 now 的会话。
func (s *Store) DeleteExpiredUserSessions(ctx context.Context, now time.Time) error {
	if err := s.db.WithContext(ctx).Where("expires_at <= ?", now).Delete(&UserSession{}).Error; err != nil {
		return fmt.Errorf("delete expired user sessions: %w", err)
	}
	return nil
}
