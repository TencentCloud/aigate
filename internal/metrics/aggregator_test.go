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

package metrics_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"aigate/internal/metrics"
)

// 累积直方图桶数：10 个延迟边界 + 1 个溢出桶。
const (
	snapshotBucketCount = 11
	// 上报快照的短 TTL：3 * evalInterval（10s 评估周期），远小于 5m 窗口。
	publishTTLTest = 30 * time.Second
)

// newSharedRedis 启动 miniredis 并返回共享 client，模拟多 pod 共用一个 Redis。
func newSharedRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	s := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: s.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return s, client
}

// filledBuckets 构造长度为 11 的累积直方图，每个桶取不同值以便验证逐字段求和。
func filledBuckets(base uint64) []uint64 {
	buckets := make([]uint64, snapshotBucketCount)
	for i := range buckets {
		buckets[i] = base + uint64(i)
	}
	return buckets
}

// lostPublishReply 让客户端在 Redis 已执行事务后「丢失」回复：模拟 500ms ctx
// 到期/断连导致 Publish 返回 error，但服务端两条命令都已生效。
type lostPublishReply struct{}

func (lostPublishReply) DialHook(next redis.DialHook) redis.DialHook { return next }
func (lostPublishReply) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return next
}
func (lostPublishReply) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		err := next(ctx, cmds)
		if !isWindowWrite(cmds) {
			return err
		}
		return errors.New("injected publish reply loss")
	}
}

// isWindowWrite 只命中「HSET + EXPIRE 同一批」的上报事务，不影响连接初始化等其它 pipeline。
func isWindowWrite(cmds []redis.Cmder) bool {
	var hset, expire bool
	for _, cmd := range cmds {
		switch cmd.Name() {
		case "hset":
			hset = true
		case "expire":
			expire = true
		}
	}
	return hset && expire
}

// TestAggregatorFleetSumsInstances 两个实例各上报一份快照，Fleet 应为逐字段求和。
func TestAggregatorFleetSumsInstances(t *testing.T) {
	s, client := newSharedRedis(t)
	a := metrics.NewAggregator(client, "node-a")
	b := metrics.NewAggregator(client, "node-b")
	if a == nil || b == nil {
		t.Fatal("带 client 的 NewAggregator 不应返回 nil")
	}
	ctx := context.Background()
	sa := metrics.WindowSnapshot{
		Requests: 20, Errors: 2, UpstreamAttempts: 30, UpstreamFailures: 3,
		LatencyBuckets: filledBuckets(1),
	}
	sb := metrics.WindowSnapshot{
		Requests: 7, Errors: 1, UpstreamAttempts: 9, UpstreamFailures: 4,
		LatencyBuckets: filledBuckets(11),
	}
	if err := a.Publish(ctx, sa); err != nil {
		t.Fatalf("Publish(node-a) 失败: %v", err)
	}
	if err := b.Publish(ctx, sb); err != nil {
		t.Fatalf("Publish(node-b) 失败: %v", err)
	}
	got, err := a.Fleet(ctx)
	if err != nil {
		t.Fatalf("Fleet 失败: %v", err)
	}
	wantBuckets := make([]uint64, snapshotBucketCount)
	for i := range wantBuckets {
		wantBuckets[i] = sa.LatencyBuckets[i] + sb.LatencyBuckets[i]
	}
	want := metrics.WindowSnapshot{
		Requests: 27, Errors: 3, UpstreamAttempts: 39, UpstreamFailures: 7,
		LatencyBuckets: wantBuckets,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Fleet = %+v, want %+v", got, want)
	}

	// 键格式、紧凑编码与上报 TTL 的固定口径。
	for _, key := range []string{"aigate:alert:window:node-a", "aigate:alert:window:node-b"} {
		if !s.Exists(key) {
			t.Errorf("窗口键 %q 不存在", key)
		}
		if got := s.TTL(key); got != publishTTLTest {
			t.Errorf("窗口键 %q TTL = %v, want %v", key, got, publishTTLTest)
		}
	}
	if got := s.HGet("aigate:alert:window:node-a", "requests"); got != "20" {
		t.Errorf("requests 字段 = %q, want 20", got)
	}
	if got := strings.Split(s.HGet("aigate:alert:window:node-a", "buckets"), ","); len(got) != snapshotBucketCount {
		t.Errorf("buckets 编码桶数 = %d, want %d: %v", len(got), snapshotBucketCount, got)
	}
}

// TestAggregatorAcquireIsExclusive 同一规则的并发选主只有一个实例持锁。
func TestAggregatorAcquireIsExclusive(t *testing.T) {
	s, client := newSharedRedis(t)
	const rule = "error_rate"
	const ttl = 10 * time.Minute
	const n = 8
	aggs := make([]*metrics.Aggregator, n)
	for i := range aggs {
		aggs[i] = metrics.NewAggregator(client, fmt.Sprintf("node-%d", i))
	}
	start := make(chan struct{})
	results := make([]bool, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range aggs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = aggs[i].Acquire(context.Background(), rule, ttl)
		}(i)
	}
	close(start)
	wg.Wait()
	winners, winnerIdx := 0, -1
	for i := range results {
		if errs[i] != nil {
			t.Errorf("Acquire(node-%d) 失败: %v", i, errs[i])
			continue
		}
		if results[i] {
			winners++
			winnerIdx = i
		}
	}
	if winners != 1 {
		t.Fatalf("持锁实例数 = %d, want 1", winners)
	}
	lockKey := "aigate:alert:lock:" + rule
	s.CheckGet(t, lockKey, fmt.Sprintf("node-%d", winnerIdx))
	if got := s.TTL(lockKey); got != ttl {
		t.Errorf("选主键 TTL = %v, want %v", got, ttl)
	}

	// 持锁者重入成功并续期；其它实例在 TTL 内仍被排除。
	s.FastForward(ttl / 2)
	if ok, err := aggs[winnerIdx].Acquire(context.Background(), rule, ttl); err != nil || !ok {
		t.Errorf("持锁者重入 = (%v, %v), want (true, nil)", ok, err)
	}
	if got := s.TTL(lockKey); got != ttl {
		t.Errorf("重入后选主键 TTL = %v, want %v（续期）", got, ttl)
	}
	if ok, err := aggs[(winnerIdx+1)%n].Acquire(context.Background(), rule, ttl); err != nil || ok {
		t.Errorf("锁期内其它实例抢锁 = (%v, %v), want (false, nil)", ok, err)
	}

	// 锁 TTL 过后释放，可重新被选主。
	s.FastForward(ttl + time.Second)
	ok, err := aggs[0].Acquire(context.Background(), rule, ttl)
	if err != nil || !ok {
		t.Errorf("冷却结束后的选主 = (%v, %v), want (true, nil)", ok, err)
	}
}

