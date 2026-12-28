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

package proxy

import "context"

// endpointContextKey 是数据面端点名的 context 键（空结构体避免跨包冲突）。
type endpointContextKey struct{}

// withEndpoint 把本次请求命中的数据面端点挂到 context 上。
// 端点取值是封闭集合；旧别名路径由入口 handler 统一归一为标准值。
func withEndpoint(ctx context.Context, endpoint string) context.Context {
	return context.WithValue(ctx, endpointContextKey{}, endpoint)
}

// endpointFromContext 读取请求端点；未挂载返回空字符串。
func endpointFromContext(ctx context.Context) string {
	endpoint, _ := ctx.Value(endpointContextKey{}).(string)
	return endpoint
}
