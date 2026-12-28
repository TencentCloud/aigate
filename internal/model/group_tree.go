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
	"sync"
	"time"
)

// GroupLimits 组树上某个分组的有效限额：沿活跃祖先链（含自身）各维度取非零最小值，
// 0 表示未限制。
type GroupLimits struct {
	RPM         int
	TPM         int
	MaxParallel int
}

// GroupTree 分组树的只读内存快照，供配额与限流共用树解析（避免两边各写一套）。
// 由 NewGroupTree 或 Store.LoadGroupTree 构造；构造后不可变，可并发读取。
type GroupTree struct {
	groups   map[uint]Group
	children map[uint][]uint
}

// NewGroupTree 用全部分组行（允许包含已软删除行）构建内存树。
// 悬空父节点的分组不会被挂到任何父节点下，但其自身仍可作为子树根。
func NewGroupTree(groups []Group) *GroupTree {
	tree := &GroupTree{
		groups:   make(map[uint]Group, len(groups)),
		children: make(map[uint][]uint, len(groups)),
	}
	for i := range groups {
		tree.groups[groups[i].ID] = groups[i]
	}
	for i := range groups {
		g := &groups[i]
		if g.ParentGroupID == 0 {
			continue
		}
		if _, ok := tree.groups[g.ParentGroupID]; !ok {
			continue
		}
		tree.children[g.ParentGroupID] = append(tree.children[g.ParentGroupID], g.ID)
	}
	return tree
}

// groupDeleted 判断分组是否为软删除状态。
// 本仓库 deleted_at 列 NOT NULL 且活跃值为哨兵 '1970-01-01 00:00:00'，
// 因此从库里扫描出的活跃行 DeletedAt.Valid 同样为 true，必须按哨兵时间判断。
func groupDeleted(g *Group) bool {
	if !g.DeletedAt.Valid || g.DeletedAt.Time.IsZero() {
		return false
	}
	t := g.DeletedAt.Time
	sentinel := t.Year() == 1970 && t.Month() == time.January && t.Day() == 1 &&
		t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0
	return !sentinel
}

