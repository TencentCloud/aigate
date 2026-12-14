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
	"sync"
	"testing"
	"time"
)

// fakePlugin 记录 Deliver 收到的批次。
type fakePlugin struct {
	mu      sync.Mutex
	batches [][]Event
}

func (*fakePlugin) Name() string { return "fake" }

func (*fakePlugin) Init(context.Context, json.RawMessage) error { return nil }

func (f *fakePlugin) Deliver(_ context.Context, events []Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, append([]Event(nil), events...))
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

func TestDispatcherFlushesOnInterval(t *testing.T) {
	p := &fakePlugin{}
	d := NewDispatcher(p)
	d.batchInterval = 10 * time.Millisecond
	d.Start()
	d.Submit(Event{ID: "a"})
	d.Submit(Event{ID: "b"})

	deadline := time.Now().Add(2 * time.Second)
	for p.delivered() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("10ms 后应刷写一批 2 条，实得 %d", p.delivered())
		}
		time.Sleep(5 * time.Millisecond)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d.Stop(stopCtx)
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
