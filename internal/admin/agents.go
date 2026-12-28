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

// Agent 管理面：登记项 CRUD、卡片发现预览与刷新。
// handler 只做编解码、校验与编排；卡片发现走 agentgw，持久化走 model。

package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"aigate/internal/agentgw"
	"aigate/internal/dto"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// agentDefaultTimeoutSeconds 是卡片发现整请求超时的缺省值（与实体零值补齐一致）。
const agentDefaultTimeoutSeconds = 60

// agentInputError 标记管理员入参问题（400），与内部错误区分。
type agentInputError struct{ msg string }

// Error 实现 error 接口。
func (e *agentInputError) Error() string { return e.msg }

// agentInput 构造一条 400 入参错误。
func agentInput(format string, args ...any) error {
	return &agentInputError{msg: fmt.Sprintf(format, args...)}
}

// writeAgentSettingsError 写过入参/内部错误：入参类 400 原文，其余走 500 通用文案。
func writeAgentSettingsError(w http.ResponseWriter, err error) {
	var inputErr *agentInputError
	if errors.As(err, &inputErr) {
		httpx.WriteError(w, http.StatusBadRequest, inputErr.Error())
		return
	}
	var validationErr *model.ValidationError
	if errors.As(err, &validationErr) {
		httpx.WriteError(w, http.StatusBadRequest, validationErr.Error())
		return
	}
	writeInternalError(w, err)
}

// handleListAgents 实现 `GET /admin/agents`（?enabled=true 可选过滤）。
func handleListAgents(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		enabledOnly, wantDisabled, err := mcpEnabledFilter(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		rows, err := store.ListAgents(r.Context(), enabledOnly)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		out := make([]dto.AgentResponse, 0, len(rows))
		for i := range rows {
			if wantDisabled && rows[i].Enabled {
				continue
			}
			resp, err := dto.NewAgentResponse(&rows[i])
			if err != nil {
				writeInternalError(w, err)
				return
			}
			out = append(out, resp)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"agents": out})
	}
}

// handleCreateAgent 实现 `POST /admin/agents`：先发现卡片，成功才落库。
func handleCreateAgent(store *model.Store, agw *agentgw.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req dto.AgentInput
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		name := ""
		if req.Name != nil {
			name = strings.TrimSpace(*req.Name)
		}
		if err := model.ValidateAgentName(name); err != nil {
			writeMutationError(w, err)
			return
		}
		cardURL, err := normalizeAgentCardURL(req.CardURL)
		if err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		authMode := model.AgentAuthModeNone
		if req.AuthMode != nil {
			authMode = normalizeAgentAuthMode(*req.AuthMode)
		}
		credentialID := uint(0)
		if req.CredentialID != nil {
			credentialID = *req.CredentialID
		}
		timeoutSeconds := agentDefaultTimeoutSeconds
		if req.TimeoutSeconds != nil {
			timeoutSeconds = *req.TimeoutSeconds
		}
		if err := validateAgentTimeout(timeoutSeconds); err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		if err := validateAgentConnection(r.Context(), store, authMode, credentialID); err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		probeStart := time.Now()
		card, err := agentgw.DiscoverCard(r.Context(), store, cardURL, authMode, credentialID,
			time.Duration(timeoutSeconds)*time.Second)
		if err != nil {
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		fetchedAt := time.Now().UTC()
		latencyMS := time.Since(probeStart).Milliseconds()
		agent := &model.Agent{
			Name:                name,
			CardURL:             cardURL,
			CardJSON:            string(card.Card),
			CardFetchedAt:       fetchedAt,
			JSONRPCURL:          card.JSONRPCURL,
			ProtocolVersion:     card.ProtocolVersion,
			AuthMode:            authMode,
			CredentialID:        credentialID,
			TimeoutSeconds:      timeoutSeconds,
			Enabled:             req.Enabled == nil || *req.Enabled,
			LastProbeAt:         &fetchedAt,
			LastProbeOK:         true,
			LastProbeLatencyMS:  latencyMS,
			LastProbeSkillCount: agentgw.CardSkillCount(card.Card),
			LastProbeErrorKind:  "",
		}
		if req.Description != nil {
			agent.Description = *req.Description
		}
		if err := store.CreateAgent(r.Context(), agent); err != nil {
			writeAgentMutationError(w, err)
			return
		}
		setAudit(r, auditActionCreate, auditResourceAgent, agent.ID, agent.Name,
			agentCreateAuditChanges(agent)...)
		if err := reloadAgentRegistry(r.Context(), agw); err != nil {
			writeInternalError(w, err)
			return
		}
		writeAgentResponse(w, http.StatusCreated, agent)
	}
}

