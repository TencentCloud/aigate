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
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/event"
)

// testClock 是可推进的假时钟；评估器与窗口共用同一时钟，保证快照与冷却一致。
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTestClock() *testClock { return &testClock{t: time.Unix(1_700_000_000, 0)} }

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type alertEvent struct {
	typ  string
	data map[string]any
}

// recordingEmitter 记录事件并给出异步唤醒信号，供 Start 的 ticker 用例等待。
type recordingEmitter struct {
	mu     sync.Mutex
	signal chan struct{}
	events []alertEvent
}

func newRecordingEmitter() *recordingEmitter {
	return &recordingEmitter{signal: make(chan struct{}, 1)}
}

func (r *recordingEmitter) emit(typ string, data map[string]any) {
	copied := make(map[string]any, len(data))
	for k, v := range data {
		copied[k] = v
	}
	r.mu.Lock()
	r.events = append(r.events, alertEvent{typ: typ, data: copied})
	r.mu.Unlock()
	select {
	case r.signal <- struct{}{}:
	default:
	}
}

func (r *recordingEmitter) of(typ string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var got []map[string]any
	for _, ev := range r.events {
		if ev.typ == typ {
			got = append(got, ev.data)
		}
	}
	return got
}

func (r *recordingEmitter) all() []alertEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]alertEvent(nil), r.events...)
}

func (r *recordingEmitter) await(t *testing.T, typ string, n int) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if len(r.of(typ)) >= n {
			return
		}
		select {
		case <-r.signal:
		case <-deadline:
			t.Fatalf("等待 %s 事件超时：已有 %d 条，期望至少 %d 条", typ, len(r.of(typ)), n)
		}
	}
}

type evaluatorFixture struct {
	c       *Collector
	e       *Evaluator
	clock   *testClock
	emitter *recordingEmitter
}

func newEvaluatorFixture(t *testing.T, rules []Rule, agg AlertAggregator) *evaluatorFixture {
	t.Helper()
	c := NewCollector()
	clk := newTestClock()
	c.window.now = clk.now
	e := NewEvaluator(c, rules, agg, "test-instance")
	e.now = clk.now
	em := newRecordingEmitter()
	e.emit = em.emit
	t.Cleanup(func() { e.Stop(context.Background()) })
	return &evaluatorFixture{c: c, e: e, clock: clk, emitter: em}
}

// seedRequests 通过真实 ObserveRequest 埋点写入 20 个客户端请求，其中 2 个非 2xx。
func (fx *evaluatorFixture) seedRequests(errors int) {
	for i := range 20 {
		status := http.StatusOK
		if i < errors {
			status = http.StatusBadGateway
		}
		fx.c.ObserveRequest("/v1/chat/completions", status, 10*time.Millisecond)
	}
}

// metricValue 从 /metrics 文本中读取指定标签序列的数值。
func metricValue(t *testing.T, c *Collector, name, rule string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	prefix := fmt.Sprintf(`%s{rule="%s"} `, name, rule)
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

// assertMetricZero 允许零值序列或「尚未创建该标签序列」两种零语义。
func assertMetricZero(t *testing.T, c *Collector, name, rule string) {
	t.Helper()
	if got := metricValue(t, c, name, rule); got != "" && got != "0" {
		t.Errorf("%s{rule=%q} = %q, want 0（或序列不存在）", name, rule, got)
	}
}

// captureWarnings 把测试期间的 slog 输出收进缓冲区，供失败回落路径断言。
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buf
}

// fakeAggregator 是 AlertAggregator 的白盒替身：记录调用顺序、可控 fleet 与选主结果。
type fakeAggregator struct {
	mu sync.Mutex

	publishErr error
	fleetErr   error
	acquireErr error
	fleet      WindowSnapshot
	winner     bool
	winnerOnce bool
	// acquireResults 按调用顺序给出选主结果，用尽后回落到 winner / winnerOnce。
	acquireResults []bool
	claimed        atomic.Bool
	forbidIO       atomic.Bool

	calls []string
	rules []string
	ttls  []time.Duration
}

func (f *fakeAggregator) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeAggregator) failOnIO() {
	if f.forbidIO.Load() {
		panic("即时慢请求路径不得访问聚合器")
	}
}

func (f *fakeAggregator) Publish(ctx context.Context, s WindowSnapshot) error {
	f.failOnIO()
	f.record("publish")
	return f.publishErr
}

