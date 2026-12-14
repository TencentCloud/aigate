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
	"sync"
)

// 本文件实现请求级事实收集器：中间件在 ctx 注入，数据面记账点通过 Observe 写入，
// 请求结束后由中间件 snapshot。收集器只服务单次请求，并发写入用互斥锁保护。

// collector 保存一次请求的结构化事实；多次 Observe 时后写覆盖并累计尝试次数。
type collector struct {
	mu       sync.Mutex
	facts    Facts
	attempts int
}

type collectorKey struct{}

// withCollector 把收集器挂到 ctx；仅中间件使用。
func withCollector(ctx context.Context, c *collector) context.Context {
	return context.WithValue(ctx, collectorKey{}, c)
}

// Observe 由数据面记账点（proxy.logUsage）调用：把一次上游尝试的事实写入请求级收集器。
// 收集器不存在（回调未启用或不在采集中间件之下）时为空操作。
func Observe(ctx context.Context, f Facts) {
	c, _ := ctx.Value(collectorKey{}).(*collector)
	if c == nil {
		return
	}
	c.mu.Lock()
	c.facts = f
	c.attempts++
	c.mu.Unlock()
}

// snapshot 返回最后一次事实与尝试次数；从未 Observe 时 ok=false。
func (c *collector) snapshot() (Facts, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.attempts == 0 {
		return Facts{}, 0, false
	}
	return c.facts, c.attempts, true
}
