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

// 本文件以白盒方式钉住 Agent context 辅助函数与请求入口中间件：
// 写入后可读、未挂载为空串、中间件按 User-Agent 归一化注入。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"aigate/internal/agentua"
	"aigate/internal/model"
)

func TestAgentContext(t *testing.T) {
	if got := agentFromContext(context.Background()); got != "" {
		t.Fatalf("agentFromContext(background) = %q, want empty", got)
	}
	ctx := withAgent(context.Background(), "codex")
	if got := agentFromContext(ctx); got != "codex" {
		t.Fatalf("agentFromContext(withAgent(codex)) = %q, want codex", got)
	}
}

func TestWithRequestAgent(t *testing.T) {
	// 未装配引擎时 Agent 恒为空串。
	h := &Handler{}
	var got string
	handle := h.withRequestAgent(func(w http.ResponseWriter, r *http.Request) {
		got = agentFromContext(r.Context())
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("User-Agent", "codex_cli_rs/1.0")
	handle(httptest.NewRecorder(), req)
	if got != "" {
		t.Fatalf("agentFromContext without engine = %q, want empty", got)
	}

	// 装配引擎后按默认规则归一化。
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "agent-ua.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	eng := agentua.NewEngine(store)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatalf("start agent ua engine: %v", err)
	}
	t.Cleanup(eng.Stop)
	h.agentUA = eng

	cases := []struct {
		name string
		ua   string
		want string
	}{
		{name: "dsh", ua: "dsh/1.0", want: "dsh"},
		{name: "codex", ua: "codex_cli_rs/1.0", want: "codex"},
		{name: "empty", ua: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			handle := h.withRequestAgent(func(w http.ResponseWriter, r *http.Request) {
				got = agentFromContext(r.Context())
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			req.Header.Set("User-Agent", tc.ua)
			handle(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Fatalf("agentFromContext = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestWithRawUserAgent 钉住原始 User-Agent 的 context 辅助函数与请求入口中间件：
// 读写一致、未挂载返回空串；中间件同时挂载归一化 Agent 与去空白后的原始 UA。
func TestWithRawUserAgent(t *testing.T) {
	if got := rawUserAgentFromContext(context.Background()); got != "" {
		t.Fatalf("rawUserAgentFromContext(background) = %q, want empty", got)
	}
	ctx := withRawUserAgent(context.Background(), " X/1 ")
	if got := rawUserAgentFromContext(ctx); got != " X/1 " {
		t.Fatalf("rawUserAgentFromContext(withRawUserAgent) = %q, want %q", got, " X/1 ")
	}

	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "raw-ua.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	eng := agentua.NewEngine(store)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatalf("start agent ua engine: %v", err)
	}
	t.Cleanup(eng.Stop)
	h := &Handler{agentUA: eng}

	cases := []struct {
		name string
		ua   string
	}{
		{name: "plain", ua: "Codex/1.0"},
		{name: "surrounding spaces", ua: "  Codex/1.0  "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotAgent, gotRaw string
			handle := h.withRequestAgent(func(w http.ResponseWriter, r *http.Request) {
				gotAgent = agentFromContext(r.Context())
				gotRaw = rawUserAgentFromContext(r.Context())
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			req.Header.Set("User-Agent", tc.ua)
			handle(httptest.NewRecorder(), req)
			if gotAgent != "codex" {
				t.Fatalf("agentFromContext = %q, want codex", gotAgent)
			}
			if gotRaw != "Codex/1.0" {
				t.Fatalf("rawUserAgentFromContext = %q, want %q", gotRaw, "Codex/1.0")
			}
		})
	}
}
