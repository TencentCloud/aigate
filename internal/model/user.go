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
	"strings"
	"time"

	"gorm.io/gorm"
)

// 用户角色。
const (
	RoleAdmin        = "admin"
	RoleGroupAdmin   = "group_admin"
	RoleProjectAdmin = "project_admin"
	RoleUser         = "user"
)

// 用户类型：普通用户与项目。
const (
	UserTypeUser    = "user"
	UserTypeProject = "project"
)

// User 网关用户：系统管理员（role=admin）、部门管理员（role=group_admin）与普通用户（role=user）。
// 认证长期为 Bearer token（纯 API 服务，无登录页）：token 只存哈希。
type User struct {
	ID                  uint           `gorm:"primaryKey"`
	Username            string         `gorm:"size:128;not null;default:''"`
	DisplayName         string         `gorm:"column:display_name;size:128;not null;default:''"`
	Type                string         `gorm:"size:16;not null;default:'user'"` // user | project
	Role                string         `gorm:"size:16;not null;default:'user'"`
	GroupID             uint           `gorm:"not null;default:0;index"`
	TokenQuotaRules     string         `gorm:"type:text;not null"`            // 用户级周期配额 JSON（空串 = 未配置）
	RPMLimit            int            `gorm:"not null;default:0"`            // 用户整体每分钟请求数上限；0 = 不限
	TPMLimit            int            `gorm:"not null;default:0"`            // 用户整体每分钟 token 上限；0 = 不限
	MaxParallelRequests int            `gorm:"not null;default:0"`            // 用户最大并发请求数；0 = 不限
	AllowedModelIDs     ModelIDList    `gorm:"type:text;not null;default:''"` // 成员允许模型集合（下游 service model ID JSON）；空 = 不额外限制
	APITokenHash        string         `gorm:"column:api_token_hash;size:64;not null;default:'';index:idx_users_api_token_hash"`
	Email               *string        `gorm:"column:email;size:255;uniqueIndex:uk_users_email,priority:1"`
	PasswordHash        string         `gorm:"column:password_hash;size:255;not null;default:''"`
	Enabled             bool           `gorm:"not null;default:true"`
	DeletedAt           gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_users_email,priority:2"`
	CreatedAt           time.Time      `gorm:"not null"`
	UpdatedAt           time.Time      `gorm:"not null"`
}

