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

package admin

// 本文件实现 Agent 上下文策略管理面 API：策略 CRUD。
// handler 只做协议编解码与参数校验，持久化走 model.AgentContextPolicy 相关方法，
// 写操作落库成功后同步 Reload 引擎快照（引擎为 nil 时跳过）。

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"aigate/internal/agentcontext"
	"aigate/internal/dto"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// handleListAgentContextPolicies 实现 `GET /admin/agent-context/policies`。
func handleListAgentContextPolicies(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := store.ListAgentContextPolicies(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		items := make([]dto.AgentContextPolicyResponse, 0, len(rows))
		for i := range rows {
			items = append(items, dto.NewAgentContextPolicyResponse(&rows[i]))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// handleCreateAgentContextPolicy 实现 `POST /admin/agent-context/policies`。
func handleCreateAgentContextPolicy(store *model.Store, eng *agentcontext.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req dto.AgentContextPolicyInput
		if err := decodeGuardrailWrite(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		agent := ""
		if req.Agent != nil {
			agent = *req.Agent
		}
		if err := agentcontext.ValidateAgentID(agent); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		normalized, err := normalizeAgentContextConfig(req.Config)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		row := &model.AgentContextPolicy{Agent: agent, Enabled: req.Enabled == nil || *req.Enabled, Config: normalized}
		if err := store.CreateAgentContextPolicy(r.Context(), row); err != nil {
			if model.IsDuplicated(err) {
				httpx.WriteError(w, http.StatusBadRequest, "agent context policy already exists for this agent")
				return
			}
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionCreate, auditResourceAgentContextPolicy, row.ID, agentContextResourceName(row),
			agentContextAuditChanges(nil, row)...)
		if !reloadAgentContext(w, r, eng) {
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, dto.NewAgentContextPolicyResponse(row))
	}
}

// handleGetAgentContextPolicy 实现 `GET /admin/agent-context/policies/{id}`。
func handleGetAgentContextPolicy(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent context policy id")
			return
		}
		row, err := store.GetAgentContextPolicy(r.Context(), id)
		if err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusNotFound, "agent context policy not found")
				return
			}
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, dto.NewAgentContextPolicyResponse(row))
	}
}

// handleUpdateAgentContextPolicy 实现 `PUT /admin/agent-context/policies/{id}`：局部更新，省略字段保持不变。
func handleUpdateAgentContextPolicy(store *model.Store, eng *agentcontext.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent context policy id")
			return
		}
		current, err := store.GetAgentContextPolicy(r.Context(), id)
		if err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusNotFound, "agent context policy not found")
				return
			}
			writeInternalError(w, err)
			return
		}
		var req dto.AgentContextPolicyInput
		if err := decodeGuardrailWrite(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		fields := make(map[string]any)
		if req.Agent != nil {
			if err := agentcontext.ValidateAgentID(*req.Agent); err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["agent"] = *req.Agent
		}
		if req.Enabled != nil {
			fields["enabled"] = *req.Enabled
		}
		if len(req.Config) > 0 {
			normalized, err := normalizeAgentContextConfig(req.Config)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["config"] = normalized
		}
		row, err := store.UpdateAgentContextPolicy(r.Context(), id, fields)
		if err != nil {
			if model.IsDuplicated(err) {
				httpx.WriteError(w, http.StatusBadRequest, "agent context policy already exists for this agent")
				return
			}
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceAgentContextPolicy, id, agentContextResourceName(row),
			agentContextAuditChanges(current, row)...)
		if !reloadAgentContext(w, r, eng) {
			return
		}
		httpx.WriteJSON(w, http.StatusOK, dto.NewAgentContextPolicyResponse(row))
	}
}

// handleDeleteAgentContextPolicy 实现 `DELETE /admin/agent-context/policies/{id}`。
func handleDeleteAgentContextPolicy(store *model.Store, eng *agentcontext.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent context policy id")
			return
		}
		current, err := store.GetAgentContextPolicy(r.Context(), id)
		if err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusNotFound, "agent context policy not found")
				return
			}
			writeInternalError(w, err)
			return
		}
		if err := store.DeleteAgentContextPolicy(r.Context(), id); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceAgentContextPolicy, id, agentContextResourceName(current))
		if !reloadAgentContext(w, r, eng) {
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// normalizeAgentContextConfig 用 ParseConfig 严格校验并回写规范化后的配置 JSON。
func normalizeAgentContextConfig(raw json.RawMessage) (string, error) {
	cfg, err := agentcontext.ParseConfig(string(raw))
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// reloadAgentContext 在写成功后同步刷新快照；失败时记录日志并写出 500 错误。
func reloadAgentContext(w http.ResponseWriter, r *http.Request, eng *agentcontext.Engine) bool {
	if eng == nil {
		return true
	}
	if err := eng.Reload(r.Context()); err != nil {
		slog.Error("agent context snapshot reload failed after admin write", "error", err)
		httpx.WriteError(w, http.StatusInternalServerError,
			"agent context policy saved, but this instance failed to reload: "+err.Error())
		return false
	}
	return true
}

// agentContextResourceName 返回审计记录使用的资源名；全局策略用 "global" 标识。
func agentContextResourceName(row *model.AgentContextPolicy) string {
	if row.Agent == "" {
		return "global"
	}
	return row.Agent
}

// agentContextAuditChanges 返回策略行的字段级审计差异；before 为 nil 表示新建。
func agentContextAuditChanges(before, after *model.AgentContextPolicy) []auditChange {
	if after == nil {
		return nil
	}
	if before == nil {
		return []auditChange{
			{Field: "agent", After: after.Agent},
			{Field: "enabled", After: after.Enabled},
			{Field: "config", After: after.Config},
		}
	}
	changes := make([]auditChange, 0, 3)
	if before.Agent != after.Agent {
		changes = append(changes, auditChange{Field: "agent", Before: before.Agent, After: after.Agent})
	}
	if before.Enabled != after.Enabled {
		changes = append(changes, auditChange{Field: "enabled", Before: before.Enabled, After: after.Enabled})
	}
	if before.Config != after.Config {
		changes = append(changes, auditChange{Field: "config", Before: before.Config, After: after.Config})
	}
	return changes
}
