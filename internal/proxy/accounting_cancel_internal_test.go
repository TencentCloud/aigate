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

package proxy

// 本文件白盒回归「请求/后台 ctx 被取消后记账仍必须完成」：
//   - 取消发生在记账前时，账本、outbox 与预占结算仍要落库，预占不得被入口兜底退回；
//   - 流式成功终态在取消后仍按记账结果放行，不被误判为记账失败而吞掉。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/quota"
	"aigate/internal/requestlog"
)

// canceledAccountingHandler 构造真实 Recorder、真实预占的记账环境：请求 ctx 在调用记账前已被取消。
func canceledAccountingHandler(t *testing.T) (*Handler, *model.Store, *quotaState, *quota.Reservation, context.Context, context.CancelFunc) {
	t.Helper()
	store := newQuotaStateStore(t)
	h := &Handler{store: store, usage: accounting.NewRecorder(store, nil)}
	res := newActiveQuotaReservation(t, store, 42)
	st := &quotaState{store: store}
	st.addReservation(res)
	base, cancel := context.WithCancel(context.Background())
	ctx := withQuotaState(withEndpoint(base, "/v1/chat/completions"), st)
	ctx = requestlog.WithRequestID(ctx, "req-canceled")
	return h, store, st, res, ctx, cancel
}

// TestLogUsageCanceledContextPersistsAccountingAndSettlesReservation 覆盖取消发生在记账前：
// 真实 Recorder 必须写入账本行与 outbox、把预占结算为 settled 并关联 usage_id；
// 结算后入口 defer 的 refundUnsettled 不得再把预占退回。
func TestLogUsageCanceledContextPersistsAccountingAndSettlesReservation(t *testing.T) {
	h, store, st, res, ctx, cancel := canceledAccountingHandler(t)
	cancel()
	key := &model.APIKey{ID: 7, UserID: 3, GroupID: 1}
	resolved := &model.Resolved{
		ProviderModelID:  11,
		ServiceModelID:   12,
		ModelID:          "mock-a",
		ServiceModelName: "mock-a",
		Provider:         "mock-provider",
	}
	usage := &provider.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
	if err := h.logUsage(ctx, key, resolved, usage, http.StatusOK, time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("logUsage = %v, want nil even when request context is canceled", err)
	}

	var row model.LLMUsageLog
	if err := store.UnscopedDB().Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("load usage row: %v", err)
	}
	if row.PromptTokens != 3 || row.CompletionTokens != 2 || row.TotalTokens != 5 {
		t.Fatalf("usage row tokens = %+v, want 3/2/5", row)
	}
	if row.StatusCode != http.StatusOK || row.APIKeyID != key.ID {
		t.Fatalf("usage row status/key = %d/%d, want 200/%d", row.StatusCode, row.APIKeyID, key.ID)
	}
	if row.Endpoint != "/v1/chat/completions" || row.RequestID != "req-canceled" {
		t.Fatalf("usage row endpoint/request_id = %q/%q, want canceled ctx values preserved",
			row.Endpoint, row.RequestID)
	}
	if row.UsageID == nil || *row.UsageID == "" {
		t.Fatal("usage row UsageID must be set")
	}

	var outbox model.UsageOutbox
	if err := store.UnscopedDB().First(&outbox).Error; err != nil {
		t.Fatalf("load usage outbox: %v", err)
	}
	if outbox.UsageID != *row.UsageID || outbox.Status != model.UsageOutboxPending {
		t.Fatalf("outbox = %s/%s, want pending for usage %s", outbox.Status, outbox.UsageID, *row.UsageID)
	}

	var resRow model.QuotaReservation
	if err := store.UnscopedDB().First(&resRow, res.ID).Error; err != nil {
		t.Fatalf("load quota reservation: %v", err)
	}
	if resRow.Status != model.QuotaReservationSettled {
		t.Fatalf("reservation status = %q, want %q", resRow.Status, model.QuotaReservationSettled)
	}
	if resRow.UsageID == nil || *resRow.UsageID != *row.UsageID {
		t.Fatalf("reservation usage_id = %v, want %q", resRow.UsageID, *row.UsageID)
	}

	st.refundUnsettled()
	var after model.QuotaReservation
	if err := store.UnscopedDB().First(&after, res.ID).Error; err != nil {
		t.Fatalf("reload quota reservation: %v", err)
	}
	if after.Status != model.QuotaReservationSettled {
		t.Fatalf("reservation status after entry refund = %q, want it to stay %q",
			after.Status, model.QuotaReservationSettled)
	}
}

// TestLogUsageCanceledContextReleasesSuccessTerminal 覆盖流式成功但记账前 ctx 被取消：
// 记账仍成功，尾帧门按成功放行扣住的成功终态（不得 abort），预占保持 settled。
func TestLogUsageCanceledContextReleasesSuccessTerminal(t *testing.T) {
	store := newQuotaStateStore(t)
	h := &Handler{store: store, usage: accounting.NewRecorder(store, nil)}
	res := newActiveQuotaReservation(t, store, 43)
	st := &quotaState{store: store}
	st.addReservation(res)

	base, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(base)
	rec := newGateRecorder()
	rec.header.Set("Content-Type", "text/event-stream")
	w, r := withTerminalGate(rec, req)
	if terminalGateFromContext(r.Context()) == nil {
		t.Fatal("terminalGateFromContext 返回 nil")
	}
	w.WriteHeader(http.StatusOK)
	const terminal = "data: [DONE]\n\n"
	if _, err := w.Write([]byte("data: one\n\n")); err != nil {
		t.Fatalf("write event: %v", err)
	}
	if _, err := w.Write([]byte(terminal)); err != nil {
		t.Fatalf("write terminal: %v", err)
	}
	if strings.Contains(rec.body.String(), terminal) {
		t.Fatal("success terminal must be held until accounting succeeds")
	}

	ctx := withQuotaState(r.Context(), st)
	cancelBase()
	key := &model.APIKey{ID: 7, UserID: 3, GroupID: 1}
	resolved := &model.Resolved{ModelID: "mock-a", ServiceModelName: "mock-a", Provider: "mock-provider"}
	if err := h.logUsage(ctx, key, resolved, &provider.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2},
		http.StatusOK, time.Now()); err != nil {
		t.Fatalf("logUsage = %v, want nil even when request context is canceled", err)
	}
	if !strings.Contains(rec.body.String(), terminal) {
		t.Fatalf("success terminal must be released after canceled-context accounting, got %q", rec.body.String())
	}

	var row model.LLMUsageLog
	if err := store.UnscopedDB().Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("load usage row: %v", err)
	}
	var resRow model.QuotaReservation
	if err := store.UnscopedDB().First(&resRow, res.ID).Error; err != nil {
		t.Fatalf("load quota reservation: %v", err)
	}
	if resRow.Status != model.QuotaReservationSettled || resRow.UsageID == nil || *resRow.UsageID != *row.UsageID {
		t.Fatalf("reservation = status %q usage_id %v, want settled with usage %q",
			resRow.Status, resRow.UsageID, *row.UsageID)
	}
}
