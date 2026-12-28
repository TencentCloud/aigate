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

// MCP 服务器管理面：CRUD、连通性探测与完整工具目录。
// handler 只做编解码与查询参数处理，持久化走 model，上游连接与目录走 mcp.Gateway 导出方法。

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"aigate/internal/dto"
	"aigate/internal/httpx"
	"aigate/internal/mcp"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// 创建时的缺省值与列默认值一致。
const (
	mcpDefaultTransport      = "http"
	mcpDefaultAuthMode       = "none"
	mcpDefaultTimeoutSeconds = 60
)

// handleListMCPServers 实现 `GET /admin/mcp/servers`（enabled 过滤与关键字在 HTTP 层处理）。
func handleListMCPServers(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		enabledOnly, wantDisabled, err := mcpEnabledFilter(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		rows, err := store.ListMCPServers(r.Context(), enabledOnly)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		keyword := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("keyword")))
		out := make([]dto.MCPServerResponse, 0, len(rows))
		for i := range rows {
			if wantDisabled && rows[i].Enabled {
				continue
			}
			if keyword != "" && !strings.Contains(strings.ToLower(
				rows[i].Name+" "+rows[i].Alias+" "+rows[i].Prefix+" "+rows[i].Description), keyword) {
				continue
			}
			resp, err := dto.NewMCPServerResponse(&rows[i])
			if err != nil {
				writeInternalError(w, err)
				return
			}
			out = append(out, resp)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"mcp_servers": out})
	}
}

// mcpEnabledFilter 解析 enabled 查询参数：true 走数据层的 enabledOnly，false 在本层过滤停用行。
func mcpEnabledFilter(r *http.Request) (enabledOnly, wantDisabled bool, err error) {
	raw := r.URL.Query().Get("enabled")
	if raw == "" {
		return false, false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false, errors.New("enabled must be true or false")
	}
	return value, !value, nil
}

// handleCreateMCPServer 实现 `POST /admin/mcp/servers`；写后立即重载注册表。
func handleCreateMCPServer(store *model.Store, gw *mcp.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req dto.MCPServerInput
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		srv, err := mcpServerFromInput(&req)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := store.CreateMCPServer(r.Context(), srv); err != nil {
			writeMCPMutationError(w, err)
			return
		}
		setAudit(r, auditActionCreate, auditResourceMCPServer, srv.ID, srv.Name,
			mcpServerCreateAuditChanges(srv)...)
		// enabled 带 default 标签，显式 false 在 INSERT 时会被 GORM 跳过，创建后补一次定向更新。
		if req.Enabled != nil && !*req.Enabled {
			updated, err := store.UpdateMCPServer(r.Context(), srv.ID, map[string]any{"enabled": false})
			if err != nil {
				writeMCPMutationError(w, err)
				return
			}
			srv = updated
			setAudit(r, auditActionCreate, auditResourceMCPServer, srv.ID, srv.Name,
				mcpServerCreateAuditChanges(srv)...)
		}
		if err := reloadMCPRegistry(r.Context(), gw); err != nil {
			writeInternalError(w, err)
			return
		}
		writeMCPServerResponse(w, http.StatusCreated, srv)
	}
}

// handleGetMCPServer 实现 `GET /admin/mcp/servers/{id}`。
func handleGetMCPServer(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid mcp server id")
			return
		}
		srv, err := store.GetMCPServer(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "mcp server")
			return
		}
		writeMCPServerResponse(w, http.StatusOK, srv)
	}
}

// handleUpdateMCPServer 实现 `PUT /admin/mcp/servers/{id}`（局部更新）。
func handleUpdateMCPServer(store *model.Store, gw *mcp.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid mcp server id")
			return
		}
		var req dto.MCPServerInput
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		before, err := store.GetMCPServer(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "mcp server")
			return
		}
		fields, err := mcpInputFields(&req)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		srv, err := store.UpdateMCPServer(r.Context(), id, fields)
		if err != nil {
			writeMCPMutationError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceMCPServer, srv.ID, srv.Name,
			mcpServerUpdateAuditChanges(before, srv, fields)...)
		if err := reloadMCPRegistry(r.Context(), gw); err != nil {
			writeInternalError(w, err)
			return
		}
		writeMCPServerResponse(w, http.StatusOK, srv)
	}
}

// handleDeleteMCPServer 实现 `DELETE /admin/mcp/servers/{id}`；写后立即重载注册表。
func handleDeleteMCPServer(store *model.Store, gw *mcp.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid mcp server id")
			return
		}
		target, err := store.GetMCPServer(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "mcp server")
			return
		}
		if err := store.DeleteMCPServer(r.Context(), id); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceMCPServer, target.ID, target.Name)
		if err := reloadMCPRegistry(r.Context(), gw); err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// handleTestMCPServerForm 实现 `POST /admin/mcp/servers/test`：探测未保存的表单。
