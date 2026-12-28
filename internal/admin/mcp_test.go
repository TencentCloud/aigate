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

package admin_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/admin"
	"aigate/internal/billing"
	"aigate/internal/mcp"
	"aigate/internal/model"
	"aigate/internal/provider"
)

// 响应结构（仅测试使用）：黑盒断言 JSON 契约，不依赖 dto 的 Go 类型。
type mcpServerResp struct {
	ID             uint              `json:"id"`
	Name           string            `json:"name"`
	Alias          string            `json:"alias"`
	Prefix         string            `json:"prefix"`
	Description    string            `json:"description"`
	Transport      string            `json:"transport"`
	URL            string            `json:"url"`
	AuthMode       string            `json:"auth_mode"`
	CredentialID   uint              `json:"credential_id"`
	CustomHeaders  map[string]string `json:"custom_headers"`
	ToolAllowlist  []string          `json:"tool_allowlist"`
	ToolDenylist   []string          `json:"tool_denylist"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Enabled        bool              `json:"enabled"`
	CreatedAt      string            `json:"created_at"`
	UpdatedAt      string            `json:"updated_at"`
}

type mcpToolPreviewResp struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type mcpConnectionTestResp struct {
	OK            bool                 `json:"ok"`
	LatencyMS     int64                `json:"latency_ms"`
	ServerName    string               `json:"server_name"`
	ServerVersion string               `json:"server_version"`
	ToolCount     int                  `json:"tool_count"`
	ToolsPreview  []mcpToolPreviewResp `json:"tools_preview"`
	ErrorKind     string               `json:"error_kind"`
	Message       string               `json:"message"`
}

type mcpToolResp struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Allowed     bool   `json:"allowed"`
}

type mcpProbeHealthResp struct {
	ProbedAt  string `json:"probed_at"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	ToolCount int    `json:"tool_count"`
	ErrorKind string `json:"error_kind"`
}

type mcpToolStatResp struct {
	ToolName     string `json:"tool_name"`
	Calls        int64  `json:"calls"`
	Errors       int64  `json:"errors"`
	AvgLatencyMS int64  `json:"avg_latency_ms"`
}

type mcpErrorKindStatResp struct {
	ErrorKind string `json:"error_kind"`
	Calls     int64  `json:"calls"`
}

type mcpRecentFailureResp struct {
	CreatedAt          string `json:"created_at"`
	ToolName           string `json:"tool_name"`
	NamespacedToolName string `json:"namespaced_tool_name"`
	ErrorKind          string `json:"error_kind"`
	APIKeyID           uint   `json:"api_key_id"`
	APIKeyName         string `json:"api_key_name"`
	UserID             uint   `json:"user_id"`
	UserName           string `json:"user_name"`
	UserType           string `json:"user_type"`
	LatencyMS          int    `json:"latency_ms"`
	RequestID          string `json:"request_id"`
}

type mcpCallSummaryResp struct {
	TotalCalls     int64                  `json:"total_calls"`
	ErrorCalls     int64                  `json:"error_calls"`
	AvgLatencyMS   int64                  `json:"avg_latency_ms"`
	ByTool         []mcpToolStatResp      `json:"by_tool"`
	ByErrorKind    []mcpErrorKindStatResp `json:"by_error_kind"`
	RecentFailures []mcpRecentFailureResp `json:"recent_failures"`
}

type mcpKeyAuthorizationResp struct {
	APIKeyID      uint     `json:"api_key_id"`
	APIKeyName    string   `json:"api_key_name"`
	APIKeyPrefix  string   `json:"api_key_prefix"`
	APIKeyEnabled bool     `json:"api_key_enabled"`
	UserID        uint     `json:"user_id"`
	UserName      string   `json:"user_name"`
	UserType      string   `json:"user_type"`
	AllowedTools  []string `json:"allowed_tools"`
}

type mcpServerSummaryResp struct {
	Health         *mcpProbeHealthResp       `json:"health"`
	Calls          mcpCallSummaryResp        `json:"calls"`
	Authorizations []mcpKeyAuthorizationResp `json:"authorizations"`
}

// mcpFixture 是装配了 MCP 网关的管理面夹具（未装配网关时 MCP 管理路由保持 404）。
type mcpFixture struct {
	srv   *httptest.Server
	store *model.Store
	token string
	gw    *mcp.Gateway
}

