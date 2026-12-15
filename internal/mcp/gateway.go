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

// Package mcp 实现 MCP 网关：进程内服务器注册表、上游连接、工具目录与下游服务端。
//
// 边界：只依赖 internal/model 等基础包，不 import internal/proxy 或 internal/admin，避免循环依赖。
package mcp

import (
	"context"
	"fmt"
	"sync"

	"aigate/internal/model"
)

// Scope 是单次 MCP 请求可访问的服务器集合与会话绑定所需身份。
type Scope struct {
	Servers   []*Server
	KeyID     uint
	UserID    uint
	GroupID   uint
	RequestID string
}

// Gateway 持有数据层、服务器注册表与下游会话绑定表；审计写入器由后续任务补齐。
type Gateway struct {
	store    *model.Store
	registry *Registry
	sessions sync.Map // sessionID -> sessionBinding；建连时绑定，逐请求复核身份
}

// NewGateway 创建网关骨架；注册表为空，需显式调用 ReloadRegistry 加载。
func NewGateway(store *model.Store) *Gateway {
	return &Gateway{store: store, registry: NewRegistry()}
}

// ReloadRegistry 同步重载注册表；管理面写操作后调用，失败回传给调用方。
func (g *Gateway) ReloadRegistry(ctx context.Context) error {
	if err := g.registry.Reload(ctx, g.store); err != nil {
		return fmt.Errorf("reload mcp registry: %w", err)
	}
	return nil
}
