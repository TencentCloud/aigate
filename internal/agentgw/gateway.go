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

// 网关骨架：启用 Agent 的只读注册表快照、卡片端点与鉴权插槽。
package agentgw

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/provider"
)

// registryRefreshInterval 是回归注册表周期重载间隔：多副本下写操作只发生在写副本，
// 其它副本依靠周期刷新收敛到数据库最新状态。
const registryRefreshInterval = 30 * time.Second

// cardCacheControl 是卡片端点的缓存策略：卡片需鉴权，故用 private 禁止共享缓存，
// max-age 与手动刷新卡片快照的节奏相称（A2A 1.0 §8.6.1）。
const cardCacheControl = "private, max-age=300"

// agentRegistry 持有启用 Agent 的只读快照；Reload 整体替换，读路径由 RWMutex 保护。
type agentRegistry struct {
	reloadMu sync.Mutex // 串行化重载，避免较早读取的旧快照覆盖并发写入后的新快照
	mu       sync.RWMutex
	byName   map[string]*model.Agent
}

// newAgentRegistry 返回一个空注册表。
func newAgentRegistry() *agentRegistry {
	return &agentRegistry{byName: map[string]*model.Agent{}}
}

// Reload 从数据层加载全部启用 Agent 并按 Name 建索引，整体替换快照；
// 单次加载失败不影响旧快照。停用或已删除的 Agent 不在快照内。
func (r *agentRegistry) Reload(ctx context.Context, store *model.Store) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	snapshot, err := loadAgentSnapshot(ctx, store)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.byName = snapshot
	r.mu.Unlock()
	return nil
}

// Refresh 从数据层重新加载全部启用 Agent，仅在内容变化时整体替换快照。
// 返回快照是否发生了替换。
func (r *agentRegistry) Refresh(ctx context.Context, store *model.Store) (bool, error) {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	snapshot, err := loadAgentSnapshot(ctx, store)
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if reflect.DeepEqual(r.byName, snapshot) {
		return false, nil
	}
	r.byName = snapshot
	return true, nil
}

// loadAgentSnapshot 从数据层加载全部启用 Agent 并按 Name 建索引。
func loadAgentSnapshot(ctx context.Context, store *model.Store) (map[string]*model.Agent, error) {
	rows, err := store.ListAgents(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("load enabled agents: %w", err)
	}
	byName := make(map[string]*model.Agent, len(rows))
	for i := range rows {
		row := rows[i]
		if row.Name == "" {
			slog.Error("跳过名称为空的 Agent", "id", row.ID)
			continue
		}
		if existing, dup := byName[row.Name]; dup {
			slog.Error("Agent 名称冲突，跳过后来者", "name", row.Name,
				"id", row.ID, "existing_id", existing.ID)
			continue
		}
		byName[row.Name] = &row
	}
	return byName, nil
}

// ByName 按 Agent 名查找启用快照，未命中返回 nil。
func (r *agentRegistry) ByName(name string) *model.Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byName[name]
}

// Gateway 持有数据层、启用 Agent 注册表、审计写入器与上游转发客户端。
type Gateway struct {
	store    *model.Store
	registry *agentRegistry
	writer   *CallWriter
	client   *http.Client

	// 周期注册表重载的装配状态：Start 启动，Stop 取消并等待退出。
	refreshInterval time.Duration
	refreshStart    sync.Once
	refreshMu       sync.Mutex
	refreshCancel   context.CancelFunc
	refreshDone     chan struct{}
}

// NewGateway 创建网关骨架；注册表为空，需显式调用 ReloadRegistry 加载。
func NewGateway(store *model.Store) *Gateway {
	return &Gateway{
		store:    store,
		registry: newAgentRegistry(),
		writer:   NewCallWriter(store, defaultCallBuffer),
		client:   provider.SSRFSafeHTTPClient(),
	}
}

// Start 启动审计写入器、按小时清理循环与注册表周期重载（retentionDays <= 0 表示不清理）。
func (g *Gateway) Start(retentionDays int) {
	g.writer.Start()
	g.writer.StartPruneLoop(context.Background(), retentionDays)
	g.startRegistryRefresh()
}

// Stop 停止注册表周期重载并关闭审计队列等待排空；ctx 到期未排空时返回 ctx 错误。
func (g *Gateway) Stop(ctx context.Context) error {
	g.stopRegistryRefresh(ctx)
	if g.writer == nil {
		return nil
	}
	return g.writer.Stop(ctx)
}

// ReloadRegistry 同步重载注册表；管理面写操作后调用，失败回传给调用方。
func (g *Gateway) ReloadRegistry(ctx context.Context) error {
	if err := g.registry.Reload(ctx, g.store); err != nil {
		return fmt.Errorf("reload agent registry: %w", err)
	}
	return nil
}

// startRegistryRefresh 启动周期重载；重复调用为空操作。
func (g *Gateway) startRegistryRefresh() {
	g.refreshStart.Do(func() {
		interval := g.refreshInterval
		if interval <= 0 {
			interval = registryRefreshInterval
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		g.refreshMu.Lock()
		g.refreshCancel = cancel
		g.refreshDone = done
		g.refreshMu.Unlock()
		go g.registryRefreshLoop(ctx, interval, done)
	})
}

func (g *Gateway) registryRefreshLoop(ctx context.Context, interval time.Duration, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if _, err := g.refreshRegistry(ctx); err != nil {
				slog.Warn("Agent 注册表周期刷新失败", "error", err)
			}
		case <-ctx.Done():
			return
		}
	}
}

// refreshRegistry 从数据层重载 Agent 注册表，仅在内容变化时替换快照。
func (g *Gateway) refreshRegistry(ctx context.Context) (bool, error) {
	changed, err := g.registry.Refresh(ctx, g.store)
	if err != nil {
		return false, fmt.Errorf("refresh agent registry: %w", err)
	}
	return changed, nil
}

// stopRegistryRefresh 通知周期重载退出并等待其结束；未启动时直接返回。
func (g *Gateway) stopRegistryRefresh(ctx context.Context) {
	g.refreshMu.Lock()
	cancel := g.refreshCancel
	done := g.refreshDone
	g.refreshMu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Register 在 mux 上注册卡片端点与 JSON-RPC 转发端点。
func (g *Gateway) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /a2a/{name}/.well-known/agent-card.json", g.handleAgentCard)
	mux.HandleFunc("GET /a2a/{name}/.well-known/agent.json", g.handleAgentCard)
	mux.HandleFunc("POST /a2a/{name}", g.handleAgentRPC)
}

// handleAgentCard 从路径取 Agent 名并交给 serveCard。
func (g *Gateway) handleAgentCard(w http.ResponseWriter, r *http.Request) {
	g.serveCard(w, r, r.PathValue("name"))
}

// serveCard 鉴权后返回改写后的 Agent 卡片：接口指向网关、认证换成网关密钥。
func (g *Gateway) serveCard(w http.ResponseWriter, r *http.Request, name string) {
	agent, _, ok := g.authorize(w, r, name, false)
	if !ok {
		return
	}
	card, err := RewriteCard(json.RawMessage(agent.CardJSON), BaseURL(r), agent.Name, agent.Description, agent.ProtocolVersion)
	if err != nil {
		slog.Error("改写 Agent 卡片失败", "agent", agent.Name, "error", err)
		httpx.WriteError(w, http.StatusInternalServerError, msgInternalError)
		return
	}
	sum := sha256.Sum256(card)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cardCacheControl)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(card)
}
