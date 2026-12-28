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
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"aigate/internal/event"
)

// newFleetRedis 启动共享 Redis，供两个评估器各自的聚合器使用。
func newFleetRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	s := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: s.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return s, client
}

// TestEvaluatorFallsBackToLocalOnRedisError Redis 故障后仍按本地窗口触发且只发一条告警。
func TestEvaluatorFallsBackToLocalOnRedisError(t *testing.T) {
	s, client := newFleetRedis(t)
	agg := NewAggregator(client, "node-a")
	fx := newEvaluatorFixture(t, DefaultRules(), agg)
	fx.seedRequests(2) // 本地 2/20 = 10%，超过默认 5% 阈值。
	s.Close()

	warn := captureWarnings(t)
	fx.e.evaluate()
	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 {
		t.Fatalf("Redis 故障后触发 %d 条告警, want 1", len(got))
	}
	if v, ok := got[0]["value"].(float64); !ok || math.Abs(v-0.1) > 1e-9 {
		t.Errorf("告警 value = %v, want 本地窗口错误率 0.1", got[0]["value"])
	}
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "1" {
		t.Errorf("aigate_alert_state = %q, want 1", got)
	}
	if !strings.Contains(warn.String(), "falling back to local window") {
		t.Errorf("未按要求 slog.Warn 回落: %s", warn.String())
	}
}

// TestFleetErrorRateTriggersOneAlert 两个实例各 1/20 错误，单实例样本不足；
// 集群级 2/40 命中规则，规则级选主保证只产生一条 alert.triggered。
func TestFleetErrorRateTriggersOneAlert(t *testing.T) {
	_, client := newFleetRedis(t)
	rules := []Rule{{
		Name: "fleet_error_rate", Kind: KindErrorRate, Threshold: 0.05,
		Window: windowSpan, MinSamples: 30, Cooldown: 10 * time.Minute,
	}}
	fa := newEvaluatorFixture(t, rules, NewAggregator(client, "node-a"))
	fb := newEvaluatorFixture(t, rules, NewAggregator(client, "node-b"))
	fa.seedRequests(1)
	fb.seedRequests(1)

	// 第一个周期只有 node-a 上报，集群 1/20 未达 min_samples。
	fa.e.evaluate()
	if n := len(fa.emitter.of(event.TypeAlertTriggered)); n != 0 {
		t.Fatalf("集群 1/20 时触发 %d 条告警, want 0", n)
	}

	// 第二个周期集群 2/40 = 5% 命中；随后 node-a 再评估一次验证持续排他。
	fb.e.evaluate()
	fa.e.evaluate()
	total := len(fa.emitter.of(event.TypeAlertTriggered)) + len(fb.emitter.of(event.TypeAlertTriggered))
	if total != 1 {
		t.Errorf("alert.triggered 共 %d 条, want 1", total)
	}
	if got := metricValue(t, fa.c, metricAlertsTriggeredTotal, rules[0].Name); got != "" && got != "0" {
		t.Errorf("未持锁实例 aigate_alerts_triggered_total = %q, want 0", got)
	}
	if got := metricValue(t, fb.c, metricAlertsTriggeredTotal, rules[0].Name); got != "1" {
		t.Errorf("持锁实例 aigate_alerts_triggered_total = %q, want 1", got)
	}
}

