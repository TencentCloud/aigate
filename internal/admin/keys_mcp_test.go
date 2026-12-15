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
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// keyMCPGrantResp 是密钥响应里 mcp_servers 的黑盒契约（不依赖 dto 的 Go 类型）。
type keyMCPGrantResp struct {
	ServerID     uint     `json:"server_id"`
	Name         string   `json:"name"`
	Prefix       string   `json:"prefix"`
	AllowedTools []string `json:"allowed_tools"`
}

type keyMCPResp struct {
	ID         uint              `json:"id"`
	Name       string            `json:"name"`
	MCPServers []keyMCPGrantResp `json:"mcp_servers"`
}

func assertKeyMCPGrants(t *testing.T, got, want []keyMCPGrantResp) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mcp_servers = %+v, want %+v", got, want)
	}
}

// TestAdminKeyMCPGrantsReplace 覆盖 PUT 全量替换、GET/列表回显、省略不改动与空数组清空。
func TestAdminKeyMCPGrantsReplace(t *testing.T) {
	f := newMCPFixture(t)
	github := createMCPServer(t, f, map[string]any{
		"name": "github", "alias": "hub", "url": "http://127.0.0.1:1/mcp",
	})
	jira := createMCPServer(t, f, map[string]any{
		"name": "jira", "url": "http://127.0.0.1:2/mcp",
	})
	ownerID := seedOwner(t, f.store)
	key := createKey(t, f.srv, f.token, ownerID, nil)
	path := "/admin/keys/" + itoa(key.ID)

	want := []keyMCPGrantResp{
		{ServerID: github.ID, Name: "github", Prefix: "hub", AllowedTools: []string{"issues"}},
		{ServerID: jira.ID, Name: "jira", Prefix: "jira", AllowedTools: []string{}},
	}
	status, body := doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
		"mcp_servers": []map[string]any{
			{"server_id": github.ID, "allowed_tools": []string{"issues"}},
			{"server_id": jira.ID},
		},
	})
	assertStatus(t, status, http.StatusOK, body)
	assertKeyMCPGrants(t, mustDecode[keyMCPResp](t, body).MCPServers, want)

	status, body = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyMCPGrants(t, mustDecode[keyMCPResp](t, body).MCPServers, want)

	// 列表路径同样带授权视图（ListKeyResponses 批量组装）。
	status, body = doRequest(t, f.srv, http.MethodGet, "/admin/keys", f.token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[struct {
		Keys []keyMCPResp `json:"keys"`
	}](t, body)
	if len(list.Keys) != 1 {
		t.Fatalf("key list = %+v, want 1 entry", list.Keys)
	}
	assertKeyMCPGrants(t, list.Keys[0].MCPServers, want)

	// 省略 mcp_servers 表示不改动（与 bindings 同构）。
	status, body = doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{"name": "renamed"})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[keyMCPResp](t, body)
	if updated.Name != "renamed" {
		t.Fatalf("name = %q, want renamed", updated.Name)
	}
	assertKeyMCPGrants(t, updated.MCPServers, want)

	// 空数组清空授权。
	status, body = doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
		"mcp_servers": []any{},
	})
	assertStatus(t, status, http.StatusOK, body)
	assertKeyMCPGrants(t, mustDecode[keyMCPResp](t, body).MCPServers, []keyMCPGrantResp{})
	status, body = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyMCPGrants(t, mustDecode[keyMCPResp](t, body).MCPServers, []keyMCPGrantResp{})

	rows, err := f.store.ListKeyMCPServers(context.Background(), key.ID)
	if err != nil {
		t.Fatalf("ListKeyMCPServers: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("grants after clear = %+v, want none", rows)
	}
}

// TestAdminKeyMCPGrantsValidation 覆盖非法授权（不存在/重复/zero id）不改落库授权。
func TestAdminKeyMCPGrantsValidation(t *testing.T) {
	f := newMCPFixture(t)
	github := createMCPServer(t, f, map[string]any{
		"name": "github", "url": "http://127.0.0.1:1/mcp",
	})
	ownerID := seedOwner(t, f.store)
	key := createKey(t, f.srv, f.token, ownerID, nil)
	path := "/admin/keys/" + itoa(key.ID)

	status, body := doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
		"mcp_servers": []map[string]any{{"server_id": github.ID, "allowed_tools": []string{"issues"}}},
	})
	assertStatus(t, status, http.StatusOK, body)

	cases := []struct {
		name   string
		grants []map[string]any
		want   string
	}{
		{"unknown server", []map[string]any{{"server_id": uint(999999)}}, "mcp server not found"},
		{"zero server id", []map[string]any{{"server_id": uint(0)}}, "mcp server id must be > 0"},
		{"duplicate server", []map[string]any{{"server_id": github.ID}, {"server_id": github.ID}}, "duplicate mcp server grant"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
				"mcp_servers": tc.grants,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if got := decodeError(t, body).Error.Message; !strings.Contains(got, tc.want) {
				t.Fatalf("error = %q, want containing %q", got, tc.want)
			}
		})
	}

	status, body = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertKeyMCPGrants(t, mustDecode[keyMCPResp](t, body).MCPServers, []keyMCPGrantResp{
		{ServerID: github.ID, Name: "github", Prefix: "github", AllowedTools: []string{"issues"}},
	})
}

// TestAdminKeyMCPGrantsScalarValidationNoPartialWrite 覆盖标量参数校验失败时授权不被全量替换。
func TestAdminKeyMCPGrantsScalarValidationNoPartialWrite(t *testing.T) {
	f := newMCPFixture(t)
	github := createMCPServer(t, f, map[string]any{
		"name": "github", "url": "http://127.0.0.1:1/mcp",
	})
	ownerID := seedOwner(t, f.store)
	key := createKey(t, f.srv, f.token, ownerID, nil)
	path := "/admin/keys/" + itoa(key.ID)

	status, body := doRequest(t, f.srv, http.MethodPut, path, f.token, map[string]any{
		"mcp_servers": []map[string]any{{"server_id": github.ID, "allowed_tools": []string{"issues"}}},
	})
	assertStatus(t, status, http.StatusOK, body)
	want := []keyMCPGrantResp{
		{ServerID: github.ID, Name: "github", Prefix: "github", AllowedTools: []string{"issues"}},
	}

	cases := []struct {
		name string
		body map[string]any
	}{
		{"invalid expires_at", map[string]any{"expires_at": "not-a-time", "mcp_servers": []any{}}},
		{"invalid token_quota_rules", map[string]any{"token_quota_rules": "not-json", "mcp_servers": []any{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, f.srv, http.MethodPut, path, f.token, tc.body)
			assertStatus(t, status, http.StatusBadRequest, body)
			status, body = doRequest(t, f.srv, http.MethodGet, path, f.token, nil)
			assertStatus(t, status, http.StatusOK, body)
			assertKeyMCPGrants(t, mustDecode[keyMCPResp](t, body).MCPServers, want)
		})
	}
}
