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

import (
	"context"
	"net/http"
	"strings"
)

// agentContextKey 是客户端 Agent 标识的 context 键（空结构体避免跨包冲突）。
type agentContextKey struct{}

// rawUserAgentContextKey 是原始 User-Agent 的 context 键（空结构体避免跨包冲突）。
type rawUserAgentContextKey struct{}

// withAgent 把从 User-Agent 解析出的 Agent 标识挂到 context 上。
// 后台任务脱离请求链后，靠恢复该值继续按 Agent 记账。
func withAgent(ctx context.Context, agent string) context.Context {
	return context.WithValue(ctx, agentContextKey{}, agent)
}

// agentFromContext 读取请求的 Agent 标识；未挂载返回空字符串。
func agentFromContext(ctx context.Context) string {
	agent, _ := ctx.Value(agentContextKey{}).(string)
	return agent
}

// withRawUserAgent 把未经归一化的原始 User-Agent 挂到 context 上，供异步记账侧采集样本。
func withRawUserAgent(ctx context.Context, ua string) context.Context {
	return context.WithValue(ctx, rawUserAgentContextKey{}, ua)
}

// rawUserAgentFromContext 读取原始 User-Agent；未挂载返回空字符串。
func rawUserAgentFromContext(ctx context.Context) string {
	ua, _ := ctx.Value(rawUserAgentContextKey{}).(string)
	return ua
}

// withRequestAgent 包装会记账的数据面入口，按引擎中已配置的规则把 User-Agent 归一化后的
// Agent 注入 context，同时挂上去空白后的原始 User-Agent；未装配引擎时 Agent 恒为空串。
// 请求路径不落库：原始 UA 随用量行进入 outbox，由派生投影侧写入观察列表。
func (h *Handler) withRequestAgent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		agent := h.agentUA.Parse(r.Header.Get("User-Agent"))
		ctx := withTurnRecorder(withAgent(r.Context(), agent), &turnRecorder{})
		ctx = withRawUserAgent(ctx, strings.TrimSpace(r.Header.Get("User-Agent")))
		next(w, r.WithContext(ctx))
	}
}