// TestAggregatorExpiry TTL 过后 Fleet 不应再含旧实例的增量。
func TestAggregatorExpiry(t *testing.T) {
	s, client := newSharedRedis(t)
	a := metrics.NewAggregator(client, "stale")
	b := metrics.NewAggregator(client, "fresh")
	ctx := context.Background()
	stale := metrics.WindowSnapshot{Requests: 100, Errors: 100, LatencyBuckets: filledBuckets(5)}
	if err := a.Publish(ctx, stale); err != nil {
		t.Fatalf("Publish(stale) 失败: %v", err)
	}
	if got, err := a.Fleet(ctx); err != nil || got.Requests != 100 {
		t.Fatalf("过期前 Fleet = (%+v, %v), want Requests=100", got, err)
	}

	s.FastForward(publishTTLTest + time.Second)
	if s.Exists("aigate:alert:window:stale") {
		t.Errorf("超过 %v 后旧实例键仍存在", publishTTLTest)
	}
	if got, err := b.Fleet(ctx); err != nil {
		t.Fatalf("全部过期后 Fleet 失败: %v", err)
	} else if got.Requests != 0 || got.Errors != 0 || len(got.LatencyBuckets) != snapshotBucketCount {
		t.Errorf("全部过期后 Fleet = %+v, want 零快照", got)
	}

	fresh := metrics.WindowSnapshot{Requests: 3, Errors: 1, LatencyBuckets: make([]uint64, snapshotBucketCount)}
	if err := b.Publish(ctx, fresh); err != nil {
		t.Fatalf("Publish(fresh) 失败: %v", err)
	}
	got, err := b.Fleet(ctx)
	if err != nil {
		t.Fatalf("Fleet 失败: %v", err)
	}
	if !reflect.DeepEqual(got, fresh) {
		t.Errorf("Fleet = %+v, want 仅新实例 %+v", got, fresh)
	}
	if got.Requests != fresh.Requests || got.Errors != fresh.Errors {
		t.Errorf("%v 后旧实例增量仍被 Fleet 计入求和: %+v, want %+v", publishTTLTest, got, fresh)
	}
}

// TestAggregatorFailOpen Redis 不可用时三个方法都返回 error，不 panic、不静默成功。
func TestAggregatorFailOpen(t *testing.T) {
	s, client := newSharedRedis(t)
	agg := metrics.NewAggregator(client, "node-a")
	s.Close()
	ctx := context.Background()
	if err := agg.Publish(ctx, metrics.WindowSnapshot{Requests: 1, LatencyBuckets: make([]uint64, snapshotBucketCount)}); err == nil {
		t.Error("Publish 在 Redis 关闭后应返回 error")
	}
	if _, err := agg.Fleet(ctx); err == nil {
		t.Error("Fleet 在 Redis 关闭后应返回 error")
	}
	if ok, err := agg.Acquire(ctx, "error_rate", time.Minute); err == nil || ok {
		t.Errorf("Acquire 在 Redis 关闭后 = (%v, %v), want (false, error)", ok, err)
	}
}

// TestAggregatorPublishErrorLeavesNoOrphanKey 回复丢失导致 Publish 返回 error 时，
// 窗口键仍应带 TTL：否则带 PID 的实例 ID 重启后永不刷新，旧快照会被 Fleet 永久计入。
func TestAggregatorPublishErrorLeavesNoOrphanKey(t *testing.T) {
	s, client := newSharedRedis(t)
	client.AddHook(lostPublishReply{})
	agg := metrics.NewAggregator(client, "node-a")
	ctx := context.Background()
	snap := metrics.WindowSnapshot{Requests: 100, Errors: 100, LatencyBuckets: filledBuckets(5)}
	if err := agg.Publish(ctx, snap); err == nil {
		t.Fatal("回复丢失注入未生效：Publish 应返回 error 供评估器 fail-open")
	}
	key := "aigate:alert:window:node-a"
	if !s.Exists(key) {
		t.Fatal("HSET 应已被 Redis 执行")
	}
	if got := s.TTL(key); got != publishTTLTest {
		t.Errorf("Publish 返回 error 后窗口键 TTL = %v, want %v（不得出现永不过期的孤儿键）", got, publishTTLTest)
	}

	// 短 TTL 到期后该实例快照不再进入 Fleet 求和。
	s.FastForward(publishTTLTest + time.Second)
	if s.Exists(key) {
		t.Error("孤儿键在短 TTL 后仍存在")
	}
	got, err := agg.Fleet(ctx)
	if err != nil {
		t.Fatalf("Fleet 失败: %v", err)
	}
	if got.Requests != 0 || got.Errors != 0 {
		t.Errorf("旧实例快照仍被 Fleet 计入: %+v, want 零快照", got)
	}
}