func (f *fakeAggregator) Fleet(ctx context.Context) (WindowSnapshot, error) {
	f.failOnIO()
	f.record("fleet")
	return f.fleet, f.fleetErr
}

func (f *fakeAggregator) Acquire(ctx context.Context, rule string, ttl time.Duration) (bool, error) {
	f.failOnIO()
	f.record("acquire")
	f.mu.Lock()
	f.rules = append(f.rules, rule)
	f.ttls = append(f.ttls, ttl)
	f.mu.Unlock()
	if f.acquireErr != nil {
		return false, f.acquireErr
	}
	f.mu.Lock()
	if len(f.acquireResults) > 0 {
		ok := f.acquireResults[0]
		f.acquireResults = f.acquireResults[1:]
		f.mu.Unlock()
		return ok, nil
	}
	f.mu.Unlock()
	if f.winnerOnce {
		return f.claimed.CompareAndSwap(false, true), nil
	}
	return f.winner, nil
}

func (f *fakeAggregator) snapshotOfCalls() ([]string, []string, []time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...), append([]string(nil), f.rules...), append([]time.Duration(nil), f.ttls...)
}

// TestEvaluatorErrorRateTriggersOnce 用假 ticker 推进一个评估周期，断言恰好一条触发事件及载荷字段。
func TestEvaluatorErrorRateTriggersOnce(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	fx.seedRequests(2)

	ticks := make(chan time.Time)
	var stopped atomic.Bool
	fx.e.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
		if d != evalInterval {
			t.Errorf("ticker 周期 = %v, want %v", d, evalInterval)
		}
		return ticks, func() { stopped.Store(true) }
	}
	fx.e.Start()
	fx.e.Start() // Start 幂等
	ticks <- fx.clock.now()
	fx.emitter.await(t, event.TypeAlertTriggered, 1)

	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 {
		t.Fatalf("alert.triggered 条数 = %d, want 1", len(got))
	}
	d := got[0]
	for _, key := range []string{"rule", "kind", "value", "threshold", "window", "model", "instance", "triggered_at"} {
		if _, ok := d[key]; !ok {
			t.Errorf("载荷缺字段 %q", key)
		}
	}
	if d["rule"] != KindErrorRate || d["kind"] != KindErrorRate {
		t.Errorf("rule/kind = %v/%v, want error_rate", d["rule"], d["kind"])
	}
	if v, ok := d["value"].(float64); !ok || v < 0.099 || v > 0.101 {
		t.Errorf("value = %v, want ~0.1", d["value"])
	}
	if v, ok := d["threshold"].(float64); !ok || v != 0.05 {
		t.Errorf("threshold = %v, want 0.05", d["threshold"])
	}
	if d["window"] != windowSpan.String() {
		t.Errorf("window = %v, want %s", d["window"], windowSpan.String())
	}
	if d["instance"] != "test-instance" {
		t.Errorf("instance = %v, want test-instance", d["instance"])
	}
	if s, ok := d["triggered_at"].(string); !ok {
		t.Errorf("triggered_at 非字符串: %v", d["triggered_at"])
	} else if _, err := time.Parse(time.RFC3339, s); err != nil {
		t.Errorf("triggered_at 非 RFC3339: %q", s)
	}
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "1" {
		t.Errorf("aigate_alert_state = %q, want 1", got)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "1" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 1", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	fx.e.Stop(ctx)
	fx.e.Stop(ctx) // Stop 幂等
	if !stopped.Load() {
		t.Error("Stop 未停止 ticker")
	}
}

// TestEvaluatorCooldownSuppresses 冷却期内重复评估不重复触发、不提前恢复。
func TestEvaluatorCooldownSuppresses(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	fx.seedRequests(2)
	fx.e.evaluate()
	for range 9 {
		fx.clock.advance(time.Minute)
		// 保持窗口内条件仍满足，隔离「重复触发」与「条件恢复」两种行为。
		fx.seedRequests(2)
		fx.e.evaluate()
	}
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("冷却期内触发 %d 次, want 1", n)
	}
	if n := len(fx.emitter.of(event.TypeAlertResolved)); n != 0 {
		t.Errorf("冷却期内恢复 %d 次, want 0", n)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "1" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 1", got)
	}
}