func newMCPFixture(t *testing.T) mcpFixture {
	t.Helper()
	store := newTestStore(t)
	src := billing.NewStoreSource(store)
	gw := mcp.NewGateway(store)
	mux := http.NewServeMux()
	admin.Register(mux, store, src, nil, gw, nil, nil, nil, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, token := seedAdmin(t, store)
	return mcpFixture{srv: srv, store: store, token: token, gw: gw}
}

// startMCPUpstream 用同一 SDK 起一台真实的 Streamable HTTP MCP 上游并注册工具。
// 回环 httptest 接收端需要放行私网上游（全局开关，不 t.Parallel）。
func startMCPUpstream(t *testing.T, names ...string) string {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "admin-mock-upstream", Version: "v1.2.3"}, nil)
	for _, name := range names {
		mcpsdk.AddTool(s, &mcpsdk.Tool{Name: name, Description: "desc-" + name},
			func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
				return &mcpsdk.CallToolResult{}, nil, nil
			})
	}
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return s }, nil)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// startAuthorizedMCPUpstream 起一台要求固定 Authorization 头的真实 MCP 上游。
func startAuthorizedMCPUpstream(t *testing.T, wantAuthorization string) string {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "bearer-mock-upstream", Version: "v1.2.3"}, nil)
	mcpsdk.AddTool(s, &mcpsdk.Tool{Name: "echo", Description: "desc-echo"},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
			return &mcpsdk.CallToolResult{}, nil, nil
		})
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return s }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != wantAuthorization {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// createMCPServer 经管理面创建 MCP 服务器并断言 201。
func createMCPServer(t *testing.T, f mcpFixture, body map[string]any) mcpServerResp {
	t.Helper()
	status, raw := doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers", f.token, body)
	assertStatus(t, status, http.StatusCreated, raw)
	return mustDecode[mcpServerResp](t, raw)
}

// TestMCPServerCRUD 覆盖创建、列表、详情、局部更新与删除。
func TestMCPServerCRUD(t *testing.T) {
	f := newMCPFixture(t)
	created := createMCPServer(t, f, map[string]any{
		"name":            "git",
		"description":     "git tools",
		"url":             "http://127.0.0.1:1/mcp",
		"transport":       "http",
		"timeout_seconds": 30,
		"enabled":         false,
	})
	if created.ID == 0 || created.Name != "git" || created.Prefix != "git" {
		t.Fatalf("created = %+v, want id>0 name/prefix=git", created)
	}
	if created.Enabled {
		t.Errorf("enabled = true, want false (创建即停用须补一次定向更新)")
	}
	if created.TimeoutSeconds != 30 || created.Transport != "http" || created.AuthMode != "none" {
		t.Errorf("created defaults/fields = %+v", created)
	}
	if created.ToolAllowlist == nil || created.ToolDenylist == nil || created.CustomHeaders == nil {
		t.Errorf("list/header fields must be empty collections, not null: %+v", created)
	}

	status, raw := doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	list := mustDecode[struct {
		MCPServers []mcpServerResp `json:"mcp_servers"`
	}](t, raw)
	if len(list.MCPServers) != 1 || list.MCPServers[0].ID != created.ID {
		t.Fatalf("list = %+v, want the created server only", list)
	}

	path := "/admin/mcp/servers/" + itoa(created.ID)
	status, raw = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpServerResp](t, raw); got.ID != created.ID || got.Prefix != "git" {
		t.Fatalf("detail = %+v", got)
	}

	status, raw = doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
		"alias": "gh", "description": "renamed", "enabled": true,
	})
	assertStatus(t, status, http.StatusOK, raw)
	updated := mustDecode[mcpServerResp](t, raw)
	if updated.Prefix != "gh" || updated.Alias != "gh" || updated.Description != "renamed" || !updated.Enabled {
		t.Fatalf("updated = %+v, want prefix=gh, enabled=true", updated)
	}

	status, raw = doRequest(t, f.srv, http.MethodDelete, path, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if !mustDecode[okResp](t, raw).OK {
		t.Fatalf("delete body = %s, want ok=true", raw)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
	assertStatus(t, status, http.StatusNotFound, raw)
}

// TestMCPServerValidation 断言非法前缀/保留字/凭据缺 id 都得到 400 与英文错误文案。
func TestMCPServerValidation(t *testing.T) {
	f := newMCPFixture(t)
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{
			name: "invalid name",
			body: map[string]any{"name": "git-hub", "url": "http://127.0.0.1:1/mcp"},
			want: "prefix must match ^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$ (hyphen is the tool-name separator)",
		},
		{
			name: "reserved alias",
			body: map[string]any{"name": "git", "alias": "enabled", "url": "http://127.0.0.1:1/mcp"},
			want: `prefix "enabled" is a reserved route word`,
		},
		{
			name: "credential mode without id",
			body: map[string]any{"name": "git", "auth_mode": "credential", "url": "http://127.0.0.1:1/mcp"},
			want: "credential id is required when auth mode is credential",
		},
		{
			name: "bearer mode without id",
			body: map[string]any{"name": "git", "auth_mode": "bearer", "url": "http://127.0.0.1:1/mcp"},
			want: "credential id is required when auth mode is bearer",
		},
		{
			name: "empty name",
			body: map[string]any{"url": "http://127.0.0.1:1/mcp"},
			want: "mcp server name is required",
		},
		{
			name: "invalid auth mode",
			body: map[string]any{"name": "git", "auth_mode": "oauth2_user", "url": "http://127.0.0.1:1/mcp"},
			want: `auth mode must be "none", "credential" or "bearer"`,
		},
		{
			name: "invalid transport",
			body: map[string]any{"name": "git", "transport": "stdio", "url": "http://127.0.0.1:1/mcp"},
			want: `transport must be "http" or "sse"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers", f.token, tc.body)
			assertStatus(t, status, http.StatusBadRequest, raw)
			if got := decodeError(t, raw).Error.Message; got != tc.want {
				t.Errorf("error message = %q, want %q", got, tc.want)
			}
		})
	}
	// 非法路径 id 也走统一 400 错误体。
	status, raw := doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/nope", f.token, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
	if got := decodeError(t, raw).Error.Message; got != "invalid mcp server id" {
		t.Errorf("error message = %q", got)
	}
}

// TestMCPServerUpdateRejectsInvalidEnum 断言更新路径同样拒绝非法 auth_mode / transport，且不落库。
func TestMCPServerUpdateRejectsInvalidEnum(t *testing.T) {
	f := newMCPFixture(t)
	created := createMCPServer(t, f, map[string]any{
		"name": "git", "transport": "http", "auth_mode": "none", "url": "http://127.0.0.1:1/mcp",
	})
	path := "/admin/mcp/servers/" + itoa(created.ID)
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"invalid auth mode", map[string]any{"auth_mode": "oauth2_user"}, `auth mode must be "none", "credential" or "bearer"`},
		{"invalid transport", map[string]any{"transport": "stdio"}, `transport must be "http" or "sse"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := doRequest(t, f.srv, http.MethodPut, path, f.token, tc.body)
			assertStatus(t, status, http.StatusBadRequest, raw)
			if got := decodeError(t, raw).Error.Message; got != tc.want {
				t.Errorf("error message = %q, want %q", got, tc.want)
			}
		})
	}
	got, err := f.store.GetMCPServer(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if got.AuthMode != "none" || got.Transport != "http" {
		t.Fatalf("rejected updates changed stored row: auth_mode=%q transport=%q", got.AuthMode, got.Transport)
	}
}

