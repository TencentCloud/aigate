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

package metrics_test

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/metrics"
)

// inferencePaths 是计划固定的八个推理 POST 路径白名单。
var inferencePaths = []string{
	"/v1/chat/completions",
	"/v1/messages",
	"/v1/responses",
	"/v1/embeddings",
	"/v1/rerank",
	"/v1/images/generations",
	"/v1/decisions",
	"/v1/systemone",
}

// serve 走真实 HTTP 处理链驱动一次中间件请求。
func serve(c *metrics.Collector, next http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	metrics.Middleware(next, c).ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func metricValue(body, line string) (float64, bool) {
	prefix := line + " "
	for _, row := range strings.Split(body, "\n") {
		if !strings.HasPrefix(row, prefix) {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(row, prefix)), 64)
		return v, err == nil
	}
	return 0, false
}

func TestMiddlewareCountsInferenceOnly(t *testing.T) {
	c := metrics.NewCollector()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, path := range inferencePaths {
		serve(c, next, http.MethodPost, path)
	}
	if rec := serve(c, next, http.MethodGet, "/v1/models"); rec.Code != http.StatusOK {
		t.Fatalf("/v1/models status = %d, want 200", rec.Code)
	}
	if rec := serve(c, next, http.MethodGet, "/admin/settings"); rec.Code != http.StatusOK {
		t.Fatalf("/admin/settings status = %d, want 200", rec.Code)
	}

	body := scrape(t, c)
	for _, path := range inferencePaths {
		assertSamples(t, body, fmt.Sprintf(`aigate_requests_total{endpoint=%q,status_code="200"} 1`, path))
	}
	for _, path := range []string{"/v1/models", "/admin/settings"} {
		if strings.Contains(body, path) {
			t.Errorf("非白名单路径 %s 被观测: %s", path, body)
		}
	}
	assertSamples(t, body, `aigate_requests_total{endpoint="",status_code=""} 0`)
}

// 白名单只约束推理 POST；同路径的其它方法保持直通且不产生指标。
func TestMiddlewareOnlyObservesPost(t *testing.T) {
	c := metrics.NewCollector()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if rec := serve(c, next, method, "/v1/chat/completions"); rec.Code != http.StatusCreated {
			t.Errorf("%s status = %d, want 201", method, rec.Code)
		}
	}
	body := scrape(t, c)
	if strings.Contains(body, `aigate_requests_total{endpoint="/v1/chat/completions"`) {
		t.Errorf("非 POST 请求被观测: %s", body)
	}
}

func TestMiddlewareUsesClientStatus(t *testing.T) {
	c := metrics.NewCollector()
	statusHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.WriteHeader(http.StatusInternalServerError) // 客户端只看到首次状态码
		_, _ = w.Write([]byte("rate limited"))
	})
	rec := serve(c, statusHandler, http.MethodPost, "/v1/chat/completions")
	if rec.Code != http.StatusTooManyRequests || rec.Body.String() != "rate limited" {
		t.Fatalf("响应 = (%d, %q), want (429, rate limited)", rec.Code, rec.Body.String())
	}
	// 只写响应体、未显式写头时按 200 计。
	noHeader := serve(c, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}), http.MethodPost, "/v1/messages")
	if noHeader.Code != http.StatusOK || noHeader.Body.String() != "ok" {
		t.Fatalf("响应 = (%d, %q), want (200, ok)", noHeader.Code, noHeader.Body.String())
	}

	body := scrape(t, c)
	assertSamples(t, body,
		`aigate_requests_total{endpoint="/v1/chat/completions",status_code="429"} 1`,
		`aigate_requests_total{endpoint="/v1/messages",status_code="200"} 1`,
	)
	if strings.Contains(body, `status_code="500"`) {
		t.Errorf("重复 WriteHeader 覆盖了客户端可见状态码: %s", body)
	}
	if strings.Contains(body, `aigate_requests_total{endpoint="/v1/chat/completions",status_code="200"}`) {
		t.Errorf("429 请求被记成 200: %s", body)
	}
}

