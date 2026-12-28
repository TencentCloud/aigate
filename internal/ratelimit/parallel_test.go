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

package ratelimit_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"aigate/internal/ratelimit"
)

func TestMemory_ParallelAcquireReleaseAndLimit(t *testing.T) {
	lim := newTestMemory(t)
	ctx := context.Background()
	scopes := []ratelimit.ParallelScope{{Key: "key:1:conc", Limit: 2, Class: "key"}}

	for _, lease := range []string{"lease-1", "lease-2"} {
		d, err := lim.AcquireParallel(ctx, scopes, lease, fixedNow)
		if err != nil {
			t.Fatalf("AcquireParallel(%s): %v", lease, err)
		}
		if !d.Allowed {
			t.Fatalf("AcquireParallel(%s): got rejected, want allowed", lease)
		}
	}

	d, err := lim.AcquireParallel(ctx, scopes, "lease-3", fixedNow)
	if err != nil {
		t.Fatalf("AcquireParallel over limit: %v", err)
	}
	if d.Allowed {
		t.Fatal("AcquireParallel over limit: got allowed, want rejected")
	}
	if d.Scope != "key:1:conc" || d.Class != "key" || d.Limit != 2 || d.Used != 2 {
		t.Errorf("rejection = %+v, want key:1:conc / key / 2 / 2", d)
	}

	if err := lim.ReleaseParallel(ctx, scopes, "lease-1"); err != nil {
		t.Fatalf("ReleaseParallel(lease-1): %v", err)
	}
	// 释放不存在的租约视为成功（幂等）。
	if err := lim.ReleaseParallel(ctx, scopes, "never-held"); err != nil {
		t.Fatalf("ReleaseParallel(never-held): %v", err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-3", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel after release = (%+v, %v), want (allowed, nil)", d, err)
	}

	// 多 scope 原子性：命中已占满的 scope 时，其它 scope 不留下占用。
	scopeA := ratelimit.ParallelScope{Key: "key:2:conc", Limit: 1, Class: "key"}
	scopeB := ratelimit.ParallelScope{Key: "model:7:conc", Limit: 1, Class: "model"}
	if d, err := lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeA}, "hold-a", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel(hold-a) = (%+v, %v), want (allowed, nil)", d, err)
	}
	d, err = lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeA, scopeB}, "both", fixedNow)
	if err != nil {
		t.Fatalf("AcquireParallel(both): %v", err)
	}
	if d.Allowed || d.Scope != scopeA.Key || d.Class != scopeA.Class || d.Used != 1 {
		t.Errorf("multi-scope rejection = %+v, want rejected on %s / %s / used 1", d, scopeA.Key, scopeA.Class)
	}
	if d, err := lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeB}, "only-b", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel(only-b) = (%+v, %v), want (allowed, nil): failed acquire must not occupy other scopes", d, err)
	}
	if d, err := lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeA}, "other-a", fixedNow); err != nil || d.Allowed || d.Used != 1 {
		t.Errorf("scopeA after failed acquire = (%+v, %v), want rejected with used 1 unchanged", d, err)
	}

	// Limit<=0 的 scope 忽略：不拦截也不占用。
	ignored := []ratelimit.ParallelScope{{Key: "zero:conc", Limit: 0, Class: "zero"}}
	for i := 0; i < 3; i++ {
		if d, err := lim.AcquireParallel(ctx, ignored, "ignored", fixedNow); err != nil || !d.Allowed {
			t.Fatalf("AcquireParallel(ignored #%d) = (%+v, %v), want (allowed, nil)", i, d, err)
		}
	}
}

