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

// 握手 ctx 与下游会话选项的白盒契约测试。
package mcp

import (
	"context"
	"testing"
	"time"
)

// TestConnectContextHTTPTimeoutAndSSELongLived 断言 http 握手带 timeout_seconds 限时，
// SSE 握手保持无 deadline（SDK 用 context.AfterFunc 长期监视握手 ctx，§8.5）。
func TestConnectContextHTTPTimeoutAndSSELongLived(t *testing.T) {
	srv := newCredentialServer("http", "https://upstream.example.test/mcp", 1)
	srv.TimeoutSeconds = 2
	ctx, cancel := connectContext(context.Background(), srv)
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("http 握手 ctx 缺少 timeout_seconds 对应的 deadline")
	}
	if d := time.Until(deadline); d <= 0 || d > 2*time.Second {
		t.Errorf("http 握手 deadline 距今 = %v, want 约 2s", d)
	}

	srv.Transport = "sse"
	sseCtx, sseCancel := connectContext(context.Background(), srv)
	defer sseCancel()
	if _, ok := sseCtx.Deadline(); ok {
		t.Error("SSE 握手 ctx 不得带 deadline（会掐断长流）")
	}
	if sseCtx != context.Background() {
		t.Error("SSE 握手应原样复用调用方 ctx")
	}
}

// TestStreamableHTTPOptionsSessionTimeout 断言下游 SDK 会话不是「永不关闭」（零值语义）。
func TestStreamableHTTPOptionsSessionTimeout(t *testing.T) {
	opts := streamableHTTPOptions()
	if opts.SessionTimeout != streamableSessionTimeout || streamableSessionTimeout != 30*time.Minute {
		t.Errorf("SessionTimeout = %v, want %v (30 分钟)", opts.SessionTimeout, streamableSessionTimeout)
	}
	if opts.MaxRequestBodyBytes != maxMCPBodyBytes {
		t.Errorf("MaxRequestBodyBytes = %d, want %d", opts.MaxRequestBodyBytes, maxMCPBodyBytes)
	}
}