// TestEvaluatorRetriggerAfterCooldown 冷却结束条件仍满足时再触发并刷新冷却。
func TestEvaluatorRetriggerAfterCooldown(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	fx.seedRequests(2)
	fx.e.evaluate()

	fx.clock.advance(10 * time.Minute)
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 2 {
		t.Fatalf("冷却结束后触发 %d 次, want 2", n)
	}
	if st := fx.e.state(KindErrorRate); st.cooldownUntil != fx.clock.now().Add(10*time.Minute) {
		t.Errorf("重新触发未刷新冷却: %v", st.cooldownUntil)
	}

	// 新冷却期内条件仍满足，不应第三次触发。
	fx.clock.advance(time.Minute)
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 2 {
		t.Errorf("刷新后的冷却期内触发 %d 次, want 2", n)
	}

	fx.clock.advance(9*time.Minute + time.Second)
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 3 {
		t.Errorf("第二次冷却结束后触发 %d 次, want 3", n)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "3" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 3", got)
	}
}

// TestEvaluatorResolved 条件恢复后只发一次恢复事件，gauge 归零且触发计数单调。
func TestEvaluatorResolved(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	fx.seedRequests(2)
	fx.e.evaluate()

	// 5m 窗口数据过期：错误率不再命中，冷却尚未结束也应恢复。
	fx.clock.advance(windowSpan + time.Second)
	fx.e.evaluate()
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertResolved)); n != 1 {
		t.Fatalf("alert.resolved 条数 = %d, want 1", n)
	}
	if d := fx.emitter.of(event.TypeAlertResolved)[0]; d["rule"] != KindErrorRate {
		t.Errorf("resolved 载荷 rule = %v, want error_rate", d["rule"])
	}
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "0" {
		t.Errorf("aigate_alert_state = %q, want 0", got)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "1" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 1（单调）", got)
	}

	// 恢复后条件再次命中，可以重新触发。
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 2 {
		t.Errorf("恢复后重新触发 %d 次, want 2", n)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "2" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 2", got)
	}
}

// TestEvaluatorMinSamples 样本数低于 min_samples 时不触发。
func TestEvaluatorMinSamples(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	for i := range 19 {
		status := http.StatusOK
		if i < 2 {
			status = http.StatusBadGateway
		}
		fx.c.ObserveRequest("/v1/chat/completions", status, 10*time.Millisecond)
	}
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 0 {
		t.Fatalf("样本 19 时触发 %d 次, want 0", n)
	}
	fx.c.ObserveRequest("/v1/chat/completions", http.StatusOK, 10*time.Millisecond)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("样本 20 时触发 %d 次, want 1", n)
	}
}

// TestSlowRequestImmediate 即时路径只写原子命中标志、不做 I/O 也不 emit；
// 推进 ticker 后由持锁者触发，冷却期内不重复，冷却结束后恢复。
func TestSlowRequestImmediate(t *testing.T) {
	agg := &fakeAggregator{}
	agg.forbidIO.Store(true)
	fx := newEvaluatorFixture(t, DefaultRules(), agg)

	fx.e.OnRequest("/v1/chat/completions", http.StatusOK, 31*time.Second)
	if n := len(fx.emitter.all()); n != 0 {
		t.Fatalf("OnRequest 直接投递了 %d 条事件, want 0", n)
	}
	assertMetricZero(t, fx.c, metricAlertState, KindSlowRequest)
	assertMetricZero(t, fx.c, metricAlertsTriggeredTotal, KindSlowRequest)
	if fx.e.slowHits[KindSlowRequest].Load() == nil {
		t.Fatal("OnRequest 未写入原子命中标志")
	}

	// 推进 ticker：命中标志被消费，经选主后由持锁者发一条触发事件。
	agg.forbidIO.Store(false)
	agg.winner = true
	fx.e.evaluate()
	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 {
		t.Fatalf("推进 ticker 后触发 %d 次, want 1", len(got))
	}
	if got[0]["rule"] != KindSlowRequest || got[0]["kind"] != KindSlowRequest {
		t.Errorf("rule/kind = %v/%v, want slow_request", got[0]["rule"], got[0]["kind"])
	}
	if v, ok := got[0]["value"].(float64); !ok || v != 31 {
		t.Errorf("value = %v, want 31", got[0]["value"])
	}
	if got[0]["window"] != "0s" {
		t.Errorf("window = %v, want 0s", got[0]["window"])
	}
	if got := metricValue(t, fx.c, metricAlertState, KindSlowRequest); got != "1" {
		t.Errorf("aigate_alert_state = %q, want 1", got)
	}
	if fx.e.slowHits[KindSlowRequest].Load() != nil {
		t.Error("命中标志未被 ticker 消费")
	}

	// 冷却期内的新慢请求不重复触发，但刷新冷却窗口。
	fx.clock.advance(time.Minute)
	fx.e.OnRequest("/v1/chat/completions", http.StatusOK, 31*time.Second)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("冷却期内触发 %d 次, want 1", n)
	}
	if st := fx.e.state(KindSlowRequest); st.cooldownUntil != fx.clock.now().Add(5*time.Minute) {
		t.Errorf("冷却期内慢请求未刷新冷却: %v", st.cooldownUntil)
	}

	fx.clock.advance(5*time.Minute + time.Second)
	fx.e.evaluate()
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertResolved)); n != 1 {
		t.Errorf("冷却结束后恢复 %d 次, want 1", n)
	}
	if got := metricValue(t, fx.c, metricAlertState, KindSlowRequest); got != "0" {
		t.Errorf("aigate_alert_state = %q, want 0", got)
	}
}

