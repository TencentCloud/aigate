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
	"testing"
	"time"
)

// TestWindowSlidingExpiry 用假时钟推进窗口，验证过期桶不计入、环形槽复用不残留旧数据。
func TestWindowSlidingExpiry(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	now := base
	w := NewWindow()
	w.now = func() time.Time { return now }

	w.Observe(WindowSnapshot{
		Requests: 3, Errors: 1, UpstreamAttempts: 4, UpstreamFailures: 2,
		LatencyBuckets: latencyDelta(0.4),
	})
	now = base.Add(299 * time.Second)
	w.Observe(WindowSnapshot{Requests: 2, LatencyBuckets: latencyDelta(0.02)})

	snap := w.Snapshot()
	if snap.Requests != 5 || snap.Errors != 1 || snap.UpstreamAttempts != 4 || snap.UpstreamFailures != 2 {
		t.Fatalf("窗口内快照 = %+v", snap)
	}
	if len(snap.LatencyBuckets) != len(latencyBucketBounds)+1 || snap.LatencyBuckets[len(snap.LatencyBuckets)-1] != 2 {
		t.Fatalf("延迟桶 = %v", snap.LatencyBuckets)
	}

	// 5m 之前的桶过期：base 秒的观测不再计入。
	now = base.Add(300 * time.Second)
	snap = w.Snapshot()
	if snap.Requests != 2 || snap.Errors != 0 || snap.UpstreamAttempts != 0 || snap.UpstreamFailures != 0 {
		t.Fatalf("过期桶仍计入快照：%+v", snap)
	}
	if snap.LatencyBuckets[len(snap.LatencyBuckets)-1] != 1 || snap.LatencyBuckets[0] != 1 {
		t.Fatalf("过期延迟桶仍计入：%v", snap.LatencyBuckets)
	}

	// 环形槽被复用时旧秒的计数必须清零。
	now = base.Add(301 * time.Second)
	w.Observe(WindowSnapshot{Requests: 7, LatencyBuckets: latencyDelta(0.02)})
	snap = w.Snapshot()
	if snap.Requests != 9 || snap.LatencyBuckets[len(snap.LatencyBuckets)-1] != 2 {
		t.Fatalf("环形槽复用残留旧数据：%+v", snap)
	}

	// 最后一桶也滑出窗口后快照归零（延迟桶长度保持固定）。
	now = base.Add(602 * time.Second)
	snap = w.Snapshot()
	if snap.Requests != 0 || snap.LatencyBuckets[len(snap.LatencyBuckets)-1] != 0 {
		t.Fatalf("全部过期后仍有计数：%+v", snap)
	}
	if len(snap.LatencyBuckets) != len(latencyBucketBounds)+1 {
		t.Fatalf("空快照延迟桶数 = %d", len(snap.LatencyBuckets))
	}
}

// TestWindowQuantile 用 latencyBucketBounds 断言分位按桶边界线性插值。
func TestWindowQuantile(t *testing.T) {
	// 100 个样本全部 <= 50ms：P99 落在第一桶内，接近 49.5ms。
	all := make([]uint64, len(latencyBucketBounds)+1)
	for i := range all {
		all[i] = 100
	}
	got := (WindowSnapshot{LatencyBuckets: all}).Quantile(0.99)
	if got <= 49*time.Millisecond || got > 50*time.Millisecond {
		t.Fatalf("Quantile(0.99) = %v, 期望落在 (49ms, 50ms]", got)
	}

	// 90 个 <= 50ms、10 个落在 (5s,10s]：P99 = 5s + 0.9*(10s-5s) = 9.5s。
	split := make([]uint64, len(latencyBucketBounds)+1)
	for i := 0; i <= 6; i++ {
		split[i] = 90
	}
	for i := 7; i < len(split); i++ {
		split[i] = 100
	}
	got = (WindowSnapshot{LatencyBuckets: split}).Quantile(0.99)
	if got < 9500*time.Millisecond-time.Millisecond || got > 9500*time.Millisecond+time.Millisecond {
		t.Fatalf("Quantile(0.99) = %v, want ~9.5s", got)
	}

	if empty := (WindowSnapshot{}).Quantile(0.99); empty != 0 {
		t.Fatalf("空快照 Quantile = %v, want 0", empty)
	}
	if low := (WindowSnapshot{LatencyBuckets: all}).Quantile(0); low != 0 {
		t.Fatalf("Quantile(0) = %v, want 0", low)
	}
	if max := (WindowSnapshot{LatencyBuckets: all}).Quantile(1); max != 50*time.Millisecond {
		t.Fatalf("Quantile(1) = %v, want 50ms 第一桶上边界", max)
	}
	// 全部样本超过最大边界时，分位封顶在最后一个边界（60s）。
	overflow := make([]uint64, len(latencyBucketBounds)+1)
	overflow[len(overflow)-1] = 100
	if capped := (WindowSnapshot{LatencyBuckets: overflow}).Quantile(0.99); capped != 60*time.Second {
		t.Fatalf("溢出桶 Quantile(0.99) = %v, want 60s", capped)
	}

	// 从真实窗口汇总出的快照也能直接估算分位。
	base := time.Unix(1_700_000_000, 0)
	w := NewWindow()
	w.now = func() time.Time { return base }
	for range 100 {
		w.Observe(WindowSnapshot{Requests: 1, LatencyBuckets: latencyDelta(0.02)})
	}
	snap := w.Snapshot()
	if got := snap.Quantile(0.99); got <= 0 || got > 50*time.Millisecond {
		t.Fatalf("窗口快照 Quantile(0.99) = %v, 期望落在 (0, 50ms]", got)
	}
}

// TestWindowZeroClockBucket 验证假时钟落在 Unix 秒 0 时该槽仍被识别。
func TestWindowZeroClockBucket(t *testing.T) {
	w := NewWindow()
	w.now = func() time.Time { return time.Unix(0, 0) }
	w.Observe(WindowSnapshot{Requests: 2, LatencyBuckets: latencyDelta(0.01)})
	if snap := w.Snapshot(); snap.Requests != 2 || snap.LatencyBuckets[0] != 1 {
		t.Fatalf("Unix 秒 0 的桶未被计入：%+v", snap)
	}
}

// TestWindowObservationIsMemoryOnly 并发观测只做互斥累加，不产生额外样本。
func TestWindowObservationIsMemoryOnly(t *testing.T) {
	w := NewWindow()
	base := time.Unix(1_700_000_000, 0)
	w.now = func() time.Time { return base }
	const n = 50
	done := make(chan struct{})
	for range n {
		go func() {
			w.Observe(WindowSnapshot{Requests: 1, LatencyBuckets: latencyDelta(0.01)})
			done <- struct{}{}
		}()
	}
	for range n {
		<-done
	}
	snap := w.Snapshot()
	if snap.Requests != n || snap.LatencyBuckets[len(snap.LatencyBuckets)-1] != n {
		t.Fatalf("并发观测丢失：%+v", snap)
	}
}
