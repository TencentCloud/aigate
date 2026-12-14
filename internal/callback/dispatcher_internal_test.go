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

package callback

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"
)

// fakePlugin 记录 Deliver 收到的批次。
// events 直接保存、不做防御性拷贝：Dispatcher 每次刷写后都会换新切片，
// 已交付的批次不会被后续 append 覆盖（满批用例负责守住这个不变量）。
type fakePlugin struct {
	mu       sync.Mutex
	batches  [][]Event
	calls    int
	failNext bool
}

func (*fakePlugin) Name() string { return "fake" }

func (*fakePlugin) Init(context.Context, json.RawMessage) error { return nil }

func (f *fakePlugin) Deliver(_ context.Context, events []Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failNext {
		f.failNext = false
		return errors.New("fake deliver failure")
	}
	f.batches = append(f.batches, events)
	return nil
}

func (*fakePlugin) Close() error { return nil }

func (f *fakePlugin) delivered() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, b := range f.batches {
		n += len(b)
	}
	return n
}

func (f *fakePlugin) deliverCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// waitFor 轮询 cond 直到为真或超时（2s），避免用固定 sleep 猜测刷写时机。
func waitFor(cond func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
	return true
}

func TestDispatcherFlushesOnInterval(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		d.Stop(stopCtx)
	})
	d.Start()
	d.Submit(Event{ID: "a"})
	d.Submit(Event{ID: "b"})

	if !waitFor(func() bool { return p.delivered() >= 2 }) {
		t.Fatalf("10ms 后应刷写一批 2 条，实得 %d", p.delivered())
	}
}

func TestDispatcherStopDrains(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = time.Hour
	d.Start()
	d.Submit(Event{ID: "x"})
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d.Stop(stopCtx)
	if p.delivered() != 1 {
		t.Fatalf("Stop 应排空剩余事件，实得 %d", p.delivered())
	}
}

func TestDispatcherSubmitAfterStopDrops(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = time.Hour
	d.Start()
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d.Stop(stopCtx)
	d.Submit(Event{ID: "late"})
	if d.Dropped() != 1 {
		t.Fatalf("Stop 后 Submit 应计入丢弃，实得 %d", d.Dropped())
	}
}

func TestDispatcherStartIdempotent(t *testing.T) {
	d := NewDispatcher(&fakePlugin{})
	d.batchInterval = time.Hour
	d.Start()
	d.Start()
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d.Stop(stopCtx)
}

func TestDispatcherFlushesFullBatch(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = time.Hour
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		d.Stop(stopCtx)
	})
	d.Start()
	for i := 0; i < BatchSize; i++ {
		d.Submit(Event{ID: strconv.Itoa(i)})
	}
	if !waitFor(func() bool { return p.delivered() >= BatchSize }) {
		t.Fatalf("满批应立即刷写 %d 条，实得 %d", BatchSize, p.delivered())
	}

	// 再灌一批：若 consumer 复用旧切片 append，第一批内容会被覆盖。
	for i := 0; i < BatchSize; i++ {
		d.Submit(Event{ID: strconv.Itoa(BatchSize + i)})
	}
	if !waitFor(func() bool { return p.delivered() >= 2*BatchSize }) {
		t.Fatalf("第二批应立即刷写，实得 %d", p.delivered())
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.batches[0]) != BatchSize {
		t.Fatalf("首批应有 %d 条，实得 %d", BatchSize, len(p.batches[0]))
	}
	for i, e := range p.batches[0] {
		if e.ID != strconv.Itoa(i) {
			t.Fatalf("首批第 %d 条 ID = %q，已被后续批次覆盖", i, e.ID)
		}
	}
}

