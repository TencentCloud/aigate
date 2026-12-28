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
	"sync"
	"time"
)

// 滑动窗口跨度与分桶粒度：最长规则窗口 5m，每秒一个桶，多留一个槽避免环形覆盖。
const (
	windowSpan        = 5 * time.Minute
	windowBucketCount = int(windowSpan/time.Second) + 1 // 301
)

// Window 是按秒分桶的滑动窗口，只做内存互斥操作，不访问 DB/Redis/网络。
// now 为可替换时钟，便于用假时钟测试过期语义。
type Window struct {
	mu      sync.Mutex
	now     func() time.Time
	buckets [windowBucketCount]windowBucket
}

// windowBucket 保存某一 Unix 秒内的累计快照；LatencyBuckets 为累积直方图，
// 长度为桶边界数 + 1（最后一桶是超过最大边界的溢出桶）。
type windowBucket struct {
	second   int64
	valid    bool
	snapshot WindowSnapshot
}

// NewWindow 创建 5m / 1s 的环形桶窗口。
func NewWindow() *Window { return &Window{now: time.Now} }

func (w *Window) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// Observe 把一次观测增量写入当前时刻所在的秒桶；增量不得包含任何 I/O。
func (w *Window) Observe(delta WindowSnapshot) {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := w.bucket(w.clock().Unix())
	addSnapshot(&b.snapshot, delta)
}

// bucket 返回 second 对应的槽；秒变化时重置该槽，保证环形复用不带入旧数据。
func (w *Window) bucket(second int64) *windowBucket {
	idx := second % int64(windowBucketCount)
	if idx < 0 {
		idx += int64(windowBucketCount)
	}
	b := &w.buckets[idx]
	if !b.valid || b.second != second {
		*b = windowBucket{
			second:   second,
			valid:    true,
			snapshot: WindowSnapshot{LatencyBuckets: make([]uint64, len(latencyBucketBounds)+1)},
		}
	}
	return b
}

// Snapshot 只汇总 [now-5m, now] 内的桶，返回逐字段可直接求和的累积快照。
func (w *Window) Snapshot() WindowSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.clock().Unix()
	cutoff := now - int64(windowSpan/time.Second)
	snap := WindowSnapshot{LatencyBuckets: make([]uint64, len(latencyBucketBounds)+1)}
	for i := range w.buckets {
		b := &w.buckets[i]
		if !b.valid || b.second > now || b.second <= cutoff {
			continue
		}
		addSnapshot(&snap, b.snapshot)
	}
	return snap
}

// addSnapshot 逐字段累加两个快照，供窗口汇总与跨实例聚合共用。
func addSnapshot(dst *WindowSnapshot, delta WindowSnapshot) {
	dst.Requests += delta.Requests
	dst.Errors += delta.Errors
	dst.UpstreamAttempts += delta.UpstreamAttempts
	dst.UpstreamFailures += delta.UpstreamFailures
	if len(delta.LatencyBuckets) > len(dst.LatencyBuckets) {
		grown := make([]uint64, len(delta.LatencyBuckets))
		copy(grown, dst.LatencyBuckets)
		dst.LatencyBuckets = grown
	}
	for i, v := range delta.LatencyBuckets {
		dst.LatencyBuckets[i] += v
	}
}

// latencyDelta 返回单次请求耗时对应的累积直方图增量：落入某桶后，
// 该桶及其右侧所有桶各加 1，因此求和结果可直接用于分位估算。
func latencyDelta(seconds float64) []uint64 {
	idx := len(latencyBucketBounds)
	for i, bound := range latencyBucketBounds {
		if seconds <= bound {
			idx = i
			break
		}
	}
	buckets := make([]uint64, len(latencyBucketBounds)+1)
	for i := idx; i < len(buckets); i++ {
		buckets[i] = 1
	}
	return buckets
}

// Quantile 从累积延迟直方图估算分位：命中桶内按上下边界线性插值，
// 超过最大边界的样本封顶在最大边界，空样本或非正分位返回 0。
func (s WindowSnapshot) Quantile(q float64) time.Duration {
	total := uint64(0)
	if n := len(s.LatencyBuckets); n > 0 {
		total = s.LatencyBuckets[n-1]
	}
	if total == 0 || q <= 0 {
		return 0
	}
	if q > 1 {
		q = 1
	}
	rank := q * float64(total)
	prev := uint64(0)
	for i, cum := range s.LatencyBuckets {
		if float64(cum) < rank {
			prev = cum
			continue
		}
		lower, upper := 0.0, latencyBucketBounds[len(latencyBucketBounds)-1]
		switch {
		case i < len(latencyBucketBounds):
			upper = latencyBucketBounds[i]
			if i > 0 {
				lower = latencyBucketBounds[i-1]
			}
		default:
			// 溢出桶没有上界，按最大边界封顶。
			lower = upper
		}
		frac := 1.0
		if count := cum - prev; count > 0 {
			frac = (rank - float64(prev)) / float64(count)
		}
		if frac < 0 {
			frac = 0
		} else if frac > 1 {
			frac = 1
		}
		return time.Duration((lower + frac*(upper-lower)) * float64(time.Second))
	}
	return 0
}
