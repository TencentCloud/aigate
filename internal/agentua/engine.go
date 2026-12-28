//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package agentua

// 本文件实现 User-Agent 规范化规则的快照引擎：全量加载、原子替换与后台 TTL 刷新。
//
// 并发模型：
//   - 请求路径 Parse / Classify 只做一次 atomic.Pointer 读，无锁、不访问存储；
//   - Reload 用 reloadMu 串行化，加载完成后整体替换快照，失败保留旧快照；
//   - Start 首次加载成功后写入初始规则（仅在尚未初始化时）并启动周期性刷新，
//     Stop 取消刷新且不等待，可重复调用。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/model"
)

// agentUASnapshotTTL 是后台快照刷新周期，让多实例部署在 30 秒内收敛。
const agentUASnapshotTTL = 30 * time.Second

// Engine 持有进程内规则快照，请求路径只读快照，不访问存储。
type Engine struct {
	store    *model.Store
	snapshot atomic.Pointer[Rules]
	reloadMu sync.Mutex

	startOnce sync.Once
	startErr  error
	stopOnce  sync.Once
	stopMu    sync.Mutex
	stopped   bool
	cancel    context.CancelFunc
}

// NewEngine 创建引擎；Start 或 Reload 之前 Parse 视快照为空，恒返回空串。
func NewEngine(store *model.Store) *Engine {
	return &Engine{store: store}
}

// Start 做首次加载（需要时写入初始规则）并启动后台 TTL 刷新（重复调用沿用首次结果）。
// 首次加载失败直接返回错误：启动期配置问题应暴露，而不是让引擎带着空快照静默运行。
func (e *Engine) Start(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.startOnce.Do(func() {
		e.reloadMu.Lock()
		err := e.load(ctx, true)
		e.reloadMu.Unlock()
		if err != nil {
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

// Reload 从存储加载规则并原子替换快照；加载或校验失败时保留旧快照并返回错误。
func (e *Engine) Reload(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	return e.load(ctx, false)
}

// Parse 规范化 User-Agent；nil 引擎、未初始化快照或未命中规则时返回空串。
func (e *Engine) Parse(userAgent string) string {
	if e == nil {
		return ""
	}
	snap := e.snapshot.Load()
	if snap == nil {
		return ""
	}
	return snap.Parse(userAgent)
}

// Classify 返回 User-Agent 的分类结果与当前快照的规则条数；
// nil 引擎或未初始化快照时返回未命中结果（RuleIndex 为 -1）与 0。
func (e *Engine) Classify(userAgent string) (MatchResult, int) {
	if e == nil {
		return MatchResult{RuleIndex: -1}, 0
	}
	snap := e.snapshot.Load()
	if snap == nil {
		return MatchResult{RuleIndex: -1}, 0
	}
	return snap.Match(userAgent), len(snap.rules)
}

// load 读取设置并替换快照；调用方必须持有 reloadMu。
// 设置值为空串表示尚未初始化：seed 为 true 时写入初始规则并回读数据库权威值
// （并发启动时以实际写入结果为准，避免本地快照与数据库不一致）；seed 为 false 时返回错误。
func (e *Engine) load(ctx context.Context, seed bool) error {
	st, err := e.store.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("load agent_ua_rules: %w", err)
	}
	raw := st.AgentUARules
	if raw == "" {
		if !seed {
			return errors.New("agent_ua_rules is not initialized")
		}
		if _, err := e.store.SeedAgentUARules(ctx, string(DefaultRulesJSON())); err != nil {
			return fmt.Errorf("seed agent_ua_rules: %w", err)
		}
		st, err = e.store.GetSettings(ctx)
		if err != nil {
			return fmt.Errorf("load agent_ua_rules after seed: %w", err)
		}
		raw = st.AgentUARules
	}
	rules, err := DecodeRules([]byte(raw))
	if err != nil {
		return err
	}
	compiled, err := CompileRules(rules)
	if err != nil {
		return err
	}
	e.snapshot.Store(compiled)
	return nil
}

// refreshLoop 每 agentUASnapshotTTL 刷新一次；失败只记告警并保留旧快照
// （数据库是事实源，下一次刷新自愈）。
func (e *Engine) refreshLoop(ctx context.Context) {
	ticker := time.NewTicker(agentUASnapshotTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := e.Reload(ctx); err != nil {
				slog.Warn("User-Agent 规范化规则快照刷新失败，保留旧快照", "error", err)
			}
		case <-ctx.Done():
			return
		}
	}
}
