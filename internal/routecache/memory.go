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
	"sync"
	"time"
)

// memEntry 是进程内缓存的单个条目：值 + 过期时间。
type memEntry struct {
	value     string
	expiresAt time.Time
}

// memoryCache 是进程内实现；仅在单实例内有效，不跨实例共享。
type memoryCache struct {
	mu      sync.Mutex
	entries map[string]memEntry
	now     func() time.Time
}

// NewMemory 创建进程内路由决策缓存实现。
func NewMemory() Cache {
	return &memoryCache{
		entries: make(map[string]memEntry),
		now:     time.Now,
	}
}

// get 返回 key 对应值（已过期则删除并视为未命中）；调用方必须持有 m.mu。
func (m *memoryCache) getLocked(k string, now time.Time) (string, bool) {
	e, ok := m.entries[k]
	if !ok {
		return "", false
	}
	if !now.Before(e.expiresAt) {
		delete(m.entries, k)
		return "", false
	}
	return e.value, true
}

// Get 返回缓存中的 candidateKey；未命中或已过期返回 ("", false)。
func (m *memoryCache) Get(ctx context.Context, serviceModelID uint, sessionKey string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getLocked(key(serviceModelID, sessionKey), m.now())
}

// Set 覆盖写入并刷新过期时间。
func (m *memoryCache) Set(ctx context.Context, serviceModelID uint, sessionKey, candidateKey string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[key(serviceModelID, sessionKey)] = memEntry{
		value:     candidateKey,
		expiresAt: m.now().Add(ttl),
	}
}

// GetTurn 返回该会话最近一次的轮次请求 ID；未命中或已过期返回 ("", false)。
func (m *memoryCache) GetTurn(ctx context.Context, serviceModelID uint, sessionKey string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getLocked(turnKey(serviceModelID, sessionKey), m.now())
}

// SetTurn 覆盖写入轮次请求 ID 并刷新过期时间。
func (m *memoryCache) SetTurn(ctx context.Context, serviceModelID uint, sessionKey, turnRequestID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[turnKey(serviceModelID, sessionKey)] = memEntry{
		value:     turnRequestID,
		expiresAt: m.now().Add(ttl),
	}
}

// Close 无资源需要释放。
func (m *memoryCache) Close() error {
	return nil
}
