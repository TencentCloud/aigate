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
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis 键前缀与超时口径：window 键保存实例 5m 快照，lock 键按规则选主。
const (
	alertKeyPrefix  = "aigate:alert:"
	windowKeyPrefix = alertKeyPrefix + "window:"
	lockKeyPrefix   = alertKeyPrefix + "lock:"
	// 上报快照的短 TTL：覆盖 3 个评估周期的抖动，且远小于 5m 窗口，
	// 实例停摆后旧快照不会被长期计入 Fleet 求和。
	publishTTL   = 3 * evalInterval
	redisTimeout = 500 * time.Millisecond
	scanCount    = 100
)

// HSET 字段名：4 个计数用十进制字符串，buckets 是累积桶的逗号分隔紧凑编码。
const (
	fieldRequests         = "requests"
	fieldErrors           = "errors"
	fieldUpstreamAttempts = "upstream_attempts"
	fieldUpstreamFailures = "upstream_failures"
	fieldBuckets          = "buckets"
)

// Aggregator 用共享 Redis 汇总各实例的窗口快照并做规则级选主，实现 AlertAggregator。
// 命令只在评估循环里发生，错误原样返回由评估器 fail-open。
type Aggregator struct {
	client   *redis.Client
	instance string
}

var _ AlertAggregator = (*Aggregator)(nil)

// NewAggregator 创建聚合器；client 为 nil 时返回 nil，表示单机形态直接用本地窗口。
func NewAggregator(client *redis.Client, instance string) *Aggregator {
	if client == nil {
		return nil
	}
	return &Aggregator{client: client, instance: instance}
}

// NewInstanceID 返回进程启动生成的稳定标识 hostname@pid。
func NewInstanceID() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return fmt.Sprintf("%s@%d", host, os.Getpid())
}

// Publish 用 TxPipeline 把 HSET 与 EXPIRE 一次提交：Redis 会执行事务内的两条命令，
// 即使客户端因超时/断连丢失 EXEC 回复，窗口键也一定带 TTL，不会留下永不过期的孤儿键
// （实例 ID 含 PID，重启不会再刷新旧键）。错误仍原样返回由评估器 fail-open。
func (a *Aggregator) Publish(ctx context.Context, s WindowSnapshot) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	key := windowKeyPrefix + a.instance
	pipe := a.client.TxPipeline()
	pipe.HSet(ctx, key, encodeSnapshot(s))
	pipe.Expire(ctx, key, publishTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("publish alert window: %w", err)
	}
	return nil
}

// Fleet 遍历全部实例窗口键并逐字段求和；SCAN 可能重复返回同一个键，故去重。
// 扫描期间刚过期的键 HGETALL 为空，直接跳过。
func (a *Aggregator) Fleet(ctx context.Context) (WindowSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	fleet := WindowSnapshot{LatencyBuckets: make([]uint64, len(latencyBucketBounds)+1)}
	seen := make(map[string]struct{})
	var cursor uint64
	for {
		keys, next, err := a.client.Scan(ctx, cursor, windowKeyPrefix+"*", scanCount).Result()
		if err != nil {
			return WindowSnapshot{}, fmt.Errorf("scan alert window keys: %w", err)
		}
		for _, key := range keys {
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			fields, err := a.client.HGetAll(ctx, key).Result()
			if err != nil {
				return WindowSnapshot{}, fmt.Errorf("read alert window %q: %w", key, err)
			}
			if len(fields) == 0 {
				continue
			}
			snap, err := decodeSnapshot(fields)
			if err != nil {
				return WindowSnapshot{}, fmt.Errorf("decode alert window %q: %w", key, err)
			}
			addSnapshot(&fleet, snap)
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	return fleet, nil
}

// acquireScript 是可重入选主：持锁者（GET == instance）直接续期并返回 1，
// 其它实例仅在键不存在时 SET NX EX <cooldown秒> 抢锁；两步在 Lua 内原子执行，
// 避免「检查持有者」与「续期/抢锁」之间被别的实例插入。
var acquireScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	redis.call("EXPIRE", KEYS[1], ARGV[2])
	return 1
end
if redis.call("SET", KEYS[1], ARGV[1], "NX", "EX", ARGV[2]) then
	return 1
end
return 0
`)

// Acquire 选出唯一执行状态机的实例：锁 TTL 取规则 cooldown，持锁者每次评估可重入并续期，
// 因此恢复与新事故都能推进；其它实例在 TTL 内仍被排除。
func (a *Aggregator) Acquire(ctx context.Context, rule string, ttl time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	seconds := int64(ttl / time.Second)
	if seconds < 1 {
		// Redis EX 的最小单位是 1 秒；规则 cooldown 已在加载期校验为正。
		seconds = 1
	}
	n, err := acquireScript.Run(ctx, a.client, []string{lockKeyPrefix + rule}, a.instance, seconds).Int64()
	if err != nil {
		return false, fmt.Errorf("acquire alert leader lock: %w", err)
	}
	return n == 1, nil
}

// encodeSnapshot 把快照编码成 4 个十进制计数与 11 个累积桶的逗号分隔值。
func encodeSnapshot(s WindowSnapshot) map[string]string {
	buckets := make([]string, len(latencyBucketBounds)+1)
	for i := range buckets {
		var v uint64
		if i < len(s.LatencyBuckets) {
			v = s.LatencyBuckets[i]
		}
		buckets[i] = strconv.FormatUint(v, 10)
	}
	return map[string]string{
		fieldRequests:         strconv.FormatInt(s.Requests, 10),
		fieldErrors:           strconv.FormatInt(s.Errors, 10),
		fieldUpstreamAttempts: strconv.FormatInt(s.UpstreamAttempts, 10),
		fieldUpstreamFailures: strconv.FormatInt(s.UpstreamFailures, 10),
		fieldBuckets:          strings.Join(buckets, ","),
	}
}

// decodeSnapshot 解析 HGETALL 结果；字段缺失或格式非法时返回错误交由评估器回落。
func decodeSnapshot(fields map[string]string) (WindowSnapshot, error) {
	var s WindowSnapshot
	for _, f := range []struct {
		name string
		dst  *int64
	}{
		{fieldRequests, &s.Requests},
		{fieldErrors, &s.Errors},
		{fieldUpstreamAttempts, &s.UpstreamAttempts},
		{fieldUpstreamFailures, &s.UpstreamFailures},
	} {
		raw, ok := fields[f.name]
		if !ok {
			return WindowSnapshot{}, fmt.Errorf("missing field %q", f.name)
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return WindowSnapshot{}, fmt.Errorf("parse field %q: %w", f.name, err)
		}
		*f.dst = v
	}
	raw, ok := fields[fieldBuckets]
	if !ok {
		return WindowSnapshot{}, fmt.Errorf("missing field %q", fieldBuckets)
	}
	parts := strings.Split(raw, ",")
	if len(parts) != len(latencyBucketBounds)+1 {
		return WindowSnapshot{}, fmt.Errorf("invalid latency bucket count %d", len(parts))
	}
	s.LatencyBuckets = make([]uint64, len(parts))
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return WindowSnapshot{}, fmt.Errorf("parse latency bucket %d: %w", i, err)
		}
		s.LatencyBuckets[i] = v
	}
	return s, nil
}