// TestEvaluatorRejectsModelFilterRules 带模型过滤的规则被明确拒绝、不进入评估。
func TestEvaluatorRejectsModelFilterRules(t *testing.T) {
	base := Rule{Kind: KindErrorRate, Threshold: 0.05, Window: windowSpan, MinSamples: 20, Cooldown: 10 * time.Minute}
	modelRule := base
	modelRule.Name = "model-error-rate"
	modelRule.Model = "target-model"
	providerRule := base
	providerRule.Name = "provider-error-rate"
	providerRule.ProviderModel = "target-provider"
	globalRule := base
	globalRule.Name = "global-error-rate"
	modelSlow := Rule{Name: "model-slow", Kind: KindSlowRequest, Threshold: 30, Cooldown: 5 * time.Minute, Model: "target-model"}
	warn := captureWarnings(t)
	fx := newEvaluatorFixture(t, []Rule{modelRule, providerRule, globalRule, modelSlow}, nil)
	if !strings.Contains(warn.String(), "model filter is not supported") {
		t.Errorf("模型过滤规则未被明确拒绝: %s", warn.String())
	}
	if len(fx.e.rules) != 1 || fx.e.rules[0].Name != "global-error-rate" {
		t.Fatalf("评估器规则表 = %+v, want 仅 global-error-rate", fx.e.rules)
	}
	if _, ok := fx.e.slowHits["model-slow"]; ok {
		t.Error("带模型过滤的慢请求规则仍进入状态机")
	}

	fx.seedRequests(2)
	for range 20 {
		fx.c.ObserveTokens("/v1/chat/completions", "other-model", 1, 1)
		fx.c.ObserveUpstream("other-provider", "success", LatencyTotal, 10*time.Millisecond)
	}
	fx.e.OnRequest("/v1/chat/completions", http.StatusOK, 31*time.Second)
	fx.e.evaluate()

	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 {
		t.Fatalf("触发事件 %d 条, want 1: %+v", len(got), fx.emitter.all())
	}
	if got[0]["rule"] != "global-error-rate" {
		t.Errorf("被模型过滤规则误触发: %v", got[0]["rule"])
	}
	assertMetricZero(t, fx.c, metricAlertsTriggeredTotal, "model-error-rate")
	assertMetricZero(t, fx.c, metricAlertsTriggeredTotal, "provider-error-rate")
}

// TestEvaluatorModelFilterRejectsConfig 配置加载期即拒绝按模型过滤的规则，不静默归一。
func TestEvaluatorModelFilterRejectsConfig(t *testing.T) {
	for _, field := range []string{"model", "provider_model"} {
		raw := fmt.Sprintf(`{"rules":[{"name":"r","kind":"error_rate","threshold":0.05,"window":"5m","cooldown":"10m","%s":"target"}]}`, field)
		if _, err := ParseRules(raw); err == nil || !strings.Contains(err.Error(), "model filter is not supported") {
			t.Errorf("ParseRules(%s) error = %v, want model filter is not supported", field, err)
		}
		if _, err := LoadRules(raw, ""); err == nil || !strings.Contains(err.Error(), "model filter is not supported") {
			t.Errorf("LoadRules(%s) error = %v, want model filter is not supported", field, err)
		}
		file := filepath.Join(t.TempDir(), "rules.json")
		if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadRules("", file); err == nil || !strings.Contains(err.Error(), "model filter is not supported") {
			t.Errorf("LoadRules(file) error = %v, want model filter is not supported", err)
		}
	}
	if rules, err := ParseRules(`{"rules":[{"name":"r","kind":"error_rate","threshold":0.05,"window":"5m","cooldown":"10m"}]}`); err != nil || len(rules) != 1 {
		t.Errorf("无模型过滤的合法规则被拒绝: rules=%+v err=%v", rules, err)
	}
	if got := len(newEvaluatorFixture(t, DefaultRules(), nil).e.rules); got != 4 {
		t.Errorf("默认规则数 = %d, want 4", got)
	}
}

