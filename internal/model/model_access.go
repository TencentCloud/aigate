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
)

// ResolveAllowedModelIDs 计算允许模型集合的有效值：各层顺序无关，所有非空层取交集。
// 所有层均为空表示不限制，返回 (nil, false)；只要存在非空层即返回受限集合（可能为空）与 true。
func ResolveAllowedModelIDs(layers ...ModelIDList) (map[uint]struct{}, bool) {
	var allowed map[uint]struct{}
	for _, layer := range layers {
		if len(layer) == 0 {
			continue
		}
		next := make(map[uint]struct{}, len(layer))
		for _, id := range layer {
			if allowed != nil {
				if _, ok := allowed[id]; !ok {
					continue
				}
			}
			next[id] = struct{}{}
		}
		allowed = next
	}
	if allowed == nil {
		return nil, false
	}
	return allowed, true
}

// GroupAllowedModelIDs 计算目标分组的有效允许模型集合：沿活跃祖先链从根到叶，
// 把每组的系统上限 AllowedModelIDsCap 与分配列表 AllowedModelIDs 作为非空层取交集。
// 目标分组缺失或已软删除时，所有层为空，视为不受限。
func (t *GroupTree) GroupAllowedModelIDs(groupID uint) (map[uint]struct{}, bool) {
	chain := t.ChainFromRoot(groupID)
	layers := make([]ModelIDList, 0, len(chain)*2)
	for i := range chain {
		layers = append(layers, chain[i].AllowedModelIDsCap, chain[i].AllowedModelIDs)
	}
	return ResolveAllowedModelIDs(layers...)
}

// EffectiveAllowedModelIDs 计算成员的有效允许模型集合：成员 allowed_model_ids 与
// 所在分组的有效集合取交集。两侧都未配置时返回 (nil, false)；成员不存在返回 error。
func (s *Store) EffectiveAllowedModelIDs(ctx context.Context, ownerID, groupID uint) (map[uint]struct{}, bool, error) {
	user, err := s.GetUserByID(ctx, ownerID)
	if err != nil {
		return nil, false, fmt.Errorf("get user %d: %w", ownerID, err)
	}
	tree, err := s.LoadGroupTree(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("load group tree: %w", err)
	}
	groupSet, groupRestricted := tree.GroupAllowedModelIDs(groupID)
	if len(user.AllowedModelIDs) == 0 {
		return groupSet, groupRestricted, nil
	}
	userSet := make(map[uint]struct{}, len(user.AllowedModelIDs))
	for _, id := range user.AllowedModelIDs {
		userSet[id] = struct{}{}
	}
	if !groupRestricted {
		return userSet, true, nil
	}
	out := make(map[uint]struct{}, len(groupSet))
	for id := range groupSet {
		if _, ok := userSet[id]; ok {
			out[id] = struct{}{}
		}
	}
	return out, true, nil
}

// ValidateDownstreamModelIDs 校验模型 ID 列表：所有 >0 的 ID 必须是活跃的下游服务模型
// （ai_model 中 model_type=down 的行）；0 表示通配，跳过校验。
// 不存在时返回稳定错误 "model %d not found"。
func (s *Store) ValidateDownstreamModelIDs(ctx context.Context, ids []uint) error {
	positive := make([]uint, 0, len(ids))
	seen := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		positive = append(positive, id)
	}
	if len(positive) == 0 {
		return nil
	}
	var rows []uint
	if err := s.db.WithContext(ctx).Model(&AIModel{}).
		Where("id IN ? AND model_type = ?", positive, AIModelKindDown).
		Pluck("id", &rows).Error; err != nil {
		return fmt.Errorf("validate downstream model ids: %w", err)
	}
	found := make(map[uint]struct{}, len(rows))
	for _, id := range rows {
		found[id] = struct{}{}
	}
	for _, id := range positive {
		if _, ok := found[id]; !ok {
			return fmt.Errorf("model %d not found", id)
		}
	}
	return nil
}
