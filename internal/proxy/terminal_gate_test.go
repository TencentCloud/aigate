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

// 本文件是尾帧门的白盒用例：SSE 只扣住最后一个完整事件与尾部未成帧字节，
// 之前的完整事件立即下发并 Flush；Release 写出扣住的尾部，Abort 丢弃尾部；
// 非 SSE 响应直通不缓存。覆盖跨 Write 拆分的半帧与分隔符。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// gateRecorder 记录真实 writer 收到的状态码、头、字节与 Flush 次数。
type gateRecorder struct {
	header  http.Header
	status  int
	body    strings.Builder
	flushes int
}

func newGateRecorder() *gateRecorder { return &gateRecorder{header: http.Header{}} }

func (r *gateRecorder) Header() http.Header { return r.header }

func (r *gateRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *gateRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(p)
}

func (r *gateRecorder) Flush() { r.flushes++ }

// newSSEGate 构造一个 SSE 响应的尾帧门（先写头再返回门）。
func newSSEGate(t *testing.T, rec *gateRecorder) (*terminalGate, http.ResponseWriter, *http.Request) {
	t.Helper()
	rec.header.Set("Content-Type", "text/event-stream")
	w, r := withTerminalGate(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	g := terminalGateFromContext(r.Context())
	if g == nil {
		t.Fatal("terminalGateFromContext 返回 nil")
	}
	w.WriteHeader(http.StatusOK)
	if rec.status != http.StatusOK {
		t.Fatalf("WriteHeader 未立即转发，status = %d", rec.status)
	}
	return g, w, r
}

func TestTerminalGateHoldsLastSSEEvent(t *testing.T) {
	const (
		event1 = "data: one\n\n"
		event2 = "data: two\n\n"
		event3 = "data: [DONE]\n\n"
	)

	t.Run("three events then release", func(t *testing.T) {
		rec := newGateRecorder()
		gate, w, _ := newSSEGate(t, rec)
		if _, ok := w.(http.Flusher); !ok {
			t.Fatal("包裹后的 writer 必须实现 http.Flusher")
		}
		unwrap, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok || unwrap.Unwrap() != rec {
			t.Fatal("包裹后的 writer 必须经 Unwrap 返回底层 writer")
		}

		for _, chunk := range []string{event1, event2, event3} {
			if _, err := w.Write([]byte(chunk)); err != nil {
				t.Fatalf("gate write: %v", err)
			}
		}
		body := rec.body.String()
		if !strings.Contains(body, event1) || !strings.Contains(body, event2) {
			t.Fatalf("前两个事件必须已到达客户端, got %q", body)
		}
		if strings.Contains(body, event3) {
			t.Fatalf("最后一个事件必须被扣住, got %q", body)
		}
		if rec.flushes == 0 {
			t.Fatal("下发之前的事件后必须 Flush 底层 writer")
		}
		// Flush 不得泄露扣住的尾部。
		w.(http.Flusher).Flush()
		if strings.Contains(rec.body.String(), event3) {
			t.Fatalf("Flush 泄露了扣住的尾部, got %q", rec.body.String())
		}

		gate.Release()
		if !strings.Contains(rec.body.String(), event3) {
			t.Fatalf("Release 后最后一个事件必须出现, got %q", rec.body.String())
		}
		flushesAfterRelease := rec.flushes
		if flushesAfterRelease == 0 {
			t.Fatal("Release 写出尾部后必须 Flush")
		}
		// 幂等：重复 Release 不得重复追加，也不得 panic。
		gate.Release()
		if got := strings.Count(rec.body.String(), event3); got != 1 {
			t.Fatalf("重复 Release 导致尾部写出 %d 次", got)
		}
	})

	t.Run("two events immediate and third appears after release", func(t *testing.T) {
		rec := newGateRecorder()
		gate, w, _ := newSSEGate(t, rec)
		_, _ = w.Write([]byte(event1))
		if got := rec.body.String(); got != "" {
			t.Fatalf("只有一个事件时必须扣住, got %q", got)
		}
		_, _ = w.Write([]byte(event2))
		if got := rec.body.String(); got != event1 {
			t.Fatalf("第二个事件到达时必须只下发第一个, got %q", got)
		}
		_, _ = w.Write([]byte(event3))
		if got := rec.body.String(); got != event1+event2 {
			t.Fatalf("第三个事件到达时前两个必须已下发, got %q", got)
		}
		gate.Release()
		if got := rec.body.String(); got != event1+event2+event3 {
			t.Fatalf("Release 后必须补齐第三事件, got %q", got)
		}
	})

	t.Run("split across writes including delimiter", func(t *testing.T) {
		rec := newGateRecorder()
		gate, w, _ := newSSEGate(t, rec)
		// 逐字节拆开：事件内容、\n\n 分隔符都跨 Write。
		for _, chunk := range []string{"data: one\n", "\ndata: two\n", "\ndata: [DONE]", "\n\n"} {
			if _, err := w.Write([]byte(chunk)); err != nil {
				t.Fatalf("gate write: %v", err)
			}
		}
		body := rec.body.String()
		if !strings.Contains(body, event1) || !strings.Contains(body, event2) {
			t.Fatalf("跨 Write 拆分的前两个事件必须已下发, got %q", body)
		}
		if strings.Contains(body, event3) {
			t.Fatalf("跨 Write 拆分的最后一个事件必须被扣住, got %q", body)
		}
		gate.Release()
		if !strings.Contains(rec.body.String(), event3) {
			t.Fatalf("Release 后必须写出跨 Write 拆分的尾部, got %q", rec.body.String())
		}
	})

	t.Run("abort drops terminal and is idempotent", func(t *testing.T) {
		rec := newGateRecorder()
		gate, w, _ := newSSEGate(t, rec)
		for _, chunk := range []string{event1, event2, event3} {
			_, _ = w.Write([]byte(chunk))
		}
		gate.Abort()
		if got := rec.body.String(); strings.Contains(got, event3) {
			t.Fatalf("Abort 后最后一个事件不得出现, got %q", got)
		}
		gate.Abort()
		gate.Release()
		if got := rec.body.String(); strings.Contains(got, event3) {
			t.Fatalf("Abort 后 Release 不得补写尾部, got %q", got)
		}
		if got := rec.body.String(); got != event1+event2 {
			t.Fatalf("Abort 不得丢弃之前已下发的事件, got %q", got)
		}
	})

	t.Run("abort before any event then later write passes through", func(t *testing.T) {
		rec := newGateRecorder()
		gate, w, _ := newSSEGate(t, rec)
		gate.Abort()
		// 记账失败后由上层写入的错误终态不受阻。
		if _, err := w.Write([]byte("data: {\"error\":\"x\"}\n\n")); err != nil {
			t.Fatalf("post-abort write: %v", err)
		}
		if got := rec.body.String(); !strings.Contains(got, `"error":"x"`) {
			t.Fatalf("Abort 之后写入的错误终态必须直通, got %q", got)
		}
	})
}

func TestTerminalGatePassesNonSSE(t *testing.T) {
	rec := newGateRecorder()
	rec.header.Set("Content-Type", "application/json")
	w, r := withTerminalGate(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	gate := terminalGateFromContext(r.Context())
	if gate == nil {
		t.Fatal("terminalGateFromContext 返回 nil")
	}
	if _, ok := w.(http.Flusher); !ok {
		t.Fatal("非 SSE 直通 writer 也必须实现 http.Flusher")
	}
	if unwrap, ok := w.(interface{ Unwrap() http.ResponseWriter }); !ok || unwrap.Unwrap() != rec {
		t.Fatal("非 SSE 直通 writer 必须经 Unwrap 返回底层 writer")
	}

	w.Header().Set("X-Test", "1")
	w.WriteHeader(http.StatusCreated)
	const body = "{\"a\":1}\n\n{\"b\":2}"
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if rec.status != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.status)
	}
	if got := rec.body.String(); got != body {
		t.Fatalf("非 SSE 响应必须立即完整到达, got %q", got)
	}
	if rec.header.Get("X-Test") != "1" {
		t.Fatal("Header 必须返回底层同一张 header map")
	}
	if rec.flushes != 0 {
		t.Fatalf("非 SSE 写入不应额外触发 Flush, got %d", rec.flushes)
	}
	w.(http.Flusher).Flush()
	if rec.flushes != 1 {
		t.Fatalf("非 SSE Flush 必须透传, got %d", rec.flushes)
	}
	// Release/Abort 在非 SSE 上都是无操作，不得 panic。
	gate.Release()
	if _, err := w.Write([]byte("tail")); err != nil {
		t.Fatalf("post-release write: %v", err)
	}
	if got := rec.body.String(); got != body+"tail" {
		t.Fatalf("Release 后非 SSE 写入必须继续直通, got %q", got)
	}
	gate.Abort()
	if _, err := w.Write([]byte("more")); err != nil {
		t.Fatalf("post-abort write: %v", err)
	}
	if got := rec.body.String(); got != body+"tailmore" {
		t.Fatalf("Abort 后非 SSE 写入必须继续直通, got %q", got)
	}
}