func TestMemory_ParallelExpiryAndRefresh(t *testing.T) {
	ctx := context.Background()

	// 过期租约不计入当前活跃数，并在检查时清理。
	lim := newTestMemory(t)
	scopes := []ratelimit.ParallelScope{{Key: "key:1:conc", Limit: 1, Class: "key"}}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-1", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel(lease-1) = (%+v, %v), want (allowed, nil)", d, err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-2", fixedNow.Add(ratelimit.ParallelLeaseTTL-time.Nanosecond)); err != nil || d.Allowed {
		t.Fatalf("AcquireParallel before expiry = (%+v, %v), want rejected", d, err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-2", fixedNow.Add(ratelimit.ParallelLeaseTTL)); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel at expiry = (%+v, %v), want allowed (expired lease not counted)", d, err)
	}

	// Refresh 只续期已存在的租约：不会新建，且续期后原过期时间仍拒绝。
	lim = newTestMemory(t)
	scopes = []ratelimit.ParallelScope{{Key: "key:1:conc", Limit: 1, Class: "key"}}
	if err := lim.RefreshParallel(ctx, scopes, "ghost", fixedNow); err != nil {
		t.Fatalf("RefreshParallel(ghost): %v", err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-1", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel after ghost refresh = (%+v, %v), want allowed", d, err)
	}
	refreshAt := fixedNow.Add(30 * time.Second)
	if err := lim.RefreshParallel(ctx, scopes, "lease-1", refreshAt); err != nil {
		t.Fatalf("RefreshParallel(lease-1): %v", err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-2", fixedNow.Add(ratelimit.ParallelLeaseTTL)); err != nil || d.Allowed {
		t.Fatalf("AcquireParallel after refresh = (%+v, %v), want rejected", d, err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-2", refreshAt.Add(ratelimit.ParallelLeaseTTL)); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel after refreshed expiry = (%+v, %v), want allowed", d, err)
	}
}

func TestRedis_ParallelAcquireReleaseAndLimit(t *testing.T) {
	mr, lim := newTestRedis(t)
	ctx := context.Background()
	scopes := []ratelimit.ParallelScope{{Key: "key:1:conc", Limit: 2, Class: "key"}}

	for _, lease := range []string{"lease-1", "lease-2"} {
		d, err := lim.AcquireParallel(ctx, scopes, lease, fixedNow)
		if err != nil {
			t.Fatalf("AcquireParallel(%s): %v", lease, err)
		}
		if !d.Allowed {
			t.Fatalf("AcquireParallel(%s): got rejected, want allowed", lease)
		}
	}
	key := ratelimit.KeyPrefix + "conc:" + scopes[0].Key
	if !mr.Exists(key) {
		t.Fatalf("expected parallel key %q to exist", key)
	}
	if ttl := mr.TTL(key); ttl <= 0 || ttl > ratelimit.ParallelLeaseTTL {
		t.Errorf("TTL = %v, want in (0, %v]", ttl, ratelimit.ParallelLeaseTTL)
	}
	for _, k := range mr.Keys() {
		if !strings.HasPrefix(k, ratelimit.KeyPrefix+"conc:") {
			t.Errorf("unexpected key %q without parallel prefix", k)
		}
	}

	d, err := lim.AcquireParallel(ctx, scopes, "lease-3", fixedNow)
	if err != nil {
		t.Fatalf("AcquireParallel over limit: %v", err)
	}
	if d.Allowed {
		t.Fatal("AcquireParallel over limit: got allowed, want rejected")
	}
	if d.Scope != "key:1:conc" || d.Class != "key" || d.Limit != 2 || d.Used != 2 {
		t.Errorf("rejection = %+v, want key:1:conc / key / 2 / 2", d)
	}

	if err := lim.ReleaseParallel(ctx, scopes, "lease-1"); err != nil {
		t.Fatalf("ReleaseParallel(lease-1): %v", err)
	}
	if err := lim.ReleaseParallel(ctx, scopes, "never-held"); err != nil {
		t.Fatalf("ReleaseParallel(never-held): %v", err)
	}
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-3", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel after release = (%+v, %v), want (allowed, nil)", d, err)
	}

	// 多 scope 原子性：命中已占满的 scope 时，其它 scope 不留下占用。
	scopeA := ratelimit.ParallelScope{Key: "key:2:conc", Limit: 1, Class: "key"}
	scopeB := ratelimit.ParallelScope{Key: "model:7:conc", Limit: 1, Class: "model"}
	if d, err := lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeA}, "hold-a", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel(hold-a) = (%+v, %v), want (allowed, nil)", d, err)
	}
	d, err = lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeA, scopeB}, "both", fixedNow)
	if err != nil {
		t.Fatalf("AcquireParallel(both): %v", err)
	}
	if d.Allowed || d.Scope != scopeA.Key || d.Class != scopeA.Class || d.Used != 1 {
		t.Errorf("multi-scope rejection = %+v, want rejected on %s / %s / used 1", d, scopeA.Key, scopeA.Class)
	}
	if d, err := lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeB}, "only-b", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel(only-b) = (%+v, %v), want (allowed, nil): failed acquire must not occupy other scopes", d, err)
	}
	if d, err := lim.AcquireParallel(ctx, []ratelimit.ParallelScope{scopeA}, "other-a", fixedNow); err != nil || d.Allowed || d.Used != 1 {
		t.Errorf("scopeA after failed acquire = (%+v, %v), want rejected with used 1 unchanged", d, err)
	}

	// Limit<=0 的 scope 忽略：不拦截也不占用（不创建 key）。
	ignored := []ratelimit.ParallelScope{{Key: "zero:conc", Limit: 0, Class: "zero"}}
	for i := 0; i < 3; i++ {
		if d, err := lim.AcquireParallel(ctx, ignored, "ignored", fixedNow); err != nil || !d.Allowed {
			t.Fatalf("AcquireParallel(ignored #%d) = (%+v, %v), want (allowed, nil)", i, d, err)
		}
	}
	if mr.Exists(ratelimit.KeyPrefix + "conc:zero:conc") {
		t.Error("ignored scope created a key")
	}

	// 过期成员不计入：FastForward 后原租约过期，可重新获取。
	mr.FastForward(ratelimit.ParallelLeaseTTL)
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-after-expiry", fixedNow.Add(ratelimit.ParallelLeaseTTL)); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel after expiry = (%+v, %v), want allowed", d, err)
	}
}

