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

//go:build e2e

package e2e

// MCP 网关端到端冒烟：真实二进制 + SDK mock 上游 + 直读库断言；不 import internal。
// 顺序对应设计 §9 的 8 步：装配 → 授权 → tools/list/call → 审计 → 凭据停用 → 上游超时。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// mcpE2EServerName 是服务器名，也是工具名前缀（合法字符集不含连字符）。
	mcpE2EServerName = "e2e_mcp_upstream"
	mcpE2ECredName   = "e2e-mcp-credential"
	// mcpE2EFakeSecret 只是测试用假 token，绝不是真实凭据。
	mcpE2EFakeSecret = "Bearer [REDACTED]"
	// mcpE2ETimeoutSeconds 是单次上游 RPC 的超时；mcpE2ESlowDelay 故意超过它。
	mcpE2ETimeoutSeconds = 2
	mcpE2ESlowDelay      = 6 * time.Second
	// mcpAuditPollTimeout 覆盖审计写入器的异步投递。
	mcpAuditPollTimeout = 10 * time.Second
)

// TestE2E_MCPGateway 用 mcp.Client 连真实网关的 /mcp，断言工具授权、JSON-RPC 错误码与审计落库。
func TestE2E_MCPGateway(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	upstreamURL, echoCalls := newMCPUpstreamMock(t)
	gw := startGateway(t, bin, dsn)
	db := openE2EDB(t, dsn)

	// 路由开关：未启用 MCP 面时该端点为 404，后续断言全部无从谈起。
	status, body := doRequest(t, http.MethodGet, gw.baseURL+"/mcp/enabled", "", nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"enabled":true`) {
		t.Fatalf("GET /mcp/enabled = %d %s, want 200 {\"enabled\":true}", status, body)
	}

	// 1/2. 建凭据并登记 127.0.0.1 私网上的 SDK mock 上游。
	credID := createMCPCredential(t, gw.baseURL)
	srvID, prefix := createMCPServer(t, gw.baseURL, upstreamURL, credID)

	// 3. 建 sk- 密钥，经 PUT /admin/keys/{id} 的 mcp_servers 全量替换只授权 echo。
	owner := createUser(t, gw.baseURL, "mcp-e2e-owner", 0)
	key := createKey(t, gw.baseURL, map[string]any{
		"name":    "mcp-e2e-key",
		"user_id": owner.ID,
	})
	grantMCPServers(t, gw.baseURL, key.ID, []map[string]any{
		{"server_id": srvID, "allowed_tools": []string{"echo"}},
	})

	// 4/5. 用 SDK 客户端连 /mcp，slow 被密钥级 allowed_tools 挡在目录外。
	session := connectMCPClient(t, gw.baseURL+"/mcp", key.Token)
	t.Cleanup(func() { _ = session.Close() })
	ctx := context.Background()

	tools, err := session.ListTools(rpcContext(t, ctx), nil)
	if err != nil {
		t.Fatalf("tools/list failed: %v", err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != prefix+"-echo" {
		t.Fatalf("tools/list = %+v, want exactly [%s-echo]", tools.Tools, prefix)
	}

	echoName := prefix + "-echo"
	result, err := session.CallTool(rpcContext(t, ctx), &sdkmcp.CallToolParams{
		Name: echoName, Arguments: map[string]any{"msg": "hello"},
	})
	if err != nil {
		t.Fatalf("tools/call %s failed: %v", echoName, err)
	}
	if len(result.Content) == 0 {
		t.Fatalf("tools/call %s returned no content", echoName)
	}
	text, ok := result.Content[0].(*sdkmcp.TextContent)
	if !ok || text.Text != "echo:hello" {
		t.Fatalf("tools/call %s content = %+v, want text %q", echoName, result.Content[0], "echo:hello")
	}
	_, err = session.CallTool(rpcContext(t, ctx), &sdkmcp.CallToolParams{
		Name: prefix + "-slow", Arguments: map[string]any{"msg": "hello"},
	})
	assertMCPRPCError(t, "未授权工具", err, jsonrpc.CodeInvalidParams,
		"tool '"+prefix+"-slow' is not available to this key")

	// 6. 直读库断言成功审计行（异步写入，需轮询）。
	row := waitMCPAuditRow(t, db, echoName, "")
	if row.IsError != 0 || row.ErrorKind != "" {
		t.Errorf("成功调用的审计行不应带错: is_error=%d error_kind=%q", row.IsError, row.ErrorKind)
	}
	if row.ToolName != "echo" || row.NamespacedToolName != echoName || row.ServerName != mcpE2EServerName {
		t.Errorf("审计行工具名不符: %+v", row)
	}
	if row.APIKeyID != key.ID || row.UserID != owner.ID || row.ServerID != srvID {
		t.Errorf("审计行身份不符: got %+v, want api_key_id=%d user_id=%d mcp_server_id=%d",
			row, key.ID, owner.ID, srvID)
	}

	// 7. 停用凭据：调用发生在已建立的会话里，必须是 JSON-RPC -32603 而不是 HTTP 403，且不回落。
	updateMCPCredentialEnabled(t, gw.baseURL, credID, false)
	before := echoCalls.Load()
	_, err = session.CallTool(rpcContext(t, ctx), &sdkmcp.CallToolParams{
		Name: echoName, Arguments: map[string]any{"msg": "after-disable"},
	})
	assertMCPRPCError(t, "凭据停用", err, jsonrpc.CodeInternalError, "upstream credential unavailable")
	if got := echoCalls.Load(); got != before {
		t.Fatalf("凭据停用后上游仍收到 %d 次 echo 调用（回落到了别的凭据）", got-before)
	}

	// 8. 恢复凭据并授权 slow：上游故意延迟超过 timeout_seconds，应得 -32603 且落 upstream_timeout。
	updateMCPCredentialEnabled(t, gw.baseURL, credID, true)
	grantMCPServers(t, gw.baseURL, key.ID, []map[string]any{
		{"server_id": srvID, "allowed_tools": []string{"echo", "slow"}},
	})
	_, err = session.CallTool(rpcContext(t, ctx), &sdkmcp.CallToolParams{
		Name: prefix + "-slow", Arguments: map[string]any{"msg": "hello"},
	})
	assertMCPRPCError(t, "上游超时", err, jsonrpc.CodeInternalError, "")
	timeoutRow := waitMCPAuditRow(t, db, prefix+"-slow", "upstream_timeout")
	if timeoutRow.ToolName != "slow" || timeoutRow.APIKeyID != key.ID {
		t.Errorf("超时审计行身份/工具名不符: %+v", timeoutRow)
	}
}

// rpcContext 给单次 RPC 加一个兜底上限，避免夹具挂住整套 e2e。
func rpcContext(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(cancel)
	return c
}

// newMCPUpstreamMock 用同一 SDK 起真的 Streamable HTTP 上游，注册 echo 与 slow 两个工具；
// 返回 echo 的实际调用次数，用于断言「凭据停用后不回落」。
func newMCPUpstreamMock(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	calls := &atomic.Int64{}
	sdk := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "e2e-mcp-upstream", Version: "v0.0.0"}, nil)
	sdkmcp.AddTool(sdk, &sdkmcp.Tool{Name: "echo", Description: "echo the message"},
		func(_ context.Context, _ *sdkmcp.CallToolRequest, in struct {
			Msg string `json:"msg"`
		}) (*sdkmcp.CallToolResult, any, error) {
			calls.Add(1)
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "echo:" + in.Msg}},
			}, nil, nil
		})
	sdkmcp.AddTool(sdk, &sdkmcp.Tool{Name: "slow", Description: "reply later than the RPC timeout"},
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in struct {
			Msg string `json:"msg"`
		}) (*sdkmcp.CallToolResult, any, error) {
			select {
			case <-time.After(mcpE2ESlowDelay):
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "slow:" + in.Msg}},
			}, nil, nil
		})
	up := httptest.NewServer(sdkmcp.NewStreamableHTTPHandler(
		func(*http.Request) *sdkmcp.Server { return sdk }, nil))
	t.Cleanup(up.Close)
	return up.URL, calls
}

// mcpBearerTransport 给下游 SDK 客户端的每个请求注入 sk- 密钥；token 来自创建响应，不进 argv。
type mcpBearerTransport struct {
	base  http.RoundTripper
	token string
}

func (t *mcpBearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(clone)
}

// connectMCPClient 用 SDK 的 Streamable HTTP transport 完成 initialize 握手。
func connectMCPClient(t *testing.T, endpoint, token string) *sdkmcp.ClientSession {
	t.Helper()
	transport := &sdkmcp.StreamableClientTransport{
		Endpoint: endpoint,
		HTTPClient: &http.Client{
			Transport: &mcpBearerTransport{base: http.DefaultTransport, token: token},
			Timeout:   30 * time.Second,
		},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "aigate-e2e", Version: "v0.0.0"}, nil)
	session, err := client.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("mcp.Client 连接 %s 失败: %v", endpoint, err)
	}
	return session
}

// assertMCPRPCError 断言错误是指定码的 jsonrpc.Error；wantMessage 为空时只校验码。
func assertMCPRPCError(t *testing.T, desc string, err error, wantCode int64, wantMessage string) {
	t.Helper()
	var wireErr *jsonrpc.Error
	if !errors.As(err, &wireErr) {
		t.Fatalf("%s: 期望 jsonrpc.Error, got %v", desc, err)
	}
	if wireErr.Code != wantCode {
		t.Errorf("%s: JSON-RPC 码 = %d, want %d (message=%q)", desc, wireErr.Code, wantCode, wireErr.Message)
	}
	if wantMessage != "" && wireErr.Message != wantMessage {
		t.Errorf("%s: JSON-RPC message = %q, want %q", desc, wireErr.Message, wantMessage)
	}
}

// ---------------------------------------------------------------- 管理面夹具（MCP 无 CLI 命令，走原生 HTTP）

func createMCPCredential(t *testing.T, baseURL string) int64 {
	t.Helper()
	status, body := doRequest(t, http.MethodPost, baseURL+"/admin/credentials", adminToken,
		mustJSON(t, map[string]any{
			"name":        mcpE2ECredName,
			"description": "e2e mcp upstream",
			"secrets": []map[string]any{
				{"key": "Authorization", "value": mcpE2EFakeSecret, "location": "header"},
			},
		}))
	if status != http.StatusCreated {
		t.Fatalf("POST /admin/credentials = %d %s, want 201", status, body)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == 0 {
		t.Fatalf("凭据创建响应缺 id: %s (err=%v)", body, err)
	}
	return out.ID
}

func updateMCPCredentialEnabled(t *testing.T, baseURL string, id int64, enabled bool) {
	t.Helper()
	status, body := doRequest(t, http.MethodPut, fmt.Sprintf("%s/admin/credentials/%d", baseURL, id), adminToken,
		mustJSON(t, map[string]any{"enabled": enabled}))
	if status != http.StatusOK {
		t.Fatalf("PUT /admin/credentials/%d (enabled=%v) = %d %s, want 200", id, enabled, status, body)
	}
}

func createMCPServer(t *testing.T, baseURL, upstreamURL string, credID int64) (int64, string) {
	t.Helper()
	status, body := doRequest(t, http.MethodPost, baseURL+"/admin/mcp/servers", adminToken,
		mustJSON(t, map[string]any{
			"name":            mcpE2EServerName,
			"transport":       "http",
			"url":             upstreamURL,
			"auth_mode":       "credential",
			"credential_id":   credID,
			"timeout_seconds": mcpE2ETimeoutSeconds,
		}))
	if status != http.StatusCreated {
		t.Fatalf("POST /admin/mcp/servers = %d %s, want 201", status, body)
	}
	var out struct {
		ID     int64  `json:"id"`
		Prefix string `json:"prefix"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == 0 || out.Prefix != mcpE2EServerName {
		t.Fatalf("服务器创建响应异常: %s (err=%v)", body, err)
	}
	return out.ID, out.Prefix
}

func grantMCPServers(t *testing.T, baseURL string, keyID int64, grants []map[string]any) {
	t.Helper()
	status, body := doRequest(t, http.MethodPut, fmt.Sprintf("%s/admin/keys/%d", baseURL, keyID), adminToken,
		mustJSON(t, map[string]any{"mcp_servers": grants}))
	if status != http.StatusOK {
		t.Fatalf("PUT /admin/keys/%d = %d %s, want 200", keyID, status, body)
	}
}

// ---------------------------------------------------------------- 直读库断言

// mcpAuditRow 是 mcp_tool_calls 中本用例关心的字段。
type mcpAuditRow struct {
	APIKeyID           int64
	UserID             int64
	ServerID           int64
	ServerName         string
	ToolName           string
	NamespacedToolName string
	IsError            int
	ErrorKind          string
}

// waitMCPAuditRow 轮询异步写入的审计行，按 namespaced_tool_name + error_kind 精确定位。
func waitMCPAuditRow(t *testing.T, db *sql.DB, namespaced, errorKind string) mcpAuditRow {
	t.Helper()
	var got mcpAuditRow
	waitFor(t, "mcp_tool_calls 落库 "+namespaced, mcpAuditPollTimeout, func() error {
		row := mcpAuditRow{}
		err := db.QueryRow(
			"SELECT api_key_id, user_id, mcp_server_id, mcp_server_name, tool_name, "+
				"namespaced_tool_name, is_error, error_kind FROM `mcp_tool_calls` "+
				"WHERE namespaced_tool_name = ? AND error_kind = ? ORDER BY id DESC LIMIT 1",
			namespaced, errorKind,
		).Scan(&row.APIKeyID, &row.UserID, &row.ServerID, &row.ServerName,
			&row.ToolName, &row.NamespacedToolName, &row.IsError, &row.ErrorKind)
		if err != nil {
			return err
		}
		got = row
		return nil
	})
	return got
}
