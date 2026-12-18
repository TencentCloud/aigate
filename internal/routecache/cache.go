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

// Package routecache 提供路由决策缓存：按「下游服务模型 + 会话」记住上次选中的候选，
// 供按会话 / 按消息的频率复用。进程内与 Redis 实现共用同一套接口；key 一律带 KeyPrefix
// 前缀，值存候选键（candidateKey）。读失败 fail-open 视为未命中，写失败只告警不返回错误。
package routecache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// KeyPrefix 是路由决策缓存键的固定前缀，避免与共享 Redis 中的其它业务 key 冲突。
const KeyPrefix = "aigate:route:decision:"

// ttl 是缓存条目（含轮次记录）的空闲过期时间：命中写回会刷新。
const ttl = time.Hour

// SessionHash 计算缓存 key 的会话段：sha256(sessionKey) 前 16 位十六进制。
// 不直接拼接原始会话标识，避免 ':' 注入与 key 过长。
func SessionHash(sessionKey string) string {
	sum := sha256.Sum256([]byte(sessionKey))
	return hex.EncodeToString(sum[:])[:16]
}

// key 构造缓存 key：KeyPrefix + serviceModelID 十进制 + ":" + SessionHash(sessionKey)。
func key(serviceModelID uint, sessionKey string) string {
	return KeyPrefix + strconv.FormatUint(uint64(serviceModelID), 10) + ":" + SessionHash(sessionKey)
}

// turnKey 构造轮次记录 key：与决策 key 同构并追加 ":turn" 后缀，避免与会话决策互相覆盖。
func turnKey(serviceModelID uint, sessionKey string) string {
	return key(serviceModelID, sessionKey) + ":turn"
}

// Cache 是路由决策缓存接口。
type Cache interface {
	// Get 返回缓存中的 candidateKey；未命中返回 ("", false)，读错误返回 ("", false)（fail-open）。
	Get(ctx context.Context, serviceModelID uint, sessionKey string) (string, bool)
	// Set 尽力而为写入/刷新 TTL；错误只告警不返回。
	Set(ctx context.Context, serviceModelID uint, sessionKey, candidateKey string)
	// GetTurn 返回该会话最近一次的轮次请求 ID；未命中或读错误返回 ("", false)（fail-open）。
	GetTurn(ctx context.Context, serviceModelID uint, sessionKey string) (string, bool)
	// SetTurn 尽力而为记录该会话最近一次的轮次请求 ID，供 per_message 判断是否新一轮；错误只告警不返回。
	SetTurn(ctx context.Context, serviceModelID uint, sessionKey, turnRequestID string)
	// Close 释放实现持有的资源。
	Close() error
}

// NewWithClient 借用外部 Redis client 构造缓存；client 为 nil 时返回内存实现。
// Close 不关闭借用的 client（由调用方负责关闭）。
func NewWithClient(client *redis.Client) Cache {
	if client == nil {
		return NewMemory()
	}
	return &redisCache{client: client}
}
