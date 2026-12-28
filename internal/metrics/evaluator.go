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

package metrics

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/event"
)

// 评估循环周期与延迟规则使用的分位。
const (
	evalInterval    = 10 * time.Second
	latencyQuantile = 0.99
)

// AlertAggregator 是集群级窗口聚合与规则级选主的契约。命令只在评估循环里发生，
// 请求即时路径不得访问它；nil 表示单机形态，直接使用本实例的窗口快照。
type AlertAggregator interface {
	Publish(ctx context.Context, s WindowSnapshot) error
	Fleet(ctx context.Context) (WindowSnapshot, error)
	Acquire(ctx context.Context, rule string, ttl time.Duration) (bool, error)
}

// AlertNotifier 把告警事件转成站内通知/邮件；可为 nil（默认不通知）。
type AlertNotifier interface {
	NotifyAlert(ctx context.Context, eventType string, data map[string]any) error
}

// ruleState 是单条规则的状态机：active 表示已触发，cooldownUntil 之后才允许
// 重复触发或由 ticker 判定恢复，triggeredAt 用于恢复事件的 triggered_at 字段。
type ruleState struct {
	active        bool
	cooldownUntil time.Time
	triggeredAt   time.Time
}

// slowHit 是一次慢请求命中：OnRequest 只写原子指针，由 ticker 消费。
type slowHit struct {
	at    time.Time
	value float64
}

// Evaluator 按固定周期评估阈值规则，驱动冷却状态机并投递告警事件。
type Evaluator struct {
	collector *Collector
	rules     []Rule
	agg       AlertAggregator
	instance  string
	slowHits  map[string]*atomic.Pointer[slowHit]

	// now / emit / newTicker 可被同包白盒测试替换；emit 默认走 event.Emit。
	now       func() time.Time
	emit      func(string, map[string]any)
	newTicker func(time.Duration) (<-chan time.Time, func())
	notifier  AlertNotifier

	mu     sync.Mutex
	states map[string]*ruleState

	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	started   atomic.Bool
	startOnce sync.Once
	stopOnce  sync.Once
}

// NewEvaluator 创建评估器；agg 为 nil 时走本地窗口，instance 为进程稳定标识。
// 请求钩子由装配层显式调用 Collector.SetRequestHook(e.OnRequest)。
func NewEvaluator(c *Collector, rules []Rule, agg AlertAggregator, instance string) *Evaluator {
	ctx, cancel := context.WithCancel(context.Background())
	accepted := make([]Rule, 0, len(rules))
	slowHits := make(map[string]*atomic.Pointer[slowHit], len(rules))
	for _, r := range rules {
		// 本期窗口没有模型归属维度；带模型过滤的规则不允许静默进入评估。
		if r.Model != "" || r.ProviderModel != "" {
			slog.Warn("alert rule rejected: model filter is not supported", "rule", r.Name)
			continue
		}
		accepted = append(accepted, r)
		if r.Kind == KindSlowRequest {
			slowHits[r.Name] = &atomic.Pointer[slowHit]{}
		}
	}
	return &Evaluator{
		collector: c,
		rules:     accepted,
		agg:       agg,
		instance:  instance,
		slowHits:  slowHits,
		now:       time.Now,
		emit:      event.Emit,
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		states: make(map[string]*ruleState, len(rules)),
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
}

// SetAlertNotifier 装配告警通知订阅方；必须在 Start 前调用，传 nil 表示不通知。
func (e *Evaluator) SetAlertNotifier(n AlertNotifier) {
	e.notifier = n
}

// Start 启动 10s 评估循环；重复调用无效果。
func (e *Evaluator) Start() {
	e.startOnce.Do(func() {
		ticks, stop := e.newTicker(evalInterval)
		e.started.Store(true)
		go func() {
			defer close(e.done)
			defer stop()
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
			slog.Warn("alert evaluator stop timed out", "error", ctx.Err())
		}
	})
}

func (e *Evaluator) clock() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// state 返回规则状态（必要时创建）；只供白盒断言与不并发的调用点使用。
func (e *Evaluator) state(name string) *ruleState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lockedState(name)
}

