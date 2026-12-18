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

// 白盒单测：路由分类频率的请求键解析与轮次判定纯函数（route_frequency.go）。
// 形状判定以 resolveRouter 拿到的统一 reqBody 形态为准。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRouteSessionKey(t *testing.T) {
	t.Run("prefers conversation id", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-ID", "conv-1")
		r.Header.Set("x-deepseek-harness-session-id", "sess-2")
		if got := routeSessionKey(r); got != "conv-1" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("falls back to harness session id", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("x-deepseek-harness-session-id", "sess-2")
		if got := routeSessionKey(r); got != "sess-2" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("trims surrounding spaces", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-ID", "  conv-1  ")
		if got := routeSessionKey(r); got != "conv-1" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("empty when absent", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		if got := routeSessionKey(r); got != "" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("blank conversation id falls back to harness session id", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-ID", "   ")
		r.Header.Set("x-deepseek-harness-session-id", "sess-2")
		if got := routeSessionKey(r); got != "sess-2" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("too long is ignored", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-ID", strings.Repeat("a", maxSessionIDLen+1))
		if got := routeSessionKey(r); got != "" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("exactly max length is kept", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-ID", strings.Repeat("a", maxSessionIDLen))
		if got := routeSessionKey(r); got != strings.Repeat("a", maxSessionIDLen) {
			t.Fatalf("got %q", got)
		}
	})
}

func TestRouteTurnRequestID(t *testing.T) {
	t.Run("returns header value", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-Request-ID", "req-1")
		if got := routeTurnRequestID(r); got != "req-1" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("trims surrounding spaces", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-Conversation-Request-ID", "  req-1  ")
		if got := routeTurnRequestID(r); got != "req-1" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("empty when absent", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		if got := routeTurnRequestID(r); got != "" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestNewestTurnIsHumanAsk(t *testing.T) {
	msg := func(role string, content any) map[string]any {
		return map[string]any{"role": role, "content": content}
	}
	reminder := "<system-reminder>remember this</system-reminder>"

	cases := []struct {
		name     string
		messages []any
		want     bool
	}{
		{
			name:     "trailing user text is a human ask",
			messages: []any{msg("user", "hi")},
			want:     true,
		},
		{
			name:     "trailing assistant is continuation",
			messages: []any{msg("user", "hi"), msg("assistant", "hello")},
			want:     false,
		},
		{
			name:     "trailing tool role is continuation",
			messages: []any{msg("user", "hi"), msg("assistant", "calling"), msg("tool", "result")},
			want:     false,
		},
		{
			name:     "trailing assistant tool_call is continuation",
			messages: []any{msg("user", "hi"), msg("assistant", "calling")},
			want:     false,
		},
		{
			name:     "user message with only reminder is not activity",
			messages: []any{msg("user", "hi"), msg("assistant", "ok"), msg("user", reminder)},
			want:     false,
		},
		{
			name: "hybrid tool_result plus text counts as human ask",
			messages: []any{
				msg("user", "hi"),
				msg("assistant", "calling"),
				msg("user", []any{
					map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "result"},
					map[string]any{"type": "text", "text": "thanks"},
				}),
			},
			want: true,
		},
		{
			name: "anthropic tool_result-only user is continuation",
			messages: []any{
				msg("user", "hi"),
				msg("assistant", "calling"),
				msg("user", []any{
					map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "result"},
				}),
			},
			want: false,
		},
		{
			name:     "reminder stripped leaves human text",
			messages: []any{msg("user", reminder+"hi")},
			want:     true,
		},
		{
			name:     "whitespace only after reminder strip is not a human ask",
			messages: []any{msg("user", reminder+"   ")},
			want:     false,
		},
		{
			name: "trailing system message looks back to user",
			messages: []any{
				msg("user", "hi"),
				msg("system", "be nice"),
			},
			want: true,
		},
		{
			name: "trailing developer message looks back to assistant",
			messages: []any{
				msg("user", "hi"),
				msg("assistant", "ok"),
				msg("developer", "be nice"),
			},
			want: false,
		},
		{
			name:     "empty messages",
			messages: nil,
			want:     false,
		},
		{
			name: "input_text block counts",
			messages: []any{
				msg("user", []any{
					map[string]any{"type": "input_text", "text": "hi"},
				}),
			},
			want: true,
		},
		{
			name: "unmatched open reminder tag keeps its text",
			messages: []any{
				msg("user", "<system-reminder>hi"),
			},
			want: true,
		},
		{
			name: "reminder block plus text plus trailing text block",
			messages: []any{msg("user", []any{
				map[string]any{"type": "text", "text": reminder + " question"},
			})},
			want: true,
		},
		{
			name: "reminder block plus tool_result is activity but not human ask",
			messages: []any{msg("user", []any{
				map[string]any{"type": "text", "text": reminder},
				map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "result"},
			})},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqBody := map[string]any{"messages": tc.messages}
			if got := newestTurnIsHumanAsk(reqBody); got != tc.want {
				t.Fatalf("newestTurnIsHumanAsk = %v, want %v", got, tc.want)
			}
		})
	}
}
