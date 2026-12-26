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

	"aigate/internal/crypto"
)

// Group 用户分组。TokenQuotaRules 为组内成员默认预算规则 JSON（沿组树向子级继承）；
// GlobalTokenQuotaRules 为组共享预算规则（按该组及其后代子树用量计量，不再覆盖站点规则）。
// ParentGroupID 为父分组 ID（0 = 根分组）。
type Group struct {
	ID              uint   `gorm:"primaryKey"`
	Name            string `gorm:"size:128;not null;default:''"`
	ParentGroupID   uint   `gorm:"not null;default:0;index"`
	TokenQuotaRules string `gorm:"type:text;not null"` // 组内成员默认预算规则 JSON（沿组树继承）
	// GlobalTokenQuotaRules 组共享预算规则（可空语义）：
	//   - 空串/非法 JSON：未配置；
	//   - "[]"：显式不限；
	//   - 规则 JSON：该组共享预算，按该组及其全部后代子树的用量判定（后代请求同样受限）。
	GlobalTokenQuotaRules string `gorm:"type:text;not null"`
	RPMLimit              int    `gorm:"not null;default:0"` // 成员默认每分钟请求数上限（沿活跃祖先链取非零最小值继承）；0 = 不限
	TPMLimit              int    `gorm:"not null;default:0"` // 成员默认每分钟 token 上限（继承规则同上）；0 = 不限
	MaxParallelRequests   int    `gorm:"not null;default:0"` // 成员默认最大并发请求数（继承规则同上）；0 = 不限
	// AllowedModelIDs 组可分配的允许模型集合（下游 service model ID JSON）；空 = 不额外限制。
	AllowedModelIDs ModelIDList `gorm:"type:text;not null;default:''"`
	// AllowedModelIDsCap 系统管理员设置的允许模型上限（与 AllowedModelIDs 逐层取交集）；空 = 无上限。
	AllowedModelIDsCap ModelIDList `gorm:"type:text;not null;default:''"`
	// MemberTokenQuotaCap 成员预算硬上限规则 JSON；空 = 无上限。
	MemberTokenQuotaCap string `gorm:"type:text;not null;default:''"`
	// SharedTokenQuotaCap 组共享预算硬上限规则 JSON；空 = 无上限。
	SharedTokenQuotaCap string `gorm:"type:text;not null;default:''"`
	// RPMLimitCap / TPMLimitCap / MaxParallelRequestsCap 系统管理员设定的上限；0 = 无上限。
	RPMLimitCap            int            `gorm:"not null;default:0"`
	TPMLimitCap            int            `gorm:"not null;default:0"`
	MaxParallelRequestsCap int            `gorm:"not null;default:0"`
	DeletedAt              gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00"`
	CreatedAt              time.Time      `gorm:"not null"`
	UpdatedAt              time.Time      `gorm:"not null"`
}

// TableName 对齐上游数据接入命名（上游平台 user_groups）。
func (Group) TableName() string { return "user_groups" }