// TestMCPServerTestConnection 断言未保存表单/已保存服务器的 initialize + tools/list 探测，
// 以及上游不可达时 200 + ok=false + error_kind。
func TestMCPServerTestConnection(t *testing.T) {
	f := newMCPFixture(t)
	url := startMCPUpstream(t, "echo", "slow")

	status, raw := doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers/test", f.token, map[string]any{
		"name": "probe", "transport": "http", "url": url,
	})
	assertStatus(t, status, http.StatusOK, raw)
	probe := mustDecode[mcpConnectionTestResp](t, raw)
	if !probe.OK || probe.ToolCount != 2 || len(probe.ToolsPreview) != 2 {
		t.Fatalf("unsaved form probe = %+v, want ok=true tool_count=2 preview=2", probe)
	}
	if probe.ServerName != "admin-mock-upstream" || probe.ServerVersion != "v1.2.3" {
		t.Errorf("server name/version = %q/%q", probe.ServerName, probe.ServerVersion)
	}
	if probe.ToolsPreview[0].Name != "echo" || probe.ToolsPreview[1].Name != "slow" {
		t.Errorf("tools_preview = %+v", probe.ToolsPreview)
	}

	created := createMCPServer(t, f, map[string]any{"name": "saved", "url": url})
	status, raw = doRequest(t, f.srv, http.MethodPost,
		"/admin/mcp/servers/"+itoa(created.ID)+"/test", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpConnectionTestResp](t, raw); !got.OK || got.ToolCount != 2 {
		t.Fatalf("saved server probe = %+v", got)
	}

	// 上游不可达：探测失败仍以 200 返回，失败信息在 ok / error_kind / message。
	status, raw = doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers/test", f.token, map[string]any{
		"name": "unreachable", "transport": "http", "url": "http://127.0.0.1:1/mcp",
	})
	assertStatus(t, status, http.StatusOK, raw)
	failure := mustDecode[mcpConnectionTestResp](t, raw)
	if failure.OK || failure.ErrorKind == "" || failure.Message == "" {
		t.Fatalf("unreachable probe = %+v, want ok=false with error_kind/message", failure)
	}

	// 只有 404（服务器不存在）/400（id 非法）走统一错误体。
	status, raw = doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers/9999/test", f.token, nil)
	assertStatus(t, status, http.StatusNotFound, raw)
	status, raw = doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers/nope/test", f.token, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
}

