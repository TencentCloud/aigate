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

// TestAuditLogsExportCSV 覆盖 audit-logs export：200 + text/csv 文本流原样写 stdout，
// 六个筛选 flag 精确进入 query（且不带分页参数），方法/路径/管理面令牌正确。
func TestAuditLogsExportCSV(t *testing.T) {
	csvBody := []byte("id,created_at,actor_id\n1,2026-12-22T10:00:00Z,1\n")
	srv, ch := newQueryRecordingServer(t, http.StatusOK, csvBody, "text/csv")
	got := runCLI(t, "--url", srv.URL, "audit-logs", "export",
		"--actor-id", "1", "--action", "update", "--resource-type", "user",
		"--resource-id", "7", "--start", "2026-12-01", "--end", "2026-12-02")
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
	if rec.path != "/admin/audit-logs/export" {
		t.Errorf("path = %q, 期望 /admin/audit-logs/export", rec.path)
	}
	if rec.query.Encode() != "action=update&actor_id=1&end=2026-12-02&resource_id=7&resource_type=user&start=2026-12-01" {
		t.Errorf("query = %q, 期望全量筛选参数", rec.query.Encode())
	}
	if rec.auth != adminAuth {
		t.Errorf("Authorization = %q, 期望管理面令牌 %q", rec.auth, adminAuth)
	}
}

// TestAuditLogsExportRejectsPaginationFlags 确认导出命令不接受分页 flag：
// 在发请求前就以退出码 2 拒绝，端点自身会忽略 page / page_size。
func TestAuditLogsExportRejectsPaginationFlags(t *testing.T) {
	srv, hits := newMockServer(t)
	got := runCLI(t, "--url", srv.URL, "audit-logs", "export", "--page", "2")
	if got.code != 2 {
		t.Fatalf("code = %d, 期望 2 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stderr, "invalid command flags") {
		t.Fatalf("stderr = %q, 期望含 invalid command flags", got.stderr)
	}
	if *hits != 0 {
		t.Fatalf("分页 flag 不应发出请求，实际 %d 次", *hits)
	}
}
