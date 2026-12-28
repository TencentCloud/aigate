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
)

// ErrNoUsableTarget 表示路由没有可用的候选边。
var ErrNoUsableTarget = errors.New("no usable target")

// AIModelTarget 是 ai_model 的自关联边：router_id（下游模型）到 upstream_id（任意模型）。
// 候选边 (router_id, upstream_id) 在活跃行内唯一；
// 定序统一按 (priority, upstream_id)。
//
// router_id 必须指向 model_type='down' 的行（CreateAIModelTarget 校验）；
// upstream_id 可以是 up 或 down 行（down 行参与递归路由，由数据面解析）。
type AIModelTarget struct {
	ID         uint `gorm:"primaryKey"`
	RouterID   uint `gorm:"not null;uniqueIndex:uk_ai_model_targets,priority:1;index:idx_ai_model_targets_router_id"`
	UpstreamID uint `gorm:"not null;uniqueIndex:uk_ai_model_targets,priority:2;index:idx_ai_model_targets_upstream_id"`
	Priority   int  `gorm:"not null;default:0"`
	// Tier 是该候选边的层级标签（如 simple/complex），由路由匹配阶段按标签分组；
	// 空串表示未标注层级。
	Tier string `gorm:"column:tier;size:64;not null;default:''"`
	// 不带 default 标签：显式 false 必须原样落库（GORM 会跳过带默认值的零值字段）。
	Enabled bool `gorm:"not null"`
	// AutoCreated 标记该边由自动创建/维护流程产生；删除上游时只自动清理此类边。
	// 不带 default 标签：显式 false 必须原样落库。
	AutoCreated bool           `gorm:"not null"`
	DeletedAt   gorm.DeletedAt `gorm:"not null;default:'1970-01-01 00:00:00';zerovalue:1970-01-01 00:00:00;uniqueIndex:uk_ai_model_targets,priority:3"`
	CreatedAt   time.Time      `gorm:"not null"`
	UpdatedAt   time.Time      `gorm:"not null"`
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (AIModelTarget) TableName() string { return "ai_model_targets" }

// CreateAIModelTarget 创建关联边；router_id 必须是 down 行，upstream_id 必须指向存在的
// ai_model 行，候选边 (router_id, upstream_id) 重复时原样返回唯一键冲突
// （调用方经 IsDuplicated 映射 409）。
//
// 存在性校验与插入在**同一事务**内：router 与 upstream 指向的行可能在并发删除，
// 分开查会让插入绕过校验（同 CreateServiceModel 的写法）。
func (s *Store) CreateAIModelTarget(ctx context.Context, t *AIModelTarget) error {
	if t.RouterID == t.UpstreamID {
		return invalidInput("upstream model cannot be the router itself")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureDownRouterExistsTx(tx, t.RouterID); err != nil {
			return err
		}
		if err := ensureUpstreamExistsTx(tx, t.UpstreamID); err != nil {
			return err
		}
		if err := tx.Create(t).Error; err != nil {
			return fmt.Errorf("create ai model target: %w", err)
		}
		return nil
	})
}

// ensureDownRouterExistsTx 校验 router_id 指向一条 down 行（up 行或不存在都拒绝为参数错误）。
func ensureDownRouterExistsTx(tx *gorm.DB, routerID uint) error {
	var n int64
	if err := tx.Model(&AIModel{}).
		Where("id = ? AND model_type = ?", routerID, AIModelKindDown).Count(&n).Error; err != nil {
		return fmt.Errorf("check ai model router: %w", err)
	}
	if n == 0 {
		return invalidInput("router must be a downstream model")
	}
	return nil
}

// ensureUpstreamExistsTx 校验 upstream_id 指向存在的 ai_model 行（up 或 down 均可）。
func ensureUpstreamExistsTx(tx *gorm.DB, upstreamID uint) error {
	var n int64
	if err := tx.Model(&AIModel{}).Where("id = ?", upstreamID).Count(&n).Error; err != nil {
		return fmt.Errorf("check ai model upstream: %w", err)
	}
	if n == 0 {
		return invalidInput("upstream model %d not found", upstreamID)
	}
	return nil
}

