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

package routecache_test

import (
	"context"
	"testing"
	"time"

	"aigate/internal/routecache"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// newTestRedisCache 启动 miniredis 并以借用 client 的方式构造 Redis 实现。
func newTestRedisCache(t *testing.T) (*miniredis.Miniredis, routecache.Cache) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	client := redis.NewClient(&redis.Options{Addr: mr.Addr(), ContextTimeoutEnabled: true})
	c := routecache.NewWithClient(client)
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if err := client.Close(); err != nil {
			t.Errorf("client.Close: %v", err)
		}
		mr.Close()
	})
	return mr, c
}

// cacheImpls 返回同一套行为断言要跑的两个实现；Redis 实现额外返回 miniredis 用于 TTL 断言。
type cacheImpl struct {
	name string
	// newCache 每次调用都新建一个隔离的缓存实例（各用例自带 key 隔离）。
	newCache func(t *testing.T) routecache.Cache
	// setTTL 返回实现中该 key 的剩余 TTL；仅 Redis 实现可断言（内存实现在白盒测试里用可控时钟）。
	remainingTTL func(t *testing.T) time.Duration
}

// forEachImpl 以同一断言覆盖内存与 Redis 两个实现。
func forEachImpl(t *testing.T, fn func(t *testing.T, impl cacheImpl)) {
	t.Run("memory", func(t *testing.T) {
		fn(t, cacheImpl{
			name:     "memory",
			newCache: func(t *testing.T) routecache.Cache { return routecache.NewMemory() },
		})
	})
	t.Run("redis", func(t *testing.T) {
		fn(t, cacheImpl{
			name: "redis",
			newCache: func(t *testing.T) routecache.Cache {
				_, c := newTestRedisCache(t)
				return c
			},
		})
	})
}

func TestCacheGetMissThenSetHit(t *testing.T) {
	forEachImpl(t, func(t *testing.T, impl cacheImpl) {
		c := impl.newCache(t)
		ctx := context.Background()

		if got, ok := c.Get(ctx, 7, "session-a"); ok || got != "" {
			t.Fatalf("Get on empty cache = (%q, %v), want (\"\", false)", got, ok)
		}
		c.Set(ctx, 7, "session-a", "down:3")
		if got, ok := c.Get(ctx, 7, "session-a"); !ok || got != "down:3" {
			t.Fatalf("Get after Set = (%q, %v), want (\"down:3\", true)", got, ok)
		}
	})
}

func TestCacheSetOverwritesValue(t *testing.T) {
	forEachImpl(t, func(t *testing.T, impl cacheImpl) {
		c := impl.newCache(t)
		ctx := context.Background()

		c.Set(ctx, 7, "sess", "12")
		c.Set(ctx, 7, "sess", "34")
		if got, ok := c.Get(ctx, 7, "sess"); !ok || got != "34" {
			t.Fatalf("Get after overwrite = (%q, %v), want (\"34\", true)", got, ok)
		}
	})
}

func TestCacheServiceModelAndSessionIsolation(t *testing.T) {
	forEachImpl(t, func(t *testing.T, impl cacheImpl) {
		c := impl.newCache(t)
		ctx := context.Background()

		c.Set(ctx, 1, "sess", "11")
		c.Set(ctx, 2, "sess", "22")
		c.Set(ctx, 1, "other", "33")

		// 不同 serviceModelID 与不同 session 互不串号。
		if got, ok := c.Get(ctx, 1, "sess"); !ok || got != "11" {
			t.Fatalf("Get(1, sess) = (%q, %v), want (\"11\", true)", got, ok)
		}
		if got, ok := c.Get(ctx, 2, "sess"); !ok || got != "22" {
			t.Fatalf("Get(2, sess) = (%q, %v), want (\"22\", true)", got, ok)
		}
		if got, ok := c.Get(ctx, 1, "other"); !ok || got != "33" {
			t.Fatalf("Get(1, other) = (%q, %v), want (\"33\", true)", got, ok)
		}
		if got, ok := c.Get(ctx, 3, "sess"); ok || got != "" {
			t.Fatalf("Get(3, sess) = (%q, %v), want (\"\", false)", got, ok)
		}
	})
}

func TestCacheTurnGetMissThenSetHit(t *testing.T) {
	forEachImpl(t, func(t *testing.T, impl cacheImpl) {
		c := impl.newCache(t)
		ctx := context.Background()

		if got, ok := c.GetTurn(ctx, 7, "sess"); ok || got != "" {
			t.Fatalf("GetTurn on empty cache = (%q, %v), want (\"\", false)", got, ok)
		}
		c.SetTurn(ctx, 7, "sess", "turn-1")
		if got, ok := c.GetTurn(ctx, 7, "sess"); !ok || got != "turn-1" {
			t.Fatalf("GetTurn after SetTurn = (%q, %v), want (\"turn-1\", true)", got, ok)
		}
		// 决策值与本轮次 ID 是独立条目，互不覆盖。
		c.Set(ctx, 7, "sess", "down:1")
		if got, ok := c.GetTurn(ctx, 7, "sess"); !ok || got != "turn-1" {
			t.Fatalf("GetTurn after decision Set = (%q, %v), want (\"turn-1\", true)", got, ok)
		}
		if got, ok := c.Get(ctx, 7, "sess"); !ok || got != "down:1" {
			t.Fatalf("Get after decision Set = (%q, %v), want (\"down:1\", true)", got, ok)
		}
	})
}