// CreateUser 创建用户（调用方可选写入 token 哈希；未生成 token 的用户哈希为空串）。
func (s *Store) CreateUser(ctx context.Context, u *User) error {
	if u.Role == "" {
		u.Role = RoleUser
	}
	if err := s.db.WithContext(ctx).Create(u).Error; err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

// GetUserByID 按 ID 查询用户。
func (s *Store) GetUserByID(ctx context.Context, id uint) (*User, error) {
	var u User
	if err := s.db.WithContext(ctx).First(&u, id).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUserByTokenHash 按 token 哈希查询用户（鉴权入口）。
func (s *Store) GetUserByTokenHash(ctx context.Context, hash string) (*User, error) {
	var u User
	if err := s.db.WithContext(ctx).Where("api_token_hash = ?", hash).First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUserByEmail 按邮箱查询用户（邮箱唯一，空邮箱直接返回 not-found）。
func (s *Store) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	if email == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var u User
	if err := s.db.WithContext(ctx).Where("email = ?", email).First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUserByUsername 按用户名查询普通用户（用户名唯一且大小写不敏感，空用户名直接返回 not-found）。
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var u User
	if err := s.db.WithContext(ctx).
		Where("type = ? AND LOWER(username) = ?", UserTypeUser, strings.ToLower(username)).
		First(&u).Error; err != nil {
		return nil, err
	}
	return &u, nil
}

// ListUsers 列出全部用户。
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	var users []User
	if err := s.db.WithContext(ctx).Order("id ASC").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

// ListUsersByType 按类型（user | project）列出用户，按 id 升序。
func (s *Store) ListUsersByType(ctx context.Context, userType string) ([]User, error) {
	var users []User
	if err := s.db.WithContext(ctx).Where("type = ?", userType).Order("id ASC").Find(&users).Error; err != nil {
		return nil, fmt.Errorf("list users by type: %w", err)
	}
	return users, nil
}

// CountUsersByRole 统计指定角色的用户数。
func (s *Store) CountUsersByRole(ctx context.Context, role string) (int64, error) {
	var n int64
	if err := s.db.WithContext(ctx).Model(&User{}).Where("role = ?", role).Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}

// CountEnabledUsersByRole 统计指定角色且处于启用状态的用户数（「最后一个管理员」保护用）。
func (s *Store) CountEnabledUsersByRole(ctx context.Context, role string) (int64, error) {
	var n int64
	if err := s.db.WithContext(ctx).Model(&User{}).
		Where("role = ? AND enabled = ?", role, true).
		Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count enabled users: %w", err)
	}
	return n, nil
}

// UpdateUser 按字段更新用户并返回更新后的实体。
func (s *Store) UpdateUser(ctx context.Context, id uint, fields map[string]any) (*User, error) {
	if len(fields) > 0 {
		if err := s.db.WithContext(ctx).Model(&User{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("update user: %w", err)
		}
	}
	return s.GetUserByID(ctx, id)
}

// DeleteUser 删除用户，并级联删除其名下的登录会话、部门/项目管理员绑定行与数据面密钥
// （含下游模型绑定、限流配置、护栏绑定与 MCP/Agent 授权）。历史用量日志保留（api_key_id 作为历史引用）。
//
// 密钥用裸 SQL 批量删除、不经过 DeleteAPIKey，所以下游模型绑定、限流配置、护栏绑定与 MCP/Agent
// 授权必须在这里单独清理，否则删用户会留下指向已不存在密钥的悬空绑定（见设计 §需要修改的现有文件）。
func (s *Store) DeleteUser(ctx context.Context, id uint) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var keyIDs []uint
		if err := tx.Model(&APIKey{}).Where("user_id = ?", id).Pluck("id", &keyIDs).Error; err != nil {
			return fmt.Errorf("list user keys: %w", err)
		}
		if len(keyIDs) > 0 {
			if err := tx.Where("api_key_id IN ?", keyIDs).Delete(&APIKeyServiceModel{}).Error; err != nil {
				return fmt.Errorf("delete key service model bindings: %w", err)
			}
			if err := tx.Where("api_key_id IN ?", keyIDs).Delete(&APIKeyModelRateLimit{}).Error; err != nil {
				return fmt.Errorf("delete key model rate limits: %w", err)
			}
			if err := tx.Where("scope = ? AND target_id IN ?", GuardrailScopeKey, keyIDs).
				Delete(&GuardrailBinding{}).Error; err != nil {
				return fmt.Errorf("delete guardrail bindings: %w", err)
			}
			if err := tx.Where("api_key_id IN ?", keyIDs).Delete(&APIKeyMCPServer{}).Error; err != nil {
				return fmt.Errorf("delete key mcp server grants: %w", err)
			}
			if err := tx.Where("api_key_id IN ?", keyIDs).Delete(&APIKeyAgent{}).Error; err != nil {
				return fmt.Errorf("delete key agent grants: %w", err)
			}
			if err := tx.Where("id IN ?", keyIDs).Delete(&APIKey{}).Error; err != nil {
				return fmt.Errorf("delete keys: %w", err)
			}
		}
		if err := tx.Where("user_id = ?", id).Delete(&UserSession{}).Error; err != nil {
			return fmt.Errorf("delete user sessions: %w", err)
		}
		if err := tx.Where("user_id = ?", id).Delete(&GroupAdmin{}).Error; err != nil {
			return fmt.Errorf("delete group admins: %w", err)
		}
		if err := tx.Where("user_id = ? OR project_id = ?", id, id).Delete(&ProjectAdmin{}).Error; err != nil {
			return fmt.Errorf("delete project admins: %w", err)
		}
		if err := tx.Delete(&User{}, id).Error; err != nil {
			return fmt.Errorf("delete user: %w", err)
		}
		return nil
	})
}