// ChainFromRoot 返回从根到目标分组的活跃祖先链（含自身）。
// 目标缺失或已软删除返回 nil；父节点缺失或已软删除时在断点处截断（只保留断点以下的部分）；
// 遇到环路用 visited 集合截断，绝不陷入死循环。
func (t *GroupTree) ChainFromRoot(groupID uint) []Group {
	g, ok := t.groups[groupID]
	if !ok || groupDeleted(&g) {
		return nil
	}
	chain := []Group{g}
	visited := map[uint]struct{}{groupID: {}}
	cur := g
	for {
		parentID := cur.ParentGroupID
		if parentID == 0 {
			break
		}
		if _, seen := visited[parentID]; seen {
			break
		}
		parent, ok := t.groups[parentID]
		if !ok || groupDeleted(&parent) {
			break
		}
		visited[parentID] = struct{}{}
		chain = append(chain, parent)
		cur = parent
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// SubtreeIDs 返回目标分组自身及其全部后代分组 ID（包含已软删除后代，升序）。
// 目标不存在返回 nil；遇到环路用 visited 集合截断。
func (t *GroupTree) SubtreeIDs(groupID uint) []uint {
	if _, ok := t.groups[groupID]; !ok {
		return nil
	}
	ids := []uint{groupID}
	visited := map[uint]struct{}{groupID: {}}
	for i := 0; i < len(ids); i++ {
		for _, childID := range t.children[ids[i]] {
			if _, seen := visited[childID]; seen {
				continue
			}
			visited[childID] = struct{}{}
			ids = append(ids, childID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// EffectiveLimits 返回目标分组沿活跃祖先链（含自身）各维度的非零最小值：
// 同时纳入分配值（RPMLimit/TPMLimit/MaxParallelRequests）与系统上限
// （RPMLimitCap/TPMLimitCap/MaxParallelRequestsCap），上限为 0 表示不限制。
// 维度全为 0 时返回 0（不限）；目标缺失或已删除时返回全 0。
func (t *GroupTree) EffectiveLimits(groupID uint) GroupLimits {
	var out GroupLimits
	for _, g := range t.ChainFromRoot(groupID) {
		out.RPM = minNonZero(out.RPM, g.RPMLimit)
		out.RPM = minNonZero(out.RPM, g.RPMLimitCap)
		out.TPM = minNonZero(out.TPM, g.TPMLimit)
		out.TPM = minNonZero(out.TPM, g.TPMLimitCap)
		out.MaxParallel = minNonZero(out.MaxParallel, g.MaxParallelRequests)
		out.MaxParallel = minNonZero(out.MaxParallel, g.MaxParallelRequestsCap)
	}
	return out
}

// HasActiveChildren 判断目标分组是否存在活跃的直接子分组。
func (t *GroupTree) HasActiveChildren(groupID uint) bool {
	for _, childID := range t.children[groupID] {
		if child, ok := t.groups[childID]; ok && !groupDeleted(&child) {
			return true
		}
	}
	return false
}

// minNonZero 返回 a、b 中较小的非零值；两者都为 0 时返回 0。
func minNonZero(a, b int) int {
	if a <= 0 {
		if b <= 0 {
			return 0
		}
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}

// groupTreeCacheKey 是请求上下文里组树缓存的私有键。
type groupTreeCacheKey struct{}

// groupTreeCache 按 *Store 共享懒加载结果，使同一请求内的配额与限流校验只查询一次组表。
type groupTreeCache struct {
	mu      sync.Mutex
	entries map[*Store]*groupTreeEntry
}

// groupTreeEntry 是一次懒加载的槽位，once 保证并发首读只查询一次。
type groupTreeEntry struct {
	once sync.Once
	tree *GroupTree
	err  error
}

// WithGroupTreeCache 返回挂载了组树懒加载缓存的上下文；缓存按 *Store 隔离共享。
// 不带该上下文的 LoadGroupTree 直接查库。
func WithGroupTreeCache(ctx context.Context, s *Store) context.Context {
	if s == nil {
		return ctx
	}
	cache, _ := ctx.Value(groupTreeCacheKey{}).(*groupTreeCache)
	if cache == nil {
		cache = &groupTreeCache{entries: make(map[*Store]*groupTreeEntry)}
		ctx = context.WithValue(ctx, groupTreeCacheKey{}, cache)
	}
	cache.mu.Lock()
	if _, ok := cache.entries[s]; !ok {
		cache.entries[s] = &groupTreeEntry{}
	}
	cache.mu.Unlock()
	return ctx
}

// LoadGroupTree 读取全部用户分组（含已软删除行，Unscoped）并构建内存树。
// 上下文带 WithGroupTreeCache 时命中缓存、不重复查库。
func (s *Store) LoadGroupTree(ctx context.Context) (*GroupTree, error) {
	if entry := groupTreeCacheEntry(ctx, s); entry != nil {
		entry.once.Do(func() { entry.tree, entry.err = s.loadGroupTree(ctx) })
		return entry.tree, entry.err
	}
	return s.loadGroupTree(ctx)
}

// groupTreeCacheEntry 取出当前上下文中该 Store 的缓存槽位，无缓存返回 nil。
func groupTreeCacheEntry(ctx context.Context, s *Store) *groupTreeEntry {
	cache, _ := ctx.Value(groupTreeCacheKey{}).(*groupTreeCache)
	if cache == nil {
		return nil
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.entries[s]
}

// loadGroupTree 实际查库构造组树。
func (s *Store) loadGroupTree(ctx context.Context) (*GroupTree, error) {
	var groups []Group
	if err := s.db.WithContext(ctx).Unscoped().Order("id ASC").Find(&groups).Error; err != nil {
		return nil, fmt.Errorf("load group tree: %w", err)
	}
	return NewGroupTree(groups), nil
}