// SyncAIModelTargets 把路由（down 行）的活跃候选边对齐为 upstreamIDs 的有序集合：
// priority 取 0 起始下标、enabled=true、tier=""、auto_created=false。
// 派生边按手工边落库（auto_created=false），使上游删除/改名/协议变更保护流程
// 将其视作管理员手工维护的边而快速失败，避免静默丢弃策略规则的目标。
// 已存在同上游的活跃边原地更新（保留行 ID），缺失的新建，集合之外的活跃边软删。
//
// 存在性校验与写入在同一事务内（同 CreateAIModelTarget）；删除候选边直接软删，
// 不调用 DeleteAIModelTarget，避免触发自动下游模型的级联删除。
func (s *Store) SyncAIModelTargets(ctx context.Context, routerID uint, upstreamIDs []uint) error {
	ordered := make([]uint, 0, len(upstreamIDs))
	seen := make(map[uint]bool, len(upstreamIDs))
	for _, upstreamID := range upstreamIDs {
		if upstreamID == 0 {
			return invalidInput("upstream model id cannot be empty")
		}
		if upstreamID == routerID {
			return invalidInput("upstream model cannot be the router itself")
		}
		if seen[upstreamID] {
			continue
		}
		seen[upstreamID] = true
		ordered = append(ordered, upstreamID)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureDownRouterExistsTx(tx, routerID); err != nil {
			return err
		}
		for _, upstreamID := range ordered {
			if err := ensureUpstreamExistsTx(tx, upstreamID); err != nil {
				return err
			}
		}
		var existing []AIModelTarget
		if err := tx.Where("router_id = ?", routerID).Find(&existing).Error; err != nil {
			return fmt.Errorf("list ai model targets: %w", err)
		}
		// 现有活跃边按上游建索引；按新顺序消费后剩下的即集合之外、需软删的行。
		remaining := make(map[uint]*AIModelTarget, len(existing))
		for i := range existing {
			remaining[existing[i].UpstreamID] = &existing[i]
		}
		for priority, upstreamID := range ordered {
			if edge, ok := remaining[upstreamID]; ok {
				delete(remaining, upstreamID)
				if err := tx.Model(&AIModelTarget{}).Where("id = ?", edge.ID).Updates(map[string]any{
					"priority":     priority,
					"enabled":      true,
					"tier":         "",
					"auto_created": false,
				}).Error; err != nil {
					return fmt.Errorf("update ai model target: %w", err)
				}
				continue
			}
			edge := &AIModelTarget{
				RouterID:    routerID,
				UpstreamID:  upstreamID,
				Priority:    priority,
				Enabled:     true,
				AutoCreated: false,
			}
			if err := tx.Create(edge).Error; err != nil {
				return fmt.Errorf("create ai model target: %w", err)
			}
		}
		for _, edge := range remaining {
			if err := tx.Where("id = ?", edge.ID).Delete(&AIModelTarget{}).Error; err != nil {
				return fmt.Errorf("delete ai model target: %w", err)
			}
		}
		return nil
	})
}

// GetAIModelTarget 按 ID 读取关联边。
func (s *Store) GetAIModelTarget(ctx context.Context, id uint) (*AIModelTarget, error) {
	var t AIModelTarget
	if err := s.db.WithContext(ctx).First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// UpdateAIModelTarget 按字段更新关联边；禁止把 upstream_id 改成路由自身。
func (s *Store) UpdateAIModelTarget(
	ctx context.Context,
	id uint,
	fields map[string]any,
) (*AIModelTarget, error) {
	existing, err := s.GetAIModelTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	updates := copyUpdateFields(fields)
	if v, ok := updates["upstream_id"]; ok {
		upstreamID, err := fieldsUint(v, "upstream_id")
		if err != nil {
			return nil, err
		}
		if existing.RouterID == upstreamID {
			return nil, invalidInput("upstream model cannot be the router itself")
		}
		updates["upstream_id"] = upstreamID
	}
	if len(updates) > 0 {
		if err := s.db.WithContext(ctx).Model(&AIModelTarget{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return nil, fmt.Errorf("update ai model target: %w", err)
		}
	}
	return s.GetAIModelTarget(ctx, id)
}

// DeleteAIModelTarget 删除关联边；不存在时返回 gorm.ErrRecordNotFound。
// 删除成功后若 router 是自动创建的下游模型且候选边归零，在同一事务内级联删除该下游模型。
// 返回被级联删除的自动下游模型 ID（未被删除时为 0）。
func (s *Store) DeleteAIModelTarget(ctx context.Context, id uint) (deletedServiceModelID uint, err error) {
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var edge AIModelTarget
		if err := tx.First(&edge, id).Error; err != nil {
			return err
		}
		res := tx.Where("id = ?", id).Delete(&AIModelTarget{})
		if res.Error != nil {
			return fmt.Errorf("delete ai model target: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		ids, err := deleteEmptyAutoServiceModelTx(tx, []uint{edge.RouterID})
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			deletedServiceModelID = ids[0]
		}
		return nil
	})
	return deletedServiceModelID, err
}

// ListAIModelTargets 列出某路由（down 行）的全部关联边，按 (priority, upstream_id) 排序。
func (s *Store) ListAIModelTargets(ctx context.Context, routerID uint) ([]AIModelTarget, error) {
	var rows []AIModelTarget
	if err := s.db.WithContext(ctx).Where("router_id = ?", routerID).
		Order("priority ASC, upstream_id ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list ai model targets: %w", err)
	}
	return rows, nil
}