// TestEvaluatorSlowRequestUsesLeaderElection 两个实例各观测到慢请求时只产生一条触发事件。
func TestEvaluatorSlowRequestUsesLeaderElection(t *testing.T) {
	agg := &fakeAggregator{winnerOnce: true}
	a := newEvaluatorFixture(t, DefaultRules(), agg)
	b := newEvaluatorFixture(t, DefaultRules(), agg)
	a.e.OnRequest("/v1/chat/completions", http.StatusOK, 31*time.Second)
	b.e.OnRequest("/v1/chat/completions", http.StatusOK, 31*time.Second)
	if n := len(a.emitter.all()) + len(b.emitter.all()); n != 0 {
		t.Fatalf("OnRequest 直接投递了 %d 条事件, want 0", n)
	}

	a.e.evaluate() // 第一个实例的 ticker 持锁
	b.e.evaluate() // 第二个实例的 ticker 未持锁
	total := len(a.emitter.of(event.TypeAlertTriggered)) + len(b.emitter.of(event.TypeAlertTriggered))
	if total != 1 {
		t.Fatalf("两个实例共触发 %d 次, want 1", total)
	}
	_, rules, _ := agg.snapshotOfCalls()
	if len(rules) != 2 {
		t.Errorf("Acquire 调用 = %v, want 两个实例各一次", rules)
	}
	if got := metricValue(t, a.c, metricAlertState, KindSlowRequest); got != "1" {
		t.Errorf("持锁实例 aigate_alert_state = %q, want 1", got)
	}
	if got := metricValue(t, a.c, metricAlertsTriggeredTotal, KindSlowRequest); got != "1" {
		t.Errorf("持锁实例触发计数 = %q, want 1", got)
	}
	assertMetricZero(t, b.c, metricAlertState, KindSlowRequest)
	assertMetricZero(t, b.c, metricAlertsTriggeredTotal, KindSlowRequest)
}

// TestEvaluatorSlowRequestHitSurvivesLostElection 只有非持锁实例有命中时，
// 命中标志必须保留到后续 tick，最终由持锁者触发而不是被丢弃。
func TestEvaluatorSlowRequestHitSurvivesLostElection(t *testing.T) {
	agg := &fakeAggregator{acquireResults: []bool{false, false, true}}
	a := newEvaluatorFixture(t, DefaultRules(), agg)
	b := newEvaluatorFixture(t, DefaultRules(), agg)
	a.e.OnRequest("/v1/chat/completions", http.StatusOK, 31*time.Second) // 仅 a 有命中
	if b.e.slowHits[KindSlowRequest].Load() != nil {
		t.Fatal("空闲实例不应有命中标志")
	}

	for tick := 1; tick <= 2; tick++ {
		a.clock.advance(evalInterval)
		b.clock.advance(evalInterval)
		a.e.evaluate() // 未持锁
		b.e.evaluate() // 空闲，不选主
		if n := len(a.emitter.all()) + len(b.emitter.all()); n != 0 {
			t.Fatalf("tick %d 未持锁却发事件 %d 条", tick, n)
		}
		if a.e.slowHits[KindSlowRequest].Load() == nil {
			t.Fatalf("tick %d 未持锁实例丢失命中标志", tick)
		}
		assertMetricZero(t, a.c, metricAlertState, KindSlowRequest)
		assertMetricZero(t, b.c, metricAlertState, KindSlowRequest)
	}

	// 第三个 tick：a 取得选主，命中最终由持锁者发出。
	a.clock.advance(evalInterval)
	b.clock.advance(evalInterval)
	a.e.evaluate()
	b.e.evaluate()
	total := len(a.emitter.of(event.TypeAlertTriggered)) + len(b.emitter.of(event.TypeAlertTriggered))
	if total != 1 {
		t.Fatalf("三个 tick 共触发 %d 次, want 1: %+v / %+v", total, a.emitter.all(), b.emitter.all())
	}
	if d := a.emitter.of(event.TypeAlertTriggered); len(d) != 1 || d[0]["rule"] != KindSlowRequest {
		t.Errorf("触发事件未由持锁实例发出: %+v", a.emitter.all())
	}
	if a.e.slowHits[KindSlowRequest].Load() != nil {
		t.Error("命中标志未被持锁者消费")
	}
	if got := metricValue(t, a.c, metricAlertState, KindSlowRequest); got != "1" {
		t.Errorf("持锁实例 aigate_alert_state = %q, want 1", got)
	}
	if got := metricValue(t, a.c, metricAlertsTriggeredTotal, KindSlowRequest); got != "1" {
		t.Errorf("持锁实例触发计数 = %q, want 1", got)
	}
	assertMetricZero(t, b.c, metricAlertsTriggeredTotal, KindSlowRequest)
	_, rules, _ := agg.snapshotOfCalls()
	if len(rules) != 3 {
		t.Errorf("Acquire 调用 = %v, want 3 次（每个 tick 一次）", rules)
	}
}

