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
	"testing"
)

// TestMCPSummaryQueryFlags 断言 `mcp summary --id <id> --start <s> --end <e>` 走
// GET /admin/mcp/servers/{id}/summary，并把 start/end 原样作为查询参数发出。
func TestMCPSummaryQueryFlags(t *testing.T) {
	srv, ch := newQueryRecordingServer(t, http.StatusOK, []byte(`{"ok":true}`), "")
	got := runCLI(t, "--url", srv.URL, "mcp", "summary", "--id", "7", "--start", "2026-12-01", "--end", "2026-12-07")
	if got.code != 0 {
		t.Fatalf("code = %d, stderr=%q", got.code, got.stderr)
	}
	rec := recvQueryRecorded(t, ch)
	if rec.method != http.MethodGet || rec.path != "/admin/mcp/servers/7/summary" ||
		rec.query.Get("start") != "2026-12-01" || rec.query.Get("end") != "2026-12-07" {
		t.Fatalf("request = %s %s?%s", rec.method, rec.path, rec.query.Encode())
	}
}