// handleGetAgent 实现 `GET /admin/agents/{id}`。
func handleGetAgent(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent id")
			return
		}
		agent, err := store.GetAgent(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "agent")
			return
		}
		writeAgentResponse(w, http.StatusOK, agent)
	}
}

// handleGetAgentSummary 实现 `GET /admin/agents/{id}/summary`：最近一次探测健康缓存、
// 区间调用汇总与当前有效密钥授权；只读，不触发上游探测、不修改缓存。
func handleGetAgentSummary(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent id")
			return
		}
		start, end, err := queryparams.ParseTimeRange(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		row, err := store.GetAgent(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "agent")
			return
		}
		calls, err := store.SummarizeAgentCalls(r.Context(), model.AgentCallSummaryFilter{
			AgentID: id,
			Start:   start,
			End:     end,
		})
		if err != nil {
			writeInternalError(w, err)
			return
		}
		auths, err := store.ListAgentKeyAuthorizations(r.Context(), id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, dto.NewAgentSummaryResponse(row, calls, auths))
	}
}

// handleUpdateAgent 实现 `PUT /admin/agents/{id}`：局部更新；name 不可改；
// 上游相关字段（card_url/auth_mode/credential_id/timeout_seconds）变更时先重拉卡片，失败不落库。
func handleUpdateAgent(store *model.Store, agw *agentgw.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent id")
			return
		}
		var req dto.AgentInput
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		before, err := store.GetAgent(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "agent")
			return
		}
		if req.Name != nil && strings.TrimSpace(*req.Name) != before.Name {
			writeAgentSettingsError(w, agentInput("agent name cannot be changed"))
			return
		}
		cardURL := before.CardURL
		if req.CardURL != nil {
			cardURL, err = normalizeAgentCardURL(req.CardURL)
			if err != nil {
				writeAgentSettingsError(w, err)
				return
			}
		}
		authMode := before.AuthMode
		if req.AuthMode != nil {
			authMode = normalizeAgentAuthMode(*req.AuthMode)
		}
		credentialID := before.CredentialID
		if req.CredentialID != nil {
			credentialID = *req.CredentialID
		}
		timeoutSeconds := before.TimeoutSeconds
		if req.TimeoutSeconds != nil {
			timeoutSeconds = *req.TimeoutSeconds
		}
		if err := validateAgentTimeout(timeoutSeconds); err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		if err := validateAgentConnection(r.Context(), store, authMode, credentialID); err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		fields := make(map[string]any)
		if req.Description != nil {
			fields["description"] = *req.Description
		}
		if req.CardURL != nil {
			fields["card_url"] = cardURL
		}
		if req.AuthMode != nil {
			fields["auth_mode"] = authMode
		}
		if req.CredentialID != nil {
			fields["credential_id"] = credentialID
		}
		if req.TimeoutSeconds != nil {
			fields["timeout_seconds"] = timeoutSeconds
		}
		if req.Enabled != nil {
			fields["enabled"] = *req.Enabled
		}
		upstreamChanged := cardURL != before.CardURL || authMode != before.AuthMode ||
			credentialID != before.CredentialID || timeoutSeconds != before.TimeoutSeconds
		var (
			fetchedAt      time.Time
			probeLatencyMS int64
			probeSkillCnt  int
		)
		if upstreamChanged {
			probeStart := time.Now()
			card, err := agentgw.DiscoverCard(r.Context(), store, cardURL, authMode, credentialID,
				time.Duration(timeoutSeconds)*time.Second)
			if err != nil {
				httpx.WriteError(w, http.StatusBadGateway, err.Error())
				return
			}
			fetchedAt = time.Now().UTC()
			probeLatencyMS = time.Since(probeStart).Milliseconds()
			probeSkillCnt = agentgw.CardSkillCount(card.Card)
			fields["card_json"] = string(card.Card)
			fields["card_fetched_at"] = fetchedAt
			fields["jsonrpc_url"] = card.JSONRPCURL
			fields["protocol_version"] = card.ProtocolVersion
		}
		after, err := store.UpdateAgent(r.Context(), id, fields)
		if err != nil {
			writeAgentMutationError(w, err)
			return
		}
		if upstreamChanged {
			recordAgentProbe(r.Context(), store, id, after, model.AgentProbeStatus{
				ProbedAt:   fetchedAt,
				OK:         true,
				LatencyMS:  probeLatencyMS,
				SkillCount: probeSkillCnt,
				ErrorKind:  "",
			})
		}
		setAudit(r, auditActionUpdate, auditResourceAgent, after.ID, after.Name,
			agentUpdateAuditChanges(before, after)...)
		if err := reloadAgentRegistry(r.Context(), agw); err != nil {
			writeInternalError(w, err)
			return
		}
		writeAgentResponse(w, http.StatusOK, after)
	}
}

