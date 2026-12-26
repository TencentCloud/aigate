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

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// projectResponse 是项目的对外表示：项目复用 users 表，但不暴露 token/前缀/角色/类型。
type projectResponse struct {
	ID                  uint   `json:"id"`
	Name                string `json:"name"`
	GroupID             uint   `json:"group_id"`
	Enabled             bool   `json:"enabled"`
	TokenQuotaRules     string `json:"token_quota_rules"`
	RPMLimit            int    `json:"rpm_limit"`
	TPMLimit            int    `json:"tpm_limit"`
	MaxParallelRequests int    `json:"max_parallel_requests"`
	AllowedModelIDs     []uint `json:"allowed_model_ids"`
	// CostSpikeMultiplier / CostSpikeMinAmount 成本突增阈值覆盖；null = 继承全局设置。
	CostSpikeMultiplier *float64  `json:"cost_spike_multiplier"`
	CostSpikeMinAmount  *int64    `json:"cost_spike_min_amount"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type projectCreateRequest struct {
	Name                string  `json:"name"`
	GroupID             uint    `json:"group_id"`
	Enabled             *bool   `json:"enabled"`
	TokenQuotaRules     *string `json:"token_quota_rules"`
	RPMLimit            int     `json:"rpm_limit"`
	TPMLimit            int     `json:"tpm_limit"`
	MaxParallelRequests int     `json:"max_parallel_requests"`
	AllowedModelIDs     []uint  `json:"allowed_model_ids"`
}

// projectUpdateRequest 是项目的局部更新请求：指针字段用于区分「未传」与「零值」。
type projectUpdateRequest struct {
	Name                *string         `json:"name"`
	GroupID             *uint           `json:"group_id"`
	Enabled             *bool           `json:"enabled"`
	TokenQuotaRules     *string         `json:"token_quota_rules"`
	RPMLimit            *int            `json:"rpm_limit"`
	TPMLimit            *int            `json:"tpm_limit"`
	MaxParallelRequests *int            `json:"max_parallel_requests"`
	AllowedModelIDs     *[]uint         `json:"allowed_model_ids"`
	CostSpikeMultiplier json.RawMessage `json:"cost_spike_multiplier"`
	CostSpikeMinAmount  json.RawMessage `json:"cost_spike_min_amount"`
}

func handleCreateProject(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		var req projectCreateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			httpx.WriteError(w, http.StatusBadRequest, "name is required")
			return
		}
		if req.RPMLimit < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "rpm_limit must not be negative")
			return
		}
		if req.TPMLimit < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "tpm_limit must not be negative")
			return
		}
		if req.MaxParallelRequests < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "max_parallel_requests must not be negative")
			return
		}
		rules := ""
		if req.TokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeOptionalRules(*req.TokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			rules = normalized
		}
		allowedModelIDs, err := normalizeAllowedModelIDs(r.Context(), store, req.AllowedModelIDs)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		// 受限角色必须把项目建在授权子树内；系统管理员保持可 group_id=0 的旧行为。
		if !scope.all {
			if req.GroupID == 0 {
				httpx.WriteError(w, http.StatusBadRequest, "group_id is required")
				return
			}
			if !scope.allowsGroup(req.GroupID) {
				httpx.WriteError(w, http.StatusForbidden, "group must be within your scope")
				return
			}
		}

		u := &model.User{
			Username:            name,
			Type:                model.UserTypeProject,
			Role:                model.RoleUser,
			GroupID:             req.GroupID,
			TokenQuotaRules:     rules,
			RPMLimit:            req.RPMLimit,
			TPMLimit:            req.TPMLimit,
			MaxParallelRequests: req.MaxParallelRequests,
			AllowedModelIDs:     allowedModelIDs,
			Enabled:             true,
		}
		if req.Enabled != nil {
			u.Enabled = *req.Enabled
		}
		if err := store.CreateUser(r.Context(), u); err != nil {
			writeInternalError(w, err)
			return
		}
		// enabled 带 default 标签，零值在 INSERT 时会被 GORM 跳过，显式 false 需补一次更新。
		if req.Enabled != nil && !*req.Enabled {
			updated, err := store.UpdateUser(r.Context(), u.ID, map[string]any{"enabled": false})
			if err != nil {
				writeInternalError(w, err)
				return
			}
			u = updated
		}
		setAudit(r, auditActionCreate, auditResourceProject, u.ID, u.Username, userCreateAuditChanges(u)...)
		httpx.WriteJSON(w, http.StatusCreated, toProjectResponse(u, nil))
	}
}

func handleListProjects(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		projects, err := store.ListUsersByType(r.Context(), model.UserTypeProject)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		overrides, err := store.ListFinOpsAlertOverrides(r.Context(), model.FinOpsScopeProject)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		out := make([]projectResponse, 0, len(projects))
		for i := range projects {
			if !scopeAllowsProject(scope, &projects[i]) {
				continue
			}
			out = append(out, toProjectResponse(&projects[i], overrideFor(overrides, projects[i].ID)))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"projects": out})
	}
}

func handleUpdateProject(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid project id")
			return
		}
		var req projectUpdateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		patch, err := parseFinOpsOverridePatch(req.CostSpikeMultiplier, req.CostSpikeMinAmount)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		overrideUpdate := hasFinOpsOverrideFields(req.CostSpikeMultiplier, req.CostSpikeMinAmount)
		fields := make(map[string]any)
		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" {
				httpx.WriteError(w, http.StatusBadRequest, "name is required")
				return
			}
			fields["username"] = name
		}
		if req.GroupID != nil {
			fields["group_id"] = *req.GroupID
		}
		if req.Enabled != nil {
			fields["enabled"] = *req.Enabled
		}
		if req.TokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeOptionalRules(*req.TokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["token_quota_rules"] = normalized
		}
		if req.RPMLimit != nil {
			if *req.RPMLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "rpm_limit must not be negative")
				return
			}
			fields["rpm_limit"] = *req.RPMLimit
		}
		if req.TPMLimit != nil {
			if *req.TPMLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "tpm_limit must not be negative")
				return
			}
			fields["tpm_limit"] = *req.TPMLimit
		}
		if req.MaxParallelRequests != nil {
			if *req.MaxParallelRequests < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "max_parallel_requests must not be negative")
				return
			}
			fields["max_parallel_requests"] = *req.MaxParallelRequests
		}
		if req.AllowedModelIDs != nil {
			ids, err := normalizeAllowedModelIDs(r.Context(), store, *req.AllowedModelIDs)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["allowed_model_ids"] = ids
		}

		before, err := store.GetUserByID(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "project")
			return
		}
		if before.Type != model.UserTypeProject {
			httpx.WriteError(w, http.StatusNotFound, "project not found")
			return
		}
		if !scopeAllowsProject(scope, before) {
			httpx.WriteError(w, http.StatusNotFound, "project not found")
			return
		}
		if !scope.all && overrideUpdate {
			httpx.WriteError(w, http.StatusForbidden, "only admin can update cost alert overrides")
			return
		}
		if !scope.all && req.GroupID != nil && (*req.GroupID == 0 || !scope.allowsGroup(*req.GroupID)) {
			httpx.WriteError(w, http.StatusForbidden, "group must be within your scope")
			return
		}
		// 基础字段与覆盖补丁在同一事务内提交：任一步失败整体回滚，审计与响应只在提交成功后产生。
		var u *model.User
		var beforeOV *model.FinOpsAlertOverride
		err = store.WithTx(r.Context(), func(tx *model.Store) error {
			if overrideUpdate {
				ov, err := tx.GetFinOpsAlertOverride(r.Context(), model.FinOpsScopeProject, id)
				if err != nil {
					return err
				}
				beforeOV = ov
			}
			updated, err := tx.UpdateUser(r.Context(), id, fields)
			if err != nil {
				return err
			}
			u = updated
			if overrideUpdate {
				return tx.PatchFinOpsAlertOverride(r.Context(), model.FinOpsScopeProject, id,
					patch.SetMultiplier, patch.Multiplier, patch.SetMinAmount, patch.MinAmount)
			}
			return nil
		})
		if err != nil {
			writeLookupError(w, err, "project")
			return
		}
		afterOV, err := store.GetFinOpsAlertOverride(r.Context(), model.FinOpsScopeProject, id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		changes := userUpdateAuditChanges(before, u)
		if overrideUpdate {
			changes = append(changes, finopsOverrideAuditChanges(
				overrideMultiplier(beforeOV), overrideMinAmount(beforeOV),
				overrideMultiplier(afterOV), overrideMinAmount(afterOV))...)
		}
		setAudit(r, auditActionUpdate, auditResourceProject, u.ID, u.Username, changes...)
		httpx.WriteJSON(w, http.StatusOK, toProjectResponse(u, afterOV))
	}
}

func handleDeleteProject(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid project id")
			return
		}
		target, err := store.GetUserByID(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "project")
			return
		}
		if target.Type != model.UserTypeProject {
			httpx.WriteError(w, http.StatusNotFound, "project not found")
			return
		}
		if !scopeAllowsProject(scope, target) {
			httpx.WriteError(w, http.StatusNotFound, "project not found")
			return
		}
		if err := store.DeleteUser(r.Context(), id); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceProject, target.ID, target.Username)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// toProjectResponse 将用户行转为项目对外表示（Name 映射 users.username）。
func toProjectResponse(u *model.User, override *model.FinOpsAlertOverride) projectResponse {
	return projectResponse{
		ID:                  u.ID,
		Name:                u.Username,
		GroupID:             u.GroupID,
		Enabled:             u.Enabled,
		TokenQuotaRules:     u.TokenQuotaRules,
		RPMLimit:            u.RPMLimit,
		TPMLimit:            u.TPMLimit,
		MaxParallelRequests: u.MaxParallelRequests,
		AllowedModelIDs:     allowedModelIDsResponse(u.AllowedModelIDs),
		CostSpikeMultiplier: overrideMultiplier(override),
		CostSpikeMinAmount:  overrideMinAmount(override),
		CreatedAt:           u.CreatedAt,
		UpdatedAt:           u.UpdatedAt,
	}
}