// lockedState 要求调用方已持有 e.mu。
func (e *Evaluator) lockedState(name string) *ruleState {
	st, ok := e.states[name]
	if !ok {
		st = &ruleState{}
		e.states[name] = st
	}
	return st
}

// evaluate 执行一次评估周期：取窗口快照，逐规则推进状态机。
func (e *Evaluator) evaluate() {
	now := e.clock()
	snap := e.snapshot()
	for _, r := range e.rules {
		switch r.Kind {
		case KindSlowRequest:
			e.evaluateSlow(r, now)
		default:
			value, samples := ruleValue(r, snap)
			e.advance(r, samples >= r.MinSamples && value >= r.Threshold, value, now)
		}
	}
}

// snapshot 先上报本地窗口再读集群级窗口；任一 Redis 失败均 slog.Warn 并回落到本地快照。
func (e *Evaluator) snapshot() WindowSnapshot {
	if e.agg == nil {
		return e.collector.Window()
	}
	local := e.collector.Window()
	if err := e.agg.Publish(e.ctx, local); err != nil {
		// 上报失败时 Fleet 里必然缺少本实例窗口，集群数据会被稀释；直接回落本地窗口。
		slog.Warn("publish alert window failed; falling back to local window", "error", err)
		return local
	}
	fleet, err := e.agg.Fleet(e.ctx)
	if err != nil {
		slog.Warn("read fleet alert window failed; falling back to local window", "error", err)
		return local
	}
	return fleet
}

// owns 用规则级选主保证只有持锁实例执行状态机；选主失败 fail-open 视为本地持锁。
func (e *Evaluator) owns(r Rule) bool {
	if e.agg == nil {
		return true
	}
	ok, err := e.agg.Acquire(e.ctx, r.Name, r.Cooldown)
	if err != nil {
		slog.Warn("alert leader election failed; falling back to local state machine", "rule", r.Name, "error", err)
		return true
	}
	return ok
}

// ruleValue 按 kind 计算与 Threshold 比较的实测值和样本数：rate 类为比例，
// latency 为 P99 秒数；error_rate 只数客户端可见的非 2xx，与上游失败严格分开。
func ruleValue(r Rule, s WindowSnapshot) (float64, int64) {
	switch r.Kind {
	case KindErrorRate:
		if s.Requests == 0 {
			return 0, 0
		}
		return float64(s.Errors) / float64(s.Requests), s.Requests
	case KindUpstreamFailureRate:
		if s.UpstreamAttempts == 0 {
			return 0, 0
		}
		return float64(s.UpstreamFailures) / float64(s.UpstreamAttempts), s.UpstreamAttempts
	case KindLatency:
		if n := len(s.LatencyBuckets); n > 0 {
			return s.Quantile(latencyQuantile).Seconds(), int64(s.LatencyBuckets[n-1])
		}
	}
	return 0, 0
}

// advance 在需要状态迁移时先选主，再由持锁者执行状态机与事件投递。
func (e *Evaluator) advance(r Rule, hit bool, value float64, now time.Time) {
	if !e.needsStateMachine(r.Name, hit) {
		return
	}
	if !e.owns(r) {
		slog.Debug("alert state machine skipped: another instance holds the leader lock", "rule", r.Name)
		return
	}
	if typ := e.transition(r, hit, now); typ != "" {
		e.fire(r, typ, value, now)
	}
}

func (e *Evaluator) needsStateMachine(name string, hit bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return hit || e.lockedState(name).active
}

// transition 在锁内判定并推进状态机，返回需要投递的事件类型（空串表示无需动作）。
func (e *Evaluator) transition(r Rule, hit bool, now time.Time) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.lockedState(r.Name)
	switch {
	case st.active && !hit:
		st.active = false
		st.cooldownUntil = time.Time{}
		return event.TypeAlertResolved
	case hit && (!st.active || !now.Before(st.cooldownUntil)):
		// 未触发或冷却结束仍命中：触发并刷新冷却。
		st.active = true
		st.cooldownUntil = now.Add(r.Cooldown)
		st.triggeredAt = now
		return event.TypeAlertTriggered
	default:
		return ""
	}
}