func TestCacheRedisKeyShapeAndTTL(t *testing.T) {
	mr, c := newTestRedisCache(t)
	ctx := context.Background()

	c.Set(ctx, 7, "session-a", "down:3")
	c.SetTurn(ctx, 7, "session-a", "turn-1")

	wantKey := routecache.KeyPrefix + "7:" + routecache.SessionHash("session-a")
	if got, err := mr.Get(wantKey); err != nil || got != "down:3" {
		t.Fatalf("redis key %q = (%q, %v), want (\"down:3\", nil)", wantKey, got, err)
	}
	if ttl := mr.TTL(wantKey); ttl != time.Hour {
		t.Fatalf("TTL(%q) = %v, want 1h", wantKey, ttl)
	}
	turnKey := wantKey + ":turn"
	if got, err := mr.Get(turnKey); err != nil || got != "turn-1" {
		t.Fatalf("redis key %q = (%q, %v), want (\"turn-1\", nil)", turnKey, got, err)
	}
	if ttl := mr.TTL(turnKey); ttl != time.Hour {
		t.Fatalf("TTL(%q) = %v, want 1h", turnKey, ttl)
	}
}

func TestCacheRedisTTLRefreshOnRewrite(t *testing.T) {
	mr, c := newTestRedisCache(t)
	ctx := context.Background()

	c.Set(ctx, 7, "session-a", "1")
	key := routecache.KeyPrefix + "7:" + routecache.SessionHash("session-a")
	mr.FastForward(30 * time.Minute)
	if ttl := mr.TTL(key); ttl != 30*time.Minute {
		t.Fatalf("TTL after 30m = %v, want 30m remaining", ttl)
	}

	// 重写（命中后的刷新）把 TTL 拉回完整 1h。
	c.Set(ctx, 7, "session-a", "2")
	if ttl := mr.TTL(key); ttl != time.Hour {
		t.Fatalf("TTL after refresh = %v, want 1h", ttl)
	}
	c.SetTurn(ctx, 7, "session-a", "t1")
	mr.FastForward(30 * time.Minute)
	c.SetTurn(ctx, 7, "session-a", "t2")
	if ttl := mr.TTL(key + ":turn"); ttl != time.Hour {
		t.Fatalf("turn TTL after refresh = %v, want 1h", ttl)
	}
}

func TestSessionHashDistinctAndStable(t *testing.T) {
	if routecache.SessionHash("a:b") == routecache.SessionHash("a") {
		t.Fatal("SessionHash(\"a:b\") must differ from SessionHash(\"a\") (colon injection)")
	}
	if routecache.SessionHash("sess-1") != routecache.SessionHash("sess-1") {
		t.Fatal("SessionHash must be stable for identical input")
	}
	h := routecache.SessionHash("sess-1")
	if len(h) != 16 {
		t.Fatalf("SessionHash length = %d, want 16 hex chars", len(h))
	}
	for _, r := range h {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			t.Fatalf("SessionHash %q contains non-hex char %q", h, r)
		}
	}
}

func TestNewWithClientNilReturnsMemory(t *testing.T) {
	c := routecache.NewWithClient(nil)
	if c == nil {
		t.Fatal("NewWithClient(nil) = nil, want memory implementation")
	}
	ctx := context.Background()
	c.Set(ctx, 1, "s", "2")
	if got, ok := c.Get(ctx, 1, "s"); !ok || got != "2" {
		t.Fatalf("Get after Set = (%q, %v), want (\"2\", true) (memory implementation)", got, ok)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestRedisFailOpenOnWrongClientAndClosedServer(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	addr := mr.Addr()
	// 客户端打错：连向未监听的地址，命令必定失败。
	wrong := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", ContextTimeoutEnabled: true})
	t.Cleanup(func() {
		if err := wrong.Close(); err != nil {
			t.Errorf("wrong.Close: %v", err)
		}
	})
	bad := routecache.NewWithClient(wrong)
	ctx := context.Background()
	if got, ok := bad.Get(ctx, 1, "s"); ok || got != "" {
		t.Fatalf("Get with unreachable redis = (%q, %v), want (\"\", false)", got, ok)
	}
	bad.Set(ctx, 1, "s", "2") // 不得 panic、不得返回错误
	if got, ok := bad.Get(ctx, 1, "s"); ok || got != "" {
		t.Fatalf("Get after failed Set = (%q, %v), want (\"\", false)", got, ok)
	}
	bad.SetTurn(ctx, 1, "s", "t")
	if got, ok := bad.GetTurn(ctx, 1, "s"); ok || got != "" {
		t.Fatalf("GetTurn with unreachable redis = (%q, %v), want (\"\", false)", got, ok)
	}

	// server 关闭后：同样 fail-open，不 panic。
	client := redis.NewClient(&redis.Options{Addr: addr, ContextTimeoutEnabled: true})
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close: %v", err)
		}
	})
	c := routecache.NewWithClient(client)
	c.Set(ctx, 1, "s", "2")
	if got, ok := c.Get(ctx, 1, "s"); !ok || got != "2" {
		t.Fatalf("Get before server close = (%q, %v), want (\"2\", true)", got, ok)
	}
	mr.Close()
	if got, ok := c.Get(ctx, 1, "s"); ok || got != "" {
		t.Fatalf("Get after server close = (%q, %v), want (\"\", false)", got, ok)
	}
	c.Set(ctx, 1, "s", "3") // 不得 panic
}

func TestNewWithClientDoesNotCloseBorrowedClient(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	t.Cleanup(mr.Close)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr(), ContextTimeoutEnabled: true})
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("client.Close: %v", err)
		}
	})

	c := routecache.NewWithClient(client)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("borrowed client must stay open after Cache.Close: %v", err)
	}
}

func TestMemoryCloseIsNoop(t *testing.T) {
	c := routecache.NewMemory()
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
