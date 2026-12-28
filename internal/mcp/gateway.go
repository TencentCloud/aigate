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

// Package mcp 实现 MCP 网关：进程内服务器注册表、上游连接、工具目录与下游服务端。
//
// 边界：只依赖 internal/model 等基础包，不 import internal/proxy 或 internal/admin，避免循环依赖。
package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// streamableSessionTimeout 是下游 Streamable HTTP 会话的空闲关闭时长：
// SDK 的 SessionTimeout 零值表示永不关闭，会话与绑定表条目会一直留在内存里。
const (
	streamableSessionTimeout = 30 * time.Minute
	// registryRefreshInterval 是注册表周期重载间隔：多副本下写操作只发生在写副本，
	// 其它副本依靠周期刷新收敛到数据库最新状态。
	registryRefreshInterval = 30 * time.Second
)

// Scope 是单次 MCP 请求可访问的服务器集合与会话绑定所需身份。
type Scope struct {
	Servers   []*Server
	KeyID     uint
	UserID    uint
	GroupID   uint
	RequestID string
}

// Gateway 持有数据层、服务器注册表、审计写入器与下游会话绑定表。
type Gateway struct {
	store    *model.Store
	registry *Registry
	server   *mcp.Server      // 一份进程级 SDK server，两种传输的 getServer 共用
	writer   *CallWriter      // 非阻塞工具调用审计
	sessions *sessionBindings // sessionID -> sessionBinding；建连时绑定，逐请求复核身份

	// 周期注册表重载的装配状态：Start 启动，Close 取消并等待退出。
	refreshInterval time.Duration
	refreshStart    sync.Once
	refreshMu       sync.Mutex
	refreshCancel   context.CancelFunc
	refreshDone     chan struct{}
}

// NewGateway 创建网关骨架；注册表为空，需显式调用 ReloadRegistry 加载。
func NewGateway(store *model.Store) *Gateway {
	g := &Gateway{
		store:    store,
		registry: NewRegistry(),
		sessions: newSessionBindings(),
		writer:   NewCallWriter(store, defaultCallBuffer),
	}
	g.server = g.newMCPServer()
	return g
}

// Start 启动审计写入器、保留期清理循环与注册表周期重载（retentionDays <= 0 表示永久保留）。
// 写入器的 Start/清理循环各用 sync.Once，重复调用为空操作。
func (g *Gateway) Start(retentionDays int) {
	g.writer.Start()
	g.writer.StartPruneLoop(context.Background(), retentionDays)
	g.startRegistryRefresh()
}

// Dropped 返回累计丢弃的审计行数，供装配点的停机 slog.Info 打印。
func (g *Gateway) Dropped() int {
	return g.writer.Dropped()
}

// ReloadRegistry 同步重载注册表；管理面写操作后调用，失败回传给调用方。
func (g *Gateway) ReloadRegistry(ctx context.Context) error {
	if err := g.registry.Reload(ctx, g.store); err != nil {
		return fmt.Errorf("reload mcp registry: %w", err)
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
				slog.Warn("MCP 注册表周期刷新失败", "error", err)
			}
		case <-ctx.Done():
			return
		}
	}
}

// refreshRegistry 从数据层重载注册表，仅内容变化时替换快照并失效工具目录缓存。
// 返回是否发生替换，供周期循环与测试判断。
func (g *Gateway) refreshRegistry(ctx context.Context) (bool, error) {
	changed, err := g.registry.Refresh(ctx, g.store)
	if err != nil {
		return false, fmt.Errorf("refresh mcp registry: %w", err)
	}
	if changed {
		g.invalidateCatalog()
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

// Register 在 mux 上注册 §8.8 的下游路由；调用方始终调用本方法。
// /mcp/enabled 与 /mcp/sse 是字面量模式，比 /mcp/{name} 优先。
func (g *Gateway) Register(mux *http.ServeMux) {
	getServer := func(*http.Request) *mcp.Server { return g.server }
	streamable := g.wrapStreamable(mcp.NewStreamableHTTPHandler(getServer, streamableHTTPOptions()))
	sse := g.wrapSSE(mcp.NewSSEHandler(getServer,
		&mcp.SSEOptions{MaxRequestBodyBytes: maxMCPBodyBytes}))

	mux.Handle("POST /mcp", streamable)
	mux.Handle("GET /mcp", streamable)
	mux.Handle("DELETE /mcp", streamable)
	mux.Handle("POST /mcp/{name}", streamable)
	mux.Handle("GET /mcp/{name}", streamable)
	mux.Handle("DELETE /mcp/{name}", streamable)
	mux.Handle("GET /mcp/sse", sse)
	mux.Handle("POST /mcp/sse", sse)
	mux.HandleFunc("GET /mcp/enabled", func(w http.ResponseWriter, _ *http.Request) {
		// 只回布尔开关，绝不返回目录或授权信息。
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"enabled": true})
	})
}

// streamableHTTPOptions 装配下游 SDK 选项：请求体上限与空闲会话关闭时长。
func streamableHTTPOptions() *mcp.StreamableHTTPOptions {
	return &mcp.StreamableHTTPOptions{
		MaxRequestBodyBytes: maxMCPBodyBytes,
		SessionTimeout:      streamableSessionTimeout,
	}
}
