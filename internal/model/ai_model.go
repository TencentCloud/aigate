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
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// AIModelKind 是 ai_model 行的种类：上游模型（up）或下游对外模型服务（down）。
//
// 与协议列 protocol_type 无关系：协议列在 up 行是协议集合，在 down 行为空集合
// （落库为空串，递归解析靠 protocol_type == "" 判定 down 节点）。
type AIModelKind string

const (
	// AIModelKindUp 上游模型：可直接作为转发目标，protocol_type 非空。
	AIModelKindUp AIModelKind = "up"
	// AIModelKindDown 下游模型服务：持有 name_key 与路由策略，协议集合为空。
	AIModelKindDown AIModelKind = "down"
)

// 路由决策频率（ai_model.classification_frequency）的取值枚举。
const (
	// ClassificationFrequencyEveryRequest 每次请求都重新做路由分类（默认）。
	ClassificationFrequencyEveryRequest = "every_request"
	// ClassificationFrequencyPerMessage 每条新的用户消息重新做路由分类。
	ClassificationFrequencyPerMessage = "per_message"
	// ClassificationFrequencyPerSession 每个会话只做一次路由分类。
	ClassificationFrequencyPerSession = "per_session"
)

// AIModel 单表实体：上游模型与下游模型服务共用一张 ai_model 表，model_type 区分种类。
// 一行要么 up 要么 down（互斥）。
//
// 上游专属列（provider/model_id/model_name/url/credential_id/protocol_type/billing_mode/
// custom_http_headers/quota_day/rpm_limit/tpm_limit/currency/enable_peak_pricing/
// use_upstream_cost/compat_options）在 down 行为零值；下游专属列（name/name_key/
// display_name/description/routing_strategy/routing_strategy_args/auto_key）在 up 行为零值。
type AIModel struct {
	// 公共列。
	ID        uint        `gorm:"primaryKey"`
	ModelType AIModelKind `gorm:"size:8;not null;default:'';index"`
	// Enabled：不带 default 标签，显式 false 必须原样落库（GORM 会跳过带默认值的零值字段）。
	// 上游模型原来的默认值是 true，由写入路径显式赋值。
	Enabled bool `gorm:"not null"`
	// 能力声明（两类都可能有，仅供 /v1/models 展示，不参与任何网关判定）。
	ContextWindow   int    `gorm:"not null;default:0"`
	MaxOutputTokens int    `gorm:"not null;default:0"`
	SupportsImage   bool   `gorm:"not null;default:false"`
	EffortLevels    string `gorm:"size:128;not null;default:''"`

	// 上游专属列。
	Provider  string `gorm:"size:64;not null;default:''"`
	ModelID   string `gorm:"size:191;not null;default:''"` // 透传给上游的原始模型 ID
	ModelName string `gorm:"size:191;not null;default:''"`
	URL       string `gorm:"size:512;not null;default:''"`
	// CredentialID 上游凭据引用；>0 时转发用凭据的首条 header 密钥实时解析。
	// 模型行**不保存**任何密钥：双通道（模型 api_key / 绑定 api_key）已随 BYOK 一并删除。
	CredentialID uint `gorm:"not null;default:0;index"`
	// Protocols 是协议集合列（原 model_type），以 JSON 字符串数组落库到 protocol_type。
	//
	// 刻意不带 gorm default 标签：GORM 在 INSERT 时会用 default 标签替换零值字段，
	// down 行的空集合会被写成默认协议，递归解析就再也分不出 down 节点。
	// 所以零值必须原样落库；up 行的默认协议集合由写入路径负责
	// （sql/init.sql 的列不设默认值）。
	// down 行的协议集合恒为空、up 行非空——这是递归解析的判定依据。
	Protocols   ProtocolList `gorm:"column:protocol_type;type:text;not null"`
	BillingMode string       `gorm:"size:32;not null;default:'per_token'"`
	// CustomHTTPHeaders 是 JSON 对象字符串。
	CustomHTTPHeaders string `gorm:"type:text;not null"`
	QuotaDay          int    `gorm:"not null;default:-1"`
	// RPMLimit / TPMLimit 上游模型每分钟请求数 / token 上限；0 = 不限。
	RPMLimit int `gorm:"not null;default:0"`
	TPMLimit int `gorm:"not null;default:0"`
	// Currency 模型计价币种（ISO 4217 三位大写）；空串表示未配置，不参与金额记账。
	Currency string `gorm:"size:3;not null;default:''"`
	// EnablePeakPricing 是否启用峰谷定价；关闭时仅使用基础价与 period='' 的通配费率行。
	EnablePeakPricing bool `gorm:"not null;default:false"`
	// UseUpstreamCost 是否优先采信上游自报的 usage.cost（>0 时直接采信，不再自算）。
	UseUpstreamCost bool `gorm:"not null;default:true"`
	// CompatOptions 模型级兼容选项（JSON 对象字符串，见 compat.go）；空串或 "{}" 表示未配置。
	CompatOptions string `gorm:"type:text;not null"`

	// 下游专属列。
	// Name 只作展示；NameKey 由 Name 归一化生成，是数据面唯一匹配键与唯一性口径。
	//
	// NameKey 的唯一性由库级生成列 active_name_key + 唯一索引 uk_ai_model_active_name_key 兜底：
	// 只有活跃的 down 行（model_type='down' 且未软删）取 name_key，up 行与软删行取 NULL，
	// 因此 up 行的空串不会互相冲突，软删后同名行也能重建。
	// Store.checkNameKeyUniqueTx 仍在写入前做友好校验，并发竞争最终由该唯一索引裁决。
	Name        string `gorm:"size:191;not null;default:''"`
	NameKey     string `gorm:"size:191;not null;default:''"`
	DisplayName string `gorm:"size:191;not null;default:''"`
	Description string `gorm:"size:512;not null;default:''"`
	// Aliases 是下游模型的全局别名列表（JSON 字符串数组，空串或 "[]" 表示未配置）。
	// 与 NameKey 共用同一归一化口径与命名空间；up 行为零值。
	Aliases string `gorm:"type:text;not null;default:''"`
	// RoutingStrategy 是策略名，RoutingStrategyArgs 是策略私有配置 JSON。
	RoutingStrategy     string `gorm:"size:32;not null;default:''"`
	RoutingStrategyArgs string `gorm:"type:text;not null"`
	// ClassificationFrequency 是路由决策频率（每次请求 / 每条新的用户消息 / 每个会话一次）。
	ClassificationFrequency string `gorm:"column:classification_frequency;size:16;not null;default:'every_request'"`
	// AutoKey 是自动维护的路由实例归属键（sha256(provider+"\x00"+model_id) 的十六进制）；
	// 手工创建的路由实例为 NULL。唯一索引允许多个 NULL。
	AutoKey *string `gorm:"size:64;uniqueIndex:uk_ai_model_auto_key,priority:1"`

	DeletedAt gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_ai_model_auto_key,priority:2"`
	CreatedAt time.Time      `gorm:"not null"`
	UpdatedAt time.Time      `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
//
// 不能依赖 GORM 默认复数化：显式声明把这条契约钉在类型上（改类型名不会静默改表名）。
func (AIModel) TableName() string { return "ai_model" }

// activeNameKeyIndex 是活跃下游服务模型 name_key 的唯一索引名（MySQL 与 SQLite 同名）。
const activeNameKeyIndex = "uk_ai_model_active_name_key"

// ensureActiveNameKeyConstraint 为 SQLite 补齐 ai_model.active_name_key 生成列及其唯一索引。
//
// MySQL 生产不跑 AutoMigrate，等价结构写在 sql/init.sql 与升级脚本里；SQLite 本地开发库
// 在这里补齐，保证测试与生产同口径。生成列只对活跃 down 行取 name_key，其余为 NULL 不参与
// 唯一冲突，所以 up 行的空 name_key 与软删行都不会阻塞同名重建。
func ensureActiveNameKeyConstraint(db *gorm.DB) error {
	if db.Dialector.Name() != "sqlite" {
		return nil
	}
	var n int64
	if err := db.Raw(
		"SELECT count(*) FROM pragma_table_xinfo('ai_model') WHERE name = 'active_name_key'",
	).Scan(&n).Error; err != nil {
		return fmt.Errorf("check ai_model.active_name_key: %w", err)
	}
	if n == 0 {
		if err := db.Exec(
			"ALTER TABLE `ai_model` ADD COLUMN `active_name_key` TEXT GENERATED ALWAYS AS (" +
				"CASE WHEN `model_type` = 'down' AND datetime(`deleted_at`) = '1970-01-01 00:00:00' " +
				"THEN `name_key` ELSE NULL END) VIRTUAL",
		).Error; err != nil {
			return fmt.Errorf("add ai_model.active_name_key: %w", err)
		}
	}
	if err := db.Exec(
		"CREATE UNIQUE INDEX IF NOT EXISTS `" + activeNameKeyIndex + "` ON `ai_model` (`active_name_key`)",
	).Error; err != nil {
		return fmt.Errorf("create %s (resolve duplicate active down ai_model.name_key rows first): %w",
			activeNameKeyIndex, err)
	}
	return nil
}

// defaultUpstreamProtocols 补齐 up 行的协议默认集合：空集合按 [openai-completions] 落库
// （协议集合在 up 行必须非空）。
func defaultUpstreamProtocols(protocols ProtocolList) ProtocolList {
	if len(protocols) == 0 {
		return ProtocolList{ModelTypeOpenAI}
	}
	return protocols
}

// BeforeCreate 是 GORM 入库前的兜底：up 行的 protocol_type 为空串时补默认协议。
//
// down 行不动——协议集合在 down 行恒为空，是递归解析判定 down 节点的依据。
// 协议列刻意不带 gorm default 标签（见 Protocols 注释），所以补齐只能在写入路径做；
// 这里再兜一层，覆盖直接 tx.Create(&AIModel{ModelType: up}) 的写入路径（如组创建/变体）。
func (m *AIModel) BeforeCreate(*gorm.DB) error {
	if m.ModelType == AIModelKindUp {
		normalized, err := NormalizeProtocols(defaultUpstreamProtocols(m.Protocols))
		if err != nil {
			return err
		}
		m.Protocols = normalized
	}
	return nil
}

// IsUp 报告该行是否为上游模型。
func (m AIModel) IsUp() bool { return m.ModelType == AIModelKindUp }

// IsDown 报告该行是否为下游模型服务。
func (m AIModel) IsDown() bool { return m.ModelType == AIModelKindDown }

// ValidAIModelKind 报告 model_type 是否为合法种类（up / down）。
func ValidAIModelKind(k AIModelKind) bool {
	return k == AIModelKindUp || k == AIModelKindDown
}

// GetCustomHTTPHeaders 解析自定义请求头配置。
func (m AIModel) GetCustomHTTPHeaders() map[string]string {
	s := strings.TrimSpace(m.CustomHTTPHeaders)
	if s == "" {
		return nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(s), &out); err != nil || len(out) == 0 {
		return nil
	}
	return out
}
