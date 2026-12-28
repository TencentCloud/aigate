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

package callback_test

// 本文件是 callback 与 requestlog 两个边缘采集中间件的测试期组合：
// 生产代码保持互不依赖，仅在这里验证任一包裹顺序下两侧共享同一请求 ID。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/callback"
	"aigate/internal/requestlog"
)

// logSink 收集 requestlog 提交的条目。
type logSink struct {
	entries []requestlog.Entry
}

func (s *logSink) Submit(e requestlog.Entry) { s.entries = append(s.entries, e) }

// eventSink 收集 callback 提交的事件。
type eventSink struct {
	events []callback.Event
}

func (s *eventSink) Submit(e callback.Event) { s.events = append(s.events, e) }

// TestRequestIDSharedAcrossMiddlewares：callback 在外层或内层时，requestlog 的 Entry.ID
// 与 callback 的 Event.ID/Event.RequestID 以及响应头都必须一致，trace 与请求日志可对账。
func TestRequestIDSharedAcrossMiddlewares(t *testing.T) {
	cases := []struct {
		name          string
		callbackOuter bool
	}{
		{"callback 外层", true},
		{"requestlog 外层", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callback.ObserveAttempt(r.Context())
				callback.Observe(r.Context(), callback.Facts{APIKeyID: 1, StatusCode: http.StatusOK})
				_, _ = w.Write([]byte(`{}`))
			})
			logs := &logSink{}
			events := &eventSink{}
			var h http.Handler
			if tc.callbackOuter {
				h = callback.Middleware(requestlog.Middleware(inner, logs, 1<<20), events)
			} else {
				h = requestlog.Middleware(callback.Middleware(inner, events), logs, 1<<20)
			}

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
			h.ServeHTTP(rec, req)

			if len(logs.entries) != 1 || len(events.events) != 1 {
				t.Fatalf("两侧应各产出一条记录：log=%d event=%d", len(logs.entries), len(events.events))
			}
			entry, ev := logs.entries[0], events.events[0]
			if entry.ID == "" || entry.ID != ev.ID || entry.ID != ev.RequestID {
				t.Errorf("请求 ID 应两侧一致：requestlog=%q trace=%q request=%q", entry.ID, ev.ID, ev.RequestID)
			}
			if got := rec.Result().Header.Get(requestlog.RequestIDHeader); got != entry.ID {
				t.Errorf("响应头应与两侧一致：header=%q id=%q", got, entry.ID)
			}
		})
	}
}
