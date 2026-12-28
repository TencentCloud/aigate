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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/metrics"
)

var metricNames = []string{
	"aigate_requests_total",
	"aigate_request_duration_seconds",
	"aigate_inflight_requests",
	"aigate_tokens_total",
	"aigate_cost_nanos_total",
	"aigate_upstream_requests_total",
	"aigate_upstream_duration_seconds",
	"aigate_alert_state",
	"aigate_alerts_triggered_total",
}

// scrape 走真实 HTTP 请求渲染 /metrics，并校验 Prometheus 文本格式响应头。
func scrape(t *testing.T, c *metrics.Collector) string {
	t.Helper()
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Fatalf("Content-Type = %q, want text/plain; version=0.0.4*", ct)
	}
	return rec.Body.String()
}

func assertMetricFamilies(t *testing.T, body string) {
	t.Helper()
	for _, name := range metricNames {
		if !strings.Contains(body, "# HELP "+name+" ") {
			t.Errorf("body 缺少指标 %s 的帮助行", name)
		}
		if !strings.Contains(body, "# TYPE "+name+" ") {
			t.Errorf("body 缺少指标 %s 的类型行", name)
		}
	}
}

func assertSamples(t *testing.T, body string, samples ...string) {
	t.Helper()
	for _, sample := range samples {
		if !strings.Contains(body, sample+"\n") {
			t.Errorf("body 缺少样本行 %q", sample)
		}
	}
}

func TestObserverIncrementsMetrics(t *testing.T) {
	c := metrics.NewCollector()
	c.ObserveRequest("/v1/chat/completions", 200, 150*time.Millisecond)
	c.ObserveTokens("/v1/chat/completions", "model-a", 11, 22)
	c.ObserveCost("/v1/chat/completions", "model-a", 1234)
	c.ObserveUpstream("provider-a", "success", metrics.LatencyTTFT, 30*time.Millisecond)
	c.ObserveUpstream("provider-a", "success", metrics.LatencyTotal, 300*time.Millisecond)

	body := scrape(t, c)
	assertMetricFamilies(t, body)
	assertSamples(t, body,
		`aigate_requests_total{endpoint="/v1/chat/completions",status_code="200"} 1`,
		`aigate_request_duration_seconds_count{endpoint="/v1/chat/completions"} 1`,
		`aigate_tokens_total{endpoint="/v1/chat/completions",kind="input",model="model-a"} 11`,
		`aigate_tokens_total{endpoint="/v1/chat/completions",kind="output",model="model-a"} 22`,
		`aigate_cost_nanos_total{endpoint="/v1/chat/completions",model="model-a"} 1234`,
		`aigate_upstream_requests_total{outcome="success",provider_model="provider-a"} 2`,
		`aigate_upstream_duration_seconds_count{kind="ttft",provider_model="provider-a"} 1`,
		`aigate_upstream_duration_seconds_count{kind="total",provider_model="provider-a"} 1`,
	)
}

func TestMetricsHandlerEscapesLabels(t *testing.T) {
	c := metrics.NewCollector()
	model := "m\"x\\y\nz"
	c.ObserveTokens("/v1/chat/completions", model, 1, 2)

	body := scrape(t, c)
	// 引号转义为 \"、反斜杠转义为 \\、换行转义为 \n（字面量）。
	assertSamples(t, body, `aigate_tokens_total{endpoint="/v1/chat/completions",kind="input",model="m\"x\\y\nz"} 1`)
	if strings.Contains(body, "m\"x\\y\nz\"") {
		t.Error("标签中出现裸换行")
	}
}

// 冷启动抓取也必须能拿到全部指标的帮助行，便于 promtool 与面板核对指标清单。
func TestHandlerExposesAllMetricFamiliesOnFreshCollector(t *testing.T) {
	body := scrape(t, metrics.NewCollector())
	assertMetricFamilies(t, body)
}