// TestFleetLeaderLockIsReentrant 用真实 miniredis + 假时钟复现多 pod 形态：
// 触发 → 冷却期内恢复 → alert.resolved 且 gauge=0 → 随后新事故 → 第二条 alert.triggered；
// 同时断言两个实例并发 Acquire 只有一个首次成功，但持锁者可重入并续期。
func TestFleetLeaderLockIsReentrant(t *testing.T) {
	s, client := newFleetRedis(t)
	const rule = "fleet_recovery"
	cooldown := 10 * time.Minute
	rules := []Rule{{
		Name: rule, Kind: KindErrorRate, Threshold: 0.05,
		Window: windowSpan, MinSamples: 20, Cooldown: cooldown,
	}}
	a := NewAggregator(client, "node-a")
	b := NewAggregator(client, "node-b")
	fx := newEvaluatorFixture(t, rules, a)

	// 两个实例并发首次选主只有一个成功，持锁者重入成功。
	const probe = "reentrancy-probe"
	start := make(chan struct{})
	results := make([]bool, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, agg := range []*Aggregator{a, b} {
		wg.Add(1)
		go func(i int, agg *Aggregator) {
			defer wg.Done()
			<-start
			results[i], errs[i] = agg.Acquire(context.Background(), probe, cooldown)
		}(i, agg)
	}
	close(start)
	wg.Wait()
	winner := -1
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("Acquire(probe, node-%d) 失败: %v", i, errs[i])
		}
		if results[i] {
			if winner != -1 {
				t.Fatal("并发首次选主出现两个持锁者")
			}
			winner = i
		}
	}
	if winner == -1 {
		t.Fatal("并发首次选主没有持锁者")
	}
	holder := []*Aggregator{a, b}[winner]
	loser := []*Aggregator{a, b}[1-winner]
	if ok, err := holder.Acquire(context.Background(), probe, cooldown); err != nil || !ok {
		t.Errorf("持锁者重入 = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := loser.Acquire(context.Background(), probe, cooldown); err != nil || ok {
		t.Errorf("非持锁实例抢锁 = (%v, %v), want (false, nil)", ok, err)
	}

	// 首次事故：集群窗口 2/20 命中，node-a 持锁并触发。
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 1 {
		t.Fatalf("首次事故触发 %d 条, want 1: %+v", n, fx.emitter.all())
	}
	if got := metricValue(t, fx.c, metricAlertState, rule); got != "1" {
		t.Fatalf("首次事故 aigate_alert_state = %q, want 1", got)
	}
	lockKey := lockKeyPrefix + rule
	s.CheckGet(t, lockKey, "node-a")

	// 冷却期内（+5m）条件恢复：窗口数据过期，node-b 仍被排除，node-a 重入后发 resolved。
	advance := windowSpan + time.Second
	fx.clock.advance(advance)
	s.FastForward(advance)
	if ok, err := b.Acquire(context.Background(), rule, cooldown); err != nil || ok {
		t.Errorf("冷却期内其它实例抢锁 = (%v, %v), want (false, nil)", ok, err)
	}
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertResolved)); n != 1 {
		t.Fatalf("冷却期内恢复事件 %d 条, want 1: %+v", n, fx.emitter.all())
	}
	if got := metricValue(t, fx.c, metricAlertState, rule); got != "0" {
		t.Errorf("恢复后 aigate_alert_state = %q, want 0", got)
	}
	if got := s.TTL(lockKey); got != cooldown {
		t.Errorf("持锁者重入后选主键 TTL = %v, want %v（续期）", got, cooldown)
	}

	// 随后新事故（+6m）：持锁者仍可重入，发出第二条 triggered。
	advance = time.Minute - time.Second
	fx.clock.advance(advance)
	s.FastForward(advance)
	fx.seedRequests(2)
	fx.e.evaluate()
	if n := len(fx.emitter.of(event.TypeAlertTriggered)); n != 2 {
		t.Fatalf("新事故后累计触发 %d 条, want 2: %+v", n, fx.emitter.all())
	}
	if got := metricValue(t, fx.c, metricAlertState, rule); got != "1" {
		t.Errorf("新事故 aigate_alert_state = %q, want 1", got)
	}
	if got := metricValue(t, fx.c, metricAlertsTriggeredTotal, rule); got != "2" {
		t.Errorf("aigate_alerts_triggered_total = %q, want 2", got)
	}
}

// TestLocalModeWithoutRedis agg == nil 时用本地 Window() 评估，且 nil client 返回 nil 聚合器。
func TestLocalModeWithoutRedis(t *testing.T) {
	if got := NewAggregator(nil, "node-a"); got != nil {
		t.Errorf("NewAggregator(nil) = %v, want nil", got)
	}
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	if got, want := NewInstanceID(), fmt.Sprintf("%s@%d", host, os.Getpid()); got != want {
		t.Errorf("NewInstanceID() = %q, want %q", got, want)
	}

	fx := newEvaluatorFixture(t, DefaultRules(), nil)
	fx.seedRequests(2)
	warn := captureWarnings(t)
	fx.e.evaluate()
	got := fx.emitter.of(event.TypeAlertTriggered)
	if len(got) != 1 {
		t.Fatalf("单机形态触发 %d 条告警, want 1", len(got))
	}
	if v, ok := got[0]["value"].(float64); !ok || math.Abs(v-0.1) > 1e-9 {
		t.Errorf("告警 value = %v, want 本地窗口错误率 0.1", got[0]["value"])
	}
	if got := metricValue(t, fx.c, metricAlertState, KindErrorRate); got != "1" {
		t.Errorf("aigate_alert_state = %q, want 1", got)
	}
	if warn.Len() > 0 {
		t.Errorf("单机形态不应产生告警日志: %s", warn.String())
	}
}
