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
	"sort"
	"time"

	"gorm.io/gorm"
)

// ProjectAdmin 项目管理员与项目的绑定（多对多：一个管理员可管多个项目，一个项目可有多个管理员）。
type ProjectAdmin struct {
	ID        uint      `gorm:"primaryKey"`
	UserID    uint      `gorm:"not null;index:idx_user_project_admins_user_id;uniqueIndex:uk_user_project_admins,priority:1"`
	ProjectID uint      `gorm:"not null;index:idx_user_project_admins_project_id;uniqueIndex:uk_user_project_admins,priority:2"`
	CreatedAt time.Time `gorm:"not null"`
}

// TableName 绑定表表名。
func (ProjectAdmin) TableName() string { return "user_project_admins" }

// ListProjectAdminUserIDs 返回项目下全部管理员用户 ID（按用户 ID 升序）。
func (s *Store) ListProjectAdminUserIDs(ctx context.Context, projectID uint) ([]uint, error) {
	var ids []uint
	if err := s.db.WithContext(ctx).Model(&ProjectAdmin{}).
		Where("project_id = ?", projectID).
		Order("user_id ASC").
		Pluck("user_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list project admin user ids: %w", err)
	}
	return ids, nil
}

// ListAdminProjectIDs 返回用户可管理的全部项目 ID（按项目 ID 升序）。
func (s *Store) ListAdminProjectIDs(ctx context.Context, userID uint) ([]uint, error) {
	var ids []uint
	if err := s.db.WithContext(ctx).Model(&ProjectAdmin{}).
		Where("user_id = ?", userID).
		Order("project_id ASC").
		Pluck("project_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list admin project ids: %w", err)
	}
	return ids, nil
}

// ReplaceProjectAdmins 在事务内全量替换项目的管理员绑定（输入去重并按用户 ID 升序写入）；
// 不校验目标用户是否存在或具备何种业务角色。
func (s *Store) ReplaceProjectAdmins(ctx context.Context, projectID uint, userIDs []uint) error {
	seen := make(map[uint]struct{}, len(userIDs))
	unique := make([]uint, 0, len(userIDs))
	for _, id := range userIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i] < unique[j] })
	rows := make([]ProjectAdmin, 0, len(unique))
	for _, id := range unique {
		rows = append(rows, ProjectAdmin{UserID: id, ProjectID: projectID})
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("project_id = ?", projectID).Delete(&ProjectAdmin{}).Error; err != nil {
			return fmt.Errorf("clear project admins: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		if err := tx.Create(&rows).Error; err != nil {
			return fmt.Errorf("create project admins: %w", err)
		}
		return nil
	})
}
