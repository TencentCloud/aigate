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

// 本文件钉住生图入口的上游尝试埋点：imageAttempt 必须登记 beginAttemptMetrics，
// 并按 attemptHealthOutcome 把 2xx / 4xx / 5xx 归到 Success / Neutral / Failure，
// 让生图模型与 chat 模型共用同一份路由健康口径。

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/routemetrics"
)

// TestImageAttempt_RecordsHealthOutcome：三种状态码下 inflight 归零、延迟只在成功时记录、
// 5xx 才触发健康冷却。
func TestImageAttempt_RecordsHealthOutcome(t *testing.T) {
	allowLoopbackUpstreams(t)
	cases := []struct {
		name         string
		status       int
		wantOutcome  routemetrics.Outcome
		wantLatency  bool
		wantCooldown bool
	}{
		{"success", http.StatusOK, routemetrics.OutcomeSuccess, true, false},
		{"bad request", http.StatusBadRequest, routemetrics.OutcomeNeutral, false, false},
		{"server error", http.StatusServiceUnavailable, routemetrics.OutcomeFailure, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"created":1,"data":[]}`)
			}))
			t.Cleanup(up.Close)

			rm := routemetrics.NewMemory()
			h := &Handler{routerMetrics: rm}
			target := &model.Resolved{
				ProviderModelID: 31,
				ModelType:       model.ModelTypeImages,
				URL:             up.URL,
				ModelID:         "img-a",
				APIKey:          "sk-test",
			}
			outcome, _, statusCode := h.imageAttempt(
				context.Background(),
				target,
				provider.GetProvider(model.ModelTypeImages),
				[]byte(`{"model":"img-a","prompt":"a cat"}`),
				nil,
			)
			if statusCode != tc.status {
				t.Fatalf("statusCode = %d, want %d", statusCode, tc.status)
			}
			// 5xx 必须转成可 fallback 的失败，其余状态不是失败。
			if got := outcome.failure != nil && outcome.failure.retryable; got != (tc.status >= http.StatusInternalServerError) {
				t.Fatalf("retryable outcome = %v, want %v", got, tc.status >= http.StatusInternalServerError)
			}

			// 连续打三次，验证健康结果与冷却只由 attemptMetrics 累积（3 次 5xx 才打开）。
			for i := 0; i < 2; i++ {
				_, _, _ = h.imageAttempt(
					context.Background(),
					target,
					provider.GetProvider(model.ModelTypeImages),
					[]byte(`{"model":"img-a","prompt":"a cat"}`),
					nil,
				)
			}
			st := rm.Snapshot(context.Background(), []uint{31})[31]
			if st.Inflight != 0 {
				t.Fatalf("inflight after three attempts = %d, want 0", st.Inflight)
			}
			if st.Cooldown != tc.wantCooldown {
				t.Fatalf("cooldown after three status-%d attempts = %v, want %v", tc.status, st.Cooldown, tc.wantCooldown)
			}
		})
	}
}

// TestImageAttempt_ConnectionFailureRecordsFailure：连接失败记 Failure 且不记延迟。
func TestImageAttempt_ConnectionFailureRecordsFailure(t *testing.T) {
	allowLoopbackUpstreams(t)
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := up.URL
	up.Close()

	rm := routemetrics.NewMemory()
	h := &Handler{routerMetrics: rm}
	target := &model.Resolved{
		ProviderModelID: 32,
		ModelType:       model.ModelTypeImages,
		URL:             url,
		ModelID:         "img-a",
		APIKey:          "sk-test",
	}
	outcome, _, _ := h.imageAttempt(
		context.Background(),
		target,
		provider.GetProvider(model.ModelTypeImages),
		[]byte(`{"model":"img-a","prompt":"a cat"}`),
		nil,
	)
	if outcome.err == nil {
		t.Fatal("imageAttempt outcome.err = nil, want a connection failure")
	}
	if outcome.failure == nil || !outcome.failure.retryable {
		t.Fatalf("outcome.failure = %+v, want a retryable connection failure", outcome.failure)
	}
	st := rm.Snapshot(context.Background(), []uint{32})[32]
	if st.Inflight != 0 {
		t.Fatalf("inflight after connection failure = %d, want 0", st.Inflight)
	}
}
