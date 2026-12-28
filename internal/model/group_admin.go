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

// GroupAdmin 部门管理员与分组的绑定（多对多：一个管理员可管多个分组，一个分组可有多个管理员）。
type GroupAdmin struct {
	ID        uint      `gorm:"primaryKey"`
	UserID    uint      `gorm:"not null;index:idx_user_group_admins_user_id;uniqueIndex:uk_user_group_admins,priority:1"`
	GroupID   uint      `gorm:"not null;index:idx_user_group_admins_group_id;uniqueIndex:uk_user_group_admins,priority:2"`
	CreatedAt time.Time `gorm:"not null"`
}

// TableName 绑定表表名。
func (GroupAdmin) TableName() string { return "user_group_admins" }

// ListGroupAdminUserIDs 返回分组下全部管理员用户 ID（按用户 ID 升序）。
func (s *Store) ListGroupAdminUserIDs(ctx context.Context, groupID uint) ([]uint, error) {
	var ids []uint
	if err := s.db.WithContext(ctx).Model(&GroupAdmin{}).
		Where("group_id = ?", groupID).
		Order("user_id ASC").
		Pluck("user_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list group admin user ids: %w", err)
	}
	return ids, nil
}

// ListAdminGroupIDs 返回用户可管理的全部分组 ID（按分组 ID 升序）。
func (s *Store) ListAdminGroupIDs(ctx context.Context, userID uint) ([]uint, error) {
	var ids []uint
	if err := s.db.WithContext(ctx).Model(&GroupAdmin{}).
		Where("user_id = ?", userID).
		Order("group_id ASC").
		Pluck("group_id", &ids).Error; err != nil {
		return nil, fmt.Errorf("list admin group ids: %w", err)
	}
	return ids, nil
}

// ReplaceGroupAdmins 在事务内全量替换分组的部门管理员绑定（输入去重并按用户 ID 升序写入）；
// 不校验目标用户是否存在或具备何种业务角色。
func (s *Store) ReplaceGroupAdmins(ctx context.Context, groupID uint, userIDs []uint) error {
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
	rows := make([]GroupAdmin, 0, len(unique))
	for _, id := range unique {
		rows = append(rows, GroupAdmin{UserID: id, GroupID: groupID})
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("group_id = ?", groupID).Delete(&GroupAdmin{}).Error; err != nil {
			return fmt.Errorf("clear group admins: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		if err := tx.Create(&rows).Error; err != nil {
			return fmt.Errorf("create group admins: %w", err)
		}
		return nil
	})
}
