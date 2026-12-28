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

//go:build e2e

package e2e

// /metrics 端点冒烟：默认经 admin 鉴权，显式 -metrics-public=true 时免鉴权；
// 两种配置下都必须是 Prometheus 文本格式，且冷启动即暴露全部指标的帮助行。

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// metricsNames 是 /metrics 必须暴露的九个指标名。
var metricsNames = []string{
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

// getMetrics 请求 /metrics 并返回状态码、Content-Type 与响应体；
// doRequest 只返回状态码与响应体，Content-Type 断言需要拿到响应头。
func getMetrics(t *testing.T, url, bearer string) (int, string, []byte) {
	t.Helper()

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("failed to build GET %s: %v", url, err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := e2eHTTPClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read GET %s response: %v", url, err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), body
}

// assertMetricsText 断言响应为 Prometheus 文本且含全部九个指标的帮助行。
func assertMetricsText(t *testing.T, desc, contentType string, body []byte) {
	t.Helper()

	if !strings.HasPrefix(contentType, "text/plain; version=0.0.4") {
		t.Errorf("%s: Content-Type = %q, want text/plain; version=0.0.4*", desc, contentType)
	}
	text := string(body)
	for _, name := range metricsNames {
		if !strings.Contains(text, "# HELP "+name+" ") {
			t.Errorf("%s: response is missing the # HELP line for %q, body=%q", desc, name, text)
		}
	}
}

// TestE2E_Metrics 覆盖默认配置：admin token 可读全部指标，无 token 被拒。
func TestE2E_Metrics(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	gw := startGateway(t, bin, dsn)
	url := gw.baseURL + "/metrics"

	status, contentType, body := getMetrics(t, url, adminToken)
	if status != http.StatusOK {
		t.Fatalf("GET /metrics with admin token: status = %d, want 200 (body=%q)", status, body)
	}
	assertMetricsText(t, "GET /metrics with admin token", contentType, body)

	status, _, body = getMetrics(t, url, "")
	if status != http.StatusUnauthorized {
		t.Errorf("GET /metrics without token: status = %d, want 401 (body=%q)", status, body)
	}
}

// TestE2E_MetricsPublic 覆盖 -metrics-public=true：无需凭据即可抓取全部指标。
func TestE2E_MetricsPublic(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	gw := startGatewayAt(t, bin, dsn, gatewayPort(t), "-metrics-public=true")

	status, contentType, body := getMetrics(t, gw.baseURL+"/metrics", "")
	if status != http.StatusOK {
		t.Fatalf("GET /metrics in public mode: status = %d, want 200 (body=%q)", status, body)
	}
	assertMetricsText(t, "GET /metrics in public mode", contentType, body)
}
