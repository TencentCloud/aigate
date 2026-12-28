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

// 本文件是流式/护栏记账尾帧门的白盒用例：
//   - logUsageDeferred 必须把无 sink 直接记账的错误传导给调用方（不再吞掉）；
//   - flushPendingUsage 在一次 flush 内所有回调都成功后才释放尾帧门，
//     任一失败即 abort，且成功回调不得提前释放成功终态；
//   - 错误终态（非 2xx 记账）在记账失败时仍保留，不被尾帧门吞掉。

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/guardrail"
	"aigate/internal/model"
)

func TestLogUsageDeferredPropagatesError(t *testing.T) {
	h := &Handler{usage: &internalUsageRecorder{err: errors.New("ledger unavailable")}}
	key := &model.APIKey{ID: 1}
	resolved := &model.Resolved{ModelID: "m", Provider: "p"}
	start := time.Now()
	const successTerminal = "data: [DONE]\n\n"
	const errorTerminal = "data: {\"type\":\"response.failed\"}\n\n"

	t.Run("success status aborts held success terminal", func(t *testing.T) {
		rec := newGateRecorder()
		rec.header.Set("Content-Type", "text/event-stream")
		w, r := withTerminalGate(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		gate := terminalGateFromContext(r.Context())
		if gate == nil {
			t.Fatal("terminalGateFromContext 返回 nil")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: one\n\n"))
		_, _ = w.Write([]byte(successTerminal))
		err := h.logUsageDeferred(r.Context(), w, key, resolved, nil, http.StatusOK, start)
		if err == nil || !errors.Is(err, errQuotaUnavailable) {
			t.Fatalf("logUsageDeferred error = %v, want errQuotaUnavailable", err)
		}
		if got := rec.body.String(); strings.Contains(got, successTerminal) {
			t.Fatalf("记账失败时成功终态不得出现: %q", got)
		}
	})

	t.Run("error status releases held error terminal", func(t *testing.T) {
		rec := newGateRecorder()
		rec.header.Set("Content-Type", "text/event-stream")
		w, r := withTerminalGate(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		gate := terminalGateFromContext(r.Context())
		if gate == nil {
			t.Fatal("terminalGateFromContext 返回 nil")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: one\n\n"))
		_, _ = w.Write([]byte(errorTerminal))

		err := h.logUsageDeferred(r.Context(), w, key, resolved, nil, http.StatusBadGateway, start)
		if err == nil || !errors.Is(err, errQuotaUnavailable) {
			t.Fatalf("logUsageDeferred error = %v, want errQuotaUnavailable", err)
		}
		if got := rec.body.String(); !strings.Contains(got, errorTerminal) {
			t.Fatalf("错误终态不得被记账失败吞掉: %q", got)
		}
	})
}

func TestGuardrailSinkFlushPendingUsageRequiresAllSuccess(t *testing.T) {
	const terminal = "data: [DONE]\n\n"

	newSinkWithGate := func(t *testing.T) (*guardrailSink, *gateRecorder, http.ResponseWriter) {
		t.Helper()
		rec := newGateRecorder()
		rec.header.Set("Content-Type", "text/event-stream")
		w, r := withTerminalGate(rec, httptest.NewRequest(http.MethodPost, "/", nil))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: one\n\n"))
		_, _ = w.Write([]byte(terminal))
		sink := newGuardrailSink(w, nil, guardrail.Meta{Route: chatRoute})
		sink.ctx = r.Context()
		return sink, rec, w
	}

	t.Run("failure in later callback aborts even after earlier success", func(t *testing.T) {
		sink, rec, _ := newSinkWithGate(t)
		first, second := 0, 0
		sink.deferUsage(func(int) error {
			first++
			return nil
		})
		sink.deferUsage(func(int) error {
			second++
			if strings.Contains(rec.body.String(), terminal) {
				t.Fatal("所有回调完成前尾帧门不得释放成功终态")
			}
			return errors.New("ledger unavailable")
		})
		err := sink.flushPendingUsage(http.StatusOK)
		if err == nil {
			t.Fatal("flushPendingUsage 必须返回回调错误")
		}
		if first != 1 || second != 1 {
			t.Fatalf("回调调用次数 = %d/%d, want 1/1（失败后仍需执行全部回调）", first, second)
		}
		if got := rec.body.String(); strings.Contains(got, terminal) {
			t.Fatalf("任一回调失败时尾帧门必须 abort，终态不得写出: %q", got)
		}
		if err2 := sink.flushPendingUsage(http.StatusOK); err2 != nil {
			t.Fatalf("第二次 flush 应无待处理回调，err = %v", err2)
		}
	})

	t.Run("all callbacks succeed then release terminal", func(t *testing.T) {
		sink, rec, _ := newSinkWithGate(t)
		calls := 0
		for i := 0; i < 2; i++ {
			sink.deferUsage(func(int) error {
				calls++
				if strings.Contains(rec.body.String(), terminal) {
					t.Fatal("所有回调完成前尾帧门不得释放成功终态")
				}
				return nil
			})
		}
		if err := sink.flushPendingUsage(http.StatusOK); err != nil {
			t.Fatalf("flushPendingUsage: %v", err)
		}
		if calls != 2 {
			t.Fatalf("回调调用次数 = %d, want 2", calls)
		}
		if got := rec.body.String(); !strings.Contains(got, terminal) {
			t.Fatalf("全部回调成功后必须释放终态: %q", got)
		}
	})

	t.Run("empty pending does not release gate", func(t *testing.T) {
		sink, rec, _ := newSinkWithGate(t)
		if err := sink.flushPendingUsage(http.StatusOK); err != nil {
			t.Fatalf("flushPendingUsage: %v", err)
		}
		if got := rec.body.String(); strings.Contains(got, terminal) {
			t.Fatalf("无待处理记账时不得释放尾帧门: %q", got)
		}
	})
}