func TestRedis_ParallelRefresh(t *testing.T) {
	mr, lim := newTestRedis(t)
	ctx := context.Background()
	scopes := []ratelimit.ParallelScope{{Key: "key:1:conc", Limit: 1, Class: "key"}}

	if d, err := lim.AcquireParallel(ctx, scopes, "lease-1", fixedNow); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel(lease-1) = (%+v, %v), want (allowed, nil)", d, err)
	}
	// 未占用的租约 Refresh 不会新建。
	if err := lim.RefreshParallel(ctx, scopes, "ghost", fixedNow); err != nil {
		t.Fatalf("RefreshParallel(ghost): %v", err)
	}
	refreshAt := fixedNow.Add(30 * time.Second)
	if err := lim.RefreshParallel(ctx, scopes, "lease-1", refreshAt); err != nil {
		t.Fatalf("RefreshParallel(lease-1): %v", err)
	}
	// 推进到原过期时间之后但在续期后的过期时间之前：仍应拒绝。
	mr.FastForward(30*time.Second + time.Second)
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-2", refreshAt.Add(time.Second)); err != nil || d.Allowed {
		t.Fatalf("AcquireParallel after refresh = (%+v, %v), want rejected", d, err)
	}
	// 推进到续期后的过期时间：允许。
	mr.FastForward(ratelimit.ParallelLeaseTTL)
	if d, err := lim.AcquireParallel(ctx, scopes, "lease-2", refreshAt.Add(ratelimit.ParallelLeaseTTL+time.Second)); err != nil || !d.Allowed {
		t.Fatalf("AcquireParallel after refreshed expiry = (%+v, %v), want allowed", d, err)
	}
}
