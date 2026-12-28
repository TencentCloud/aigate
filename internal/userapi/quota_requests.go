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

package userapi

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"aigate/internal/dto"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// 提额申请的提示文案（与 spec/design 的措辞对齐）。
const (
	msgInvalidQuotaRequestID       = "invalid quota request id"
	msgNoMonthlyQuotaRule          = "target has no monthly quota rule"
	msgMonthlyQuotaUnlimited       = "monthly quota is unlimited"
	msgAmountMustBePositive        = "amount must be positive"
	msgAmountExceedsMaximumLimit   = "amount exceeds maximum allowed limit"
	msgReasonRequired              = "reason is required"
	msgReasonTooLong               = "reason is too long"
	msgQuotaRequestPendingExists   = "a pending quota request already exists for this target this month"
	msgQuotaRequestNotFound        = "quota request not found"
	msgQuotaRequestNoLongerPending = "quota request is no longer pending"
	msgQuotaRequestExpired         = "quota request expired"
)

// maxQuotaRequestReasonRunes 申请原因去首尾空白后的最大长度（按 rune 计）。
const maxQuotaRequestReasonRunes = 500

// quotaRequestCreateRequest 是提交提额申请的请求体：amount 只接受 JSON 整数。
type quotaRequestCreateRequest struct {
	Amount int64  `json:"amount"`
	Reason string `json:"reason"`
}

// monthlyIncreaseResponse 是目标当前业务月可提额资格的对外表示（用户面列表附加字段）。
type monthlyIncreaseResponse struct {
	Eligible       bool   `json:"eligible"`
	Unit           string `json:"unit"`
	Limit          int    `json:"limit"`
	ApprovedAmount int64  `json:"approved_amount"`
}

// quotaRequestListResponse 是 GET /api/user/quota-requests 的响应体。
type quotaRequestListResponse struct {
	Requests         []dto.QuotaRequest      `json:"requests"`
	MonthlyIncrease  monthlyIncreaseResponse `json:"monthly_increase"`
	PlatformCurrency string                  `json:"platform_currency"`
}

// handleListQuotaRequests 实现 `GET /api/user/quota-requests`：列出目标全部申请单，
// 并返回目标当前业务月的可提额资格与平台结算币种。
// 目标解析沿用配额视图口径（project_id / admin 的 user_id / 缺省自己）。
func handleListQuotaRequests(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := currentUser(w, r)
		if !ok {
			return
		}
		target, err := resolveTargetUser(r, store, self)
		if err != nil {
			if writeResolveError(w, err) {
				return
			}
			writeLookupError(w, err, "user")
			return
		}
		now := time.Now()
		currentMonth := quota.MonthKey(now)
		rows, err := store.ListQuotaRequestsByTarget(r.Context(), target.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		views, err := dto.BuildQuotaRequests(r.Context(), store, rows, currentMonth)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		increase, err := quota.MonthlyIncreaseEligibility(r.Context(), store, target.ID, target.GroupID, now)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		platform := model.DefaultPlatformCurrency
		if settings, getErr := store.GetSettings(r.Context()); getErr == nil && settings.PlatformCurrency != "" {
			platform = settings.PlatformCurrency
		}
		httpx.WriteJSON(w, http.StatusOK, quotaRequestListResponse{
			Requests: views,
			MonthlyIncrease: monthlyIncreaseResponse{
				Eligible:       increase.Eligible,
				Unit:           increase.Unit,
				Limit:          increase.Limit,
				ApprovedAmount: increase.ApprovedAmount,
			},
			PlatformCurrency: platform,
		})
	}
}

