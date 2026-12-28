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

// agentDataBody 是 create/update 用例经 --data 传入并期望逐字节送达的请求体。
var agentDataBody = []byte(`{"name":"weather","card_url":"https://agent.example/card"}`)

// TestAgentCommands 逐字覆盖 §5 表格的 8 条 agent 命令。
func TestAgentCommands(t *testing.T) {
	runCommandCases(t, []commandCase{
		{
			name:       "agent list",
			args:       []string{"agent", "list"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/agents",
		},
		{
			name:       "agent create --data",
			args:       []string{"agent", "create", "--data", string(agentDataBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/agents",
			wantBody:   agentDataBody,
		},
		{
			name:       "agent discover --data",
			args:       []string{"agent", "discover", "--data", string(agentDataBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/agents/discover",
			wantBody:   agentDataBody,
		},
		{
			name:       "agent get --id 5",
			args:       []string{"agent", "get", "--id", "5"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/agents/5",
		},
		{
			name:       "agent update --id 5 --data",
			args:       []string{"agent", "update", "--id", "5", "--data", string(agentDataBody)},
			wantMethod: http.MethodPut,
			wantPath:   "/admin/agents/5",
			wantBody:   agentDataBody,
		},
		{
			name:       "agent delete --id 5",
			args:       []string{"agent", "delete", "--id", "5"},
			wantMethod: http.MethodDelete,
			wantPath:   "/admin/agents/5",
		},
		{
			name:       "agent refresh --id 5",
			args:       []string{"agent", "refresh", "--id", "5"},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/agents/5/refresh",
		},
		{
			name:       "agent summary --id 5",
			args:       []string{"agent", "summary", "--id", "5"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/agents/5/summary",
		},
	})
}

// TestAgentSummaryQueryFlags 断言 `agent summary --id <id> --start <s> --end <e>` 走
// GET /admin/agents/{id}/summary，并把 start/end 原样作为查询参数发出。
func TestAgentSummaryQueryFlags(t *testing.T) {
	srv, ch := newQueryRecordingServer(t, http.StatusOK, []byte(`{"ok":true}`), "")
	got := runCLI(t, "--url", srv.URL, "agent", "summary", "--id", "7", "--start", "2026-12-01", "--end", "2026-12-07")
	if got.code != 0 {
		t.Fatalf("code = %d, stderr=%q", got.code, got.stderr)
	}
	rec := recvQueryRecorded(t, ch)
	if rec.method != http.MethodGet || rec.path != "/admin/agents/7/summary" ||
		rec.query.Get("start") != "2026-12-01" || rec.query.Get("end") != "2026-12-07" {
		t.Fatalf("request = %s %s?%s", rec.method, rec.path, rec.query.Encode())
	}
}

// TestAgentListEnabledFlag 断言 agent list 的 --enabled 查询参数精确进入 URL。
func TestAgentListEnabledFlag(t *testing.T) {
	srv, ch := newQueryRecordingServer(t, http.StatusOK, []byte(`{"ok":true}`), "")
	got := runCLI(t, "--url", srv.URL, "agent", "list", "--enabled", "false")
	if got.code != 0 {
		t.Fatalf("code = %d, 期望 0 (stderr=%q)", got.code, got.stderr)
	}
	rec := recvQueryRecorded(t, ch)
	if rec.method != http.MethodGet {
		t.Errorf("method = %q, 期望 %q", rec.method, http.MethodGet)
	}
	if rec.path != "/admin/agents" {
		t.Errorf("path = %q, 期望 /admin/agents", rec.path)
	}
	if rec.query.Encode() != "enabled=false" {
		t.Errorf("query = %q, 期望 enabled=false", rec.query.Encode())
	}
	if rec.auth != adminAuth {
		t.Errorf("Authorization = %q, 期望管理面令牌 %q", rec.auth, adminAuth)
	}
}