// evaluateSlow 用 Load 判断是否需要选主，只有持锁者才 Swap 消费本地命中标志；
// 未持锁实例保留标志到下个 tick 重试，避免选主失败时丢失慢请求命中。
// 持锁者发触发事件；冷却结束且期间无新命中时发一次恢复事件。
func (e *Evaluator) evaluateSlow(r Rule, now time.Time) {
	hits := e.slowHits[r.Name]
	if hits == nil {
		return
	}
	hit := hits.Load()
	e.mu.Lock()
	st := e.lockedState(r.Name)
	needed := hit != nil || st.active
	e.mu.Unlock()
	if !needed {
		return
	}
	if !e.owns(r) {
		slog.Debug("alert state machine skipped: another instance holds the leader lock; keeping slow hit", "rule", r.Name)
		return
	}
	hit = hits.Swap(nil)
	typ, value := e.slowTransition(r, hit, now)
	if typ == "" {
		return
	}
	at := now
	if hit != nil {
		at = hit.at
	}
	e.fire(r, typ, value, at)
}

// slowTransition 在锁内推进慢请求状态机，返回事件类型与实测耗时（秒）。
func (e *Evaluator) slowTransition(r Rule, hit *slowHit, now time.Time) (string, float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.lockedState(r.Name)
	if hit != nil {
		if st.active && now.Before(st.cooldownUntil) {
			// 冷却期内的新命中：静默刷新冷却，不重复触发。
			st.cooldownUntil = now.Add(r.Cooldown)
			return "", 0
		}
		st.active = true
		st.cooldownUntil = now.Add(r.Cooldown)
		st.triggeredAt = now
		return event.TypeAlertTriggered, hit.value
	}
	if st.active && !now.Before(st.cooldownUntil) {
		st.active = false
		st.cooldownUntil = time.Time{}
		return event.TypeAlertResolved, 0
	}
	return "", 0
}

// OnRequest 是请求观测钩子：只做原子阈值判断并写入命中标志/时间戳，
// 不做 I/O、不发事件；事件由 ticker 经选主后投递，延迟不超过一个评估周期。
func (e *Evaluator) OnRequest(endpoint string, status int, d time.Duration) {
	value := d.Seconds()
	now := e.clock()
	for _, r := range e.rules {
		if r.Kind != KindSlowRequest || value < r.Threshold {
			continue
		}
		e.slowHits[r.Name].Store(&slowHit{at: now, value: value})
	}
}

// fire 只由持锁者调用：翻转 gauge、递增计数并投递事件；at 为触发时刻。
func (e *Evaluator) fire(r Rule, typ string, value float64, at time.Time) {
	switch typ {
	case event.TypeAlertTriggered:
		e.collector.alertState.WithLabelValues(r.Name).Set(1)
		e.collector.alertsTriggered.WithLabelValues(r.Name).Inc()
	case event.TypeAlertResolved:
		e.collector.alertState.WithLabelValues(r.Name).Set(0)
	}
	if typ == event.TypeAlertResolved {
		e.mu.Lock()
		last := e.lockedState(r.Name).triggeredAt
		e.mu.Unlock()
		if !last.IsZero() {
			at = last
		}
	}
	payload := e.payload(r, value, at)
	e.emit(typ, payload)
	// 通知失败只记 warn，不影响指标更新、事件投递或后续评估。
	if e.notifier != nil {
		if err := e.notifier.NotifyAlert(e.ctx, typ, payload); err != nil {
			slog.Warn("alert notification failed", "rule", r.Name, "error", err)
		}
	}
}

// payload 只含结构化字段，不含请求内容、密钥与用户标识。
func (e *Evaluator) payload(r Rule, value float64, at time.Time) map[string]any {
	return map[string]any{
		"rule":         r.Name,
		"kind":         r.Kind,
		"value":        value,
		"threshold":    r.Threshold,
		"window":       r.Window.String(),
		"model":        r.Model,
		"instance":     e.instance,
		"triggered_at": at.UTC().Format(time.RFC3339),
	}
}
