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

// 管理面提额申请审批接口：列表（按部门作用域精确可见性）、同意与拒绝、以及审计落库。
// 可见性与审批权限按当前分组管理员绑定实时判断，与用户面接口共用 dto.QuotaRequest 结构。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"aigate/internal/auth"
	"aigate/internal/dto"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// 提额申请审批的错误文案（与设计稿措辞对齐）。
const (
	msgInvalidQuotaRequestID            = "invalid quota request id"
	msgInvalidStatus                    = "invalid status"
	msgNoteTooLong                      = "note is too long"
	msgQuotaRequestNotFound             = "quota request not found"
	msgCannotDecideOwnQuotaRequest      = "cannot decide own quota request"
	msgQuotaRequestNoLongerPending      = "quota request is no longer pending"
	msgQuotaRequestExpired              = "quota request expired"
	msgMonthlyQuotaRuleChanged          = "monthly quota rule changed"
	msgAmountExceedsMaximumAllowedLimit = "amount exceeds maximum allowed limit"
)

// maxQuotaRequestNoteRunes 审批备注去首尾空白后的最大长度（按 rune 计）。
const maxQuotaRequestNoteRunes = 500

// quotaRequestListResponse 是 GET /admin/quota-requests 的响应体。
type quotaRequestListResponse struct {
	Requests         []dto.QuotaRequest `json:"requests"`
	PlatformCurrency string             `json:"platform_currency"`
}

// quotaRequestDecisionRequest 是同意/拒绝请求的可选请求体。
type quotaRequestDecisionRequest struct {
	Note string `json:"note"`
}

// handleListQuotaRequests 实现 GET /admin/quota-requests：列出当前账号可见范围内的申请单，
// 支持按派生状态过滤（先按当前业务月派生 expired 再过滤），并返回平台结算币种。
func handleListQuotaRequests(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.UserFromContext(r.Context())
		if !ok || actor == nil {
			httpx.WriteError(w, http.StatusForbidden, "insufficient role")
			return
		}
		status := r.URL.Query().Get("status")
		if status != "" && !validQuotaRequestStatus(status) {
			httpx.WriteError(w, http.StatusBadRequest, msgInvalidStatus)
			return
		}

		currentMonth := quota.MonthKey(time.Now())
		var (
			rows []model.QuotaRequest
			err  error
		)
		switch actor.Role {
		case model.RoleAdmin:
			rows, err = store.ListAllQuotaRequests(r.Context())
		case model.RoleGroupAdmin:
			groupIDs, listErr := store.ListAdminGroupIDs(r.Context(), actor.ID)
			if listErr != nil {
				writeInternalError(w, listErr)
				return
			}
			rows, err = store.ListQuotaRequestsByRoutedGroups(r.Context(), groupIDs)
		default:
			httpx.WriteError(w, http.StatusForbidden, "insufficient role")
			return
		}
		if err != nil {
			writeInternalError(w, err)
			return
		}

		filtered := filterQuotaRequestsByStatus(rows, status, currentMonth)
		views, err := dto.BuildQuotaRequests(r.Context(), store, filtered, currentMonth)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		platform := model.DefaultPlatformCurrency
		if settings, getErr := store.GetSettings(r.Context()); getErr == nil && settings.PlatformCurrency != "" {
			platform = settings.PlatformCurrency
		}
		httpx.WriteJSON(w, http.StatusOK, quotaRequestListResponse{
			Requests:         views,
			PlatformCurrency: platform,
		})
	}
}

// handleApproveQuotaRequest 实现 POST /admin/quota-requests/{id}/approve：
// 全额同意一张本月仍为 pending 的申请单。
func handleApproveQuotaRequest(store *model.Store) http.HandlerFunc {
	return handleDecideQuotaRequest(store, true)
}

// handleRejectQuotaRequest 实现 POST /admin/quota-requests/{id}/reject：
// 拒绝一张本月仍为 pending 的申请单（不做月度规则适用性校验）。
func handleRejectQuotaRequest(store *model.Store) http.HandlerFunc {
	return handleDecideQuotaRequest(store, false)
}