// ServiceModelProtocols 批量返回每个下游服务模型（down 行）可见叶子上游的协议名集合
// （展开多协议候选并去重，键为下游模型 ID，值为协议名）。
//
// 候选边可能指向另一条服务模型（down 行）：沿边逐层下钻直到 up 行，用叶子协议族决定
// mode 与预览入口种类；环上的行只访问一次。没有叶子候选的下游模型不出现在结果中
// （调用方按 chat 兜底）。
// 软删过滤：手写 JOIN 不经过 GORM 的 deleted_at 注入，ON 子句里排除已软删的上游行。
func (s *Store) ServiceModelProtocols(ctx context.Context, serviceModelIDs []uint) (map[uint][]string, error) {
	out := make(map[uint][]string, len(serviceModelIDs))
	if len(serviceModelIDs) == 0 {
		return out, nil
	}
	type row struct {
		RouterID     uint
		UpstreamID   uint
		ModelType    AIModelKind
		ProtocolType ProtocolList
	}
	adj := make(map[uint][]row)
	expanded := make(map[uint]bool)
	frontier := make([]uint, 0, len(serviceModelIDs))
	for _, id := range serviceModelIDs {
		if !expanded[id] {
			frontier = append(frontier, id)
		}
	}
	for len(frontier) > 0 {
		for _, id := range frontier {
			expanded[id] = true
		}
		var rows []row
		if err := s.db.WithContext(ctx).
			Model(&AIModelTarget{}).
			Joins("JOIN ai_model ON ai_model.id = ai_model_targets.upstream_id AND ai_model.deleted_at = '1970-01-01 00:00:00'").
			Where("ai_model_targets.router_id IN ?", frontier).
			Select("ai_model_targets.router_id, ai_model.id AS upstream_id, ai_model.model_type, ai_model.protocol_type").
			Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("list service model protocols: %w", err)
		}
		next := make([]uint, 0)
		for _, r := range rows {
			adj[r.RouterID] = append(adj[r.RouterID], r)
			if r.ModelType == AIModelKindDown && !expanded[r.UpstreamID] {
				next = append(next, r.UpstreamID)
			}
		}
		// dedupe next to avoid querying the same downstream twice
		if len(next) > 1 {
			uniq := next[:0]
			seen := make(map[uint]bool, len(next))
			for _, id := range next {
				if !seen[id] {
					seen[id] = true
					uniq = append(uniq, id)
				}
			}
			next = uniq
		}
		frontier = next
	}
	memo := make(map[uint][]string)
	visiting := make(map[uint]bool)
	var collect func(uint) []string
	collect = func(id uint) []string {
		if cached, ok := memo[id]; ok {
			return cached
		}
		if visiting[id] {
			return nil
		}
		visiting[id] = true
		seen := make(map[string]bool)
		var result []string
		add := func(protocols []string) {
			for _, p := range protocols {
				if p == "" || seen[p] {
					continue
				}
				seen[p] = true
				result = append(result, p)
			}
		}
		for _, r := range adj[id] {
			switch r.ModelType {
			case AIModelKindUp:
				add(r.ProtocolType)
			case AIModelKindDown:
				add(collect(r.UpstreamID))
			}
		}
		delete(visiting, id)
		memo[id] = result
		return result
	}
	for _, id := range serviceModelIDs {
		if protocols := collect(id); len(protocols) > 0 {
			out[id] = protocols
		}
	}
	return out, nil
}

// matchTargetsSelect 是 MatchTargets 的候选字段投影：
// down 行的 protocol_type 为空串，不能让候选 Protocols 变空；用 CASE 只在 up 行取协议值。
const matchTargetsSelect = "ai_model_targets.priority AS priority," +
	" ai_model_targets.tier AS tier," +
	" ai_model.id AS provider_model_id," +
	" CASE WHEN ai_model.model_type = 'down' THEN ai_model.id ELSE 0 END AS downstream_id," +
	" ai_model.model_id AS model_id," +
	" ai_model.model_name AS model_name, ai_model.provider AS provider," +
	" CASE WHEN ai_model.model_type = 'up' THEN ai_model.protocol_type ELSE '' END AS protocol_type," +
	" CASE WHEN ai_model.model_type = 'down' THEN 1 ELSE 0 END AS is_downstream," +
	" ai_model.currency AS currency, ai_model.context_window AS context_window," +
	" ai_model.rpm_limit AS rpm_limit, ai_model.tpm_limit AS tpm_limit"

// MatchTargets 返回某路由的全部可用候选边（ai_model_targets.enabled 与上游行
// enabled 都为真，且上游未软删），按 (priority, upstream_id) 排序；
// 没有可用候选边时返回 ErrNoUsableTarget。
//
// 候选可指向 down 行（递归路由，由数据面解析，见 IsDownstream/DownstreamID）。
func (s *Store) MatchTargets(ctx context.Context, routerID uint) ([]Candidate, error) {
	var out []Candidate
	err := s.db.WithContext(ctx).Model(&AIModelTarget{}).
		Joins("JOIN ai_model ON ai_model.id = ai_model_targets.upstream_id").
		Where("ai_model_targets.router_id = ?", routerID).
		Where("ai_model_targets.enabled = ? AND ai_model.enabled = ?", true, true).
		Where("ai_model.deleted_at = ?", "1970-01-01 00:00:00").
		Select(matchTargetsSelect).
		Order("ai_model_targets.priority ASC, ai_model_targets.upstream_id ASC").
		Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("match ai model targets: %w", err)
	}
	if len(out) == 0 {
		return nil, ErrNoUsableTarget
	}
	return out, nil
}
