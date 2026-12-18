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
	"errors"
	"log/slog"

	"github.com/redis/go-redis/v9"
)

// redisCache 是多实例共享的 Redis 实现；读失败 fail-open 视为未命中，
// 写失败只告警不返回错误，绝不把 Redis 故障透传给调用方。
type redisCache struct {
	client *redis.Client
}

// Get 读取决策缓存：命中返回值，redis.Nil 或其它命令错误均返回未命中（fail-open）。
func (r *redisCache) Get(ctx context.Context, serviceModelID uint, sessionKey string) (string, bool) {
	val, err := r.client.Get(ctx, key(serviceModelID, sessionKey)).Result()
	if errors.Is(err, redis.Nil) {
		return "", false
	}
	if err != nil {
		slog.Warn("routecache: read decision failed; failing open", "service_model_id", serviceModelID, "error", err)
		return "", false
	}
	return val, true
}

// Set 写入/刷新决策缓存（SET ... EX ttl）；错误只告警不返回。
func (r *redisCache) Set(ctx context.Context, serviceModelID uint, sessionKey, candidateKey string) {
	if err := r.client.Set(ctx, key(serviceModelID, sessionKey), candidateKey, ttl).Err(); err != nil {
		slog.Warn("routecache: write decision failed; ignoring", "service_model_id", serviceModelID, "error", err)
	}
}

// GetTurn 读取轮次记录：redis.Nil 或其它命令错误均返回未命中（fail-open）。
func (r *redisCache) GetTurn(ctx context.Context, serviceModelID uint, sessionKey string) (string, bool) {
	val, err := r.client.Get(ctx, turnKey(serviceModelID, sessionKey)).Result()
	if errors.Is(err, redis.Nil) {
		return "", false
	}
	if err != nil {
		slog.Warn("routecache: read turn failed; failing open", "service_model_id", serviceModelID, "error", err)
		return "", false
	}
	return val, true
}

// SetTurn 写入/刷新轮次记录（SET ... EX ttl）；错误只告警不返回。
func (r *redisCache) SetTurn(ctx context.Context, serviceModelID uint, sessionKey, turnRequestID string) {
	if err := r.client.Set(ctx, turnKey(serviceModelID, sessionKey), turnRequestID, ttl).Err(); err != nil {
		slog.Warn("routecache: write turn failed; ignoring", "service_model_id", serviceModelID, "error", err)
	}
}

// Close 不关闭借用的 client：外部 client 由调用方负责关闭。
func (r *redisCache) Close() error {
	return nil
}