func handleTestMCPServerForm(gw *mcp.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req dto.MCPServerInput
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		row, err := mcpServerFromInput(&req)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		testMCPUpstream(w, r, gw, nil, row)
	}
}

// handleTestMCPServer 实现 `POST /admin/mcp/servers/{id}/test`：探测已保存的服务器。
func handleTestMCPServer(store *model.Store, gw *mcp.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid mcp server id")
			return
		}
		row, err := store.GetMCPServer(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "mcp server")
			return
		}
		testMCPUpstream(w, r, gw, store, row)
	}
}

// testMCPUpstream 沿用 connectivity.go 的口径：探测结果一律 200 + ok，
// 只有凭据解析失败（服务端配置问题）走统一错误体 500。
// store 为 nil 表示未保存的表单（不写健康缓存），非 nil 时在写出响应前尽力写回。
func testMCPUpstream(w http.ResponseWriter, r *http.Request, gw *mcp.Gateway, store *model.Store, row *model.MCPServer) {
	srv, err := mcp.ServerFromModel(row)
	if err != nil {
		recordMCPProbe(r.Context(), store, row, model.MCPProbeStatus{
			ProbedAt:  time.Now().UTC(),
			OK:        false,
			ErrorKind: "invalid_config",
		})
		writeMCPUpstreamFailure(w, row, "invalid_config")
		return
	}
	result, err := gw.ProbeUpstream(r.Context(), srv)
	if err != nil {
		outcome := mcp.ClassifyUpstreamError(err)
		recordMCPProbe(r.Context(), store, row, model.MCPProbeStatus{
			ProbedAt:  time.Now().UTC(),
			OK:        false,
			ErrorKind: outcome,
		})
		writeMCPUpstreamFailure(w, row, outcome)
		return
	}
	ok := result.ErrorKind == "" && result.Message == ""
	probe := model.MCPProbeStatus{
		ProbedAt:  time.Now().UTC(),
		OK:        ok,
		LatencyMS: result.LatencyMS,
		ErrorKind: result.ErrorKind,
	}
	if ok {
		probe.ToolCount = result.ToolCount
	}
	recordMCPProbe(r.Context(), store, row, probe)
	httpx.WriteJSON(w, http.StatusOK, toMCPConnectionTest(result))
}

// recordMCPProbe 把已保存服务器的探测结果尽力写回健康缓存；未保存表单（store == nil）不写。
// 写缓存失败只记结构化字段（不含凭据 / URL / 响应体），忽略写回条件，不改变探测响应。
func recordMCPProbe(ctx context.Context, store *model.Store, row *model.MCPServer, probe model.MCPProbeStatus) {
	if store == nil {
		return
	}
	if _, err := store.UpdateMCPServerProbe(ctx, row.ID, row, probe); err != nil {
		slog.Error("mcp probe cache update failed", "server_id", row.ID, "error", err)
	}
}

// writeMCPUpstreamFailure 以统一 500 响应上游/凭据类失败，只记归类后的结构化字段。
// 原始 err 链可能含上游 URL、query token、凭据明文与响应体（见 catalog.go 的 catalogFailure），
// 因此绝不把它交给 writeInternalError 的 slog；%w 传播只留在 mcp 包内部。
func writeMCPUpstreamFailure(w http.ResponseWriter, row *model.MCPServer, outcome string) {
	slog.Error("mcp 管理面上游失败", "server_id", row.ID, "server_name", row.Name,
		"credential_id", row.CredentialID, "outcome", outcome)
	httpx.WriteError(w, http.StatusInternalServerError, "internal server error")
}

// toMCPConnectionTest 把探测结果映射成对外结构；失败时 tools_preview 为空数组（不是 null）。
func toMCPConnectionTest(result mcp.ProbeResult) dto.MCPConnectionTest {
	preview := make([]dto.MCPToolPreview, 0, len(result.Tools))
	for _, tool := range result.Tools {
		preview = append(preview, dto.MCPToolPreview{Name: tool.Name, Description: tool.Description})
	}
	return dto.MCPConnectionTest{
		OK:            result.ErrorKind == "" && result.Message == "",
		LatencyMS:     result.LatencyMS,
		ServerName:    result.ServerName,
		ServerVersion: result.ServerVersion,
		ToolCount:     result.ToolCount,
		ToolsPreview:  preview,
		ErrorKind:     result.ErrorKind,
		Message:       result.Message,
	}
}