// Setting 全局设置（单行，id=1）。
// 禁止加 gorm.DeletedAt：保留期清理循环依赖物理删（软删会让清理永远扫不到旧行）。
type Setting struct {
	ID                        uint   `gorm:"primaryKey"`
	DefaultTokenQuotaRules    string `gorm:"type:text;not null"`         // 全局默认用户配额规则（M2）
	GlobalTokenQuotaRules     string `gorm:"type:text;not null"`         // 全站/按组全局配额规则（M2）
	QuotaUnit                 string `gorm:"size:8;not null;default:''"` // 全局预算计量单位（token | cost）；空串仅升级后首次启动前未解析
	GlobalQuotaScope          string `gorm:"size:16;not null;default:'site'"`
	GlobalRPMLimit            int    `gorm:"not null;default:0"`            // 全站每分钟请求数上限；0 = 不限
	GlobalTPMLimit            int    `gorm:"not null;default:0"`            // 全站每分钟 token 上限；0 = 不限
	GlobalMaxParallelRequests int    `gorm:"not null;default:0"`            // 全站最大并发请求数；0 = 不限
	UserKeyLimit              int    `gorm:"not null;default:5"`            // 普通用户可创建的密钥数上限；0 = 不限
	PlatformCurrency          string `gorm:"size:3;not null;default:'CNY'"` // 平台结算币种（ISO 4217），全局唯一
	// AgentUARules 是 User-Agent 规范化规则 JSON 文本；空串表示尚未初始化（引擎首次启动写入初始规则），
	// "[]" 表示管理员显式清空规则。
	AgentUARules string `gorm:"type:text;not null;default:''"`
	// AutoServiceModelBackfillV1 是一次性回填标记；内部字段，不进入对外 DTO。
	AutoServiceModelBackfillV1 bool `gorm:"not null;default:false"`
	// 邮件通知通道（SMTP）：由系统管理员在管理后台配置。
	// SMTPPassword 落库为 enc:v1: 密文（未配置主密钥时明文），只写不读回；
	// 读取明文统一走 GetSMTPSettings。
	SMTPHost      string `gorm:"column:smtp_host;size:255;not null;default:''"`
	SMTPPort      int    `gorm:"column:smtp_port;not null;default:0"`
	SMTPUsername  string `gorm:"column:smtp_username;size:255;not null;default:''"`
	SMTPPassword  string `gorm:"column:smtp_password;size:512;not null;default:''"`
	SMTPFrom      string `gorm:"column:smtp_from;size:255;not null;default:''"`
	SMTPSecurity  string `gorm:"column:smtp_security;size:16;not null;default:'starttls'"`
	PublicBaseURL string `gorm:"column:public_base_url;size:255;not null;default:''"`
	// 成本告警（FinOps）：全局开关、燃烧率阈值百分比、突增倍率与最小触发金额（整货币单位）。
	CostAlertEnabled         bool      `gorm:"column:cost_alert_enabled;not null;default:true"`
	CostBurnThresholdPercent int       `gorm:"column:cost_burn_threshold_percent;not null;default:90"`
	CostSpikeMultiplier      float64   `gorm:"column:cost_spike_multiplier;not null;default:2"`
	CostSpikeMinAmount       int64     `gorm:"column:cost_spike_min_amount;not null;default:1"`
	UpdatedAt                time.Time `gorm:"not null"`
}

// SMTPSettings 是解密后的 SMTP 发送配置（明文密码仅在此结构内存在，不进日志与响应）。
type SMTPSettings struct {
	Host          string
	Port          int
	Username      string
	Password      string
	From          string
	Security      string
	PublicBaseURL string
}

// 用户密钥数上限默认值（0 表示不限）。
const DefaultUserKeyLimit = 5

// DefaultPlatformCurrency 平台结算币种默认值（人民币）。
const DefaultPlatformCurrency = "CNY"

// 路由策略的默认值：由 decision 策略的配置默认值使用
// （路由配置存于 ai_model.routing_strategy_args，不再来自 settings 列）。
const (
	DefaultAutoRouterMaxCandidates   = 8
	DefaultAutoRouterMaxChars        = 8000
	DefaultAutoRouterTimeoutMs       = 2000
	DefaultAutoRouterCooldownSeconds = 30
)

// GetSettings 读取全局设置（不存在时以默认值创建；并发首建冲突时回读）。
func (s *Store) GetSettings(ctx context.Context) (*Setting, error) {
	var st Setting
	err := s.db.WithContext(ctx).First(&st, 1).Error
	if err == nil {
		return &st, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("get settings: %w", err)
	}
	st = Setting{
		ID:                       1,
		DefaultTokenQuotaRules:   "[]",
		GlobalTokenQuotaRules:    "[]",
		QuotaUnit:                QuotaUnitToken,
		GlobalQuotaScope:         "site",
		UserKeyLimit:             DefaultUserKeyLimit,
		PlatformCurrency:         DefaultPlatformCurrency,
		SMTPSecurity:             "starttls",
		CostAlertEnabled:         true,
		CostBurnThresholdPercent: 90,
		CostSpikeMultiplier:      2,
		CostSpikeMinAmount:       1,
	}
	if err := s.db.WithContext(ctx).Create(&st).Error; err != nil {
		// 两个请求同时未命中时会并发首建，其中一个撞主键冲突：回读一次即成功。
		var existing Setting
		if rerr := s.db.WithContext(ctx).First(&existing, 1).Error; rerr == nil {
			return &existing, nil
		}
		return nil, fmt.Errorf("create settings: %w", err)
	}
	return &st, nil
}

