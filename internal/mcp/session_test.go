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

// 下游会话绑定的白盒测试：直接调用未导出的 bindSession / checkSession。
package mcp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestSessionBinding 覆盖会话身份绑定、换 key 拒绝、身份字段逐项比对与解绑（Review Focus 4）。
func TestSessionBinding(t *testing.T) {
	g := NewGateway(nil)
	scopeA := &Scope{
		KeyID: 11, UserID: 7, GroupID: 3, RequestID: "req-a",
		Servers: []*Server{{ID: 1, Name: "alpha"}},
	}
	g.bindSession("sess-1", scopeA)

	// 同一身份即使 RequestID 与服务器集合逐请求变化，也不算身份不符。
	sameKey := &Scope{
		KeyID: 11, UserID: 7, GroupID: 3, RequestID: "req-b",
		Servers: []*Server{{ID: 2, Name: "beta"}},
	}
	if !g.checkSession("sess-1", sameKey) {
		t.Error("同 key 会话应通过（范围由每次请求重算，不冻结在会话表里）")
	}
	if g.checkSession("sess-unknown", sameKey) {
		t.Error("未绑定的会话 id 应拒绝（fail-closed）")
	}

	for _, tc := range []struct {
		name  string
		scope *Scope
	}{
		{"换 key", &Scope{KeyID: 12, UserID: 7, GroupID: 3}},
		{"换 user", &Scope{KeyID: 11, UserID: 8, GroupID: 3}},
		{"换 group", &Scope{KeyID: 11, UserID: 7, GroupID: 4}},
		{"空 scope", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if g.checkSession("sess-1", tc.scope) {
				t.Errorf("身份不符的 scope %+v 不应通过", tc.scope)
			}
		})
	}

	// 不同会话互不干扰；解绑后不再通过。
	scopeB := &Scope{KeyID: 12, UserID: 8, GroupID: 4}
	g.bindSession("sess-2", scopeB)
	if !g.checkSession("sess-2", scopeB) || g.checkSession("sess-2", scopeA) {
		t.Error("会话绑定应按 session id 隔离")
	}
	g.unbindSession("sess-1")
	if g.checkSession("sess-1", scopeA) {
		t.Error("解绑后的会话应不再通过")
	}
	if !g.checkSession("sess-2", scopeB) {
		t.Error("解绑不应影响其他会话")
	}

	// 重复绑定同一会话以最新身份为准。
	g.bindSession("sess-2", scopeA)
	if g.checkSession("sess-2", scopeB) || !g.checkSession("sess-2", scopeA) {
		t.Error("重复绑定应以最新身份为准")
	}
}

// TestSessionIDFromRequest 覆盖 SSE 的 ?sessionid= 与 Streamable 的 Mcp-Session-Id 两种来源。
func TestSessionIDFromRequest(t *testing.T) {
	cases := []struct {
		name   string
		target string
		header string
		want   string
	}{
		{"SSE 查询参数", "/mcp/sse?sessionid=sse-1", "", "sse-1"},
		{"Streamable 头", "/mcp", "mcp-1", "mcp-1"},
		{"头大小写不敏感", "/mcp", "mcp-2", "mcp-2"},
		{"两者都在优先查询参数", "/mcp/sse?sessionid=sse-2", "mcp-3", "sse-2"},
		{"无会话", "/mcp", "", ""},
		{"空查询参数回落头", "/mcp/sse?sessionid=", "mcp-4", "mcp-4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.target, nil)
			if tc.header != "" {
				r.Header.Set("mcp-session-id", tc.header)
			}
			if got := sessionIDFromRequest(r); got != tc.want {
				t.Errorf("sessionIDFromRequest = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSessionBindingExpiresAndRefreshes 覆盖空闲 TTL：过期后拒绝并清理，有效访问则刷新到期时间。
func TestSessionBindingExpiresAndRefreshes(t *testing.T) {
	g := NewGateway(nil)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g.sessions.now = func() time.Time { return now }
	scope := &Scope{KeyID: 11, UserID: 7, GroupID: 3}
	g.bindSession("sess-1", scope)

	now = now.Add(sessionBindingTTL - time.Second)
	if !g.checkSession("sess-1", scope) {
		t.Fatal("未到期的绑定应通过")
	}
	now = now.Add(sessionBindingTTL - time.Second)
	if !g.checkSession("sess-1", scope) {
		t.Fatal("有效访问应刷新到期时间")
	}
	if !g.sessionBound("sess-1") {
		t.Fatal("未到期的绑定应视为已绑定")
	}
	now = now.Add(sessionBindingTTL + time.Second)
	if g.checkSession("sess-1", scope) {
		t.Fatal("空闲过期后的绑定不应通过")
	}
	if _, ok := g.sessions.entries["sess-1"]; ok {
		t.Fatal("检查发现过期后应删除条目")
	}
	if g.sessionBound("sess-1") {
		t.Fatal("过期绑定不应视为已绑定")
	}
}

// TestSessionBindingMismatchDoesNotRefresh 断言身份不符的请求不会延长会话寿命。
func TestSessionBindingMismatchDoesNotRefresh(t *testing.T) {
	g := NewGateway(nil)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g.sessions.now = func() time.Time { return now }
	scope := &Scope{KeyID: 11, UserID: 7, GroupID: 3}
	g.bindSession("sess-1", scope)

	if g.checkSession("sess-1", &Scope{KeyID: 12, UserID: 7, GroupID: 3}) {
		t.Fatal("身份不符不应通过")
	}
	now = now.Add(sessionBindingTTL + time.Second)
	if g.checkSession("sess-1", scope) {
		t.Fatal("身份不符的请求不应刷新绑定到期时间")
	}
}

// TestSessionBindingCapacityEvictsEarliest 断言容量上限生效，最早到期的条目被淘汰。
func TestSessionBindingCapacityEvictsEarliest(t *testing.T) {
	g := NewGateway(nil)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g.sessions.now = func() time.Time { return now }
	scope := &Scope{KeyID: 11, UserID: 7, GroupID: 3}
	for i := 0; i < maxSessionBindings; i++ {
		now = now.Add(time.Millisecond)
		g.bindSession(fmt.Sprintf("sess-%d", i), scope)
	}
	if got := len(g.sessions.entries); got != maxSessionBindings {
		t.Fatalf("entry count = %d, want %d", got, maxSessionBindings)
	}
	g.bindSession("sess-overflow", scope)
	if got := len(g.sessions.entries); got != maxSessionBindings {
		t.Fatalf("entry count after overflow = %d, want %d", got, maxSessionBindings)
	}
	if g.sessionBound("sess-0") {
		t.Fatal("最早到期的条目应被淘汰")
	}
	if !g.sessionBound("sess-overflow") || !g.sessionBound(fmt.Sprintf("sess-%d", maxSessionBindings-1)) {
		t.Fatal("新绑定与最近条目应保留")
	}
}