// TestEvaluatorIgnoresMidStreamUpstreamFailureInErrorRate 流式中途上游失败只进上游失败率。
func TestEvaluatorIgnoresMidStreamUpstreamFailureInErrorRate(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	for range 20 {
		fx.c.ObserveRequest("/v1/chat/completions", http.StatusOK, 10*time.Millisecond)
	}
	for i := range 20 {
		outcome := "success"
		if i < 2 {
			outcome = outcomeFailure
		}
		fx.c.ObserveUpstream("upstream-a", outcome, LatencyTotal, 10*time.Millisecond)
	}
	fx.e.evaluate()

	for _, d := range fx.emitter.of(event.TypeAlertTriggered) {
		if d["rule"] == KindErrorRate || d["kind"] == KindErrorRate {
			t.Fatalf("上游失败误计入 error_rate: %+v", d)
		}
	}
	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 || got[0]["rule"] != KindUpstreamFailureRate {
		t.Fatalf("upstream_failure_rate 触发事件 = %+v, want 1 条", fx.emitter.all())
	}
	if v, ok := got[0]["value"].(float64); !ok || v < 0.099 || v > 0.101 {
		t.Errorf("value = %v, want ~0.1", got[0]["value"])
	}
	if got[0]["kind"] != KindUpstreamFailureRate {
		t.Errorf("kind = %v, want upstream_failure_rate", got[0]["kind"])
	}
}

// TestEvaluatorLatencyRuleUsesP99 延迟规则用 P99 分位与阈值秒数比较，并受 min_samples 约束。
func TestEvaluatorLatencyRuleUsesP99(t *testing.T) {
	rules := []Rule{{Name: KindLatency, Kind: KindLatency, Threshold: 5, Window: windowSpan, MinSamples: 20, Cooldown: 10 * time.Minute}}
	fx := newEvaluatorFixture(t, rules, nil)
	for range 19 {
		fx.c.ObserveRequest("/v1/chat/completions", http.StatusOK, 15*time.Second)
	}
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 0 {
		t.Fatalf("延迟样本 19 时触发 %d 次, want 0", n)
	}
	fx.c.ObserveRequest("/v1/chat/completions", http.StatusOK, 15*time.Second)
	fx.e.evaluate()
	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 {
		t.Fatalf("延迟样本 20 时触发 %d 次, want 1", len(got))
	}
	if v, ok := got[0]["value"].(float64); !ok || v < 29 || v > 30 {
		t.Errorf("P99 value = %v, want ~29.8s", got[0]["value"])
	}
}

// TestEvaluatorFleetLeaderElection 有聚合器时按 Publish→Fleet→Acquire 顺序选主，只有持锁者跑状态机。
func TestEvaluatorFleetLeaderElection(t *testing.T) {
	agg := &fakeAggregator{
		winner: true,
		fleet:  WindowSnapshot{Requests: 20, Errors: 2, LatencyBuckets: make([]uint64, len(latencyBucketBounds)+1)},
	}
	fx := newEvaluatorFixture(t, DefaultRules(), agg)
	fx.e.evaluate()

	calls, rules, ttls := agg.snapshotOfCalls()
	if len(calls) != 3 || calls[0] != "publish" || calls[1] != "fleet" || calls[2] != "acquire" {
		t.Fatalf("聚合器调用顺序 = %v, want [publish fleet acquire]", calls)
	}
	if len(rules) != 1 || rules[0] != KindErrorRate {
		t.Errorf("Acquire 规则 = %v, want [error_rate]", rules)
	}
	if len(ttls) != 1 || ttls[0] != 10*time.Minute {
		t.Errorf("Acquire TTL = %v, want 10m", ttls)
	}
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("集群级窗口触发 %d 次, want 1", n)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "1" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 1", got)
	}

	// 未持锁实例不翻转 gauge、不递增计数、不发事件。
	agg.winner = false
	loser := newEvaluatorFixture(t, DefaultRules(), agg)
	loser.e.evaluate()
	if n := len(loser.emitter.of(event.TypeAlertTriggered)); n != 0 {
		t.Errorf("未持锁实例发了 %d 条触发事件", n)
	}
	assertMetricZero(t, loser.c, metricAlertState, KindErrorRate)
	assertMetricZero(t, loser.c, metricAlertsTriggeredTotal, KindErrorRate)
}

