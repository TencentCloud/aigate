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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/callback"
	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/quota"
)

// internalUsageRecorder 是最小 UsageRecorder 桩：不落库，只记录调用并可选返回错误。
type internalUsageRecorder struct {
	calls int
	err   error
}

func (r *internalUsageRecorder) Record(context.Context, *model.LLMUsageLog, []*quota.Reservation) error {
	r.calls++
	return r.err
}

type eventSink struct {
	mu     sync.Mutex
	events []callback.Event
}

func (s *eventSink) Submit(e callback.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *eventSink) last(t *testing.T) callback.Event {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == 0 {
		t.Fatal("未收到 callback 事件")
	}
	return s.events[len(s.events)-1]
}

func TestLogUsageInjectsCallbackFacts(t *testing.T) {
	sink := &eventSink{}
	h := &Handler{usage: &internalUsageRecorder{}}
	key := &model.APIKey{ID: 7, UserID: 3, GroupID: 1}
	resolved := &model.Resolved{ModelID: "ccr/gpt", Provider: "openai"}

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callback.ObserveAttempt(r.Context())
		h.logUsage(r.Context(), key, resolved, &provider.Usage{
			PromptTokens: 3, CompletionTokens: 5, TotalTokens: 8,
		}, http.StatusOK, time.Now())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"}}]}`))
	})
	srv := httptest.NewServer(callback.Middleware(inner, sink))
	defer srv.Close()

	body := `{"model":"gpt","user":"u-1","messages":[{"role":"user","content":"hello"}]}`
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	e := sink.last(t)
	if e.APIKeyID != 7 || e.UserID != 3 || e.GroupID != 1 {
		t.Errorf("身份事实不符：%+v", e)
	}
	if e.ModelResolved != "ccr/gpt" || e.Provider != "openai" || e.EndUser != "u-1" {
		t.Errorf("模型/终端用户不符：%+v", e)
	}
	if e.Usage == nil || e.Usage.PromptTokens != 3 || e.Usage.CompletionTokens != 5 {
		t.Errorf("usage 不符：%+v", e.Usage)
	}
	if e.Attempts != 1 || e.StatusCode != http.StatusOK {
		t.Errorf("attempts/status 不符：%+v", e)
	}
	var out map[string]any
	if err := json.Unmarshal(e.Output, &out); err != nil || out["content"] != "hi" {
		t.Errorf("output 应重建为 assistant 消息：%s", e.Output)
	}
}

func TestLogUsageLastObserveWins(t *testing.T) {
	sink := &eventSink{}
	h := &Handler{usage: &internalUsageRecorder{}}
	key := &model.APIKey{ID: 1}
	resolved := &model.Resolved{ModelID: "m1", Provider: "p"}

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		// 两次上游尝试：每个尝试开始计数一次，失败尝试不记账。
		callback.ObserveAttempt(ctx)
		callback.ObserveAttempt(ctx)
		h.logUsage(ctx, key, resolved, nil, http.StatusInternalServerError, time.Now())
		h.logUsage(ctx, key, resolved, &provider.Usage{PromptTokens: 1, TotalTokens: 1}, http.StatusOK, time.Now())
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(callback.Middleware(inner, sink))
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("请求失败：%v", err)
	}
	resp.Body.Close()

	e := sink.last(t)
	if e.Attempts != 2 || e.StatusCode != http.StatusOK {
		t.Errorf("fallback 应收敛到最后一次成功且 attempts=2：%+v", e)
	}
	if e.Usage == nil || e.Usage.TotalTokens != 1 {
		t.Errorf("usage 应为最后一次：%+v", e.Usage)
	}
}