func TestObserverNeverBlocks(t *testing.T) {
	c := metrics.NewCollector()
	c.SetRequestHook(func(string, int, time.Duration) {})

	const goroutines = 16
	const iterations = 32
	var wg sync.WaitGroup
	done := make(chan struct{})
	for g := range goroutines {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iterations {
				label := fmt.Sprintf("model-%d", i)
				c.ObserveRequest("/v1/chat/completions", 200, time.Duration(i)*time.Millisecond)
				c.ObserveTokens("/v1/chat/completions", label, int64(i), int64(id))
				c.ObserveCost("/v1/chat/completions", label, int64(i))
				c.ObserveUpstream(label, "failure", metrics.LatencyTotal, time.Duration(i)*time.Millisecond)
			}
		}(g)
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("并发 Observe* 阻塞")
	}
	if body := scrape(t, c); !strings.Contains(body, "aigate_requests_total") {
		t.Fatal("并发观测后指标未渲染")
	}
}

func TestSetRequestHookReceivesObservations(t *testing.T) {
	c := metrics.NewCollector()
	var mu sync.Mutex
	var gotEndpoint string
	var gotStatus int
	var gotDuration time.Duration
	calls := 0
	c.SetRequestHook(func(endpoint string, status int, d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		gotEndpoint, gotStatus, gotDuration = endpoint, status, d
	})
	c.ObserveRequest("/v1/messages", 429, 2*time.Second)
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 || gotEndpoint != "/v1/messages" || gotStatus != 429 || gotDuration != 2*time.Second {
		t.Fatalf("hook = (%d, %q, %d, %v), want (1, /v1/messages, 429, 2s)", calls, gotEndpoint, gotStatus, gotDuration)
	}
}

func TestWindowReturnsZeroSnapshot(t *testing.T) {
	snap := metrics.NewCollector().Window()
	if snap.Requests != 0 || snap.Errors != 0 || snap.UpstreamAttempts != 0 || snap.UpstreamFailures != 0 {
		t.Fatalf("零值快照被填充: %+v", snap)
	}
}

// TestCollectorWindowTracksObservations 断言四个 Observe* 在指标之外同步写窗口。
func TestCollectorWindowTracksObservations(t *testing.T) {
	c := metrics.NewCollector()
	c.ObserveRequest("/v1/chat/completions", 200, 120*time.Millisecond)
	c.ObserveRequest("/v1/chat/completions", 503, 3*time.Second)
	c.ObserveTokens("/v1/chat/completions", "model-a", 3, 4)
	c.ObserveCost("/v1/chat/completions", "model-a", 5)
	c.ObserveUpstream("provider-a", "success", metrics.LatencyTotal, 100*time.Millisecond)
	c.ObserveUpstream("provider-a", "failure", metrics.LatencyTotal, 200*time.Millisecond)
	c.ObserveUpstream("provider-a", "neutral", metrics.LatencyTTFT, 50*time.Millisecond)

	snap := c.Window()
	if snap.Requests != 2 || snap.Errors != 1 {
		t.Fatalf("窗口请求/错误计数 = (%d, %d), want (2, 1)", snap.Requests, snap.Errors)
	}
	if snap.UpstreamAttempts != 3 || snap.UpstreamFailures != 1 {
		t.Fatalf("窗口上游计数 = (%d, %d), want (3, 1)", snap.UpstreamAttempts, snap.UpstreamFailures)
	}
	// 10 个边界 + 1 个溢出桶；120ms 落在 250ms 桶，3s 落在 5s 桶。
	if len(snap.LatencyBuckets) != 11 {
		t.Fatalf("延迟桶数 = %d, want 11", len(snap.LatencyBuckets))
	}
	b := snap.LatencyBuckets
	if b[0] != 0 || b[1] != 0 || b[2] != 1 || b[5] != 1 || b[6] != 2 || b[len(b)-1] != 2 {
		t.Fatalf("请求延迟累积桶 = %v", b)
	}
	if q := snap.Quantile(0.99); q <= 0 || q > 5*time.Second {
		t.Fatalf("Quantile(0.99) = %v, 期望不超过 5s", q)
	}
}
