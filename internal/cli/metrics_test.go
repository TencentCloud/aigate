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

package cli_test

import (
	"net/http"
	"strings"
	"testing"
)

// TestMetricsCommandUsesAdminPlane 钉住 `aigatectl metrics` 的契约：单 token 走
// client.PlaneAdmin 携带 admin token，GET /metrics，响应体（Prometheus 文本）原样写 stdout。
func TestMetricsCommandUsesAdminPlane(t *testing.T) {
	respBody := []byte("# HELP aigate_requests_total 数据面请求计数\n# TYPE aigate_requests_total counter\naigate_requests_total{endpoint=\"/v1/chat/completions\",status_code=\"200\"} 3\n")
	srv, ch := newRecordingServer(t, http.StatusOK, respBody)
	got := runCLI(t, "--url", srv.URL, "metrics")
	if got.code != 0 {
		t.Fatalf("code = %d, 期望 0 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
	}
	if got.stdout != string(respBody) {
		t.Fatalf("stdout = %q, 期望原样 %q", got.stdout, respBody)
	}
	if got.stderr != "" {
		t.Fatalf("2xx stderr 应为空，实际 %q", got.stderr)
	}
	rec := recvRecorded(t, ch)
	if rec.method != http.MethodGet {
		t.Errorf("method = %q, 期望 %q", rec.method, http.MethodGet)
	}
	if rec.path != "/metrics" {
		t.Errorf("path = %q, 期望 /metrics", rec.path)
	}
	if rec.auth != adminAuth {
		t.Errorf("Authorization = %q, 期望管理面令牌 %q", rec.auth, adminAuth)
	}
	if !strings.HasPrefix(rec.auth, "Bearer ") {
		t.Errorf("Authorization = %q, 期望 Bearer 形式", rec.auth)
	}
	if len(rec.body) != 0 {
		t.Errorf("metrics 不应带请求体，实际 %q", rec.body)
	}
	if rec.contentType != "" {
		t.Errorf("metrics 不应带 Content-Type，实际 %q", rec.contentType)
	}
}

// TestMetricsCommandRequiresAdminToken 钉住「端点免鉴权不等于 CLI 免凭据」：
// 即便网关设置了 -metrics-public=true，aigatectl metrics 仍走 PlaneAdmin，
// 缺少 AIGATE_ADMIN_TOKEN 时本地退出 2 且不发请求。
func TestMetricsCommandRequiresAdminToken(t *testing.T) {
	srv, hits := newMockServer(t)
	env := defaultEnv()
	delete(env, "AIGATE_ADMIN_TOKEN")
	got := runCLIWithInput(t, strings.NewReader(""), env, "--url", srv.URL, "metrics")
	if got.code != 2 {
		t.Fatalf("code = %d, 期望 2 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stderr, "missing token") {
		t.Errorf("stderr = %q, 期望含 missing token", got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout 应为空，实际 %q", got.stdout)
	}
	if *hits != 0 {
		t.Errorf("缺 token 不应发出请求，实际 %d 次", *hits)
	}
}
