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

// 下游会话绑定：session id 到调用方身份的映射，供两种传输的包装层建连时绑定、逐请求复核。
package mcp

import (
	"net/http"
	"sync"
	"time"
)

const (
	// sseSessionParam 是旧版 SSE 传输的会话 id 查询参数（SDK 的 endpoint 事件给出）。
	sseSessionParam = "sessionid"
	// streamableSessionHeader 是 Streamable HTTP 传输的会话 id 头。
	streamableSessionHeader = "Mcp-Session-Id"
	// sessionBindingTTL 与会话绑定的空闲过期时间对齐 SDK 的 SessionTimeout：
	// SDK 空闲关闭会话时不会回调本进程，绑定条目须自行过期，避免表无限增长。
	sessionBindingTTL = streamableSessionTimeout
	// maxSessionBindings 是绑定表容量上限；超出时先清理过期条目，再淘汰最早到期者。
	maxSessionBindings = 4096
)

// sessionBinding 记录建连那次请求算出的身份与范围快照。
// 只比身份：服务器范围每次请求由 authKeyMCP 从授权表重算、中间件再从本次 header 现算，
// 不把范围冻结在会话里，避免 SDK 后续请求不回传收窄条件时把同 key 的正常会话误判为越权。
type sessionBinding struct {
	KeyID     uint
	Scope     *Scope
	expiresAt time.Time
}

// sessionBindings 是带空闲过期与容量上限的会话绑定表；并发访问由互斥锁保护。
type sessionBindings struct {
	mu      sync.Mutex
	entries map[string]sessionBinding
	now     func() time.Time
}

// newSessionBindings 返回一个空的绑定表。
func newSessionBindings() *sessionBindings {
	return &sessionBindings{
		entries: make(map[string]sessionBinding),
		now:     time.Now,
	}
}

// bindSession 记录（或覆盖）会话的身份；建连成功后由传输包装层调用。
func (g *Gateway) bindSession(sessionID string, s *Scope) {
	if sessionID == "" || s == nil {
		return
	}
	g.sessions.bind(sessionID, s)
}

// checkSession 复核会话身份：未绑定、空 scope 或身份不符一律 false（fail-closed）。
// 状态码由传输包装层按自身口径给出（SSE POST 401、Streamable 403），本函数只判定身份。
func (g *Gateway) checkSession(sessionID string, s *Scope) bool {
	if sessionID == "" || s == nil {
		return false
	}
	return g.sessions.checkAndRefresh(sessionID, s)
}

// unbindSession 在会话结束（DELETE / 关闭）时移除绑定，避免绑定表无限增长。
func (g *Gateway) unbindSession(sessionID string) {
	if sessionID == "" {
		return
	}
	g.sessions.unbind(sessionID)
}

// bound 判断会话 id 是否仍有未过期的绑定，供 authKeyMCP 兜底复核使用。
func (g *Gateway) sessionBound(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	return g.sessions.bound(sessionID)
}

func (s *sessionBindings) bind(sessionID string, scope *Scope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	if _, exists := s.entries[sessionID]; !exists && len(s.entries) >= maxSessionBindings {
		s.evictEarliestLocked()
	}
	s.entries[sessionID] = sessionBinding{
		KeyID:     scope.KeyID,
		Scope:     scope,
		expiresAt: now.Add(sessionBindingTTL),
	}
}

func (s *sessionBindings) checkAndRefresh(sessionID string, scope *Scope) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	binding, ok := s.entries[sessionID]
	if !ok {
		return false
	}
	now := s.now()
	if !now.Before(binding.expiresAt) {
		delete(s.entries, sessionID)
		return false
	}
	if !sameSessionIdentity(binding, scope) {
		return false
	}
	binding.expiresAt = now.Add(sessionBindingTTL)
	s.entries[sessionID] = binding
	return true
}

func (s *sessionBindings) bound(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	binding, ok := s.entries[sessionID]
	if !ok {
		return false
	}
	if !s.now().Before(binding.expiresAt) {
		delete(s.entries, sessionID)
		return false
	}
	return true
}

func (s *sessionBindings) unbind(sessionID string) {
	s.mu.Lock()
	delete(s.entries, sessionID)
	s.mu.Unlock()
}

func (s *sessionBindings) clear() {
	s.mu.Lock()
	s.entries = make(map[string]sessionBinding)
	s.mu.Unlock()
}

// sweepLocked 清理已过期的绑定；调用方须持有 s.mu。
func (s *sessionBindings) sweepLocked(now time.Time) {
	for id, binding := range s.entries {
		if !now.Before(binding.expiresAt) {
			delete(s.entries, id)
		}
	}
}

// evictEarliestLocked 淘汰最早到期的绑定，保证表容量有上界；调用方须持有 s.mu。
func (s *sessionBindings) evictEarliestLocked() {
	var oldestID string
	var oldest time.Time
	first := true
	for id, binding := range s.entries {
		if first || binding.expiresAt.Before(oldest) {
			oldestID = id
			oldest = binding.expiresAt
			first = false
		}
	}
	if oldestID != "" {
		delete(s.entries, oldestID)
	}
}

// sameSessionIdentity 逐项比对密钥与所属用户/分组；RequestID 与 Servers 逐请求变化，不参与比对。
func sameSessionIdentity(binding sessionBinding, s *Scope) bool {
	if binding.KeyID == 0 || binding.KeyID != s.KeyID {
		return false
	}
	if binding.Scope == nil {
		return false
	}
	return binding.Scope.UserID == s.UserID && binding.Scope.GroupID == s.GroupID
}

// sessionIDFromRequest 读本次请求的会话 id：SSE 用 ?sessionid=，Streamable 用 Mcp-Session-Id。
// 两者同时出现时以 ?sessionid= 优先（SSE 的 POST 一定带它，Streamable 不带它）。
func sessionIDFromRequest(r *http.Request) string {
	if id := r.URL.Query().Get(sseSessionParam); id != "" {
		return id
	}
	return r.Header.Get(streamableSessionHeader)
}