// handleMCPServerTools 实现 `GET /admin/mcp/servers/{id}/tools`：完整目录并标 allowed。
func handleMCPServerTools(store *model.Store, gw *mcp.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid mcp server id")
			return
		}
		row, err := store.GetMCPServer(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "mcp server")
			return
		}
		srv, err := mcp.ServerFromModel(row)
		if err != nil {
			writeMCPUpstreamFailure(w, row, "invalid_config")
			return
		}
		catalog, err := gw.ToolCatalog(r.Context(), srv)
		if err != nil {
			writeMCPUpstreamFailure(w, row, mcp.ClassifyUpstreamError(err))
			return
		}
		out := make([]dto.MCPTool, 0, len(catalog))
		for _, tool := range catalog {
			out = append(out, dto.MCPTool{
				Name: tool.Name, Description: tool.Description, Allowed: tool.Allowed,
			})
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"tools": out})
	}
}

// handleGetMCPServerSummary 实现 `GET /admin/mcp/servers/{id}/summary`：
// 最近一次探测健康缓存、区间调用汇总与当前有效密钥授权；只读，不触发上游探测。
func handleGetMCPServerSummary(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid mcp server id")
			return
		}
		start, end, err := queryparams.ParseTimeRange(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		row, err := store.GetMCPServer(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "mcp server")
			return
		}
		calls, err := store.SummarizeMCPToolCalls(r.Context(), model.MCPCallSummaryFilter{
			ServerID: id,
			Start:    start,
			End:      end,
		})
		if err != nil {
			writeInternalError(w, err)
			return
		}
		auths, err := store.ListMCPKeyAuthorizations(r.Context(), id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, dto.NewMCPServerSummaryResponse(row, calls, auths))
	}
}

// mcpServerFromInput 按缺省值构造实体（创建与未保存表单探测共用）。
func mcpServerFromInput(req *dto.MCPServerInput) (*model.MCPServer, error) {
	srv := &model.MCPServer{
		Transport:      mcpDefaultTransport,
		AuthMode:       mcpDefaultAuthMode,
		CustomHeaders:  "{}",
		ToolAllowlist:  "[]",
		ToolDenylist:   "[]",
		TimeoutSeconds: mcpDefaultTimeoutSeconds,
		Enabled:        true,
	}
	if req.Name != nil {
		srv.Name = *req.Name
	}
	if req.Alias != nil {
		srv.Alias = *req.Alias
	}
	if req.Description != nil {
		srv.Description = *req.Description
	}
	if req.Transport != nil {
		srv.Transport = *req.Transport
	}
	if req.URL != nil {
		srv.URL = *req.URL
	}
	if req.AuthMode != nil {
		srv.AuthMode = *req.AuthMode
	}
	if req.CredentialID != nil {
		srv.CredentialID = *req.CredentialID
	}
	if req.CustomHeaders != nil {
		value, err := encodeMCPColumn("custom headers", *req.CustomHeaders)
		if err != nil {
			return nil, err
		}
		srv.CustomHeaders = value
	}
	if req.ToolAllowlist != nil {
		value, err := encodeMCPColumn("tool allowlist", *req.ToolAllowlist)
		if err != nil {
			return nil, err
		}
		srv.ToolAllowlist = value
	}
	if req.ToolDenylist != nil {
		value, err := encodeMCPColumn("tool denylist", *req.ToolDenylist)
		if err != nil {
			return nil, err
		}
		srv.ToolDenylist = value
	}
	if req.TimeoutSeconds != nil {
		srv.TimeoutSeconds = *req.TimeoutSeconds
	}
	if req.Enabled != nil {
		srv.Enabled = *req.Enabled
	}
	return srv, nil
}

// mcpInputFields 把显式传入的字段转成 UpdateMCPServer 的列名键；JSON 列在边界编码成文本。
func mcpInputFields(req *dto.MCPServerInput) (map[string]any, error) {
	fields := make(map[string]any)
	if req.Name != nil {
		fields["name"] = *req.Name
	}
	if req.Alias != nil {
		fields["alias"] = *req.Alias
	}
	if req.Description != nil {
		fields["description"] = *req.Description
	}
	if req.Transport != nil {
		fields["transport"] = *req.Transport
	}
	if req.URL != nil {
		fields["url"] = *req.URL
	}
	if req.AuthMode != nil {
		fields["auth_mode"] = *req.AuthMode
	}
	if req.CredentialID != nil {
		fields["credential_id"] = *req.CredentialID
	}
	if req.CustomHeaders != nil {
		value, err := encodeMCPColumn("custom headers", *req.CustomHeaders)
		if err != nil {
			return nil, err
		}
		fields["custom_headers"] = value
	}
	if req.ToolAllowlist != nil {
		value, err := encodeMCPColumn("tool allowlist", *req.ToolAllowlist)
		if err != nil {
			return nil, err
		}
		fields["tool_allowlist"] = value
	}
	if req.ToolDenylist != nil {
		value, err := encodeMCPColumn("tool denylist", *req.ToolDenylist)
		if err != nil {
			return nil, err
		}
		fields["tool_denylist"] = value
	}
	if req.TimeoutSeconds != nil {
		fields["timeout_seconds"] = *req.TimeoutSeconds
	}
	if req.Enabled != nil {
		fields["enabled"] = *req.Enabled
	}
	return fields, nil
}

