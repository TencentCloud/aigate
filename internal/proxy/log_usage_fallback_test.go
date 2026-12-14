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

package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/callback"
	"aigate/internal/model"
	"aigate/internal/proxy"
)

// fallbackEventSink 收集 callback 事件；Submit 必须非阻塞，用带缓冲 channel 承接。
type fallbackEventSink struct {
	ch chan callback.Event
}

func newFallbackEventSink() *fallbackEventSink {
	return &fallbackEventSink{ch: make(chan callback.Event, 4)}
}

func (s *fallbackEventSink) Submit(e callback.Event) {
	select {
	case s.ch <- e:
	default:
	}
}

// wait 等待一条事件（中间件在 handler 返回前同步 Submit，超时只防御回归）。
func (s *fallbackEventSink) wait(t *testing.T) callback.Event {
	t.Helper()
	select {
	case e := <-s.ch:
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("3 秒内未收到 callback 事件")
		return callback.Event{}
	}
}

// TestLogUsageFallbackAttempts 验证真实 fallback 循环把每次上游尝试注入 callback 事实：
// primary 返回 503、backup 成功，客户端看到 200 与 fallback 头，事件里 Attempts >= 2。
func TestLogUsageFallbackAttempts(t *testing.T) {
	allowPrivateUpstreams(t)
	store, _ := newTestStore(t)

	primaryUp, _ := startUpstream(t, respondConstantJSON(http.StatusServiceUnavailable,
		`{"error":{"message":"primary down"}}`))
	backupUp, _ := startUpstream(t, respondConstantJSON(http.StatusOK, okChatBody))

	usage := proxy.NewUsageWriter(store, 0, nil)
	usage.Start()
	t.Cleanup(func() { usage.Stop(context.Background()) })

	sink := newFallbackEventSink()
	mux := http.NewServeMux()
	handler := proxy.NewHandler(store, usage, 429)
	handler.Register(mux)
	server := httptest.NewServer(callback.Middleware(mux, sink))
	t.Cleanup(server.Close)

	pm := mustCreateAIModel(t, store, withCompat(newAIModel("mock-a", primaryUp.URL),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, store, newAIModel("mock-b", backupUp.URL))
	user := mustCreateUser(t, store, "tester")
	_, token := mustCreateKey(t, store, user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/chat/completions",
		strings.NewReader(reqWithModel("mock-a")))
	if err != nil {
		t.Fatalf("构造请求失败：%v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, readBody(t, resp))
	}
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want mock-b", got)
	}
	_ = readBody(t, resp)

	e := sink.wait(t)
	if e.Attempts < 2 {
		t.Errorf("Attempts = %d, want >= 2（fallback 循环每次尝试都应计数）", e.Attempts)
	}
	if e.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", e.StatusCode)
	}
}
