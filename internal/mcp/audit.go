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

// 工具调用审计：非阻塞异步写入器、封闭错误类型与保留期清理循环。
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/model"
)

const (
	// defaultCallBuffer 是队列容量下限的默认值，与其它异步写入队列的 256 口径一致。
	defaultCallBuffer = 256
	// defaultPruneInterval 是审计行清理周期（保留期见 -mcp-call-retention-days）。
	defaultPruneInterval = time.Hour
	// defaultStopBudget 与 cmd/aigate 的统一停机预算一致，单次清理不得超过它。
	defaultStopBudget = 10 * time.Second
)

// 审计行的 ErrorKind 封闭枚举（§8.10）：只记错误类型，不记上游错误正文。
const (
	ErrorKindSuccess             = ""
	ErrorKindUpstreamTimeout     = "upstream_timeout"
	ErrorKindUpstreamUnreachable = "upstream_unreachable"
	ErrorKindUpstreamError       = "upstream_error"
	ErrorKindInvalidArguments    = "invalid_arguments"
	ErrorKindToolNotFound        = "tool_not_found"
	ErrorKindForbidden           = "forbidden"
)

// CallWriter 是工具调用审计的异步写入器：转发路径只投递，不阻塞请求。
// 有界队列满时丢弃并告警（审计表不是计费真源，容忍极低概率丢失）。
// 只落元数据（工具名、字节数、错误类型、耗时），绝不写 arguments/result 正文。
type CallWriter struct {
	store *model.Store
	ch    chan model.MCPToolCall
	done  chan struct{}

	dropped    atomic.Int64
	startOnce  sync.Once
	stopOnce   sync.Once
	pruneStart sync.Once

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
		ch:    make(chan model.MCPToolCall, buffer),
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
				if err := w.store.InsertMCPToolCall(ctx, &entry); err != nil {
					// 只记元数据；数据库错误链不外传，更不进客户端响应。
					slog.Error("MCP 工具调用审计落库失败", "tool_name", entry.ToolName,
						"error_kind", entry.ErrorKind, "error", err)
				}
			}
		}()
	})
}

// Submit 投递一条审计行；队列满或已关闭时丢弃并计数，绝不阻塞数据面。
func (w *CallWriter) Submit(entry model.MCPToolCall) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		w.dropped.Add(1)
		return
	}
	select {
	case w.ch <- entry:
	default:
		n := w.dropped.Add(1)
		slog.Warn("MCP 审计队列已满，丢弃一行", "dropped_total", n)
	}
}

// Stop 关闭队列并等待排空；ctx 到期仍未排空时直接返回。重复调用为空操作。
// 未调用 Start 时也会先启动 consumer，保证队列被排空且 done 一定关闭。
func (w *CallWriter) Stop(ctx context.Context) {
	w.stopOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		close(w.ch)
		w.mu.Unlock()
		w.Start()
		select {
		case <-w.done:
		case <-ctx.Done():
		}
	})
}

// Dropped 返回累计丢弃条数，供停机日志打印。
func (w *CallWriter) Dropped() int {
	return int(w.dropped.Load())
}

// StartPruneLoop 按保留期启动清理循环：启动时先清一次（覆盖停机期间累积的旧行），
// 此后每小时一次；ctx 到期或队列排空（done 关闭）后退出。retentionDays <= 0 时不清理。
// 重复调用为空操作；每次数据库操作都受统一 10 秒停机预算约束。
func (w *CallWriter) StartPruneLoop(ctx context.Context, retentionDays int) {
	if retentionDays <= 0 {
		return
	}
	w.pruneStart.Do(func() {
		go w.pruneLoop(ctx, time.Duration(retentionDays)*24*time.Hour)
	})
}

// pruneLoop 是唯一的清理 goroutine，队列排空后退出，不在停机时留下悬挂 ticker。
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
	pruneCtx, cancel := context.WithTimeout(ctx, defaultStopBudget)
	defer cancel()
	before := time.Now().UTC().Add(-retention)
	n, err := w.store.DeleteMCPToolCallsBefore(pruneCtx, before)
	if err != nil {
		slog.Warn("MCP 审计行清理失败", "retention", retention.String(), "error", err)
		return
	}
	if n > 0 {
		slog.Info("MCP 审计行清理完成", "rows", n, "retention", retention.String())
	}
}

// callErrorKind 把上游 RPC 错误归类进封闭枚举；客户端断连由调用方在投递前判定。
func callErrorKind(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorKindUpstreamTimeout
	}
	return ErrorKindUpstreamError
}

// connectErrorKind 把连接期失败归类进封闭枚举，与 catalogOutcome / RPC 文案保持一致：
// 凭据不可用不是「上游不可达」，握手超时单独成类。
func connectErrorKind(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return ErrorKindUpstreamTimeout
	case errors.Is(err, errUpstreamCredential), errors.Is(err, errUpstreamUnauthorized):
		return ErrorKindUpstreamError
	default:
		return ErrorKindUpstreamUnreachable
	}
}

// callResultBytes 只统计结果的字节数，正文绝不写进审计行。
func callResultBytes(res *mcp.CallToolResult) int {
	data, err := json.Marshal(res)
	if err != nil {
		return 0
	}
	return len(data)
}