// TestEvaluatorFleetFailureFallsBackToLocal Fleet 失败时回落到本地窗口并仍可选主。
func TestEvaluatorFleetFailureFallsBackToLocal(t *testing.T) {
	agg := &fakeAggregator{winner: true, fleetErr: errors.New("redis unavailable")}
	fx := newEvaluatorFixture(t, DefaultRules(), agg)
	fx.seedRequests(2)
	warn := captureWarnings(t)
	fx.e.evaluate()

	calls, _, _ := agg.snapshotOfCalls()
	if len(calls) < 2 || calls[0] != "publish" || calls[1] != "fleet" {
		t.Fatalf("聚合器调用顺序 = %v, want publish 先于 fleet", calls)
	}
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("回落本地窗口后触发 %d 次, want 1", n)
	}
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "1" {
		t.Errorf("aigate_alert_state = %q, want 1", got)
	}
	if !strings.Contains(warn.String(), "falling back to local window") || !strings.Contains(warn.String(), "redis unavailable") {
		t.Errorf("Fleet 失败未按要求 slog.Warn: %s", warn.String())
	}
}

// TestEvaluatorAcquireErrorIsLocalOwner 选主失败 fail-open，视为本地持锁。
func TestEvaluatorAcquireErrorIsLocalOwner(t *testing.T) {
	agg := &fakeAggregator{
		acquireErr: errors.New("lock unavailable"),
		fleet:      WindowSnapshot{Requests: 20, Errors: 2, LatencyBuckets: make([]uint64, len(latencyBucketBounds)+1)},
	}
	fx := newEvaluatorFixture(t, DefaultRules(), agg)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Fatalf("选主失败后触发 %d 次, want 1", n)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "1" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 1", got)
	}
}

// TestEvaluatorPublishErrorFallsBackToLocalWindow Publish 失败立即回落本地窗口、
// 跳过 Fleet，仍按本地数据触发一条告警。
func TestEvaluatorPublishErrorFallsBackToLocalWindow(t *testing.T) {
	agg := &fakeAggregator{
		publishErr: errors.New("publish failed"),
		winner:     true,
		// Fleet 数据不满足阈值：若误用 Fleet 就不会触发，可区分回落是否生效。
		fleet: WindowSnapshot{Requests: 100, Errors: 0, LatencyBuckets: make([]uint64, len(latencyBucketBounds)+1)},
	}
	fx := newEvaluatorFixture(t, DefaultRules(), agg)
	fx.seedRequests(2)
	warn := captureWarnings(t)
	fx.e.evaluate()
	calls, _, _ := agg.snapshotOfCalls()
	if len(calls) != 2 || calls[0] != "publish" || calls[1] != "acquire" {
		t.Errorf("Publish 失败后调用顺序 = %v, want [publish acquire]（跳过 fleet）", calls)
	}
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("回落本地窗口后触发 %d 次, want 1", n)
	}
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "1" {
		t.Errorf("aigate_alert_state = %q, want 1", got)
	}
	if !strings.Contains(warn.String(), "falling back to local window") || !strings.Contains(warn.String(), "publish failed") {
		t.Errorf("Publish 失败未按要求 slog.Warn 回落: %s", warn.String())
	}
}

// TestEvaluatorStopBeforeStartIsBounded 未 Start 时 Stop 也应在 ctx 范围内立即返回。
func TestEvaluatorStopBeforeStartIsBounded(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	fx.e.Stop(ctx)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Errorf("Stop 耗时 %v, 期望有界等待", elapsed)
	}
}