// flushWriter 是可观测底层写入、写头与 Flush 能力的响应写出器。
type flushWriter struct {
	header  http.Header
	body    bytes.Buffer
	status  int
	flushed bool
}

func (w *flushWriter) Header() http.Header         { return w.header }
func (w *flushWriter) WriteHeader(status int)      { w.status = status }
func (w *flushWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *flushWriter) Flush()                      { w.flushed = true }

func TestMiddlewarePreservesFlusher(t *testing.T) {
	c := metrics.NewCollector()
	base := &flushWriter{header: make(http.Header)}
	var gotFlusher http.Flusher
	var gotUnwrap http.ResponseWriter
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			t.Error("包装 writer 未实现 http.Flusher")
		} else {
			gotFlusher = f
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			t.Error("包装 writer 未实现 Unwrap")
		} else {
			gotUnwrap = u.Unwrap()
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush = %v, want nil", err)
		}
		_, _ = w.Write([]byte("chunk"))
	})
	metrics.Middleware(next, c).ServeHTTP(base, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))

	if gotFlusher == nil {
		t.Fatal("handler 未收到 http.Flusher")
	}
	if gotUnwrap != base {
		t.Errorf("Unwrap() = %v, want 原 writer", gotUnwrap)
	}
	if !base.flushed || base.status != http.StatusOK || base.body.String() != "chunk" {
		t.Errorf("底层 writer = (flushed=%t, status=%d, body=%q), want (true, 200, chunk)",
			base.flushed, base.status, base.body.String())
	}
	assertSamples(t, scrape(t, c), `aigate_requests_total{endpoint="/v1/chat/completions",status_code="200"} 1`)
}

func TestMiddlewareInflight(t *testing.T) {
	c := metrics.NewCollector()
	const endpoint = "/v1/chat/completions"
	line := `aigate_inflight_requests{endpoint="` + endpoint + `"}`
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		v, ok := metricValue(scrape(t, c), line)
		if !ok || v != 1 {
			t.Errorf("handler 内在途数 = (%v, %t), want (1, true)", v, ok)
		}
		w.WriteHeader(http.StatusAccepted)
	})
	serve(c, next, http.MethodPost, endpoint)

	v, ok := metricValue(scrape(t, c), line)
	if !ok || v != 0 {
		t.Fatalf("请求结束后在途数 = (%v, %t), want (0, true)", v, ok)
	}
	assertSamples(t, scrape(t, c), `aigate_requests_total{endpoint="/v1/chat/completions",status_code="202"} 1`)
}

func TestMiddlewareCallsRequestHook(t *testing.T) {
	c := metrics.NewCollector()
	var gotEndpoint string
	var gotStatus int
	var gotDuration time.Duration
	calls := 0
	c.SetRequestHook(func(endpoint string, status int, d time.Duration) {
		calls++
		gotEndpoint, gotStatus, gotDuration = endpoint, status, d
	})
	const wait = 20 * time.Millisecond
	const endpoint = "/v1/chat/completions"
	serve(c, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(wait)
		w.WriteHeader(http.StatusTooManyRequests)
	}), http.MethodPost, endpoint)
	serve(c, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}), http.MethodGet, "/v1/models")

	if calls != 1 || gotEndpoint != endpoint || gotStatus != http.StatusTooManyRequests {
		t.Fatalf("hook = (%d, %q, %d, %v), want (1, %s, 429, >=%v)",
			calls, gotEndpoint, gotStatus, gotDuration, endpoint, wait)
	}
	if gotDuration < wait || gotDuration > 5*time.Second {
		t.Errorf("hook 耗时 = %v, want >= %v 且合理", gotDuration, wait)
	}
	sum, ok := metricValue(scrape(t, c), `aigate_request_duration_seconds_sum{endpoint="`+endpoint+`"}`)
	if !ok || math.Abs(sum-gotDuration.Seconds()) > 1e-6 {
		t.Errorf("直方图 sum = (%v, %t), hook 耗时 = %v 秒，两者应相同", sum, ok, gotDuration.Seconds())
	}
}
