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

// 本文件实现回调事件的异步投递器：有界队列 + 单 consumer + 满即丢 + 按批次/周期刷写。
// 数据面中间件在请求路径上同步调用 Submit，因此 Submit 绝不阻塞、绝不 panic；
// 投递失败只告警，绝不影响数据面。除 BatchSize 外与 requestlog.Writer 保持同口径。

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// QueueCapacity 是待投递队列容量；满即丢弃（容忍极低概率丢失，不拖慢请求）。
	QueueCapacity = 256
	// BatchSize 是单次 Deliver 的最大事件数，达到即刷写。
	// Event 含请求/响应全文，单条体积远大于日志行，32 条批次控制单请求体积与内存峰值。
	BatchSize = 32
	// BatchBytesLimit 是单次 Deliver 的正文体积预算（按输入+输出字节累计），超出即先刷写，
	// 避免一个 POST 达数十 MiB 被摄取端以 413 整批拒绝。
	BatchBytesLimit = 8 << 20
	// BatchInterval 是未凑满一批时的最长等待，到点刷写当前批次。
	BatchInterval = 2 * time.Second
)

// Dispatcher 有界队列 + 单 consumer 的异步批量投递器，实现 Sink。
type Dispatcher struct {
	p       Plugin
	ch      chan Event
	done    chan struct{}
	dropped atomic.Int64

	// batchInterval 允许测试注入更短周期（生产由 BatchInterval 初始化）。
	batchInterval time.Duration
	// batchBytesLimit 允许测试注入更小体积预算（生产由 BatchBytesLimit 初始化）。
	batchBytesLimit int

	startOnce sync.Once
	stopOnce  sync.Once

	// mu/closed 保护「Submit 发送」与「Stop 关闭」的竞争：
	// Submit 持读锁发送，Stop 持写锁置位并 close(ch)，避免 send on closed channel。
	mu     sync.RWMutex
	closed bool
}

// 编译期断言：Dispatcher 必须实现 Sink。
var _ Sink = (*Dispatcher)(nil)

// NewDispatcher 创建投递器；消费循环由 Start 启动。
func NewDispatcher(p Plugin) *Dispatcher {
	return &Dispatcher{
		p:               p,
		ch:              make(chan Event, QueueCapacity),
		done:            make(chan struct{}),
		batchInterval:   BatchInterval,
		batchBytesLimit: BatchBytesLimit,
	}
}

// Submit 投递一条事件并实现 Sink：队列满或已关闭时丢弃并计数，绝不阻塞。
//
// 发送必须非阻塞：Submit 持读锁发送，一旦阻塞等待会与 Stop 的写锁互等；
// closed 分支不告警是刻意的，关停期本就不再接收事件，刷日志没有意义。
func (d *Dispatcher) Submit(e Event) {
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		d.dropped.Add(1)
		return
	}
	select {
	case d.ch <- e:
		d.mu.RUnlock()
	default:
		d.mu.RUnlock()
		n := d.dropped.Add(1)
		slog.Warn("callback queue full, dropping event", "dropped_total", n)
	}
}

// Dropped 返回累计丢弃条数。
func (d *Dispatcher) Dropped() int64 {
	return d.dropped.Load()
}

// Start 启动消费 goroutine（重复调用为空操作）。
func (d *Dispatcher) Start() {
	d.startOnce.Do(func() { go d.loop() })
}

// Stop 关闭队列并等待排空；ctx 到期仍未排空时放行。重复调用为空操作。
// 排空结束（或 ctx 放行）后调用 p.Close()（ctx 放行时 Deliver 可能仍在飞行）。
func (d *Dispatcher) Stop(ctx context.Context) {
	d.stopOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		close(d.ch)
		d.mu.Unlock()
		d.Start() // 保证 consumer 一定运行、channel 一定排空、done 一定关闭
		select {
		case <-d.done:
		case <-ctx.Done():
			// 超时放行：consumer 可能仍卡在 Deliver，队列里未投递的事件随进程退出丢失；
			// 只补一条可见性告警，不改变停机顺序与预算，Close 仍在下方照常调用。
			slog.Warn("callback dispatcher stop timed out, undelivered events may be lost", "dropped", d.Dropped())
		}
		if err := d.p.Close(); err != nil {
			slog.Warn("callback close plugin failed", "error", err)
		}
	})
}

// loop 是唯一 consumer：按批次或周期刷写，channel 关闭后清空剩余并返回。
func (d *Dispatcher) loop() {
	defer close(d.done)
	ctx := context.Background()
	batch := make([]Event, 0, BatchSize)
	batchBytes := 0
	ticker := time.NewTicker(d.batchInterval)
	defer ticker.Stop()

	// flush 把当前批次交给插件；失败只告警、不重试、不中断消费。
	// 刷写后换一个新切片，保证交给插件的批次不会被后续 append 覆盖。
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := d.p.Deliver(ctx, batch); err != nil {
			slog.Warn("callback deliver batch failed", "error", err, "events", len(batch))
		}
		batch = make([]Event, 0, BatchSize)
		batchBytes = 0
	}

	for {
		select {
		case e, ok := <-d.ch:
			if !ok {
				flush() // 排空：提交最后不足一批的事件
				return
			}
			// 正文体积超预算时先刷写已有批次；单条超预算的事件独占一批，不拆分。
			size := len(e.Input) + len(e.Output)
			if len(batch) > 0 && batchBytes+size > d.batchBytesLimit {
				flush()
			}
			batch = append(batch, e)
			batchBytes += size
			if len(batch) >= BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}
