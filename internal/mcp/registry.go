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

// 服务器注册表：从数据层加载启用服务器，构建只读快照与按名/前缀索引。

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"

	"aigate/internal/model"
)

// Server 是 MCPServer 的运行时视图：JSON 字段已解码，调用方只读、不得修改。
type Server struct {
	ID             uint
	Name           string
	Alias          string
	Prefix         string
	Transport      string
	URL            string
	AuthMode       string
	CredentialID   uint
	CustomHeaders  map[string]string
	ToolAllowlist  []string
	ToolDenylist   []string
	TimeoutSeconds int
}

// Registry 持有进程内服务器快照；Reload 整体替换快照，读路径由 RWMutex 保护。
type Registry struct {
	reloadMu sync.Mutex // 串行化重载，避免较早读取的旧快照覆盖并发写入后的新快照
	mu       sync.RWMutex
	byID     map[uint]*Server
	byName   map[string]*Server // Name 与 Alias 都进索引
	byPrefix map[string]*Server
	version  uint64 // 每次 reload 递增，用于失效工具目录缓存
}

// NewRegistry 返回一个空注册表。
func NewRegistry() *Registry {
	return &Registry{
		byID:     make(map[uint]*Server),
		byName:   make(map[string]*Server),
		byPrefix: make(map[string]*Server),
	}
}

// Reload 从数据层加载启用服务器并原子替换快照；单次失败不影响旧快照。
func (r *Registry) Reload(ctx context.Context, store *model.Store) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	snap, err := loadRegistrySnapshot(ctx, store)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.byID, r.byName, r.byPrefix = snap.byID, snap.byName, snap.byPrefix
	r.version++
	r.mu.Unlock()
	return nil
}

// Refresh 从数据层重新加载启用服务器；内容与当前快照一致时不重建、不递增版本。
// 返回快照是否发生了替换，供周期刷新决定是否失效工具目录缓存。
func (r *Registry) Refresh(ctx context.Context, store *model.Store) (bool, error) {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	snap, err := loadRegistrySnapshot(ctx, store)
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if reflect.DeepEqual(r.byID, snap.byID) {
		return false, nil
	}
	r.byID, r.byName, r.byPrefix = snap.byID, snap.byName, snap.byPrefix
	r.version++
	return true, nil
}

// registrySnapshot 是一次加载得到的按 id/name/prefix 索引的服务器快照。
type registrySnapshot struct {
	byID     map[uint]*Server
	byName   map[string]*Server
	byPrefix map[string]*Server
}

// loadRegistrySnapshot 从数据层加载启用服务器并建索引。
func loadRegistrySnapshot(ctx context.Context, store *model.Store) (*registrySnapshot, error) {
	rows, err := store.ListMCPServers(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("load enabled mcp servers: %w", err)
	}
	snap := &registrySnapshot{
		byID:     make(map[uint]*Server, len(rows)),
		byName:   make(map[string]*Server, len(rows)*2),
		byPrefix: make(map[string]*Server, len(rows)),
	}
	for i := range rows {
		srv, err := serverFromModel(&rows[i])
		if err != nil {
			slog.Error("跳过无法解码的 MCP 服务器", "id", rows[i].ID, "name", rows[i].Name, "error", err)
			continue
		}
		// 前缀由写库时分配且带唯一索引；历史数据或并发写入造成重名时，后加载者跳过且不覆盖。
		if srv.Prefix == "" {
			slog.Error("跳过前缀为空的 MCP 服务器", "id", srv.ID, "name", srv.Name)
			continue
		}
		if existing, ok := snap.byPrefix[srv.Prefix]; ok {
			slog.Error("MCP 服务器前缀冲突，跳过后来者", "prefix", srv.Prefix,
				"name", srv.Name, "id", srv.ID, "existing_id", existing.ID)
			continue
		}
		if existing, ok := snap.byName[srv.Name]; ok {
			slog.Error("MCP 服务器名称冲突，跳过后来者", "name", srv.Name,
				"id", srv.ID, "existing_id", existing.ID)
			continue
		}
		if srv.Alias != "" {
			if existing, ok := snap.byName[srv.Alias]; ok {
				slog.Error("MCP 服务器别名冲突，跳过后来者", "alias", srv.Alias,
					"name", srv.Name, "id", srv.ID, "existing_id", existing.ID)
				continue
			}
		}
		snap.byID[srv.ID] = srv
		snap.byName[srv.Name] = srv
		if srv.Alias != "" {
			snap.byName[srv.Alias] = srv
		}
		snap.byPrefix[srv.Prefix] = srv
	}
	return snap, nil
}

// serverFromModel 把 GORM 实体解码成运行时视图；坏 JSON 绝不退化成「不过滤」。
func serverFromModel(row *model.MCPServer) (*Server, error) {
	srv := &Server{
		ID:             row.ID,
		Name:           row.Name,
		Alias:          row.Alias,
		Prefix:         row.Prefix,
		Transport:      row.Transport,
		URL:            row.URL,
		AuthMode:       row.AuthMode,
		CredentialID:   row.CredentialID,
		TimeoutSeconds: row.TimeoutSeconds,
	}
	var err error
	if srv.CustomHeaders, err = decodeJSONStringMap(row.CustomHeaders); err != nil {
		return nil, fmt.Errorf("decode custom headers: %w", err)
	}
	if srv.ToolAllowlist, err = decodeJSONStringSlice(row.ToolAllowlist); err != nil {
		return nil, fmt.Errorf("decode tool allowlist: %w", err)
	}
	if srv.ToolDenylist, err = decodeJSONStringSlice(row.ToolDenylist); err != nil {
		return nil, fmt.Errorf("decode tool denylist: %w", err)
	}
	return srv, nil
}

// decodeJSONStringMap 解码自定义头；空串与 null 视为空对象。
func decodeJSONStringMap(raw string) (map[string]string, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]string{}, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

// decodeJSONStringSlice 解码工具白/黑名单；空串视为未配置（不启用该层过滤）。
func decodeJSONStringSlice(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ByID 按服务器 ID 查找，未命中返回 nil。
func (r *Registry) ByID(id uint) *Server {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byID[id]
}

// ByName 按 Name 或 Alias 查找，未命中返回 nil。
func (r *Registry) ByName(name string) *Server {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byName[name]
}

// ByPrefix 按工具名 Prefix 查找，未命中返回 nil。
func (r *Registry) ByPrefix(prefix string) *Server {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byPrefix[prefix]
}

// Prefixes 返回已知前缀，按长度降序（同长度按字典序），供最长前缀匹配使用。
func (r *Registry) Prefixes() []string {
	r.mu.RLock()
	prefixes := make([]string, 0, len(r.byPrefix))
	for prefix := range r.byPrefix {
		prefixes = append(prefixes, prefix)
	}
	r.mu.RUnlock()
	sort.Slice(prefixes, func(i, j int) bool {
		if len(prefixes[i]) != len(prefixes[j]) {
			return len(prefixes[i]) > len(prefixes[j])
		}
		return prefixes[i] < prefixes[j]
	})
	return prefixes
}

// Version 返回快照版本号；每次成功 Reload 递增。
func (r *Registry) Version() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.version
}