// TestEvaluatorRulesWithNoHitsIssueNoEvents 空闲窗口下不发事件也不访问选主。
func TestEvaluatorRulesWithNoHitsIssueNoEvents(t *testing.T) {
	agg := &fakeAggregator{winner: true}
	fx := newEvaluatorFixture(t, DefaultRules(), agg)
	fx.e.evaluate()
	calls, rules, _ := agg.snapshotOfCalls()
	if len(calls) != 2 || calls[0] != "publish" || calls[1] != "fleet" {
		t.Errorf("空闲周期调用 = %v, want [publish fleet]", calls)
	}
	if len(rules) != 0 {
		t.Errorf("空闲周期不应选主: %v", rules)
	}
	if n := len(fx.emitter.all()); n != 0 {
		t.Errorf("空闲周期产生 %d 条事件", n)
	}
}

// 编译期确认白盒替身满足接口。
var _ AlertAggregator = (*fakeAggregator)(nil)

// recordingNotifier 记录评估器发出的告警通知调用，并可注入返回错误。
type recordingNotifier struct {
	mu    sync.Mutex
	calls []alertEvent
	err   error
}

func (n *recordingNotifier) NotifyAlert(ctx context.Context, typ string, data map[string]any) error {
	copied := make(map[string]any, len(data))
	for k, v := range data {
		copied[k] = v
	}
	n.mu.Lock()
	n.calls = append(n.calls, alertEvent{typ: typ, data: copied})
	err := n.err
	n.mu.Unlock()
	return err
}

func (n *recordingNotifier) of(typ string) []map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	var got []map[string]any
	for _, call := range n.calls {
		if call.typ == typ {
			got = append(got, call.data)
		}
	}
	return got
}

func (n *recordingNotifier) setErr(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.err = err
}

// TestEvaluatorNotifiesAlertSubscriber 断言触发/恢复事件都会通知订阅方，通知错误被吞掉且不影响评估，
// 未设置订阅方时不 panic、事件行为不变。
func TestEvaluatorNotifiesAlertSubscriber(t *testing.T) {
	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	rec := &recordingNotifier{}
	fx.e.SetAlertNotifier(rec)

	fx.seedRequests(2)
	fx.e.evaluate()
	triggered := rec.of(event.TypeAlertTriggered)
	if len(triggered) != 1 {
		t.Fatalf("触发通知条数 = %d, want 1", len(triggered))
	}
	if triggered[0]["rule"] != KindErrorRate {
		t.Errorf("触发通知 rule = %v, want %s", triggered[0]["rule"], KindErrorRate)
	}

	// 窗口数据过期后恢复，通知类型为 alert.resolved。
	fx.clock.advance(windowSpan + time.Second)
	fx.e.evaluate()
	resolved := rec.of(event.TypeAlertResolved)
	if len(resolved) != 1 {
		t.Fatalf("恢复通知条数 = %d, want 1", len(resolved))
	}
	if resolved[0]["rule"] != KindErrorRate {
		t.Errorf("恢复通知 rule = %v, want %s", resolved[0]["rule"], KindErrorRate)
	}

	// 通知返回错误时评估照常完成：指标更新、事件投递、后续仍可再触发。
	rec.setErr(errors.New("notify down"))
	fx.seedRequests(2)
	fx.e.evaluate()
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "1" {
		t.Errorf("通知失败后 aigate_alert_state = %q, want 1", got)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, KindErrorRate); got != "2" {
		t.Errorf("通知失败后 aigate_alerts_triggered_total = %q, want 2", got)
	}
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 2 {
		t.Errorf("通知失败后事件条数 = %d, want 2", n)
	}
	if n := len(rec.of(event.TypeAlertTriggered)); n != 2 {
		t.Errorf("通知失败时仍应调用订阅方: 触发通知条数 = %d, want 2", n)
	}

	// 错误仍存在时恢复，随后清除错误再次命中：状态机与通知都继续工作。
	fx.clock.advance(windowSpan + time.Second)
	fx.e.evaluate()
	if n := len(rec.of(event.TypeAlertResolved)); n != 2 {
		t.Fatalf("再次恢复通知条数 = %d, want 2", n)
	}
	rec.setErr(nil)
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(rec.of(event.TypeAlertTriggered)); n != 3 {
		t.Errorf("恢复后重新触发的通知条数 = %d, want 3", n)
	}

	// 未设置订阅方：不 panic，事件投递不变。
	plain := newEvaluatorFixture(t, DefaultRules(), nil)
	plain.seedRequests(2)
	plain.e.evaluate()
	if n := len(plain.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Errorf("未设置订阅方时触发事件条数 = %d, want 1", n)
	}
}
