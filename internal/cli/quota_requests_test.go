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
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// quotaRequestCreateBody 是 self quota-requests create 经 --data 传入并期望逐字节送达的请求体。
var quotaRequestCreateBody = []byte(`{"amount":50,"reason":"launch week traffic"}`)

// quotaRequestNoteBody 是 approve/reject 经 --data 传入的可选审批备注请求体。
var quotaRequestNoteBody = []byte(`{"note":"approved"}`)

// TestQuotaRequestAdminCommands 覆盖管理面 quota-requests 资源的 3 条命令：
// list 的 --status 进入 query，approve/reject 的 --id 拼进路径并以 --data 作为
// 可选请求体，全部走 PlaneAdmin（Bearer adm-test-token）。
func TestQuotaRequestAdminCommands(t *testing.T) {
	respBody := []byte(`{"ok":true}`)
	cases := []struct {
		name       string
		args       []string
		wantMethod string
		wantPath   string
		wantQuery  string
		wantBody   []byte
	}{
		{
			name:       "quota-requests list",
			args:       []string{"quota-requests", "list"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/quota-requests",
		},
		{
			name:       "quota-requests list --status pending",
			args:       []string{"quota-requests", "list", "--status", "pending"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/quota-requests",
			wantQuery:  "status=pending",
		},
		{
			name:       "quota-requests approve --id 7",
			args:       []string{"quota-requests", "approve", "--id", "7"},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/quota-requests/7/approve",
		},
		{
			name:       "quota-requests approve --id 7 --data",
			args:       []string{"quota-requests", "approve", "--id", "7", "--data", string(quotaRequestNoteBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/quota-requests/7/approve",
			wantBody:   quotaRequestNoteBody,
		},
		{
			name:       "quota-requests reject --id 8 --data",
			args:       []string{"quota-requests", "reject", "--id", "8", "--data", string(quotaRequestNoteBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/quota-requests/8/reject",
			wantBody:   quotaRequestNoteBody,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ch := newQueryRecordingServer(t, http.StatusOK, respBody, "")
			got := runCLI(t, append([]string{"--url", srv.URL}, tc.args...)...)
			if got.code != 0 {
				t.Fatalf("code = %d, 期望 0 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
			}
			if got.stdout != string(respBody) {
				t.Fatalf("stdout = %q, 期望原样 %q", got.stdout, respBody)
			}
			if got.stderr != "" {
				t.Fatalf("2xx stderr 应为空，实际 %q", got.stderr)
			}
			rec := recvQueryRecorded(t, ch)
			if rec.method != tc.wantMethod {
				t.Errorf("method = %q, 期望 %q", rec.method, tc.wantMethod)
			}
			if rec.path != tc.wantPath {
				t.Errorf("path = %q, 期望 %q", rec.path, tc.wantPath)
			}
			if rec.query.Encode() != tc.wantQuery {
				t.Errorf("query = %q, 期望 %q", rec.query.Encode(), tc.wantQuery)
			}
			if !bytes.Equal(rec.body, tc.wantBody) {
				t.Errorf("body = %q, 期望 %q", rec.body, tc.wantBody)
			}
			if rec.auth != adminAuth {
				t.Errorf("Authorization = %q, 期望管理面令牌 %q", rec.auth, adminAuth)
			}
		})
	}
}

// TestQuotaRequestSelfCommands 覆盖 self quota-requests 子组的 3 条命令：
// list 接受 --user-id/--project-id，create 接受 --project-id 并以 --data 为体，
// withdraw 的 --id 拼进路径；全部走 PlaneUser（Bearer usr-test-token）。
func TestQuotaRequestSelfCommands(t *testing.T) {
	respBody := []byte(`{"ok":true}`)
	cases := []struct {
		name       string
		args       []string
		wantMethod string
		wantPath   string
		wantQuery  string
		wantBody   []byte
	}{
		{
			name:       "self quota-requests list",
			args:       []string{"self", "quota-requests", "list"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/user/quota-requests",
		},
		{
			name:       "self quota-requests list --user-id 2 --project-id 5",
			args:       []string{"self", "quota-requests", "list", "--user-id", "2", "--project-id", "5"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/user/quota-requests",
			wantQuery:  "project_id=5&user_id=2",
		},
		{
			name:       "self quota-requests create --data",
			args:       []string{"self", "quota-requests", "create", "--data", string(quotaRequestCreateBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/api/user/quota-requests",
			wantBody:   quotaRequestCreateBody,
		},
		{
			name:       "self quota-requests create --project-id 5 --data",
			args:       []string{"self", "quota-requests", "create", "--project-id", "5", "--data", string(quotaRequestCreateBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/api/user/quota-requests",
			wantQuery:  "project_id=5",
			wantBody:   quotaRequestCreateBody,
		},
		{
			name:       "self quota-requests withdraw --id 9",
			args:       []string{"self", "quota-requests", "withdraw", "--id", "9"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/user/quota-requests/9/withdraw",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ch := newSelfRecordingServer(t, http.StatusOK, respBody)
			got := runCLI(t, append([]string{"--url", srv.URL}, tc.args...)...)
			if got.code != 0 {
				t.Fatalf("code = %d, 期望 0 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
			}
			if got.stdout != string(respBody) {
				t.Fatalf("stdout = %q, 期望原样 %q", got.stdout, respBody)
			}
			if got.stderr != "" {
				t.Fatalf("2xx stderr 应为空，实际 %q", got.stderr)
			}
			rec := recvSelfRecorded(t, ch)
			if rec.method != tc.wantMethod {
				t.Errorf("method = %q, 期望 %q", rec.method, tc.wantMethod)
			}
			if rec.path != tc.wantPath {
				t.Errorf("path = %q, 期望 %q", rec.path, tc.wantPath)
			}
			if rec.rawQuery != tc.wantQuery {
				t.Errorf("query = %q, 期望 %q", rec.rawQuery, tc.wantQuery)
			}
			if !bytes.Equal(rec.body, tc.wantBody) {
				t.Errorf("body = %q, 期望 %q", rec.body, tc.wantBody)
			}
			wantCT := ""
			if tc.wantBody != nil {
				wantCT = "application/json"
			}
			if rec.contentType != wantCT {
				t.Errorf("Content-Type = %q, 期望 %q", rec.contentType, wantCT)
			}
			if rec.auth != userAuth {
				t.Errorf("auth = %q, 期望用户面令牌 %q", rec.auth, userAuth)
			}
		})
	}
}

// TestQuotaRequestRequiresID 覆盖带 --id 的 3 条命令（approve/reject/withdraw）：
// 缺少 --id 时本地退出 2、写英文诊断且不发请求。
func TestQuotaRequestRequiresID(t *testing.T) {
	for _, args := range [][]string{
		{"quota-requests", "approve"},
		{"quota-requests", "reject"},
		{"self", "quota-requests", "withdraw"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv, hits := newMockServer(t)
			got := runCLI(t, append([]string{"--url", srv.URL}, args...)...)
			if got.code != 2 {
				t.Fatalf("code = %d, 期望 2 (stderr=%q)", got.code, got.stderr)
			}
			if !strings.Contains(got.stderr, "--id") {
				t.Fatalf("stderr = %q, 期望含 --id 诊断", got.stderr)
			}
			if *hits != 0 {
				t.Fatalf("缺少 --id 不应发出请求，实际命中 %d 次", *hits)
			}
		})
	}
}

// TestQuotaRequestHelp 断言两条命令树都能通过 --help 列出各自动作。
func TestQuotaRequestHelp(t *testing.T) {
	gotAdmin := runCLI(t, "quota-requests", "--help")
	assertExit0(t, gotAdmin)
	assertHelpLines(t, gotAdmin.stdout, "list", "approve", "reject")

	gotSelf := runCLI(t, "self", "quota-requests", "--help")
	assertExit0(t, gotSelf)
	assertHelpLines(t, gotSelf.stdout, "list", "create", "withdraw")

	gotSelfTop := runCLI(t, "self", "--help")
	assertExit0(t, gotSelfTop)
	assertHelpLines(t, gotSelfTop.stdout, "quota-requests")
}