// GetSMTPSettings 读取 SMTP 发送配置，返回解密后的明文密码（仅内部发送与测试使用）。
// 解密失败时包装错误返回；首次读取会创建默认设置行。
func (s *Store) GetSMTPSettings(ctx context.Context) (*SMTPSettings, error) {
	st, err := s.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	password, err := crypto.Open(st.SMTPPassword)
	if err != nil {
		return nil, fmt.Errorf("open smtp password: %w", err)
	}
	return &SMTPSettings{
		Host:          st.SMTPHost,
		Port:          st.SMTPPort,
		Username:      st.SMTPUsername,
		Password:      password,
		From:          st.SMTPFrom,
		Security:      st.SMTPSecurity,
		PublicBaseURL: st.PublicBaseURL,
	}, nil
}

// UpdateSettings 更新全局设置。
func (s *Store) UpdateSettings(ctx context.Context, fields map[string]any) (*Setting, error) {
	if len(fields) > 0 {
		if err := s.db.WithContext(ctx).Model(&Setting{}).Where("id = ?", 1).Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("update settings: %w", err)
		}
	}
	return s.GetSettings(ctx)
}

// SeedAgentUARules 仅在 agent_ua_rules 为空串（尚未初始化）时写入初始规则；
// 返回是否真的写入（已有值或管理员显式写入 "[]" 时返回 false）。
func (s *Store) SeedAgentUARules(ctx context.Context, raw string) (bool, error) {
	if _, err := s.GetSettings(ctx); err != nil {
		return false, err
	}
	res := s.db.WithContext(ctx).Model(&Setting{}).Where("id = ? AND agent_ua_rules = ?", 1, "").Updates(map[string]any{"agent_ua_rules": raw})
	if res.Error != nil {
		return false, fmt.Errorf("seed agent_ua_rules: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// 分组树写校验的哨兵错误（对外由 HTTP 层映射为英文错误文案）。
var (
	// ErrGroupParentNotFound 父分组不存在或已软删除。
	ErrGroupParentNotFound = errors.New("parent group not found")
	// ErrGroupParentSelf 父分组不能是分组自身。
	ErrGroupParentSelf = errors.New("parent group must not be the group itself")
	// ErrGroupParentDescendant 父分组不能是分组的后代节点（会形成环）。
	ErrGroupParentDescendant = errors.New("parent group must not be a descendant of the group")
	// ErrGroupHasChildren 分组仍有活跃子分组，不能删除。
	ErrGroupHasChildren = errors.New("group has child groups")
)

// CreateGroup 创建分组。TokenQuotaRules 语义：空串 = 未配置（回退全局默认）；"[]" = 显式不限。
// ParentGroupID 非 0 时要求父分组活跃存在，否则返回 ErrGroupParentNotFound。
func (s *Store) CreateGroup(ctx context.Context, g *Group) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if g.ParentGroupID != 0 {
			groups, err := lockActiveGroupsTx(tx)
			if err != nil {
				return err
			}
			if !groupExists(groups, g.ParentGroupID) {
				return ErrGroupParentNotFound
			}
		}
		if err := tx.Create(g).Error; err != nil {
			return fmt.Errorf("create group: %w", err)
		}
		return nil
	})
}

// lockActiveGroupsTx 以当前读锁定全部活跃分组行，串行化会改变父子关系的写操作，
// 避免并发 reparent 成环或「建子组 + 删父组」产生悬空父节点。
// SQLite 无行锁（_txlock=immediate 已串行写事务），保持普通读。
func lockActiveGroupsTx(tx *gorm.DB) ([]Group, error) {
	var groups []Group
	if err := currentRead(tx.Model(&Group{})).Order("id ASC").Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("lock active groups: %w", err)
	}
	return groups, nil
}

