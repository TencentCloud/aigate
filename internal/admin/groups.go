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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// groupResponse 是分组的对外表示。
// TokenQuotaRules 语义：空串 = 未配置（回退全局默认）；"[]" = 显式不限；其余为规范化后的规则 JSON。
type groupResponse struct {
	ID              uint   `json:"id"`
	Name            string `json:"name"`
	ParentGroupID   uint   `json:"parent_group_id"`
	TokenQuotaRules string `json:"token_quota_rules"`
	// GlobalTokenQuotaRules 组共享预算规则（按该组及其后代子树用量计量）：空串/非法 JSON = 未配置；"[]" = 显式不限。
	GlobalTokenQuotaRules string `json:"global_token_quota_rules"`
	// RPMLimit / TPMLimit / MaxParallelRequests 成员默认限流与并发上限，沿活跃祖先链取非零最小值继承；0 = 不限。
	RPMLimit               int    `json:"rpm_limit"`
	TPMLimit               int    `json:"tpm_limit"`
	MaxParallelRequests    int    `json:"max_parallel_requests"`
	AllowedModelIDs        []uint `json:"allowed_model_ids"`
	AllowedModelIDsCap     []uint `json:"allowed_model_ids_cap"`
	MemberTokenQuotaCap    string `json:"member_token_quota_cap"`
	SharedTokenQuotaCap    string `json:"shared_token_quota_cap"`
	RPMLimitCap            int    `json:"rpm_limit_cap"`
	TPMLimitCap            int    `json:"tpm_limit_cap"`
	MaxParallelRequestsCap int    `json:"max_parallel_requests_cap"`
	// CostSpikeMultiplier / CostSpikeMinAmount 成本突增阈值覆盖；null = 继承全局设置。
	CostSpikeMultiplier *float64  `json:"cost_spike_multiplier"`
	CostSpikeMinAmount  *int64    `json:"cost_spike_min_amount"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// groupCreateRequest 是创建请求；token_quota_rules 省略或空串表示未配置。
type groupCreateRequest struct {
	Name                   string  `json:"name"`
	ParentGroupID          uint    `json:"parent_group_id"`
	TokenQuotaRules        *string `json:"token_quota_rules"`
	GlobalTokenQuotaRules  *string `json:"global_token_quota_rules"`
	RPMLimit               int     `json:"rpm_limit"`
	TPMLimit               int     `json:"tpm_limit"`
	MaxParallelRequests    int     `json:"max_parallel_requests"`
	AllowedModelIDs        []uint  `json:"allowed_model_ids"`
	AllowedModelIDsCap     []uint  `json:"allowed_model_ids_cap"`
	MemberTokenQuotaCap    *string `json:"member_token_quota_cap"`
	SharedTokenQuotaCap    *string `json:"shared_token_quota_cap"`
	RPMLimitCap            int     `json:"rpm_limit_cap"`
	TPMLimitCap            int     `json:"tpm_limit_cap"`
	MaxParallelRequestsCap int     `json:"max_parallel_requests_cap"`
}

// groupUpdateRequest 是局部更新请求：指针字段用于区分「未传」与「零值」。
type groupUpdateRequest struct {
	Name                   *string         `json:"name"`
	ParentGroupID          *uint           `json:"parent_group_id"`
	TokenQuotaRules        *string         `json:"token_quota_rules"`
	GlobalTokenQuotaRules  *string         `json:"global_token_quota_rules"`
	RPMLimit               *int            `json:"rpm_limit"`
	TPMLimit               *int            `json:"tpm_limit"`
	MaxParallelRequests    *int            `json:"max_parallel_requests"`
	AllowedModelIDs        *[]uint         `json:"allowed_model_ids"`
	AllowedModelIDsCap     *[]uint         `json:"allowed_model_ids_cap"`
	MemberTokenQuotaCap    *string         `json:"member_token_quota_cap"`
	SharedTokenQuotaCap    *string         `json:"shared_token_quota_cap"`
	RPMLimitCap            *int            `json:"rpm_limit_cap"`
	TPMLimitCap            *int            `json:"tpm_limit_cap"`
	MaxParallelRequestsCap *int            `json:"max_parallel_requests_cap"`
	CostSpikeMultiplier    json.RawMessage `json:"cost_spike_multiplier"`
	CostSpikeMinAmount     json.RawMessage `json:"cost_spike_min_amount"`
}

func handleCreateGroup(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req groupCreateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		rules := ""
		if req.TokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeGroupRules(*req.TokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			rules = normalized
		}
		globalRules := ""
		if req.GlobalTokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeGroupRules(*req.GlobalTokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			globalRules = normalized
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
		if req.RPMLimitCap < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "rpm_limit_cap must not be negative")
			return
		}
		if req.TPMLimitCap < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "tpm_limit_cap must not be negative")
			return
		}
		if req.MaxParallelRequestsCap < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "max_parallel_requests_cap must not be negative")
			return
		}
		allowedModelIDs, err := normalizeAllowedModelIDs(r.Context(), store, req.AllowedModelIDs)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		allowedModelIDsCap, err := normalizeAllowedModelIDs(r.Context(), store, req.AllowedModelIDsCap)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		memberCap := ""
		if req.MemberTokenQuotaCap != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeCapRules("member_token_quota_cap", *req.MemberTokenQuotaCap, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			memberCap = normalized
		}
		sharedCap := ""
		if req.SharedTokenQuotaCap != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeCapRules("shared_token_quota_cap", *req.SharedTokenQuotaCap, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			sharedCap = normalized
		}
		g := &model.Group{
			Name:                   req.Name,
			ParentGroupID:          req.ParentGroupID,
			TokenQuotaRules:        rules,
			GlobalTokenQuotaRules:  globalRules,
			RPMLimit:               req.RPMLimit,
			TPMLimit:               req.TPMLimit,
			MaxParallelRequests:    req.MaxParallelRequests,
			AllowedModelIDs:        allowedModelIDs,
			AllowedModelIDsCap:     allowedModelIDsCap,
			MemberTokenQuotaCap:    memberCap,
			SharedTokenQuotaCap:    sharedCap,
			RPMLimitCap:            req.RPMLimitCap,
			TPMLimitCap:            req.TPMLimitCap,
			MaxParallelRequestsCap: req.MaxParallelRequestsCap,
		}
		if err := store.CreateGroup(r.Context(), g); err != nil {
			writeGroupMutationError(w, err)
			return
		}
		setAudit(r, auditActionCreate, auditResourceUserGroup, g.ID, g.Name,
			auditChange{Field: "name", Before: nil, After: g.Name},
			auditChange{Field: "parent_group_id", Before: nil, After: g.ParentGroupID},
			auditChange{Field: "token_quota_rules", Before: nil, After: g.TokenQuotaRules},
			auditChange{Field: "global_token_quota_rules", Before: nil, After: g.GlobalTokenQuotaRules},
			auditChange{Field: "rpm_limit", Before: nil, After: g.RPMLimit},
			auditChange{Field: "tpm_limit", Before: nil, After: g.TPMLimit},
			auditChange{Field: "max_parallel_requests", Before: nil, After: g.MaxParallelRequests},
			auditChange{Field: "allowed_model_ids", Before: nil, After: allowedModelIDs},
			auditChange{Field: "allowed_model_ids_cap", Before: nil, After: allowedModelIDsCap},
			auditChange{Field: "member_token_quota_cap", Before: nil, After: g.MemberTokenQuotaCap},
			auditChange{Field: "shared_token_quota_cap", Before: nil, After: g.SharedTokenQuotaCap},
			auditChange{Field: "rpm_limit_cap", Before: nil, After: g.RPMLimitCap},
			auditChange{Field: "tpm_limit_cap", Before: nil, After: g.TPMLimitCap},
			auditChange{Field: "max_parallel_requests_cap", Before: nil, After: g.MaxParallelRequestsCap},
		)
		httpx.WriteJSON(w, http.StatusCreated, toGroupResponse(g, nil))
	}
}

func handleListGroups(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		groups, err := store.ListGroups(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		overrides, err := store.ListFinOpsAlertOverrides(r.Context(), model.FinOpsScopeGroup)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		out := make([]groupResponse, 0, len(groups))
		for i := range groups {
			if !scope.allowsGroup(groups[i].ID) {
				continue
			}
			out = append(out, toGroupResponse(&groups[i], overrideFor(overrides, groups[i].ID)))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"user_groups": out})
	}
}

func handleGetGroup(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid group id")
			return
		}
		g, err := store.GetGroup(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "group")
			return
		}
		if !scope.allowsGroup(g.ID) {
			httpx.WriteError(w, http.StatusNotFound, "group not found")
			return
		}
		ov, err := store.GetFinOpsAlertOverride(r.Context(), model.FinOpsScopeGroup, g.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, toGroupResponse(g, ov))
	}
}

func handleUpdateGroup(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid group id")
			return
		}
		before, err := store.GetGroup(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "group")
			return
		}
		if !scope.allowsGroup(before.ID) {
			httpx.WriteError(w, http.StatusNotFound, "group not found")
			return
		}
		var req groupUpdateRequest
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
		if !scope.all && overrideUpdate {
			httpx.WriteError(w, http.StatusForbidden, "only admin can update cost alert overrides")
			return
		}
		if !scope.all && hasGroupCapsUpdate(&req) {
			httpx.WriteError(w, http.StatusForbidden, "only admin can update parent_group_id or quota and rate caps")
			return
		}
		fields := make(map[string]any)
		if req.Name != nil {
			fields["name"] = *req.Name
		}
		if req.ParentGroupID != nil {
			fields["parent_group_id"] = *req.ParentGroupID
		}
		if req.TokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeGroupRules(*req.TokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["token_quota_rules"] = normalized
		}
		if req.GlobalTokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeGroupRules(*req.GlobalTokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["global_token_quota_rules"] = normalized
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
		if req.AllowedModelIDsCap != nil {
			ids, err := normalizeAllowedModelIDs(r.Context(), store, *req.AllowedModelIDsCap)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["allowed_model_ids_cap"] = ids
		}
		if req.MemberTokenQuotaCap != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeCapRules("member_token_quota_cap", *req.MemberTokenQuotaCap, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["member_token_quota_cap"] = normalized
		}
		if req.SharedTokenQuotaCap != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeCapRules("shared_token_quota_cap", *req.SharedTokenQuotaCap, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["shared_token_quota_cap"] = normalized
		}
		if req.RPMLimitCap != nil {
			if *req.RPMLimitCap < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "rpm_limit_cap must not be negative")
				return
			}
			fields["rpm_limit_cap"] = *req.RPMLimitCap
		}
		if req.TPMLimitCap != nil {
			if *req.TPMLimitCap < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "tpm_limit_cap must not be negative")
				return
			}
			fields["tpm_limit_cap"] = *req.TPMLimitCap
		}
		if req.MaxParallelRequestsCap != nil {
			if *req.MaxParallelRequestsCap < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "max_parallel_requests_cap must not be negative")
				return
			}
			fields["max_parallel_requests_cap"] = *req.MaxParallelRequestsCap
		}
		// 基础字段与覆盖补丁在同一事务内提交：任一步失败整体回滚，审计与响应只在提交成功后产生。
		var g *model.Group
		var beforeOV *model.FinOpsAlertOverride
		err = store.WithTx(r.Context(), func(tx *model.Store) error {
			if overrideUpdate {
				ov, err := tx.GetFinOpsAlertOverride(r.Context(), model.FinOpsScopeGroup, id)
				if err != nil {
					return err
				}
				beforeOV = ov
			}
			updated, err := tx.UpdateGroup(r.Context(), id, fields)
			if err != nil {
				return err
			}
			g = updated
			if overrideUpdate {
				return tx.PatchFinOpsAlertOverride(r.Context(), model.FinOpsScopeGroup, id,
					patch.SetMultiplier, patch.Multiplier, patch.SetMinAmount, patch.MinAmount)
			}
			return nil
		})
		if err != nil {
			if isGroupWriteError(err) {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
			} else {
				writeLookupError(w, err, "group")
			}
			return
		}
		afterOV, err := store.GetFinOpsAlertOverride(r.Context(), model.FinOpsScopeGroup, id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		changes := groupAuditChanges(before, g, fields)
		if overrideUpdate {
			changes = append(changes, finopsOverrideAuditChanges(
				overrideMultiplier(beforeOV), overrideMinAmount(beforeOV),
				overrideMultiplier(afterOV), overrideMinAmount(afterOV))...)
		}
		setAudit(r, auditActionUpdate, auditResourceUserGroup, g.ID, g.Name, changes...)
		httpx.WriteJSON(w, http.StatusOK, toGroupResponse(g, afterOV))
	}
}

// handleDeleteGroup 删除分组本身；不级联用户/密钥（引用该组的 user.group_id 保留为悬空值，
// 读侧按「组不存在」回退全局默认规则）。
func handleDeleteGroup(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid group id")
			return
		}
		target, err := store.GetGroup(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "group")
			return
		}
		if err := store.DeleteGroup(r.Context(), id); err != nil {
			writeGroupMutationError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceUserGroup, target.ID, target.Name)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// requestScope 取出 scopedHandler 注入的部门作用域；缺失时按无权限处理（防御性分支）。
func requestScope(w http.ResponseWriter, r *http.Request) (adminScope, bool) {
	scope, ok := scopeFromRequest(r)
	if !ok {
		httpx.WriteError(w, http.StatusForbidden, "insufficient role")
		return adminScope{}, false
	}
	return scope, true
}

// hasGroupCapsUpdate 报告更新请求是否包含仅系统管理员可改的父分组或上限字段。
func hasGroupCapsUpdate(req *groupUpdateRequest) bool {
	return req.ParentGroupID != nil ||
		req.AllowedModelIDsCap != nil ||
		req.MemberTokenQuotaCap != nil ||
		req.SharedTokenQuotaCap != nil ||
		req.RPMLimitCap != nil ||
		req.TPMLimitCap != nil ||
		req.MaxParallelRequestsCap != nil
}

// normalizeAllowedModelIDs 校验允许模型 ID 列表：正 ID 必须为现存下游模型，
// 去重后按升序返回（0 无通配语义，直接拒绝）。
func normalizeAllowedModelIDs(
	ctx context.Context,
	store *model.Store,
	ids []uint,
) (model.ModelIDList, error) {
	for _, id := range ids {
		if id == 0 {
			return nil, errors.New("model id must be positive")
		}
	}
	if err := store.ValidateDownstreamModelIDs(ctx, ids); err != nil {
		return nil, err
	}
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return model.ModelIDList(out), nil
}

// normalizeCapRules 规范化上限规则文本：空白 = 未配置；其余须为合法规则 JSON 数组。
func normalizeCapRules(name, raw, unit string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	return normalizeRulesJSON(name, raw, unit)
}

// allowedModelIDsResponse 将模型 ID 列表转为响应切片（空列表输出 [] 而非 null）。
func allowedModelIDsResponse(ids model.ModelIDList) []uint {
	if len(ids) == 0 {
		return []uint{}
	}
	return []uint(ids)
}

// toGroupResponse 将分组实体转为对外表示。
func toGroupResponse(g *model.Group, override *model.FinOpsAlertOverride) groupResponse {
	return groupResponse{
		ID:                     g.ID,
		Name:                   g.Name,
		ParentGroupID:          g.ParentGroupID,
		TokenQuotaRules:        g.TokenQuotaRules,
		GlobalTokenQuotaRules:  g.GlobalTokenQuotaRules,
		RPMLimit:               g.RPMLimit,
		TPMLimit:               g.TPMLimit,
		MaxParallelRequests:    g.MaxParallelRequests,
		AllowedModelIDs:        allowedModelIDsResponse(g.AllowedModelIDs),
		AllowedModelIDsCap:     allowedModelIDsResponse(g.AllowedModelIDsCap),
		MemberTokenQuotaCap:    g.MemberTokenQuotaCap,
		SharedTokenQuotaCap:    g.SharedTokenQuotaCap,
		RPMLimitCap:            g.RPMLimitCap,
		TPMLimitCap:            g.TPMLimitCap,
		MaxParallelRequestsCap: g.MaxParallelRequestsCap,
		CostSpikeMultiplier:    overrideMultiplier(override),
		CostSpikeMinAmount:     overrideMinAmount(override),
		CreatedAt:              g.CreatedAt,
		UpdatedAt:              g.UpdatedAt,
	}
}

// isGroupWriteError 判断是否为分组树写校验的哨兵错误（映射 400 + 英文原文）。
func isGroupWriteError(err error) bool {
	return errors.Is(err, model.ErrGroupParentNotFound) ||
		errors.Is(err, model.ErrGroupParentSelf) ||
		errors.Is(err, model.ErrGroupParentDescendant) ||
		errors.Is(err, model.ErrGroupHasChildren)
}

// writeGroupMutationError 把分组写操作错误映射为响应：树校验哨兵 → 400 原文；其余 → 500 通用错误。
func writeGroupMutationError(w http.ResponseWriter, err error) {
	if isGroupWriteError(err) {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeInternalError(w, err)
}

// normalizeGroupRules 规范化分组策略文本：
//   - 空串（或仅空白）= 未配置，原样返回空串（读侧回退全局默认）；
//   - 其余非空值必须是合法 JSON 数组，并经配额规则校验与规范化后返回（单位须与全局预算单位一致）。
func normalizeGroupRules(raw, unit string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	return normalizeRulesJSON("token_quota_rules", raw, unit)
}

// groupAuditChanges 只记录本次请求实际传入（且规范化后）的字段；未传入的字段不在此处比较。
func groupAuditChanges(before, after *model.Group, fields map[string]any) []auditChange {
	changes := make([]auditChange, 0, len(fields))
	if _, ok := fields["name"]; ok && before.Name != after.Name {
		changes = append(changes, auditChange{Field: "name", Before: before.Name, After: after.Name})
	}
	if _, ok := fields["parent_group_id"]; ok && before.ParentGroupID != after.ParentGroupID {
		changes = append(changes, auditChange{
			Field:  "parent_group_id",
			Before: before.ParentGroupID,
			After:  after.ParentGroupID,
		})
	}
	if _, ok := fields["token_quota_rules"]; ok && before.TokenQuotaRules != after.TokenQuotaRules {
		changes = append(changes, auditChange{
			Field: "token_quota_rules", Before: before.TokenQuotaRules, After: after.TokenQuotaRules,
		})
	}
	if _, ok := fields["global_token_quota_rules"]; ok &&
		before.GlobalTokenQuotaRules != after.GlobalTokenQuotaRules {
		changes = append(changes, auditChange{
			Field:  "global_token_quota_rules",
			Before: before.GlobalTokenQuotaRules,
			After:  after.GlobalTokenQuotaRules,
		})
	}
	if _, ok := fields["rpm_limit"]; ok && before.RPMLimit != after.RPMLimit {
		changes = append(changes, auditChange{Field: "rpm_limit", Before: before.RPMLimit, After: after.RPMLimit})
	}
	if _, ok := fields["tpm_limit"]; ok && before.TPMLimit != after.TPMLimit {
		changes = append(changes, auditChange{Field: "tpm_limit", Before: before.TPMLimit, After: after.TPMLimit})
	}
	if _, ok := fields["max_parallel_requests"]; ok && before.MaxParallelRequests != after.MaxParallelRequests {
		changes = append(changes, auditChange{Field: "max_parallel_requests", Before: before.MaxParallelRequests, After: after.MaxParallelRequests})
	}
	if _, ok := fields["allowed_model_ids"]; ok &&
		!slices.Equal(before.AllowedModelIDs, after.AllowedModelIDs) {
		changes = append(changes, auditChange{
			Field:  "allowed_model_ids",
			Before: allowedModelIDsResponse(before.AllowedModelIDs),
			After:  allowedModelIDsResponse(after.AllowedModelIDs),
		})
	}
	if _, ok := fields["allowed_model_ids_cap"]; ok &&
		!slices.Equal(before.AllowedModelIDsCap, after.AllowedModelIDsCap) {
		changes = append(changes, auditChange{
			Field:  "allowed_model_ids_cap",
			Before: allowedModelIDsResponse(before.AllowedModelIDsCap),
			After:  allowedModelIDsResponse(after.AllowedModelIDsCap),
		})
	}
	if _, ok := fields["member_token_quota_cap"]; ok &&
		before.MemberTokenQuotaCap != after.MemberTokenQuotaCap {
		changes = append(changes, auditChange{
			Field:  "member_token_quota_cap",
			Before: before.MemberTokenQuotaCap,
			After:  after.MemberTokenQuotaCap,
		})
	}
	if _, ok := fields["shared_token_quota_cap"]; ok &&
		before.SharedTokenQuotaCap != after.SharedTokenQuotaCap {
		changes = append(changes, auditChange{
			Field:  "shared_token_quota_cap",
			Before: before.SharedTokenQuotaCap,
			After:  after.SharedTokenQuotaCap,
		})
	}
	if _, ok := fields["rpm_limit_cap"]; ok && before.RPMLimitCap != after.RPMLimitCap {
		changes = append(changes, auditChange{Field: "rpm_limit_cap", Before: before.RPMLimitCap, After: after.RPMLimitCap})
	}
	if _, ok := fields["tpm_limit_cap"]; ok && before.TPMLimitCap != after.TPMLimitCap {
		changes = append(changes, auditChange{Field: "tpm_limit_cap", Before: before.TPMLimitCap, After: after.TPMLimitCap})
	}
	if _, ok := fields["max_parallel_requests_cap"]; ok && before.MaxParallelRequestsCap != after.MaxParallelRequestsCap {
		changes = append(changes, auditChange{Field: "max_parallel_requests_cap", Before: before.MaxParallelRequestsCap, After: after.MaxParallelRequestsCap})
	}
	return changes
}
