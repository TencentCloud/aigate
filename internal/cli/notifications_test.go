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

// TestSelfNotifications 覆盖 self notifications 子组的三条用户面命令：list 映射为
// GET /api/user/notifications 并透传 status/page/page-size 三个 query flag；read 经
// --id 拼成 POST /api/user/notifications/<id>/read；read-all 为 POST
// /api/user/notifications/read-all。三者均走用户面令牌，且都不带请求体。
func TestSelfNotifications(t *testing.T) {
	respBody := []byte(`{"ok":true,"n":1}`)
	cases := []struct {
		name       string
		args       []string
		wantMethod string
		wantPath   string
		wantQuery  string
	}{
		{
			name:       "self notifications list",
			args:       []string{"self", "notifications", "list"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/user/notifications",
			wantQuery:  "",
		},
		{
			name:       "self notifications list with filters",
			args:       []string{"self", "notifications", "list", "--status", "unread", "--page", "2", "--page-size", "10"},
			wantMethod: http.MethodGet,
			wantPath:   "/api/user/notifications",
			wantQuery:  "page=2&page_size=10&status=unread",
		},
		{
			name:       "self notifications read --id 6",
			args:       []string{"self", "notifications", "read", "--id", "6"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/user/notifications/6/read",
			wantQuery:  "",
		},
		{
			name:       "self notifications read-all",
			args:       []string{"self", "notifications", "read-all"},
			wantMethod: http.MethodPost,
			wantPath:   "/api/user/notifications/read-all",
			wantQuery:  "",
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
			if len(rec.body) != 0 {
				t.Errorf("body = %q, 期望为空", rec.body)
			}
			if rec.auth != userAuth {
				t.Errorf("Authorization = %q, 期望用户面令牌 %q", rec.auth, userAuth)
			}
		})
	}
}

// TestSelfNotificationsLocalErrors 覆盖不发请求的本地错误：read 缺 --id 退出 2，
// 未知子动作退出 2；两者都应写出英文诊断且不触碰网络。
func TestSelfNotificationsLocalErrors(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name:       "read without --id",
			args:       []string{"self", "notifications", "read"},
			wantStderr: "missing required --id",
		},
		{
			name:       "unknown action",
			args:       []string{"self", "notifications", "archive"},
			wantStderr: `unknown self notifications action "archive"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, hits := newMockServer(t)
			got := runCLI(t, append([]string{"--url", srv.URL}, tc.args...)...)
			if got.code != 2 {
				t.Fatalf("code = %d, 期望 2 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, 期望含 %q", got.stderr, tc.wantStderr)
			}
			if *hits != 0 {
				t.Errorf("本地错误不应发出请求，实际 %d 次", *hits)
			}
		})
	}
}

// TestSelfNotificationsHelp 断言 self notifications --help 逐行列出 3 个子动作。
func TestSelfNotificationsHelp(t *testing.T) {
	got := runCLI(t, "self", "notifications", "--help")
	assertExit0(t, got)
	assertHelpLines(t, got.stdout, "list", "read", "read-all")
}