// handleCreateQuotaRequest 实现 `POST /api/user/quota-requests`：为调用者自己或绑定的项目
// 提交本月提额申请。目标只接受 `?project_id=`（忽略 user_id，禁止代他人提交）；
// 校验顺序：目标 → 月度规则可追加 → amount → reason → 同目标同月唯一 pending。
func handleCreateQuotaRequest(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := currentUser(w, r)
		if !ok {
			return
		}
		target, err := resolveProjectTarget(r, store, self)
		if err != nil {
			if writeResolveError(w, err) {
				return
			}
			writeLookupError(w, err, "user")
			return
		}
		if target == nil {
			target = self
		}

		var req quotaRequestCreateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}

		now := time.Now()
		increase, err := quota.MonthlyIncreaseEligibility(r.Context(), store, target.ID, target.GroupID, now)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !increase.Eligible {
			switch increase.Reason {
			case quota.IncreaseReasonNoMonthlyRule:
				httpx.WriteError(w, http.StatusBadRequest, msgNoMonthlyQuotaRule)
			case quota.IncreaseReasonUnlimited:
				httpx.WriteError(w, http.StatusBadRequest, msgMonthlyQuotaUnlimited)
			default:
				writeInternalError(w, fmt.Errorf("unexpected monthly increase ineligible reason %q", increase.Reason))
			}
			return
		}
		if req.Amount <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, msgAmountMustBePositive)
			return
		}
		if !quota.IncreaseLimitFits(increase.Limit, req.Amount, increase.Unit) {
			httpx.WriteError(w, http.StatusBadRequest, msgAmountExceedsMaximumLimit)
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			httpx.WriteError(w, http.StatusBadRequest, msgReasonRequired)
			return
		}
		if utf8.RuneCountInString(reason) > maxQuotaRequestReasonRunes {
			httpx.WriteError(w, http.StatusBadRequest, msgReasonTooLong)
			return
		}

		routedGroupID, err := store.QuotaRequestApproverGroup(r.Context(), target.GroupID, self.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		month := quota.MonthKey(now)
		pendingKey := month
		row := &model.QuotaRequest{
			TargetUserID:    target.ID,
			RequesterUserID: self.ID,
			Month:           month,
			Unit:            increase.Unit,
			Amount:          req.Amount,
			Reason:          reason,
			Status:          model.QuotaRequestStatusPending,
			PendingKey:      &pendingKey,
			RoutedGroupID:   routedGroupID,
		}
		if err := store.CreateQuotaRequest(r.Context(), row); err != nil {
			if model.IsDuplicated(err) {
				httpx.WriteError(w, http.StatusConflict, msgQuotaRequestPendingExists)
				return
			}
			writeInternalError(w, err)
			return
		}
		view, err := dto.BuildQuotaRequest(r.Context(), store, row, month)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, view)
	}
}

// handleWithdrawQuotaRequest 实现 `POST /api/user/quota-requests/{id}/withdraw`：
// 仅原申请人（按 requester_user_id 匹配）可撤回自己本月仍为 pending 的申请单，
// 不要求调用者当前仍可访问目标（项目管理员失绑后仍可撤回）。
func handleWithdrawQuotaRequest(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := currentUser(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, msgInvalidQuotaRequestID)
			return
		}
		row, err := store.GetQuotaRequestByID(r.Context(), id)
		if err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusNotFound, msgQuotaRequestNotFound)
				return
			}
			writeInternalError(w, err)
			return
		}
		if row.RequesterUserID != self.ID {
			httpx.WriteError(w, http.StatusNotFound, msgQuotaRequestNotFound)
			return
		}
		if row.Status != model.QuotaRequestStatusPending {
			httpx.WriteError(w, http.StatusConflict, msgQuotaRequestNoLongerPending)
			return
		}
		now := time.Now()
		currentMonth := quota.MonthKey(now)
		if row.Month != currentMonth || row.EffectiveStatus(currentMonth) != model.QuotaRequestStatusPending {
			httpx.WriteError(w, http.StatusConflict, msgQuotaRequestExpired)
			return
		}
		withdrawn, err := store.WithdrawQuotaRequest(r.Context(), row.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !withdrawn {
			httpx.WriteError(w, http.StatusConflict, msgQuotaRequestNoLongerPending)
			return
		}
		updated, err := store.GetQuotaRequestByID(r.Context(), row.ID)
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
