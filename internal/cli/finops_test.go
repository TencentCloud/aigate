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

// TestFinOpsShowbackCSV 覆盖 finops showback：200 + text/csv 原样写 stdout，
// --scope/--period/--format 三个查询 flag 精确进入 query，方法/路径/管理面令牌正确。
func TestFinOpsShowbackCSV(t *testing.T) {
	csvBody := []byte("period,period_start,group_id\n2026-12,2026-12-01T00:00:00Z,1\n")
	srv, ch := newQueryRecordingServer(t, http.StatusOK, csvBody, "text/csv")
	got := runCLI(t, "--url", srv.URL, "finops", "showback",
		"--scope", "group", "--period", "2026-12", "--format", "csv")
	if got.code != 0 {
		t.Fatalf("code = %d, 期望 0 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
	}
	if got.stdout != string(csvBody) {
		t.Fatalf("stdout = %q, 期望 CSV 文本原样 %q", got.stdout, csvBody)
	}
	if got.stderr != "" {
		t.Fatalf("2xx stderr 应为空，实际 %q", got.stderr)
	}
	rec := recvQueryRecorded(t, ch)
	if rec.method != http.MethodGet {
		t.Errorf("method = %q, 期望 %q", rec.method, http.MethodGet)
	}
	if rec.path != "/admin/finops/showback" {
		t.Errorf("path = %q, 期望 /admin/finops/showback", rec.path)
	}
	if rec.query.Encode() != "format=csv&period=2026-12&scope=group" {
		t.Errorf("query = %q, 期望 scope/period/format 全部透传", rec.query.Encode())
	}
	if rec.auth != adminAuth {
		t.Errorf("Authorization = %q, 期望管理面令牌 %q", rec.auth, adminAuth)
	}
}

// TestFinOpsShowbackDefaults 断言只传 --scope 时仅发送 scope（period/format 缺省交给服务端），
// JSON 响应体原样写 stdout。
func TestFinOpsShowbackDefaults(t *testing.T) {
	jsonBody := []byte(`{"scope":"project","period":"2026-12","rows":[]}`)
	srv, ch := newQueryRecordingServer(t, http.StatusOK, jsonBody, "application/json")
	got := runCLI(t, "--url", srv.URL, "finops", "showback", "--scope", "project")
	if got.code != 0 {
		t.Fatalf("code = %d, 期望 0 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
	}
	if got.stdout != string(jsonBody) {
		t.Fatalf("stdout = %q, 期望 JSON 原样 %q", got.stdout, jsonBody)
	}
	rec := recvQueryRecorded(t, ch)
	if rec.query.Encode() != "scope=project" {
		t.Errorf("query = %q, 期望仅 scope=project", rec.query.Encode())
	}
}

// TestFinOpsShowbackRejectsUnknownFlag 确认命令只接受契约声明的三个 query flag：
// 未知 flag 在发请求前以退出码 2 拒绝。
func TestFinOpsShowbackRejectsUnknownFlag(t *testing.T) {
	srv, hits := newMockServer(t)
	got := runCLI(t, "--url", srv.URL, "finops", "showback", "--scope", "group", "--bogus", "x")
	if got.code != 2 {
		t.Fatalf("code = %d, 期望 2 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stderr, "invalid command flags") {
		t.Fatalf("stderr = %q, 期望含 invalid command flags", got.stderr)
	}
	if *hits != 0 {
		t.Fatalf("未知 flag 不应发出请求，实际 %d 次", *hits)
	}
}