// TestMCPServerBearerModeProbe 断言 bearer 模式从现有凭据的普通 API Key 值补上 Bearer 前缀，
// 用凭据项的 key 名不参与请求头的规则完成探测。
func TestMCPServerBearerModeProbe(t *testing.T) {
	url := startAuthorizedMCPUpstream(t, "Bearer ghp_token")
	f := newMCPFixture(t)
	cred := createCredential(t, f.srv, f.token, "github-studyzy",
		[]map[string]any{headerSecret("api_key", "ghp_token")}, nil)
	created := createMCPServer(t, f, map[string]any{
		"name": "github", "url": url, "auth_mode": "bearer", "credential_id": cred.ID,
	})
	if created.AuthMode != "bearer" || created.CredentialID != cred.ID {
		t.Fatalf("created = %+v, want bearer with credential %d", created, cred.ID)
	}
	status, raw := doRequest(t, f.srv, http.MethodPost,
		"/admin/mcp/servers/"+itoa(created.ID)+"/test", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	probe := mustDecode[mcpConnectionTestResp](t, raw)
	if !probe.OK || probe.ToolCount != 1 {
		t.Fatalf("bearer probe = %+v, want ok=true tool_count=1", probe)
	}
}

// TestMCPServerProbeUnauthorizedClassification 断言上游 401 显示为明确鉴权失败，不显示 unreachable。
func TestMCPServerProbeUnauthorizedClassification(t *testing.T) {
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing required Authorization header", http.StatusUnauthorized)
	}))
	defer up.Close()
	f := newMCPFixture(t)
	status, raw := doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers/test", f.token, map[string]any{
		"name": "needs-auth", "transport": "http", "url": up.URL,
	})
	assertStatus(t, status, http.StatusOK, raw)
	probe := mustDecode[mcpConnectionTestResp](t, raw)
	if probe.OK || probe.ErrorKind != "unauthorized" || probe.Message != "upstream rejected credential" {
		t.Fatalf("unauthorized probe = %+v, want ok=false error_kind=unauthorized message=upstream rejected credential", probe)
	}
}