// groupExists 判断 ID 是否在给定的活跃分组列表中。
func groupExists(groups []Group, id uint) bool {
	for i := range groups {
		if groups[i].ID == id {
			return true
		}
	}
	return false
}

// validateGroupParentTx 校验 parentID 作为 id 的父分组是否合法：
// 非 0 时父分组必须活跃存在，且不能是 id 自身或其后代。
func validateGroupParentTx(groups []Group, id, parentID uint) error {
	if parentID == 0 {
		return nil
	}
	if parentID == id {
		return ErrGroupParentSelf
	}
	parentOf := make(map[uint]uint, len(groups))
	for i := range groups {
		parentOf[groups[i].ID] = groups[i].ParentGroupID
	}
	if _, ok := parentOf[parentID]; !ok {
		return ErrGroupParentNotFound
	}
	visited := make(map[uint]struct{}, len(groups))
	for cur := parentID; cur != 0; {
		if cur == id {
			return ErrGroupParentDescendant
		}
		if _, seen := visited[cur]; seen {
			break
		}
		visited[cur] = struct{}{}
		next, ok := parentOf[cur]
		if !ok {
			break
		}
		cur = next
	}
	return nil
}

// GetGroup 按 ID 查询分组。
func (s *Store) GetGroup(ctx context.Context, id uint) (*Group, error) {
	var g Group
	if err := s.db.WithContext(ctx).First(&g, id).Error; err != nil {
		return nil, err
	}
	return &g, nil
}

// ListGroups 列出全部分组。
func (s *Store) ListGroups(ctx context.Context) ([]Group, error) {
	var groups []Group
	if err := s.db.WithContext(ctx).Order("id ASC").Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	return groups, nil
}

// UpdateGroup 按字段更新分组。fields["parent_group_id"] 存在时，在同一事务内
// 校验父分组（非自环、非后代、父分组活跃存在）后再更新。
func (s *Store) UpdateGroup(ctx context.Context, id uint, fields map[string]any) (*Group, error) {
	if len(fields) == 0 {
		return s.GetGroup(ctx, id)
	}
	rawParent, hasParent := fields["parent_group_id"]
	if !hasParent {
		if err := s.db.WithContext(ctx).Model(&Group{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("update group: %w", err)
		}
		return s.GetGroup(ctx, id)
	}
	parentID, err := fieldsUint(rawParent, "parent_group_id")
	if err != nil {
		return nil, err
	}
	fields = withNormalizedParent(fields, parentID)
	var updated Group
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		groups, err := lockActiveGroupsTx(tx)
		if err != nil {
			return err
		}
		// 目标分组不存在时不做父校验，交由更新后的回读返回 ErrRecordNotFound。
		if groupExists(groups, id) {
			if err := validateGroupParentTx(groups, id, parentID); err != nil {
				return err
			}
		}
		if err := tx.Model(&Group{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			return fmt.Errorf("update group: %w", err)
		}
		if err := tx.First(&updated, id).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// withNormalizedParent 复制更新字段并把 parent_group_id 归一化为 uint（与校验值一致）。
func withNormalizedParent(fields map[string]any, parentID uint) map[string]any {
	out := make(map[string]any, len(fields))
	for k, v := range fields {
		out[k] = v
	}
	out["parent_group_id"] = parentID
	return out
}

// DeleteGroup 删除分组。存在活跃子分组时在同一事务内返回 ErrGroupHasChildren。
func (s *Store) DeleteGroup(ctx context.Context, id uint) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockActiveGroupsTx(tx); err != nil {
			return err
		}
		var children int64
		if err := tx.Model(&Group{}).Where("parent_group_id = ?", id).Count(&children).Error; err != nil {
			return fmt.Errorf("check group children: %w", err)
		}
		if children > 0 {
			return ErrGroupHasChildren
		}
		// 分组删掉后其部门管理员绑定不再有意义，随事务一并清理。
		if err := tx.Where("group_id = ?", id).Delete(&GroupAdmin{}).Error; err != nil {
			return fmt.Errorf("delete group admins: %w", err)
		}
		if err := tx.Delete(&Group{}, id).Error; err != nil {
			return fmt.Errorf("delete group: %w", err)
		}
		return nil
	})
}
