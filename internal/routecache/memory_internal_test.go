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

package routecache

import (
	"context"
	"testing"
	"time"
)

// newClockMemory 返回注入了可控时钟的进程内实现，用于白盒推进过期时间。
func newClockMemory(t *testing.T) (*memoryCache, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	m := NewMemory().(*memoryCache)
	m.now = func() time.Time { return now }
	return m, &now
}

func TestMemoryEntryExpiresAfterTTL(t *testing.T) {
	m, now := newClockMemory(t)
	ctx := context.Background()

	m.Set(ctx, 1, "sess", "cand")
	if got, ok := m.Get(ctx, 1, "sess"); !ok || got != "cand" {
		t.Fatalf("Get before TTL = (%q, %v), want (\"cand\", true)", got, ok)
	}

	*now = now.Add(ttl - time.Nanosecond)
	if got, ok := m.Get(ctx, 1, "sess"); !ok || got != "cand" {
		t.Fatalf("Get at TTL-1ns = (%q, %v), want (\"cand\", true)", got, ok)
	}

	*now = now.Add(time.Nanosecond) // 恰好 1h：过期
	if got, ok := m.Get(ctx, 1, "sess"); ok || got != "" {
		t.Fatalf("Get at TTL = (%q, %v), want (\"\", false) (expired)", got, ok)
	}
	if _, ok := m.entries[key(1, "sess")]; ok {
		t.Fatal("expired entry must be deleted on read")
	}
}

func TestMemorySetRefreshesTTL(t *testing.T) {
	m, now := newClockMemory(t)
	ctx := context.Background()

	m.Set(ctx, 1, "sess", "cand")
	*now = now.Add(30 * time.Minute)
	m.Set(ctx, 1, "sess", "cand2") // 刷新过期时间
	*now = now.Add(30 * time.Minute)
	if got, ok := m.Get(ctx, 1, "sess"); !ok || got != "cand2" {
		t.Fatalf("Get after refresh = (%q, %v), want (\"cand2\", true)", got, ok)
	}
}

func TestMemoryTurnExpiresAfterTTL(t *testing.T) {
	m, now := newClockMemory(t)
	ctx := context.Background()

	m.SetTurn(ctx, 1, "sess", "t1")
	*now = now.Add(ttl)
	if got, ok := m.GetTurn(ctx, 1, "sess"); ok || got != "" {
		t.Fatalf("GetTurn at TTL = (%q, %v), want (\"\", false)", got, ok)
	}
}