// TestMCPServerToolsCatalog 断言完整目录（含被过滤掉的）并标 allowed。
func TestMCPServerToolsCatalog(t *testing.T) {
	f := newMCPFixture(t)
	url := startMCPUpstream(t, "echo", "slow")
	created := createMCPServer(t, f, map[string]any{
		"name": "git", "url": url, "tool_denylist": []string{"slow"},
	})
	status, raw := doRequest(t, f.srv, http.MethodGet,
		"/admin/mcp/servers/"+itoa(created.ID)+"/tools", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	catalog := mustDecode[struct {
		Tools []mcpToolResp `json:"tools"`
	}](t, raw)
	if len(catalog.Tools) != 2 {
		t.Fatalf("tools = %+v, want the full 2-tool catalog", catalog.Tools)
	}
	if catalog.Tools[0].Name != "echo" || !catalog.Tools[0].Allowed ||
		catalog.Tools[0].Description != "desc-echo" {
		t.Errorf("echo tool = %+v, want allowed=true with description", catalog.Tools[0])
	}
	if catalog.Tools[1].Name != "slow" || catalog.Tools[1].Allowed {
		t.Errorf("slow tool = %+v, want allowed=false (denylist)", catalog.Tools[1])
	}
}

// TestDeleteReferencedCredential 断言被 MCP 服务器引用的凭据删除得 409 且文案逐字匹配，
// 并且 MCP 服务器响应不回显凭据明文。
func TestDeleteReferencedCredential(t *testing.T) {
	f := newMCPFixture(t)
	const secret = "sk-mcp-upstream-secret"
	cred := createCredential(t, f.srv, f.token, "mcp-cred",
		[]map[string]any{headerSecret("Authorization", "Bearer "+secret)}, nil)
	created := createMCPServer(t, f, map[string]any{
		"name": "git", "url": "http://127.0.0.1:1/mcp",
		"auth_mode": "credential", "credential_id": cred.ID,
	})
	if created.CredentialID != cred.ID {
		t.Fatalf("credential_id = %d, want %d", created.CredentialID, cred.ID)
	}
	status, raw := doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/"+itoa(created.ID), f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("mcp server response leaked credential plaintext: %s", raw)
	}

	credPath := "/admin/credentials/" + itoa(cred.ID)
	status, raw = doRequest(t, f.srv, http.MethodDelete, credPath, f.token, nil)
	assertStatus(t, status, http.StatusConflict, raw)
	const want = "credential is referenced by 1 mcp server(s); detach them before deleting"
	if got := decodeError(t, raw).Error.Message; got != want {
		t.Fatalf("error message = %q, want %q", got, want)
	}

	status, raw = doRequest(t, f.srv, http.MethodDelete, "/admin/mcp/servers/"+itoa(created.ID), f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	status, raw = doRequest(t, f.srv, http.MethodDelete, credPath, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
}

// TestAdminWriteReloadsRegistry 断言每个管理面写操作都同步重载注册表（Version 递增）。
func TestAdminWriteReloadsRegistry(t *testing.T) {
	f := newMCPFixture(t)
	before := f.gw.Registry().Version()
	created := createMCPServer(t, f, map[string]any{
		"name": "git", "url": "http://127.0.0.1:1/mcp", "enabled": false,
	})
	afterCreate := f.gw.Registry().Version()
	if afterCreate <= before {
		t.Fatalf("registry version after create = %d, want > %d", afterCreate, before)
	}
	path := "/admin/mcp/servers/" + itoa(created.ID)
	status, raw := doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{"enabled": true})
	assertStatus(t, status, http.StatusOK, raw)
	afterUpdate := f.gw.Registry().Version()
	if afterUpdate <= afterCreate {
		t.Fatalf("registry version after update = %d, want > %d", afterUpdate, afterCreate)
	}
	status, raw = doRequest(t, f.srv, http.MethodDelete, path, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if after := f.gw.Registry().Version(); after <= afterUpdate {
		t.Errorf("registry version after delete = %d, want > %d", after, afterUpdate)
	}
}

// TestMCPServerListFilters 断言 enabled 过滤与关键字检索。
func TestMCPServerListFilters(t *testing.T) {
	f := newMCPFixture(t)
	createMCPServer(t, f, map[string]any{"name": "git", "description": "code search"})
	createMCPServer(t, f, map[string]any{"name": "docs", "enabled": false})

	cases := []struct {
		path string
		want int
	}{
		{path: "/admin/mcp/servers", want: 2},
		{path: "/admin/mcp/servers?enabled=true", want: 1},
		{path: "/admin/mcp/servers?enabled=false", want: 1},
		{path: "/admin/mcp/servers?keyword=code", want: 1},
		{path: "/admin/mcp/servers?keyword=DOCS", want: 1},
		{path: "/admin/mcp/servers?keyword=missing", want: 0},
	}
	for _, tc := range cases {
		status, raw := doRequest(t, f.srv, http.MethodGet, tc.path, f.token, nil)
		assertStatus(t, status, http.StatusOK, raw)
		got := mustDecode[struct {
			MCPServers []mcpServerResp `json:"mcp_servers"`
		}](t, raw)
		if len(got.MCPServers) != tc.want {
			t.Errorf("%s: servers = %d, want %d", tc.path, len(got.MCPServers), tc.want)
		}
	}
	status, raw := doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers?enabled=maybe", f.token, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
}

// TestMCPServerTestConnectionCredentialFailure 断言凭据解析失败走统一 500 错误体，
// 且日志只含归类后的结构化字段、绝不回显上游 URL / 凭据明文 / 响应体。
func TestMCPServerTestConnectionCredentialFailure(t *testing.T) {
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newMCPFixture(t)
	cred := createCredential(t, f.srv, f.token, "disabled-cred",
		[]map[string]any{headerSecret("Authorization", "Bearer sk-disabled")},
		map[string]any{"enabled": false})
	created := createMCPServer(t, f, map[string]any{
		"name": "git", "url": "http://127.0.0.1:1/mcp",
		"auth_mode": "credential", "credential_id": cred.ID,
	})
	status, raw := doRequest(t, f.srv, http.MethodPost,
		"/admin/mcp/servers/"+itoa(created.ID)+"/test", f.token, nil)
	assertStatus(t, status, http.StatusInternalServerError, raw)
	if got := decodeError(t, raw).Error.Message; got != "internal server error" {
		t.Errorf("error message = %q, want generic internal server error", got)
	}
	assertMCPLogsRedacted(t, &logs)
	if !strings.Contains(logs.String(), "outcome=unauthorized") {
		t.Errorf("log missing classified outcome: %s", logs.String())
	}

	// /tools 上游失败同样不得把原始错误链交给 writeInternalError 的 slog。
	status, raw = doRequest(t, f.srv, http.MethodGet,
		"/admin/mcp/servers/"+itoa(created.ID)+"/tools", f.token, nil)
	assertStatus(t, status, http.StatusInternalServerError, raw)
	if got := decodeError(t, raw).Error.Message; got != "internal server error" {
		t.Errorf("tools error message = %q, want generic internal server error", got)
	}
	assertMCPLogsRedacted(t, &logs)
}

// assertMCPLogsRedacted 断言管理面日志没有上游 URL、凭据明文、SDK 传输链或响应体片段。
func assertMCPLogsRedacted(t *testing.T, logs *bytes.Buffer) {
	t.Helper()
	out := logs.String()
	for _, leak := range []string{
		"http://127.0.0.1:1/mcp", "sk-disabled", "Bearer", `Post "`, "initialize", "rejected by transport",
	} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaked %q: %s", leak, out)
		}
	}
}