// encodeMCPColumn 把 JSON 类型的入参编码成存储列文本。
func encodeMCPColumn(name string, value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode %s: %w", name, err)
	}
	return string(raw), nil
}

// writeMCPServerResponse 组装并写出服务器响应（失败视为内部错误）。
func writeMCPServerResponse(w http.ResponseWriter, status int, srv *model.MCPServer) {
	resp, err := dto.NewMCPServerResponse(srv)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	httpx.WriteJSON(w, status, resp)
}

// writeMCPMutationError 把 model 层写错误映射为响应：校验类 400 原文、唯一键冲突 409、
// 记录不存在 404，其余走 500 通用文案。
func writeMCPMutationError(w http.ResponseWriter, err error) {
	switch {
	case model.IsValidationError(err):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	case model.IsDuplicated(err):
		httpx.WriteError(w, http.StatusConflict, "mcp server name or prefix already exists")
	case model.IsNotFound(err):
		httpx.WriteError(w, http.StatusNotFound, "mcp server not found")
	default:
		writeInternalError(w, err)
	}
}

// reloadMCPRegistry 让写操作即刻对数据面生效：同步重载注册表并失效工具目录缓存。
func reloadMCPRegistry(ctx context.Context, gw *mcp.Gateway) error {
	if gw == nil {
		return nil
	}
	if err := gw.ReloadRegistry(ctx); err != nil {
		return fmt.Errorf("reload mcp registry after admin write: %w", err)
	}
	gw.InvalidateCatalog()
	return nil
}

// mcpServerCreateAuditChanges 描述新建 MCP 服务器的可配置字段；custom_headers 只记掩码，url 交给脱敏器。
func mcpServerCreateAuditChanges(srv *model.MCPServer) []auditChange {
	return []auditChange{
		{Field: "name", Before: nil, After: srv.Name},
		{Field: "alias", Before: nil, After: srv.Alias},
		{Field: "description", Before: nil, After: srv.Description},
		{Field: "transport", Before: nil, After: srv.Transport},
		{Field: "url", Before: nil, After: srv.URL},
		{Field: "auth_mode", Before: nil, After: srv.AuthMode},
		{Field: "credential_id", Before: nil, After: srv.CredentialID},
		{Field: "custom_headers", Before: nil, After: "***"},
		{Field: "tool_allowlist", Before: nil, After: jsonListAuditValue(srv.ToolAllowlist)},
		{Field: "tool_denylist", Before: nil, After: jsonListAuditValue(srv.ToolDenylist)},
		{Field: "timeout_seconds", Before: nil, After: srv.TimeoutSeconds},
		{Field: "enabled", Before: nil, After: srv.Enabled},
	}
}

// mcpServerUpdateAuditChanges 只记录本次请求实际变更的字段；custom_headers 只记掩码。
func mcpServerUpdateAuditChanges(before, after *model.MCPServer, fields map[string]any) []auditChange {
	changes := make([]auditChange, 0, len(fields))
	add := func(column string, beforeValue, afterValue any) {
		if _, ok := fields[column]; !ok {
			return
		}
		if reflect.DeepEqual(beforeValue, afterValue) {
			return
		}
		changes = append(changes, auditChange{Field: column, Before: beforeValue, After: afterValue})
	}
	add("name", before.Name, after.Name)
	add("alias", before.Alias, after.Alias)
	add("description", before.Description, after.Description)
	add("transport", before.Transport, after.Transport)
	add("url", before.URL, after.URL)
	add("auth_mode", before.AuthMode, after.AuthMode)
	add("credential_id", before.CredentialID, after.CredentialID)
	if _, ok := fields["custom_headers"]; ok && before.CustomHeaders != after.CustomHeaders {
		changes = append(changes, auditChange{Field: "custom_headers", Before: "***", After: "***"})
	}
	add("tool_allowlist", jsonListAuditValue(before.ToolAllowlist), jsonListAuditValue(after.ToolAllowlist))
	add("tool_denylist", jsonListAuditValue(before.ToolDenylist), jsonListAuditValue(after.ToolDenylist))
	add("timeout_seconds", before.TimeoutSeconds, after.TimeoutSeconds)
	add("enabled", before.Enabled, after.Enabled)
	return changes
}
