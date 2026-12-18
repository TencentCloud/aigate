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
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSubIDCommandsCoverNewTwoSegmentPaths 钉住第二段路径参数（--sub-id）的
// 命令：带两段 id 的端点用 --id（父资源）+ --sub-id（子资源）精确拼出路径。
func TestSubIDCommandsCoverNewTwoSegmentPaths(t *testing.T) {
	runCommandCases(t, []commandCase{
		{
			name:       "provider-model-groups prices-delete",
			args:       []string{"provider-model-groups", "prices-delete", "--id", "4", "--sub-id", "11"},
			wantMethod: http.MethodDelete,
			wantPath:   "/admin/provider-model-groups/4/prices/11",
		},
		{
			name:       "provider-model-groups prices-correct",
			args:       []string{"provider-model-groups", "prices-correct", "--id", "4", "--sub-id", "11", "--data", `{"reason":"fix"}`},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/provider-model-groups/4/prices/11/correct",
			wantBody:   []byte(`{"reason":"fix"}`),
		},
		{
			name:       "service-models targets-update",
			args:       []string{"service-models", "targets-update", "--id", "4", "--sub-id", "9", "--data", `{"priority":1}`},
			wantMethod: http.MethodPut,
			wantPath:   "/admin/service-models/4/targets/9",
			wantBody:   []byte(`{"priority":1}`),
		},
		{
			name:       "service-models targets-delete",
			args:       []string{"service-models", "targets-delete", "--id", "4", "--sub-id", "9"},
			wantMethod: http.MethodDelete,
			wantPath:   "/admin/service-models/4/targets/9",
		},
	})
}

// TestSubIDValidation 覆盖 --sub-id 的本地校验：缺失、非正整数或用在未声明
// --sub-id 的命令上，都退出 2 且不发请求。
func TestSubIDValidation(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"prices-delete missing sub-id", []string{"provider-model-groups", "prices-delete", "--id", "4"}, "missing required --sub-id"},
		{"targets-delete non-positive sub-id", []string{"service-models", "targets-delete", "--id", "4", "--sub-id", "0"}, "invalid --sub-id"},
		{"sub-id on unsupported command", []string{"service-models", "get", "--id", "4", "--sub-id", "9"}, "--sub-id is not supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, hits := newMockServer(t)
			got := runCLI(t, append([]string{"--url", srv.URL}, tc.args...)...)
			if got.code != 2 {
				t.Fatalf("code = %d, 期望 2 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, tc.want) {
				t.Fatalf("stderr = %q, 期望含 %q", got.stderr, tc.want)
			}
			if *hits != 0 {
				t.Fatalf("本地校验失败不应发出请求，实际 %d 次", *hits)
			}
		})
	}
}

// TestSubIDHelpWithGlobalFlag 钉住 --sub-id 与 --id 同为全局 flag：写在资源之前
// 时 --help 仍渲染资源帮助，不会被误当成位置 token（回归：helpTokens 漏跳 --sub-id）。
func TestSubIDHelpWithGlobalFlag(t *testing.T) {
	cases := [][]string{
		{"--sub-id", "9", "guardrails", "--help"},
		{"--sub-id=9", "service-models", "targets-delete", "--help"},
		{"--id", "9", "provider-model-groups", "--help"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			got := runCLIWithInput(t, strings.NewReader(""), defaultEnv(), args...)
			if got.code != 0 {
				t.Fatalf("code = %d, 期望 0 (stderr=%q)", got.code, got.stderr)
			}
			if got.stderr != "" {
				t.Fatalf("stderr = %q, 期望为空", got.stderr)
			}
			// 两个位置 token 时是命令级 Usage，一个 token 时是资源级命令列表；两者都算帮助输出。
			if strings.TrimSpace(got.stdout) == "" {
				t.Fatalf("stdout 为空，期望帮助输出")
			}
		})
	}
}

// TestSubIDCommandsRequirePositiveIDs 钉住 sub-id 命令的 --id 也走正整数校验：
// 非正整数 --id 本地退出 2 且不发请求（与 --sub-id 的校验口径一致）。
func TestSubIDCommandsRequirePositiveIDs(t *testing.T) {
	for _, args := range [][]string{
		{"provider-model-groups", "prices-delete", "--id", "abc", "--sub-id", "2"},
		{"provider-model-groups", "prices-delete", "--id", "0", "--sub-id", "2"},
		{"service-models", "targets-delete", "--id", "abc", "--sub-id", "2"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			srv, hits := newMockServer(t)
			got := runCLI(t, append([]string{"--url", srv.URL}, args...)...)
			if got.code != 2 {
				t.Fatalf("code = %d, 期望 2 (stdout=%q stderr=%q)", got.code, got.stdout, got.stderr)
			}
			if !strings.Contains(got.stderr, "invalid --id") {
				t.Fatalf("stderr = %q, 期望含 invalid --id", got.stderr)
			}
			if *hits != 0 {
				t.Fatalf("本地校验失败不应发出请求，实际 %d 次", *hits)
			}
		})
	}
}

// TestNewResourceQueryFlags 覆盖新资源的 query flag 透传（连字符→下划线）。
func TestNewResourceQueryFlags(t *testing.T) {
	runCommandCases(t, []commandCase{
		{
			name:       "mcp list --enabled --keyword",
			args:       []string{"mcp", "list", "--enabled", "true", "--keyword", "git"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/mcp/servers",
		},
		{
			name:       "guardrails templates --lang",
			args:       []string{"guardrails", "templates", "--lang", "zh-CN"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/guardrails/templates",
		},
		{
			name:       "guardrail-runs list --request-id --page",
			args:       []string{"guardrail-runs", "list", "--request-id", "req-1", "--page", "2"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/guardrail-runs",
		},
	})
}

// TestNewResourceQueryFlagsEncoded 断言 query 参数名按契约转换为下划线并编码。
func TestNewResourceQueryFlagsEncoded(t *testing.T) {
	var rawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	got := runCLI(t, "--url", srv.URL, "guardrail-runs", "list", "--guardrail-id", "7", "--action", "block")
	if got.code != 0 {
		t.Fatalf("code = %d, stderr=%q", got.code, got.stderr)
	}
	if rawQuery != "action=block&guardrail_id=7" {
		t.Fatalf("rawQuery = %q, 期望 action=block&guardrail_id=7", rawQuery)
	}
}