// TestMCPServerSummary 覆盖 Summary 接口：health=null、调用汇总与失败口径、授权字段、
// 空结果数组非 null、校验顺序、日期参数校验与健康探针字段映射。
func TestMCPServerSummary(t *testing.T) {
	f := newMCPFixture(t)
	ctx := context.Background()
	github := createMCPServer(t, f, map[string]any{
		"name": "github", "url": "http://127.0.0.1:1/mcp",
	})
	owner := seedOwner(t, f.store)
	key := &model.APIKey{Name: "ci", UserID: owner, ProxyTokenHash: "hash-ci", ProxyTokenPrefix: "sk-ci"}
	if err := f.store.CreateAPIKeyWithServiceModels(ctx, key, nil); err != nil {
		t.Fatalf("CreateAPIKeyWithServiceModels: %v", err)
	}
	if err := f.store.ReplaceKeyMCPServers(ctx, key.ID, []model.APIKeyMCPServer{
		{MCPServerID: github.ID},
	}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers: %v", err)
	}

	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, call := range []*model.MCPToolCall{
		{MCPServerID: github.ID, APIKeyID: key.ID, UserID: owner, ToolName: "create_issue",
			NamespacedToolName: "github-create_issue", IsError: true, ErrorKind: "forbidden",
			LatencyMS: 300, RequestID: "req-gateway", CreatedAt: at.Add(3 * time.Hour)},
		{MCPServerID: github.ID, APIKeyID: key.ID, UserID: owner, ToolName: "create_issue",
			NamespacedToolName: "github-create_issue", IsError: true, ErrorKind: "",
			LatencyMS: 100, RequestID: "req-tool", CreatedAt: at.Add(2 * time.Hour)},
		{MCPServerID: github.ID, APIKeyID: key.ID, UserID: owner, ToolName: "list_issues",
			LatencyMS: 200, RequestID: "req-ok", CreatedAt: at.Add(time.Hour)},
	} {
		if err := f.store.InsertMCPToolCall(ctx, call); err != nil {
			t.Fatalf("InsertMCPToolCall: %v", err)
		}
	}

	basePath := "/admin/mcp/servers/" + itoa(github.ID) + "/summary"
	status, raw := doRequest(t, f.srv, http.MethodGet, basePath+"?start=2026-12-01&end=2026-12-01", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	summary := mustDecode[mcpServerSummaryResp](t, raw)
	if summary.Health != nil {
		t.Errorf("health = %+v, want JSON null before any probe", summary.Health)
	}
	if summary.Calls.TotalCalls != 3 || summary.Calls.ErrorCalls != 2 || summary.Calls.AvgLatencyMS != 200 {
		t.Errorf("calls totals = %+v, want total=3 error=2 avg=200", summary.Calls)
	}
	wantByTool := []mcpToolStatResp{
		{ToolName: "create_issue", Calls: 2, Errors: 2, AvgLatencyMS: 200},
		{ToolName: "list_issues", Calls: 1, Errors: 0, AvgLatencyMS: 200},
	}
	if !reflect.DeepEqual(summary.Calls.ByTool, wantByTool) {
		t.Errorf("by_tool = %+v, want %+v", summary.Calls.ByTool, wantByTool)
	}
	wantByErrorKind := []mcpErrorKindStatResp{
		{ErrorKind: "", Calls: 1},
		{ErrorKind: "forbidden", Calls: 1},
	}
	if !reflect.DeepEqual(summary.Calls.ByErrorKind, wantByErrorKind) {
		t.Errorf("by_error_kind = %+v, want %+v", summary.Calls.ByErrorKind, wantByErrorKind)
	}
	if len(summary.Calls.RecentFailures) != 2 {
		t.Fatalf("recent_failures = %+v, want 2", summary.Calls.RecentFailures)
	}
	failure := summary.Calls.RecentFailures[0]
	if failure.CreatedAt == "" || failure.ToolName != "create_issue" ||
		failure.NamespacedToolName != "github-create_issue" || failure.ErrorKind != "forbidden" ||
		failure.APIKeyID != key.ID || failure.APIKeyName != "ci" ||
		failure.UserID != owner || failure.UserName != "owner" || failure.UserType != "user" ||
		failure.LatencyMS != 300 || failure.RequestID != "req-gateway" {
		t.Errorf("recent failure = %+v", failure)
	}
	if second := summary.Calls.RecentFailures[1]; second.RequestID != "req-tool" || second.ErrorKind != "" {
		t.Errorf("recent failure[1] = %+v, want tool error with empty error_kind", second)
	}
	if len(summary.Authorizations) != 1 {
		t.Fatalf("authorizations = %+v, want 1", summary.Authorizations)
	}
	auth := summary.Authorizations[0]
	if auth.APIKeyID != key.ID || auth.APIKeyName != "ci" || auth.APIKeyPrefix != "sk-ci" ||
		!auth.APIKeyEnabled || auth.UserID != owner || auth.UserName != "owner" || auth.UserType != "user" {
		t.Errorf("authorization = %+v", auth)
	}
	if auth.AllowedTools == nil || len(auth.AllowedTools) != 0 {
		t.Errorf("allowed_tools = %#v, want non-nil empty array", auth.AllowedTools)
	}

	// 缺省日期不设时间边界：三条调用全部计入。
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpServerSummaryResp](t, raw); got.Calls.TotalCalls != 3 {
		t.Errorf("unbounded total_calls = %d, want 3", got.Calls.TotalCalls)
	}
	// 区间外的日期过滤掉全部调用，空数组仍然不是 null。
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath+"?start=2026-12-02&end=2026-12-02", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	filtered := mustDecode[mcpServerSummaryResp](t, raw)
	if filtered.Calls.TotalCalls != 0 || filtered.Calls.ByTool == nil || filtered.Calls.ByErrorKind == nil ||
		filtered.Calls.RecentFailures == nil || filtered.Authorizations == nil {
		t.Errorf("filtered summary = %+v, want zero totals and non-nil arrays", filtered)
	}

	// 无调用无授权的服务器：零值 + 全部数组为 []（非 null）。
	empty := createMCPServer(t, f, map[string]any{"name": "empty", "url": "http://127.0.0.1:1/mcp"})
	status, raw = doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/"+itoa(empty.ID)+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	emptySummary := mustDecode[mcpServerSummaryResp](t, raw)
	if emptySummary.Health != nil {
		t.Errorf("empty server health = %+v, want null", emptySummary.Health)
	}
	if emptySummary.Calls.TotalCalls != 0 || emptySummary.Calls.ErrorCalls != 0 || emptySummary.Calls.AvgLatencyMS != 0 {
		t.Errorf("empty calls totals = %+v, want zeros", emptySummary.Calls)
	}
	if emptySummary.Calls.ByTool == nil || emptySummary.Calls.ByErrorKind == nil || emptySummary.Calls.RecentFailures == nil {
		t.Errorf("empty calls arrays = %+v, want non-nil empty slices", emptySummary.Calls)
	} else if len(emptySummary.Calls.ByTool) != 0 || len(emptySummary.Calls.ByErrorKind) != 0 || len(emptySummary.Calls.RecentFailures) != 0 {
		t.Errorf("empty calls arrays = %+v, want empty", emptySummary.Calls)
	}
	if emptySummary.Authorizations == nil || len(emptySummary.Authorizations) != 0 {
		t.Errorf("empty authorizations = %#v, want non-nil empty slice", emptySummary.Authorizations)
	}

	// 校验顺序：非法 id 先于日期，日期先于服务器存在性。
	status, raw = doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/nope/summary?start=bad", f.token, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
	if got := decodeError(t, raw).Error.Message; got != "invalid mcp server id" {
		t.Errorf("invalid id message = %q", got)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/9999/summary?start=bad", f.token, nil)
	assertStatus(t, status, http.StatusBadRequest, raw)
	if got := decodeError(t, raw).Error.Message; got != "invalid start" {
		t.Errorf("bad start message = %q", got)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/9999/summary", f.token, nil)
	assertStatus(t, status, http.StatusNotFound, raw)
	if got := decodeError(t, raw).Error.Message; got != "mcp server not found" {
		t.Errorf("not found message = %q", got)
	}

	// 日期参数错误文案原文透传。
	for _, tc := range []struct{ query, want string }{
		{"?start=bad", "invalid start"},
		{"?end=bad", "invalid end"},
		{"?start=2026-12-02&end=2026-12-01", "invalid time range"},
	} {
		status, raw = doRequest(t, f.srv, http.MethodGet, basePath+tc.query, f.token, nil)
		assertStatus(t, status, http.StatusBadRequest, raw)
		if got := decodeError(t, raw).Error.Message; got != tc.want {
			t.Errorf("%s message = %q, want %q", tc.query, got, tc.want)
		}
	}

	// 已探测的健康缓存映射到 health 五字段（成功与失败各一次）。
	row, err := f.store.GetMCPServer(ctx, github.ID)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	probedAt := time.Date(2026, 12, 26, 10, 20, 0, 0, time.UTC)
	updated, err := f.store.UpdateMCPServerProbe(ctx, github.ID, row, model.MCPProbeStatus{
		ProbedAt: probedAt, OK: true, LatencyMS: 120, ToolCount: 48,
	})
	if err != nil || !updated {
		t.Fatalf("UpdateMCPServerProbe(ok) = %v, %v", updated, err)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	health := mustDecode[mcpServerSummaryResp](t, raw).Health
	if health == nil || health.ProbedAt != "2026-12-26T10:20:00Z" || !health.OK ||
		health.LatencyMS != 120 || health.ToolCount != 48 || health.ErrorKind != "" {
		t.Errorf("health = %+v, want probed ok with latency/tools", health)
	}
	updated, err = f.store.UpdateMCPServerProbe(ctx, github.ID, row, model.MCPProbeStatus{
		ProbedAt: probedAt.Add(time.Minute), OK: false, ErrorKind: "timeout",
	})
	if err != nil || !updated {
		t.Fatalf("UpdateMCPServerProbe(fail) = %v, %v", updated, err)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath, f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	health = mustDecode[mcpServerSummaryResp](t, raw).Health
	if health == nil || health.ProbedAt != "2026-12-26T10:21:00Z" || health.OK ||
		health.LatencyMS != 0 || health.ToolCount != 0 || health.ErrorKind != "timeout" {
		t.Errorf("failed health = %+v, want ok=false error_kind=timeout", health)
	}
}

// TestMCPServerProbeHealthCache 断言已保存服务器探测写回健康缓存、未保存表单不写，
// 探测失败与凭据解析失败也如实落缓存，且只有连接字段变化才清空旧缓存。
func TestMCPServerProbeHealthCache(t *testing.T) {
	f := newMCPFixture(t)
	url := startMCPUpstream(t, "echo", "ping")

	// 成功：已保存服务器探测后 summary 的 health 五字段来自探测结果。
	created := createMCPServer(t, f, map[string]any{"name": "saved", "url": url})
	basePath := "/admin/mcp/servers/" + itoa(created.ID)
	status, raw := doRequest(t, f.srv, http.MethodPost, basePath+"/test", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if probe := mustDecode[mcpConnectionTestResp](t, raw); !probe.OK || probe.ToolCount != 2 {
		t.Fatalf("saved probe = %+v, want ok=true tool_count=2", probe)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	health := mustDecode[mcpServerSummaryResp](t, raw).Health
	if health == nil || !health.OK || health.LatencyMS <= 0 || health.ToolCount != 2 ||
		health.ErrorKind != "" || health.ProbedAt == "" {
		t.Fatalf("cached health = %+v, want ok=true latency>0 tool_count=2 probed_at set", health)
	}

	// 未保存表单探测不写任何缓存：新服务器仍无 health。
	unsaved := createMCPServer(t, f, map[string]any{"name": "unsaved", "url": url})
	status, raw = doRequest(t, f.srv, http.MethodPost, "/admin/mcp/servers/test", f.token, map[string]any{
		"name": "unsaved", "url": url,
	})
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpConnectionTestResp](t, raw); !got.OK {
		t.Fatalf("unsaved form probe = %+v, want ok=true", got)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, "/admin/mcp/servers/"+itoa(unsaved.ID)+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpServerSummaryResp](t, raw).Health; got != nil {
		t.Fatalf("unsaved form wrote health cache: %+v", got)
	}

	// 上游 401：响应仍是 200 + 原探测结构，缓存记 ok=false + unauthorized。
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing required Authorization header", http.StatusUnauthorized)
	}))
	t.Cleanup(up.Close)
	unauthorized := createMCPServer(t, f, map[string]any{"name": "needsauth", "url": up.URL})
	unauthPath := "/admin/mcp/servers/" + itoa(unauthorized.ID)
	status, raw = doRequest(t, f.srv, http.MethodPost, unauthPath+"/test", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	failure := mustDecode[mcpConnectionTestResp](t, raw)
	if failure.OK || failure.ErrorKind != "unauthorized" || failure.Message != "upstream rejected credential" ||
		failure.ToolsPreview == nil {
		t.Fatalf("unauthorized probe = %+v, want ok=false error_kind=unauthorized message=upstream rejected credential tools_preview=[]", failure)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, unauthPath+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	health = mustDecode[mcpServerSummaryResp](t, raw).Health
	if health == nil || health.OK || health.ErrorKind != "unauthorized" || health.ProbedAt == "" {
		t.Fatalf("unauthorized cached health = %+v, want ok=false error_kind=unauthorized probed_at set", health)
	}

	// 凭据解析失败：响应仍是统一 500 错误体，缓存按归类结果记 ok=false + unauthorized。
	cred := createCredential(t, f.srv, f.token, "disabled-cred",
		[]map[string]any{headerSecret("Authorization", "Bearer sk-disabled")},
		map[string]any{"enabled": false})
	broken := createMCPServer(t, f, map[string]any{
		"name": "broken", "url": "http://127.0.0.1:1/mcp",
		"auth_mode": "credential", "credential_id": cred.ID,
	})
	brokenPath := "/admin/mcp/servers/" + itoa(broken.ID)
	status, raw = doRequest(t, f.srv, http.MethodPost, brokenPath+"/test", f.token, nil)
	assertStatus(t, status, http.StatusInternalServerError, raw)
	if got := decodeError(t, raw).Error.Message; got != "internal server error" {
		t.Fatalf("credential failure message = %q, want unified 500 body", got)
	}
	status, raw = doRequest(t, f.srv, http.MethodGet, brokenPath+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	health = mustDecode[mcpServerSummaryResp](t, raw).Health
	if health == nil || health.OK || health.ErrorKind != "unauthorized" || health.ProbedAt == "" {
		t.Fatalf("credential failure cached health = %+v, want ok=false error_kind=unauthorized probed_at set", health)
	}

	// 连接字段以外的更新（如启停）保留缓存；连接字段变化清回未探测。
	status, raw = doRequest(t, f.srv, http.MethodPut, basePath, f.token, map[string]any{"enabled": false})
	assertStatus(t, status, http.StatusOK, raw)
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpServerSummaryResp](t, raw).Health; got == nil || !got.OK || got.ToolCount != 2 {
		t.Fatalf("health after enabled-only update = %+v, want cached probe retained", got)
	}
	status, raw = doRequest(t, f.srv, http.MethodPut, basePath, f.token, map[string]any{"timeout_seconds": 30})
	assertStatus(t, status, http.StatusOK, raw)
	status, raw = doRequest(t, f.srv, http.MethodGet, basePath+"/summary", f.token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	if got := mustDecode[mcpServerSummaryResp](t, raw).Health; got != nil {
		t.Fatalf("health after connection field update = %+v, want null", got)
	}
}