// handleDeleteAgent 实现 `DELETE /admin/agents/{id}`；删除与密钥授权清理由 model 在同一事务完成。
func handleDeleteAgent(store *model.Store, agw *agentgw.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent id")
			return
		}
		target, err := store.GetAgent(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "agent")
			return
		}
		if err := store.DeleteAgent(r.Context(), id); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceAgent, target.ID, target.Name)
		if err := reloadAgentRegistry(r.Context(), agw); err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// handleDiscoverAgent 实现 `POST /admin/agents/discover`：保存前探测，不落库。
func handleDiscoverAgent(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req dto.AgentDiscoverRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		name := strings.TrimSpace(req.Name)
		if err := model.ValidateAgentName(name); err != nil {
			writeMutationError(w, err)
			return
		}
		cardURL, err := normalizeAgentCardURL(&req.CardURL)
		if err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		authMode := normalizeAgentAuthMode(req.AuthMode)
		timeoutSeconds := req.TimeoutSeconds
		if timeoutSeconds == 0 {
			timeoutSeconds = agentDefaultTimeoutSeconds
		}
		if err := validateAgentTimeout(timeoutSeconds); err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		if err := validateAgentConnection(r.Context(), store, authMode, req.CredentialID); err != nil {
			writeAgentSettingsError(w, err)
			return
		}
		card, err := agentgw.DiscoverCard(r.Context(), store, cardURL, authMode, req.CredentialID,
			time.Duration(timeoutSeconds)*time.Second)
		if err != nil {
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		publicCard, err := agentgw.RewriteCard(card.Card, agentgw.BaseURL(r), name, "", card.ProtocolVersion)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, dto.AgentDiscoverResponse{
			Card:            card.Card,
			PublicCard:      publicCard,
			JSONRPCURL:      card.JSONRPCURL,
			ProtocolVersion: card.ProtocolVersion,
		})
	}
}

// handleRefreshAgent 实现 `POST /admin/agents/{id}/refresh`：用已存配置重拉卡片，
// 失败保留旧快照并返回 502。
func handleRefreshAgent(store *model.Store, agw *agentgw.Gateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid agent id")
			return
		}
		before, err := store.GetAgent(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "agent")
			return
		}
		probeStart := time.Now()
		card, err := agentgw.DiscoverCard(r.Context(), store, before.CardURL, before.AuthMode,
			before.CredentialID, time.Duration(before.TimeoutSeconds)*time.Second)
		if err != nil {
			if r.Context().Err() == nil {
				recordAgentProbe(r.Context(), store, id, before, model.AgentProbeStatus{
					ProbedAt:   time.Now().UTC(),
					OK:         false,
					LatencyMS:  time.Since(probeStart).Milliseconds(),
					SkillCount: 0,
					ErrorKind:  agentgw.ClassifyCardProbeError(err),
				})
			}
			httpx.WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		fetchedAt := time.Now().UTC()
		latencyMS := time.Since(probeStart).Milliseconds()
		probeSkillCnt := agentgw.CardSkillCount(card.Card)
		after, err := store.UpdateAgent(r.Context(), id, map[string]any{
			"card_json":        string(card.Card),
			"card_fetched_at":  fetchedAt,
			"jsonrpc_url":      card.JSONRPCURL,
			"protocol_version": card.ProtocolVersion,
		})
		if err != nil {
			writeAgentMutationError(w, err)
			return
		}
		recordAgentProbe(r.Context(), store, id, before, model.AgentProbeStatus{
			ProbedAt:   fetchedAt,
			OK:         true,
			LatencyMS:  latencyMS,
			SkillCount: probeSkillCnt,
			ErrorKind:  "",
		})
		setAudit(r, auditActionUpdate, auditResourceAgent, after.ID, after.Name,
			agentUpdateAuditChanges(before, after)...)
		if err := reloadAgentRegistry(r.Context(), agw); err != nil {
			writeInternalError(w, err)
			return
		}
		writeAgentResponse(w, http.StatusOK, after)
	}
}

// normalizeAgentAuthMode 把空串按缺省值 none 处理，其余原样返回由校验判定。
func normalizeAgentAuthMode(mode string) string {
	trimmed := strings.TrimSpace(mode)
	if trimmed == "" {
		return model.AgentAuthModeNone
	}
	return trimmed
}

// normalizeAgentCardURL 去空白并核对 card_url 形态（与 agentgw 的入口校验口径一致）。
func normalizeAgentCardURL(raw *string) (string, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return "", agentInput("card_url is required")
	}
	trimmed := strings.TrimSpace(*raw)
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", agentInput("invalid card_url: %v", err)
	}
	if u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", agentInput("invalid card_url: must be an absolute http or https URL")
	}
	if u.User != nil {
		return "", agentInput("invalid card_url: userinfo is not allowed")
	}
	return trimmed, nil
}

