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

// 上游连接：按 Server 构造 SDK client 与 http/sse transport，共用包装后的 SSRF 安全 client。
package mcp

import (
	"context"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/version"
)

// clientKey 是上游连接缓存键：server_id + 凭据指纹。M1 每次调用新建上游 client/session、
// 不复用连接（会话池属 M2）；本类型保留给 M2 的 sync.Map[clientKey]*clientEntry
// 惰性连接与空闲回收使用，M3 的按人凭据也走这一维度。
type clientKey struct {
	ServerID              uint
	CredentialFingerprint string
}

// newUpstreamHTTPClient 构造规定组合：SSRF 安全 client 的 Timeout 为 0、保留 CheckRedirect，
// 再把 Transport 换成 authTransport；同一台服务器的 http/sse 两种传输共用这一份。
func newUpstreamHTTPClient(srv *Server, store *model.Store) *http.Client {
	client := provider.SSRFSafeHTTPClient()
	client.Transport = &authTransport{base: client.Transport, srv: srv, store: store}
	return client
}

// upstreamTransport 按 transport 构造 SDK transport。M1 不做 SSE 重连，也不需要
// 服务端主动通知的 standalone SSE 长连接；超时由调用方按 RPC 用 context 控制。
func upstreamTransport(srv *Server, client *http.Client) (mcp.Transport, error) {
	switch srv.Transport {
	case "http":
		return &mcp.StreamableClientTransport{
			Endpoint:             srv.URL,
			HTTPClient:           client,
			MaxRetries:           -1,
			DisableStandaloneSSE: true,
		}, nil
	case "sse":
		return &mcp.SSEClientTransport{Endpoint: srv.URL, HTTPClient: client}, nil
	default:
		return nil, fmt.Errorf("unsupported mcp transport %q", srv.Transport)
	}
}

// connectContext 给握手 ctx 加 timeout_seconds 限时（§8.5 要求 initialize 也受该超时约束）。
// SSE 传输用 context.AfterFunc(ctx, cancel) 长期监视握手 ctx，带 deadline 会掐断长流，
// 故该传输必须保持无 deadline 握手，超时仍只由每次 RPC 的 context 承担。
func connectContext(ctx context.Context, srv *Server) (context.Context, context.CancelFunc) {
	if srv.Transport == "sse" {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, rpcTimeout(srv))
}

// connectUpstream 连接一台上游 MCP 服务器并完成握手；调用方负责关闭返回的会话。
func connectUpstream(ctx context.Context, srv *Server, store *model.Store) (*mcp.Client, *mcp.ClientSession, error) {
	transport, err := upstreamTransport(srv, newUpstreamHTTPClient(srv, store))
	if err != nil {
		return nil, nil, fmt.Errorf("build mcp upstream transport: %w", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "aigate-mcp", Version: version.Version}, nil)
	connectCtx, cancel := connectContext(ctx, srv)
	defer cancel()
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connect mcp upstream %q: %w", srv.Name, err)
	}
	return client, session, nil
}
