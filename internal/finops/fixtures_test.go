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

package finops

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"aigate/internal/model"
)

// alertEvent 记录一次 emit 或通知调用的实际入参。
type alertEvent struct {
	eventType string
	payload   map[string]any
}

// alertRecorder 串行记录告警事件；emit 与 notifier 共用同一记录结构便于计数断言。
type alertRecorder struct {
	mu     sync.Mutex
	events []alertEvent
}

// record 追加一条事件记录。
func (r *alertRecorder) record(eventType string, payload map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, alertEvent{eventType: eventType, payload: payload})
}

// all 返回当前记录的副本。
func (r *alertRecorder) all() []alertEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]alertEvent(nil), r.events...)
}

// count 统计某事件类型的记录条数。
func (r *alertRecorder) count(eventType string) int {
	n := 0
	for _, ev := range r.all() {
		if ev.eventType == eventType {
			n++
		}
	}
	return n
}

// recordingNotifier 把通知调用记录到 alertRecorder。
type recordingNotifier struct {
	rec *alertRecorder
}

// NotifyAlert 记录一次通知调用并返回 nil。
func (n *recordingNotifier) NotifyAlert(_ context.Context, eventType string, payload map[string]any) error {
	n.rec.record(eventType, payload)
	return nil
}

// fakeClock 可注入的评估时钟。
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回当前假时间。
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Set 推进假时间。
func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// finopsHarness 组合评估器、假时钟与事件/通知记录器。
type finopsHarness struct {
	evaluator *Evaluator
	clock     *fakeClock
	events    *alertRecorder
	notifies  *alertRecorder
}

// setNow 设置评估器读取的当前时间。
func (h *finopsHarness) setNow(t time.Time) {
	h.clock.Set(t)
}

// evaluate 以当前假时间执行一次评估。
func (h *finopsHarness) evaluate(t *testing.T) {
	t.Helper()
	h.evaluator.EvaluateOnce(context.Background())
}

// newFinopsStore 建一个隔离的临时 SQLite 库并完成建表。
func newFinopsStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "finops-test.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// newFinopsEvaluator 创建带假时钟、记录式 emitter 与记录式 notifier 的评估器；
// 业务时区固定为 UTC 并在 cleanup 还原。
func newFinopsEvaluator(t *testing.T, store *model.Store) *finopsHarness {
	t.Helper()
	prev := model.BusinessLocation()
	model.SetLocation(time.UTC)
	t.Cleanup(func() { model.SetLocation(prev) })

	clock := &fakeClock{now: time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)}
	events := &alertRecorder{}
	notifies := &alertRecorder{}
	ev := NewEvaluator(store)
	ev.now = clock.Now
	ev.emit = func(eventType string, payload map[string]any) {
		events.record(eventType, payload)
	}
	ev.SetNotifier(&recordingNotifier{rec: notifies})
	return &finopsHarness{clock: clock, evaluator: ev, events: events, notifies: notifies}
}

// seedUsage 写入一条用量明细（含成本平台币纳元与发生时间）。
func seedUsage(t *testing.T, store *model.Store, entry *model.LLMUsageLog) {
	t.Helper()
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage: %v", err)
	}
}

// seedSpend 按目标（用户/项目与分组）与发生时间写入一笔平台币成本。
func seedSpend(t *testing.T, store *model.Store, userID, groupID uint, costNanos int64, at time.Time) {
	t.Helper()
	seedUsage(t, store, &model.LLMUsageLog{
		UserID:            userID,
		GroupID:           groupID,
		CostPlatformNanos: costNanos,
		CreatedAt:         at,
	})
}

// seedProject 创建一个项目并写入其配额规则 JSON。
func seedProject(t *testing.T, store *model.Store, name, rules string, groupID uint) *model.User {
	t.Helper()
	p := &model.User{
		Username:        name,
		Type:            model.UserTypeProject,
		Role:            model.RoleUser,
		GroupID:         groupID,
		TokenQuotaRules: rules,
	}
	if err := store.CreateUser(context.Background(), p); err != nil {
		t.Fatalf("create project %q: %v", name, err)
	}
	return p
}

// seedGroup 入库一个分组。
func seedGroup(t *testing.T, store *model.Store, g *model.Group) *model.Group {
	t.Helper()
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group %q: %v", g.Name, err)
	}
	return g
}