// handleDecideQuotaRequest 是同意/拒绝共用的处理流程：
// 解析 ID → 可见性（不可见统一 404）→ 本人申请 403 → 状态/月份校验 409 →
// 可选备注校验 → 同意时的月度规则与上限校验 → 条件更新 → 写审计并返回重读后的 DTO。
func handleDecideQuotaRequest(store *model.Store, approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.UserFromContext(r.Context())
		if !ok || actor == nil {
			httpx.WriteError(w, http.StatusForbidden, "insufficient role")
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, msgInvalidQuotaRequestID)
			return
		}
		req, err := store.GetQuotaRequestByID(r.Context(), id)
		if err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusNotFound, msgQuotaRequestNotFound)
				return
			}
			writeInternalError(w, err)
			return
		}
		visible, err := quotaRequestVisible(r.Context(), store, actor, req)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !visible {
			httpx.WriteError(w, http.StatusNotFound, msgQuotaRequestNotFound)
			return
		}
		if req.RequesterUserID == actor.ID {
			httpx.WriteError(w, http.StatusForbidden, msgCannotDecideOwnQuotaRequest)
			return
		}
		if req.Status != model.QuotaRequestStatusPending {
			httpx.WriteError(w, http.StatusConflict, msgQuotaRequestNoLongerPending)
			return
		}
		now := time.Now()
		currentMonth := quota.MonthKey(now)
		if req.Month != currentMonth || req.EffectiveStatus(currentMonth) != model.QuotaRequestStatusPending {
			httpx.WriteError(w, http.StatusConflict, msgQuotaRequestExpired)
			return
		}
		note, err := readQuotaRequestNote(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if utf8.RuneCountInString(note) > maxQuotaRequestNoteRunes {
			httpx.WriteError(w, http.StatusBadRequest, msgNoteTooLong)
			return
		}

		targetStatus := model.QuotaRequestStatusRejected
		if approve {
			targetStatus = model.QuotaRequestStatusApproved
			target, err := store.GetUserByID(r.Context(), req.TargetUserID)
			if err != nil {
				if model.IsNotFound(err) {
					httpx.WriteError(w, http.StatusConflict, msgMonthlyQuotaRuleChanged)
					return
				}
				writeInternalError(w, err)
				return
			}
			increase, err := quota.MonthlyIncreaseEligibility(r.Context(), store, target.ID, target.GroupID, now)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			if !increase.Eligible || increase.Unit != req.Unit {
				httpx.WriteError(w, http.StatusConflict, msgMonthlyQuotaRuleChanged)
				return
			}
			if !quota.IncreaseLimitFits(increase.Limit, req.Amount, req.Unit) {
				httpx.WriteError(w, http.StatusConflict, msgAmountExceedsMaximumAllowedLimit)
				return
			}
		}

		var decided bool
		if approve {
			decided, err = store.ApproveQuotaRequest(r.Context(), req.ID, actor.ID, note, now)
		} else {
			decided, err = store.RejectQuotaRequest(r.Context(), req.ID, actor.ID, note, now)
		}
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !decided {
			httpx.WriteError(w, http.StatusConflict, msgQuotaRequestNoLongerPending)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceQuotaRequest, req.ID, "",
			auditChange{Field: "status", After: targetStatus},
			auditChange{Field: "approver_note", After: note})
		updated, err := store.GetQuotaRequestByID(r.Context(), req.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		view, err := dto.BuildQuotaRequest(r.Context(), store, updated, currentMonth)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, view)
	}
}

// readQuotaRequestNote 读取审批备注：空 body（或全空白）等价无备注；
// 其余按 {"note": string} 解析并去首尾空白。解析失败返回错误由调用方按 400 处理。
func readQuotaRequestNote(r *http.Request) (string, error) {
	body, err := httpx.ReadBody(r)
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return "", nil
	}
	var req quotaRequestDecisionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", fmt.Errorf("invalid json body: %w", err)
	}
	return strings.TrimSpace(req.Note), nil
}

// validQuotaRequestStatus 报告是否为合法的派生状态过滤值。
func validQuotaRequestStatus(status string) bool {
	switch status {
	case model.QuotaRequestStatusPending,
		model.QuotaRequestStatusApproved,
		model.QuotaRequestStatusRejected,
		model.QuotaRequestStatusWithdrawn,
		model.QuotaRequestStatusExpired:
		return true
	}
	return false
}

// filterQuotaRequestsByStatus 按业务月派生状态过滤申请单；status 为空返回原集合。
func filterQuotaRequestsByStatus(rows []model.QuotaRequest, status, currentMonth string) []model.QuotaRequest {
	if status == "" {
		return rows
	}
	filtered := make([]model.QuotaRequest, 0, len(rows))
	for i := range rows {
		if rows[i].EffectiveStatus(currentMonth) == status {
			filtered = append(filtered, rows[i])
		}
	}
	return filtered
}

// quotaRequestVisible 报告 actor 是否可见该申请单：系统管理员可见全部；
// group_admin 仅当 routed_group_id 精确等于其当前绑定的分组（不展开子树）。
func quotaRequestVisible(
	ctx context.Context,
	store *model.Store,
	actor *model.User,
	req *model.QuotaRequest,
) (bool, error) {
	switch actor.Role {
	case model.RoleAdmin:
		return true, nil
	case model.RoleGroupAdmin:
		ids, err := store.ListAdminGroupIDs(ctx, actor.ID)
		if err != nil {
			return false, fmt.Errorf("list admin group ids: %w", err)
		}
		for _, id := range ids {
			if id == req.RoutedGroupID {
				return true, nil
			}
		}
		return false, nil
	default:
		return false, nil
	}
}