// RotateUserToken 换发用户访问 token，仅更新哈希并返回一次性明文（旧 token 立即失效）。
func (s *Store) RotateUserToken(ctx context.Context, id uint) (plain string, err error) {
	plain, hash, _, err := GenerateToken(TokenPrefixAccess)
	if err != nil {
		return "", err
	}
	res := s.db.WithContext(ctx).Model(&User{}).Where("id = ?", id).
		Updates(map[string]any{"api_token_hash": hash})
	if res.Error != nil {
		return "", fmt.Errorf("rotate user token: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return "", gorm.ErrRecordNotFound
	}
	return plain, nil
}

// ensureUserTokenHashIndex 兼容历史 SQLite 库：把 api_token_hash 唯一索引改为普通索引，
// 使未生成 token、哈希为空串的多个用户可以共存。仅 SQLite 执行（MySQL 走迁移脚本）。
func ensureUserTokenHashIndex(db *gorm.DB) error {
	if db.Dialector.Name() != "sqlite" {
		return nil
	}
	var n int64
	if err := db.Raw(
		"SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'users' AND name = 'uk_users_api_token_hash'",
	).Scan(&n).Error; err != nil {
		return fmt.Errorf("check uk_users_api_token_hash: %w", err)
	}
	if n > 0 {
		if err := db.Exec("DROP INDEX IF EXISTS `uk_users_api_token_hash`").Error; err != nil {
			return fmt.Errorf("drop uk_users_api_token_hash: %w", err)
		}
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS `idx_users_api_token_hash` ON `users` (`api_token_hash`)").Error; err != nil {
		return fmt.Errorf("create idx_users_api_token_hash: %w", err)
	}
	return nil
}

// activeUsernameKeyIndex 是活跃普通用户用户名的唯一索引名（MySQL 与 SQLite 同名）。
const activeUsernameKeyIndex = "uk_users_active_username"

// ensureActiveUsernameKeyConstraint 为 SQLite 补齐 users.active_username_key 生成列及其唯一索引。
//
// MySQL 生产不跑 AutoMigrate，等价结构写在 sql/init.sql 与升级脚本里；SQLite 本地开发库
// 在这里补齐，保证测试与生产同口径。生成列只对活跃（未软删）的普通用户取小写用户名，
// 项目行、空用户名与软删行取 NULL，不参与唯一冲突，兼容历史数据与已有用户。
func ensureActiveUsernameKeyConstraint(db *gorm.DB) error {
	if db.Dialector.Name() != "sqlite" {
		return nil
	}
	var n int64
	if err := db.Raw(
		"SELECT count(*) FROM pragma_table_xinfo('users') WHERE name = 'active_username_key'",
	).Scan(&n).Error; err != nil {
		return fmt.Errorf("check users.active_username_key: %w", err)
	}
	if n == 0 {
		if err := db.Exec(
			"ALTER TABLE `users` ADD COLUMN `active_username_key` TEXT GENERATED ALWAYS AS (" +
				"CASE WHEN `type` = 'user' AND datetime(`deleted_at`) = '1970-01-01 00:00:00' AND `username` <> '' " +
				"THEN lower(`username`) ELSE NULL END) VIRTUAL",
		).Error; err != nil {
			return fmt.Errorf("add users.active_username_key: %w", err)
		}
	}
	if err := db.Exec(
		"CREATE UNIQUE INDEX IF NOT EXISTS `" + activeUsernameKeyIndex + "` ON `users` (`active_username_key`)",
	).Error; err != nil {
		return fmt.Errorf("create %s (resolve duplicate active usernames first): %w", activeUsernameKeyIndex, err)
	}
	return nil
}
