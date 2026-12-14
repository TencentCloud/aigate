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
	"testing"
)

func TestObserveWithoutCollectorIsNoop(t *testing.T) {
	Observe(context.Background(), Facts{APIKeyID: 1}) // 不得 panic
}

func TestCollectorLastWinsAndCountsAttempts(t *testing.T) {
	c := &collector{}
	ctx := withCollector(context.Background(), c)

	Observe(ctx, Facts{APIKeyID: 1, ModelResolved: "m1"})
	Observe(ctx, Facts{APIKeyID: 2, ModelResolved: "m2"})

	f, attempts, ok := c.snapshot()
	if !ok || attempts != 2 {
		t.Fatalf("snapshot = (%+v, %d, %v)，want attempts=2 ok=true", f, attempts, ok)
	}
	if f.APIKeyID != 2 || f.ModelResolved != "m2" {
		t.Errorf("后写应覆盖，实得 %+v", f)
	}
}

func TestCollectorEmptySnapshot(t *testing.T) {
	c := &collector{}
	if _, _, ok := c.snapshot(); ok {
		t.Fatal("未 Observe 时 snapshot 应返回 ok=false")
	}
}

func TestObserveDerivedContext(t *testing.T) {
	c := &collector{}
	ctx := withCollector(context.Background(), c)
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	Observe(child, Facts{APIKeyID: 9})
	if f, _, ok := c.snapshot(); !ok || f.APIKeyID != 9 {
		t.Fatalf("派生的 ctx 应继承收集器，实得 %+v ok=%v", f, ok)
	}
}