func TestDispatcherFlushesOnByteBudget(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = time.Hour
	d.batchBytesLimit = 1 << 10
	d.Start()
	d.Submit(Event{ID: "a", Input: make([]byte, 800)})
	d.Submit(Event{ID: "b", Input: make([]byte, 800)})

	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d.Stop(stopCtx)

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.batches) != 2 {
		t.Fatalf("超预算应拆成两批，实得 %d 批：%+v", len(p.batches), p.batches)
	}
	for i, want := range []string{"a", "b"} {
		if len(p.batches[i]) != 1 || p.batches[i][0].ID != want {
			t.Fatalf("第 %d 批应只含 %q，实得 %+v", i, want, p.batches[i])
		}
	}
}

func TestDispatcherDropsWhenQueueFull(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = time.Hour
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		d.Stop(stopCtx) // 排空队列里剩余的 256 条
	})

	// 不调用 Start：没有 consumer，队列灌满后继续提交只会走丢弃分支。
	for i := 0; i < QueueCapacity+10; i++ {
		d.Submit(Event{ID: "x"})
	}
	if got := d.Dropped(); got != 10 {
		t.Fatalf("队列满后应丢弃 10 条，实得 %d", got)
	}
}

func TestDispatcherContinuesAfterDeliverError(t *testing.T) {
	p := &fakePlugin{failNext: true}
	d := NewDispatcher(p)
	d.batchInterval = time.Hour
	d.Start()
	// 凑满一批触发立刷；这一批被插件报错吞掉，不应进入 batches。
	for i := 0; i < BatchSize; i++ {
		d.Submit(Event{ID: "fail"})
	}
	if !waitFor(func() bool { return p.deliverCalls() >= 1 }) {
		t.Fatal("满批后应发生一次 Deliver 调用")
	}

	d.Submit(Event{ID: "ok"})
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d.Stop(stopCtx)

	if p.delivered() != 1 {
		t.Fatalf("失败后应继续投递后续事件，实得 %d", p.delivered())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.batches) != 1 || len(p.batches[0]) != 1 || p.batches[0][0].ID != "ok" {
		t.Fatalf("第二批应只含 ok 事件，实得 %+v", p.batches)
	}
}

func TestDispatcherConcurrentSubmitStop(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = time.Millisecond
	d.Start()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				d.Submit(Event{ID: "x"})
			}
		}()
	}
	d.Stop(context.Background())
	wg.Wait()
	if got := int64(p.delivered()) + d.Dropped(); got != 4000 {
		t.Fatalf("事件必须守恒（delivered+dropped），实得 %d", got)
	}
}

// blockingPlugin 的 Deliver 阻塞到 test 放行，用于构造「Stop 超时时 Deliver 仍在飞行」。
type blockingPlugin struct {
	entered chan struct{} // Deliver 首次进入时关闭
	release chan struct{} // test 放行 Deliver
	closed  chan struct{} // Close 被调用时关闭
}

func (*blockingPlugin) Name() string                                { return "blocking" }
func (*blockingPlugin) Init(context.Context, json.RawMessage) error { return nil }

func (p *blockingPlugin) Deliver(_ context.Context, _ []Event) error {
	close(p.entered)
	<-p.release
	return nil
}

func (p *blockingPlugin) Close() error {
	close(p.closed)
	return nil
}

// Stop 的 ctx 到期时放行：不 panic、不阻塞调用方，且无论 Deliver 仍在飞行都调用 Close。
func TestDispatcherStopTimeoutStillCloses(t *testing.T) {
	p := &blockingPlugin{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		closed:  make(chan struct{}),
	}
	d := NewDispatcher(p)
	d.batchInterval = time.Millisecond
	d.Start()
	d.Submit(Event{ID: "x"})
	select {
	case <-p.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Deliver 未进入阻塞")
	}
	// 测试结束放行 Deliver，避免 consumer goroutine 泄漏。
	t.Cleanup(func() { close(p.release) })

	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	d.Stop(stopCtx)
	select {
	case <-p.closed:
	default:
		t.Fatal("Stop 超时放行后仍应调用 plugin.Close()")
	}
}
