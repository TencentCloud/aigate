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

// Agent 调用审计：非阻塞异步写入器、封闭错误类型与保留期清理循环。
package agentgw

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/model"
)

const (
	// defaultCallBuffer 是审计队列容量的默认值。
	defaultCallBuffer = 256
	// defaultPruneInterval 是审计行清理周期（保留期由 -agent-call-retention-days 决定）。
	defaultPruneInterval = time.Hour
	// pruneBudget 是单次清理的时间上限，与统一停机预算一致。
	pruneBudget = 10 * time.Second
)

// 审计行的 ErrorKind 封闭枚举（设计 §6.1）：只记错误类型，不记请求与响应正文。
const (
	ErrorKindSuccess             = ""
	ErrorKindInvalidRequest      = "invalid_request"
	ErrorKindClientCanceled      = "client_canceled"
	ErrorKindUpstreamTimeout     = "upstream_timeout"
	ErrorKindUpstreamUnreachable = "upstream_unreachable"
	ErrorKindUpstreamError       = "upstream_error"
)

// CallWriter 是 Agent 调用审计的异步写入器：转发路径只投递，不阻塞请求。
// 有界队列满时丢弃并计数告警（审计表不是计费真源，容忍极少量丢弃）。
type CallWriter struct {
	store *model.Store
	ch    chan model.AgentCall
	done  chan struct{}

	dropped    atomic.Int64
	startOnce  sync.Once
	stopOnce   sync.Once
	pruneStart sync.Once
	// stopErr 只在 stopOnce 内写入；sync.Once 保证并发读取方的可见性。
	stopErr error

	// mu/closed 保护「Submit 发送」与「Stop 关闭」的竞争，避免 send on closed channel。
	mu     sync.RWMutex
	closed bool
}

// NewCallWriter 创建写入器（buffer < 1 时使用 256）。
func NewCallWriter(store *model.Store, buffer int) *CallWriter {
	if buffer < 1 {
		buffer = defaultCallBuffer
	}
	return &CallWriter{
		store: store,
		ch:    make(chan model.AgentCall, buffer),
		done:  make(chan struct{}),
	}
}

// Start 启动唯一的 consumer goroutine（重复调用为空操作）。
func (w *CallWriter) Start() {
	w.startOnce.Do(func() {
		go func() {
			defer close(w.done)
			ctx := context.Background()
			for entry := range w.ch {
				if err := w.store.InsertAgentCall(ctx, &entry); err != nil {
					// 只记元数据；数据库错误链不外传。
					slog.Error("Agent 调用审计落库失败", "agent", entry.AgentName,
						"method", entry.Method, "error_kind", entry.ErrorKind, "error", err)
				}
			}
		}()
	})
}

// Submit 投递一条审计行；队列满或已关闭时丢弃并计数，绝不阻塞数据面。
func (w *CallWriter) Submit(call model.AgentCall) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		w.dropped.Add(1)
		return
	}
	select {
	case w.ch <- call:
	default:
		n := w.dropped.Add(1)
		slog.Warn("Agent 审计队列已满，丢弃一行", "dropped_total", n)
	}
}

// Stop 关闭队列并等待排空；ctx 到期仍未排空时返回 ctx 错误。重复调用为空操作。
func (w *CallWriter) Stop(ctx context.Context) error {
	w.stopOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		close(w.ch)
		w.mu.Unlock()
		w.Start()
		select {
		case <-w.done:
		case <-ctx.Done():
			w.stopErr = fmt.Errorf("stop agent call writer: %w", ctx.Err())
		}
	})
	return w.stopErr
}

// Dropped 返回累计丢弃条数。
func (w *CallWriter) Dropped() int64 {
	return w.dropped.Load()
}

// StartPruneLoop 按保留期启动清理循环：启动时先清一次，此后每小时一次；
// ctx 到期或 consumer 退出（done 关闭）后退出。retentionDays <= 0 时不清理。
func (w *CallWriter) StartPruneLoop(ctx context.Context, retentionDays int) {
	if retentionDays <= 0 {
		return
	}
	w.pruneStart.Do(func() {
		go w.pruneLoop(ctx, time.Duration(retentionDays)*24*time.Hour)
	})
}

// pruneLoop 是唯一的清理 goroutine，避免停机时遗留悬挂 ticker。
func (w *CallWriter) pruneLoop(ctx context.Context, retention time.Duration) {
	w.pruneOnce(ctx, retention)
	ticker := time.NewTicker(defaultPruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			w.pruneOnce(ctx, retention)
		case <-ctx.Done():
			return
		case <-w.done:
			return
		}
	}
}

// pruneOnce 删除创建时间早于「现在 − 保留期」的审计行。
func (w *CallWriter) pruneOnce(ctx context.Context, retention time.Duration) {
	pruneCtx, cancel := context.WithTimeout(ctx, pruneBudget)
	defer cancel()
	before := time.Now().UTC().Add(-retention)
	n, err := w.store.DeleteAgentCallsBefore(pruneCtx, before)
	if err != nil {
		slog.Warn("Agent 审计行清理失败", "retention", retention.String(), "error", err)
		return
	}
	if n > 0 {
		slog.Info("Agent 审计行清理完成", "rows", n, "retention", retention.String())
	}
}
