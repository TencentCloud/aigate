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

package agentcontext

// 本文件实现 Agent 提示词策略的快照引擎：全量加载、原子替换、后台 TTL 刷新，
// 以及按「专属覆盖全局」优先级选择策略。
//
// 并发模型：
//   - 请求路径 Apply 只做一次 atomic.Pointer 读，无锁、不访问存储；
//   - Reload 用 reloadMu 串行化，加载完成后整体替换快照，失败保留旧快照；
//   - Start 首次 Reload 成功后启动周期性刷新，Stop 取消刷新且不等待，可重复调用。

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/model"
)

// agentContextSnapshotTTL 是后台快照刷新周期，让多实例部署在 30 秒内收敛
// （与护栏快照一致）。
const agentContextSnapshotTTL = 30 * time.Second

// snapshot 是一次加载得到的只读快照，替换后不再修改。
type snapshot struct {
	global *policy
	agents map[string]*policy
}

// policy 是快照中的一条策略；Config 为值语义，读方不得修改。
type policy struct {
	enabled bool
	config  Config
}

// Engine 持有进程内策略快照，请求路径只读快照，不访问存储。
type Engine struct {
	store    *model.Store
	snapshot atomic.Pointer[snapshot]
	reloadMu sync.Mutex

	startOnce sync.Once
	startErr  error
	stopOnce  sync.Once
	stopMu    sync.Mutex
	stopped   bool
	cancel    context.CancelFunc
}

// NewEngine 创建引擎；Start 或 Reload 之前 Apply 视快照为空（不改写）。
func NewEngine(store *model.Store) *Engine {
	return &Engine{store: store}
}

// Start 做首次加载并启动后台 TTL 刷新（重复调用沿用首次结果）。
// 首次加载失败直接返回错误：启动期配置问题应暴露，而不是让引擎带着空快照静默运行。
func (e *Engine) Start(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.startOnce.Do(func() {
		if err := e.Reload(ctx); err != nil {
			e.startErr = err
			return
		}
		e.stopMu.Lock()
		if e.stopped {
			e.stopMu.Unlock()
			return
		}
		refreshCtx, cancel := context.WithCancel(context.Background())
		e.cancel = cancel
		e.stopMu.Unlock()
		go e.refreshLoop(refreshCtx)
	})
	return e.startErr
}

// Stop 停止后台刷新；可重复调用，不等待刷新 goroutine 结束。
func (e *Engine) Stop() {
	if e == nil {
		return
	}
	e.stopOnce.Do(func() {
		e.stopMu.Lock()
		e.stopped = true
		cancel := e.cancel
		e.stopMu.Unlock()
		if cancel != nil {
			cancel()
		}
	})
}

// Reload 一次性从存储加载全部策略行并原子替换快照；单条非法配置只记告警并跳过，
// 不影响其余策略，也不使整个引擎失效。存储读取失败时保留旧快照。
func (e *Engine) Reload(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	rows, err := e.store.ListAgentContextPolicies(ctx)
	if err != nil {
		return fmt.Errorf("load agent context policies: %w", err)
	}
	next := &snapshot{agents: make(map[string]*policy)}
	for i := range rows {
		row := &rows[i]
		cfg, err := ParseConfig(row.Config)
		if err != nil {
			slog.Warn("跳过无效的 Agent 上下文策略", "id", row.ID, "agent", row.Agent, "error", err)
			continue
		}
		p := &policy{enabled: row.Enabled, config: cfg}
		if row.Agent == "" {
			next.global = p
			continue
		}
		next.agents[row.Agent] = p
	}
	e.snapshot.Store(next)
	return nil
}

// Apply 按优先级选择策略并依次执行一期提示词改写与二期禁用裁剪；任一发生改写返回 true。
// 优先级：存在 Agent 专属行就使用它（enabled=false 即不改写，不回落）；
// 否则使用启用的全局默认行。Agent 标识已由入口按配置规则解析，空串只匹配全局默认。
//
// 快照只读：改写只修改调用方本次请求的 body，快照内容保持不变。
func (e *Engine) Apply(agent string, route Route, body map[string]any) bool {
	promptChanged := e.ApplyPrompt(agent, route, body)
	filterChanged := e.ApplyFilter(agent, route, body)
	return promptChanged || filterChanged
}

// ApplyPrompt 仅执行一期提示词改写（system prompt 与 user suffix）；规则同上。
func (e *Engine) ApplyPrompt(agent string, route Route, body map[string]any) bool {
	p := e.enabledPolicy(agent)
	if p == nil {
		return false
	}
	return RewritePrompt(route, body, p.config)
}

// ApplyFilter 仅执行二期禁用工具、MCP 服务器与 skill 的裁剪；规则同上。
func (e *Engine) ApplyFilter(agent string, route Route, body map[string]any) bool {
	p := e.enabledPolicy(agent)
	if p == nil {
		return false
	}
	return filterRequest(route, body, p.config)
}

// enabledPolicy 返回本次请求生效的启用策略；nil 表示不改写。
func (e *Engine) enabledPolicy(agent string) *policy {
	if e == nil {
		return nil
	}
	snap := e.snapshot.Load()
	if snap == nil {
		return nil
	}
	p := snap.policyFor(agent)
	if p == nil || !p.enabled {
		return nil
	}
	return p
}

// policyFor 返回 Agent 应使用的策略；nil 表示不改写。
func (s *snapshot) policyFor(agent string) *policy {
	if agent != "" {
		if p, ok := s.agents[agent]; ok {
			return p
		}
	}
	return s.global
}

// refreshLoop 每 agentContextSnapshotTTL 刷新一次；失败只记告警并保留旧快照
// （数据库是事实源，下一次刷新自愈）。
func (e *Engine) refreshLoop(ctx context.Context) {
	ticker := time.NewTicker(agentContextSnapshotTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := e.Reload(ctx); err != nil {
				slog.Warn("Agent 上下文策略快照刷新失败，保留旧快照", "error", err)
			}
		case <-ctx.Done():
			return
		}
	}
}