// validateAgentTimeout 校验发现超时的上下界（秒）。
func validateAgentTimeout(seconds int) error {
	if seconds < 1 || seconds > 3600 {
		return agentInput("timeout_seconds must be 1..3600")
	}
	return nil
}

// validateAgentConnection 校验 auth_mode/credential_id 的组合并确认凭据存在。
func validateAgentConnection(ctx context.Context, store *model.Store, authMode string, credID uint) error {
	switch authMode {
	case model.AgentAuthModeNone:
		if credID != 0 {
			return agentInput("credential id must be 0 when auth mode is %q", authMode)
		}
	case model.AgentAuthModeCredential:
		if credID == 0 {
			return agentInput("credential id is required when auth mode is credential")
		}
		exists, err := credentialExists(ctx, store, credID)
		if err != nil {
			return err
		}
		if !exists {
			return agentInput("credential %d not found", credID)
		}
	default:
		return agentInput("auth mode must be %q or %q",
			model.AgentAuthModeNone, model.AgentAuthModeCredential)
	}
	return nil
}

// writeAgentMutationError 把 model 层写错误映射为响应：校验类 400、唯一键冲突 409、
// 不存在 404，其余 500。
func writeAgentMutationError(w http.ResponseWriter, err error) {
	switch {
	case model.IsValidationError(err):
		writeMutationError(w, err)
	case model.IsDuplicated(err):
		httpx.WriteError(w, http.StatusConflict, "agent name already exists")
	case model.IsNotFound(err):
		httpx.WriteError(w, http.StatusNotFound, "agent not found")
	default:
		writeInternalError(w, err)
	}
}

// reloadAgentRegistry 让写操作即刻对数据面生效：同步重载 Agent 注册表。
func reloadAgentRegistry(ctx context.Context, agw *agentgw.Gateway) error {
	if agw == nil {
		return nil
	}
	if err := agw.ReloadRegistry(ctx); err != nil {
		return fmt.Errorf("reload agent registry after admin write: %w", err)
	}
	return nil
}

// recordAgentProbe 以探测前的连接字段快照条件写回最近一次探测健康缓存；
// 条件不满足或写库失败只记日志（含 agent_id），不改变调用方响应与状态码。
func recordAgentProbe(ctx context.Context, store *model.Store, id uint, snapshot *model.Agent, probe model.AgentProbeStatus) {
	if _, err := store.UpdateAgentProbe(ctx, id, snapshot, probe); err != nil {
		slog.Error("agent probe health update failed", "agent_id", id, "error", err)
	}
}

// writeAgentResponse 组装并写出 Agent 响应（组装失败视为内部错误）。
func writeAgentResponse(w http.ResponseWriter, status int, row *model.Agent) {
	resp, err := dto.NewAgentResponse(row)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	httpx.WriteJSON(w, status, resp)
}

// agentCreateAuditChanges 描述新建 Agent 的可配置字段（Before 恒为 nil）。
func agentCreateAuditChanges(agent *model.Agent) []auditChange {
	return []auditChange{
		{Field: "name", Before: nil, After: agent.Name},
		{Field: "description", Before: nil, After: agent.Description},
		{Field: "card_url", Before: nil, After: agent.CardURL},
		{Field: "auth_mode", Before: nil, After: agent.AuthMode},
		{Field: "credential_id", Before: nil, After: agent.CredentialID},
		{Field: "timeout_seconds", Before: nil, After: agent.TimeoutSeconds},
		{Field: "enabled", Before: nil, After: agent.Enabled},
	}
}

// agentUpdateAuditChanges 只记录实际变化的字段（含刷新卡片带来的接口与版本变化）。
func agentUpdateAuditChanges(before, after *model.Agent) []auditChange {
	changes := make([]auditChange, 0, 9)
	add := func(field string, beforeValue, afterValue any) {
		if reflect.DeepEqual(beforeValue, afterValue) {
			return
		}
		changes = append(changes, auditChange{Field: field, Before: beforeValue, After: afterValue})
	}
	add("name", before.Name, after.Name)
	add("description", before.Description, after.Description)
	add("card_url", before.CardURL, after.CardURL)
	add("auth_mode", before.AuthMode, after.AuthMode)
	add("credential_id", before.CredentialID, after.CredentialID)
	add("timeout_seconds", before.TimeoutSeconds, after.TimeoutSeconds)
	add("enabled", before.Enabled, after.Enabled)
	add("jsonrpc_url", before.JSONRPCURL, after.JSONRPCURL)
	add("protocol_version", before.ProtocolVersion, after.ProtocolVersion)
	return changes
}
