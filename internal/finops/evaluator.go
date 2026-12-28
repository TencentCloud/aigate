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

// Package finops 实现成本告警（燃烧率与突增）评估与月度 showback 聚合：
// 按配额规则枚举预算目标、计算成本燃烧率、驱动告警状态机并生成告警载荷。
//
// 边界：不 import internal/admin 与 internal/proxy；评估不在请求路径发生，
// 读取或写入失败只记日志并跳过，绝不阻塞数据面，也不发送错误的告警事件。
package finops

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/event"
	"aigate/internal/model"
)

// evalInterval 是成本告警的固定评估周期（不对外配置）。
const evalInterval = 5 * time.Minute

// AlertNotifier 把告警事件转成站内通知/邮件；可为 nil（默认不通知）。
type AlertNotifier interface {
	NotifyAlert(ctx context.Context, eventType string, payload map[string]any) error
}

// Evaluator 按固定周期评估成本告警并驱动状态机。
type Evaluator struct {
	store *model.Store

	// now / emit / newTicker 可由同包白盒测试替换；emit 默认走 event.Emit。
	now       func() time.Time
	emit      func(string, map[string]any)
	newTicker func(time.Duration) (<-chan time.Time, func())
	notifier  AlertNotifier

	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	started   atomic.Bool
	startOnce sync.Once
	stopOnce  sync.Once
}

// NewEvaluator 创建成本告警评估器；Start 前需完成通知订阅装配。
func NewEvaluator(store *model.Store) *Evaluator {
	ctx, cancel := context.WithCancel(context.Background())
	return &Evaluator{
		store: store,
		now:   time.Now,
		emit:  event.Emit,
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
}

// SetNotifier 装配告警通知订阅方；必须在 Start 前调用，传 nil 表示不通知。
func (e *Evaluator) SetNotifier(n AlertNotifier) {
	e.notifier = n
}

// Start 启动 5min 评估循环：先立即评估一次，之后每个 tick 评估；重复调用无效果。
func (e *Evaluator) Start() {
	e.startOnce.Do(func() {
		ticks, stop := e.newTicker(evalInterval)
		e.started.Store(true)
		go func() {
			defer close(e.done)
			defer stop()
			e.evaluate()
			for {
				select {
				case <-e.ctx.Done():
					return
				case <-ticks:
					e.evaluate()
				}
			}
		}()
	})
}

// Stop 取消评估循环并在 ctx 范围内有界等待 goroutine 退出；重复调用无效果。
func (e *Evaluator) Stop(ctx context.Context) {
	e.stopOnce.Do(func() {
		e.cancel()
		if !e.started.Load() {
			return
		}
		select {
		case <-e.done:
		case <-ctx.Done():
			slog.Warn("finops alert evaluator stop timed out", "error", ctx.Err())
		}
	})
}

// evaluate 用内部生命周期上下文执行一次评估。
func (e *Evaluator) evaluate() {
	e.EvaluateOnce(e.ctx)
}

// clock 读当前时间（测试可注入 fake clock）。
func (e *Evaluator) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// EvaluateOnce 执行一次完整评估（测试与 tick 共用），读 e.now()。
// 读取设置失败只告警返回；告警开关关闭时直接返回；单个子评估的失败只在内部告警。
func (e *Evaluator) EvaluateOnce(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := e.clock()
	st, err := e.store.GetSettings(ctx)
	if err != nil {
		slog.Warn("finops alert evaluation: get settings failed", "error", err)
		return
	}
	if !st.CostAlertEnabled {
		return
	}
	e.evaluateBurn(ctx, now, st)
	e.evaluateSpike(ctx, now, st)
}

// emitAlert 按既有告警出口顺序投递事件再通知；通知失败只记警告。
func (e *Evaluator) emitAlert(ctx context.Context, eventType string, payload map[string]any) {
	if e.emit != nil {
		e.emit(eventType, payload)
	}
	if e.notifier == nil {
		return
	}
	if err := e.notifier.NotifyAlert(ctx, eventType, payload); err != nil {
		slog.Warn("finops alert notification failed", "event_type", eventType, "error", err)
	}
}

// emitResolvedFromSnapshot 用触发快照的身份字段与 triggered_at 合并当前数值后
// 发出恢复事件；快照解析失败时只告警，不发送恢复事件。
func (e *Evaluator) emitResolvedFromSnapshot(
	ctx context.Context,
	snapshotJSON string,
	resolvedAt time.Time,
	current map[string]any,
) {
	fields := make(map[string]any, len(current)+1)
	for k, v := range current {
		fields[k] = v
	}
	fields["resolved_at"] = resolvedAt.UTC().Format(time.RFC3339)
	payload, ok := mergeResolvedPayload(snapshotJSON, fields)
	if !ok {
		return
	}
	e.emitAlert(ctx, event.TypeAlertResolved, payload)
}
