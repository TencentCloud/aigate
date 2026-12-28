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

// 提额申请管理面审批接口测试：列表可见性与状态过滤、同意/拒绝校验、本月规则变更与上限、
// 以及审计落库。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// ---------------------------------------------------------------------------
// 响应结构（仅本文件使用）
// ---------------------------------------------------------------------------

type quotaRequestResp struct {
	ID              uint       `json:"id"`
	TargetUserID    uint       `json:"target_user_id"`
	TargetType      string     `json:"target_type"`
	TargetName      string     `json:"target_name"`
	RequesterUserID uint       `json:"requester_user_id"`
	RequesterName   string     `json:"requester_name"`
	Month           string     `json:"month"`
	Unit            string     `json:"unit"`
	Amount          int64      `json:"amount"`
	Reason          string     `json:"reason"`
	Status          string     `json:"status"`
	RoutedGroupID   uint       `json:"routed_group_id"`
	RoutedGroupName string     `json:"routed_group_name"`
	ApproverUserID  uint       `json:"approver_user_id"`
	ApproverName    string     `json:"approver_name"`
	ApproverNote    string     `json:"approver_note"`
	CreatedAt       string     `json:"created_at"`
	DecidedAt       *time.Time `json:"decided_at"`
}

type quotaRequestListResp struct {
	Requests         []quotaRequestResp `json:"requests"`
	PlatformCurrency string             `json:"platform_currency"`
}

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

// quotaRequestMonthKey 返回当前业务月键（与接口口径一致）。
func quotaRequestMonthKey() string { return quota.MonthKey(time.Now()) }

// quotaRequestPrevMonthKey 返回上一业务月键（按业务时区从当前月回退一个月）。
func quotaRequestPrevMonthKey() string {
	now := time.Now().In(model.BusinessLocation())
	return time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, now.Location()).Format("2006-01")
}

// quotaRequestApprovePath 返回管理面同意申请路径。
func quotaRequestApprovePath(id uint) string {
	return "/admin/quota-requests/" + itoa(id) + "/approve"
}

// quotaRequestRejectPath 返回管理面拒绝申请路径。
func quotaRequestRejectPath(id uint) string {
	return "/admin/quota-requests/" + itoa(id) + "/reject"
}

// seedQuotaRequest 直接经 model 层写入一张 pending 提额申请单（pending_key = month）。
func seedQuotaRequest(
	t *testing.T,
	store *model.Store,
	targetUserID, requesterUserID uint,
	month, unit string,
	amount int64,
	routedGroupID uint,
) *model.QuotaRequest {
	t.Helper()
	pendingKey := month
	req := &model.QuotaRequest{
		TargetUserID:    targetUserID,
		RequesterUserID: requesterUserID,
		Month:           month,
		Unit:            unit,
		Amount:          amount,
		Reason:          "seed",
		Status:          model.QuotaRequestStatusPending,
		PendingKey:      &pendingKey,
		RoutedGroupID:   routedGroupID,
	}
	if err := store.CreateQuotaRequest(context.Background(), req); err != nil {
		t.Fatalf("create quota request: %v", err)
	}
	return req
}

// seedApprovedQuotaRequest 直接经 model 层写入一张已通过申请单。
func seedApprovedQuotaRequest(
	t *testing.T,
	store *model.Store,
	targetUserID, requesterUserID uint,
	month, unit string,
	amount int64,
	routedGroupID uint,
) *model.QuotaRequest {
	t.Helper()
	req := seedQuotaRequest(t, store, targetUserID, requesterUserID, month, unit, amount, routedGroupID)
	ok, err := store.ApproveQuotaRequest(context.Background(), req.ID, requesterUserID, "", time.Now())
	if err != nil {
		t.Fatalf("approve quota request: %v", err)
	}
	if !ok {
		t.Fatalf("approve quota request = false, want true")
	}
	return req
}

// setQuotaRequestUnitCost 将站点预算计量单位设为 cost，供本文件以 cost 规则建组的用例使用。
func setQuotaRequestUnitCost(t *testing.T, store *model.Store) {
	t.Helper()
	if _, err := store.GetSettings(context.Background()); err != nil {
		t.Fatalf("ensure settings row: %v", err)
	}
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"quota_unit": "cost"}); err != nil {
		t.Fatalf("set quota_unit to cost: %v", err)
	}
}

// bindQuotaRequestGroupAdmin 为分组绑定一个 group_admin。
func bindQuotaRequestGroupAdmin(t *testing.T, store *model.Store, groupID, adminID uint) {
	t.Helper()
	if err := store.ReplaceGroupAdmins(context.Background(), groupID, []uint{adminID}); err != nil {
		t.Fatalf("replace group admins: %v", err)
	}
}

// setQuotaRequestGroupRules 直接改写分组的默认规则（模拟管理员变更分组规则）。
func setQuotaRequestGroupRules(t *testing.T, store *model.Store, groupID uint, rules string) {
	t.Helper()
	if _, err := store.UpdateGroup(context.Background(), groupID, map[string]any{"token_quota_rules": rules}); err != nil {
		t.Fatalf("update group rules: %v", err)
	}
}

// quotaRequestRootID 返回测试服务预置的管理员「root」的用户 ID。
func quotaRequestRootID(t *testing.T, store *model.Store) uint {
	t.Helper()
	u, err := store.GetUserByUsername(context.Background(), "root")
	if err != nil {
		t.Fatalf("get root user: %v", err)
	}
	return u.ID
}

// quotaRequestsByID 把列表响应按申请 ID 建索引，并拒绝重复 ID。
func quotaRequestsByID(t *testing.T, list quotaRequestListResp) map[uint]quotaRequestResp {
	t.Helper()
	out := make(map[uint]quotaRequestResp, len(list.Requests))
	for _, row := range list.Requests {
		if _, dup := out[row.ID]; dup {
			t.Errorf("duplicate request id %d in list", row.ID)
		}
		out[row.ID] = row
	}
	return out
}

// assertQuotaRequestSet 断言列表恰好包含 want 中的申请 ID。
func assertQuotaRequestSet(t *testing.T, got map[uint]quotaRequestResp, want []uint, label string) {
	t.Helper()
	wantSet := make(map[uint]bool, len(want))
	for _, id := range want {
		wantSet[id] = true
	}
	if len(got) != len(wantSet) {
		t.Errorf("%s: got %d requests, want %d", label, len(got), len(wantSet))
	}
	for id := range got {
		if !wantSet[id] {
			t.Errorf("%s: unexpected request id %d", label, id)
		}
	}
	for id := range wantSet {
		if _, ok := got[id]; !ok {
			t.Errorf("%s: missing request id %d", label, id)
		}
	}
}

// assertQuotaRequestMessage 断言统一错误体中的错误文案。
func assertQuotaRequestMessage(t *testing.T, body []byte, want string) {
	t.Helper()
	if got := decodeError(t, body).Error.Message; got != want {
		t.Errorf("error message: want %q, got %q", want, got)
	}
}

// assertQuotaRequestPending 断言存储层申请状态仍为 pending。
func assertQuotaRequestPending(t *testing.T, store *model.Store, id uint) {
	t.Helper()
	stored, err := store.GetQuotaRequestByID(context.Background(), id)
	if err != nil {
		t.Fatalf("get quota request %d: %v", id, err)
	}
	if stored.Status != model.QuotaRequestStatusPending {
		t.Errorf("stored status = %q, want pending", stored.Status)
	}
}

// ---------------------------------------------------------------------------
// 用例
// ---------------------------------------------------------------------------

// TestQuotaRequestAdminListVisibility 覆盖管理面列表：admin 全量、group_admin 精确绑定组、
// 父组管理员看不到路由到子组的申请、解绑后原管理员失去审批权且管理员仍可审批，
// 以及派生状态过滤与非法 status 400。
func TestQuotaRequestAdminListVisibility(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	setQuotaRequestUnitCost(t, store)
	parent := createGroup(t, srv, adminToken, "parent", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	child := createGroupUnder(t, srv, adminToken, "child", parent.ID)
	other := createGroup(t, srv, adminToken, "other", `[{"mode":"month","limit":100,"unit":"cost"}]`)

	gaParentID, gaParentToken := seedUser(t, store, "parent-admin", model.RoleGroupAdmin, true)
	bindQuotaRequestGroupAdmin(t, store, parent.ID, gaParentID)
	gaChildID, gaChildToken := seedUser(t, store, "child-admin", model.RoleGroupAdmin, true)
	bindQuotaRequestGroupAdmin(t, store, child.ID, gaChildID)

	requesterID, _ := seedUser(t, store, "requester", model.RoleUser, true)
	targetParent := seedUserInGroup(t, store, "target-parent", parent.ID)
	targetChild := seedUserInGroup(t, store, "target-child", child.ID)
	targetOther := seedUserInGroup(t, store, "target-other", other.ID)
	targetExpired := seedUserInGroup(t, store, "target-expired", parent.ID)
	targetApproved := seedUserInGroup(t, store, "target-approved", parent.ID)

	month := quotaRequestMonthKey()
	prevMonth := quotaRequestPrevMonthKey()
	reqParent := seedQuotaRequest(t, store, targetParent, requesterID, month, quota.UnitCost, 10, parent.ID)
	reqChild := seedQuotaRequest(t, store, targetChild, requesterID, month, quota.UnitCost, 10, child.ID)
	reqUnrouted := seedQuotaRequest(t, store, targetOther, requesterID, month, quota.UnitCost, 10, 0)
	reqExpired := seedQuotaRequest(t, store, targetExpired, requesterID, prevMonth, quota.UnitCost, 10, parent.ID)
	reqApproved := seedApprovedQuotaRequest(t, store, targetApproved, requesterID, month, quota.UnitCost, 10, parent.ID)

	t.Run("admin sees all with default platform currency", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		list := mustDecode[quotaRequestListResp](t, body)
		if list.PlatformCurrency != model.DefaultPlatformCurrency {
			t.Errorf("platform_currency: want %q, got %q", model.DefaultPlatformCurrency, list.PlatformCurrency)
		}
		got := quotaRequestsByID(t, list)
		assertQuotaRequestSet(t, got, []uint{
			reqParent.ID, reqChild.ID, reqUnrouted.ID, reqExpired.ID, reqApproved.ID,
		}, "admin list")
		if row := got[reqExpired.ID]; row.Status != model.QuotaRequestStatusExpired {
			t.Errorf("previous-month pending status: want expired, got %q", row.Status)
		}
		if row := got[reqApproved.ID]; row.Status != model.QuotaRequestStatusApproved {
			t.Errorf("approved status: want approved, got %q", row.Status)
		}
	})

	t.Run("group_admin sees exact bound group only", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests", gaParentToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := quotaRequestsByID(t, mustDecode[quotaRequestListResp](t, body))
		// 路由到父组的申请（不含路由到子组的，也不含未路由的）。
		assertQuotaRequestSet(t, got, []uint{reqParent.ID, reqExpired.ID, reqApproved.ID}, "parent group_admin")
	})

	t.Run("child group_admin sees child-routed only", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests", gaChildToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := quotaRequestsByID(t, mustDecode[quotaRequestListResp](t, body))
		assertQuotaRequestSet(t, got, []uint{reqChild.ID}, "child group_admin")
	})

	t.Run("status pending filters out expired pending rows", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests?status=pending", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := quotaRequestsByID(t, mustDecode[quotaRequestListResp](t, body))
		assertQuotaRequestSet(t, got, []uint{reqParent.ID, reqChild.ID, reqUnrouted.ID}, "status pending")
	})

	t.Run("status expired filters derived expired rows", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests?status=expired", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := quotaRequestsByID(t, mustDecode[quotaRequestListResp](t, body))
		assertQuotaRequestSet(t, got, []uint{reqExpired.ID}, "status expired")
	})

	t.Run("status approved filters approved rows", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests?status=approved", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := quotaRequestsByID(t, mustDecode[quotaRequestListResp](t, body))
		assertQuotaRequestSet(t, got, []uint{reqApproved.ID}, "status approved")
	})

	t.Run("invalid status rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/quota-requests?status=bogus", adminToken, nil)
		assertStatus(t, status, http.StatusBadRequest, body)
		assertQuotaRequestMessage(t, body, "invalid status")
	})

	t.Run("removed binding loses decide access, admin can still decide", func(t *testing.T) {
		if err := store.ReplaceGroupAdmins(context.Background(), parent.ID, nil); err != nil {
			t.Fatalf("clear parent admins: %v", err)
		}
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqParent.ID), gaParentToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
		assertQuotaRequestMessage(t, body, "quota request not found")
		assertQuotaRequestPending(t, store, reqParent.ID)

		status, body = doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqParent.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.ID != reqParent.ID || got.Status != model.QuotaRequestStatusApproved {
			t.Errorf("admin approve after unbind: want id=%d approved, got %+v", reqParent.ID, got)
		}
	})
}

// TestQuotaRequestApproveReject 覆盖审批核心路径：同组 group_admin 同意/拒绝成功、
// 任意路由（含 routed_group_id=0）与 admin 审批、非绑定组与祖先组 404、
// 审批自身 403、重复决定 409、备注校验、空 body、跨月 expired。
func TestQuotaRequestApproveReject(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	setQuotaRequestUnitCost(t, store)
	adminID := quotaRequestRootID(t, store)
	g := createGroup(t, srv, adminToken, "group-g", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	parent := createGroup(t, srv, adminToken, "parent", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	child := createGroupUnder(t, srv, adminToken, "child", parent.ID)
	other := createGroup(t, srv, adminToken, "other", `[{"mode":"month","limit":100,"unit":"cost"}]`)

	gaGID, gaGToken := seedUser(t, store, "ga-g", model.RoleGroupAdmin, true)
	bindQuotaRequestGroupAdmin(t, store, g.ID, gaGID)
	gaParentID, gaParentToken := seedUser(t, store, "ga-parent", model.RoleGroupAdmin, true)
	bindQuotaRequestGroupAdmin(t, store, parent.ID, gaParentID)
	gaOtherID, gaOtherToken := seedUser(t, store, "ga-other", model.RoleGroupAdmin, true)
	bindQuotaRequestGroupAdmin(t, store, other.ID, gaOtherID)

	requesterID, _ := seedUser(t, store, "requester", model.RoleUser, true)
	approveTarget := seedUserInGroup(t, store, "target-approve", g.ID)
	tooLongTarget := seedUserInGroup(t, store, "target-too-long", g.ID)
	emptyTarget := seedUserInGroup(t, store, "target-empty", g.ID)
	rejectTarget := seedUserInGroup(t, store, "target-reject", g.ID)
	unroutedTarget := seedUserInGroup(t, store, "target-unrouted", g.ID)
	adminOwnTarget := seedUserInGroup(t, store, "target-admin-own", g.ID)
	childTarget := seedUserInGroup(t, store, "target-child", parent.ID)
	prevTarget := seedUserInGroup(t, store, "target-prev", g.ID)
	gaOwnTarget := seedUserInGroup(t, store, "target-ga-own", g.ID)

	month := quotaRequestMonthKey()
	prevMonth := quotaRequestPrevMonthKey()
	reqApprove := seedQuotaRequest(t, store, approveTarget, requesterID, month, quota.UnitCost, 10, g.ID)
	reqTooLong := seedQuotaRequest(t, store, tooLongTarget, requesterID, month, quota.UnitCost, 10, g.ID)
	reqEmpty := seedQuotaRequest(t, store, emptyTarget, requesterID, month, quota.UnitCost, 10, g.ID)
	reqReject := seedQuotaRequest(t, store, rejectTarget, requesterID, month, quota.UnitCost, 10, g.ID)
	reqUnrouted := seedQuotaRequest(t, store, unroutedTarget, requesterID, month, quota.UnitCost, 10, 0)
	reqAdminOwn := seedQuotaRequest(t, store, adminOwnTarget, adminID, month, quota.UnitCost, 10, g.ID)
	reqChildRouted := seedQuotaRequest(t, store, childTarget, requesterID, month, quota.UnitCost, 10, child.ID)
	reqExpired := seedQuotaRequest(t, store, prevTarget, requesterID, prevMonth, quota.UnitCost, 10, g.ID)
	reqGAOwn := seedQuotaRequest(t, store, gaOwnTarget, gaGID, month, quota.UnitCost, 10, g.ID)

	t.Run("non-bound group_admin gets 404", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqTooLong.ID), gaOtherToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
		assertQuotaRequestMessage(t, body, "quota request not found")
	})

	t.Run("ancestor group_admin gets 404 for child-routed request", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqChildRouted.ID), gaParentToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
		assertQuotaRequestMessage(t, body, "quota request not found")
	})

	t.Run("invalid and unknown ids", func(t *testing.T) {
		for _, path := range []string{"/admin/quota-requests/abc/approve", "/admin/quota-requests/0/approve"} {
			status, body := doRequest(t, srv, http.MethodPost, path, adminToken, nil)
			assertStatus(t, status, http.StatusBadRequest, body)
			assertQuotaRequestMessage(t, body, "invalid quota request id")
		}
		status, body := doRequest(t, srv, http.MethodPost, "/admin/quota-requests/999999/approve", adminToken, nil)
		assertStatus(t, status, http.StatusNotFound, body)
		assertQuotaRequestMessage(t, body, "quota request not found")
	})

	t.Run("same-group group_admin approves with trimmed note", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqApprove.ID), gaGToken,
			map[string]any{"note": "  looks good  "})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.ID != reqApprove.ID || got.Status != model.QuotaRequestStatusApproved {
			t.Errorf("approve response: want id=%d approved, got %+v", reqApprove.ID, got)
		}
		if got.ApproverUserID != gaGID || got.ApproverName != "ga-g" {
			t.Errorf("approver: want %d/ga-g, got %d/%q", gaGID, got.ApproverUserID, got.ApproverName)
		}
		if got.ApproverNote != "looks good" {
			t.Errorf("approver_note: want trimmed %q, got %q", "looks good", got.ApproverNote)
		}
		if got.DecidedAt == nil {
			t.Errorf("decided_at should be set after approve, got %+v", got)
		}
		stored, err := store.GetQuotaRequestByID(context.Background(), reqApprove.ID)
		if err != nil {
			t.Fatalf("get approved request: %v", err)
		}
		if stored.Status != model.QuotaRequestStatusApproved || stored.ApproverUserID != gaGID ||
			stored.ApproverNote != "looks good" || stored.DecidedAt == nil || stored.PendingKey != nil {
			t.Errorf("stored approved request mismatch: %+v", stored)
		}
	})

	t.Run("repeated approve and reject conflict", func(t *testing.T) {
		for _, path := range []string{
			quotaRequestApprovePath(reqApprove.ID),
			quotaRequestRejectPath(reqApprove.ID),
		} {
			status, body := doRequest(t, srv, http.MethodPost, path, gaGToken, nil)
			assertStatus(t, status, http.StatusConflict, body)
			assertQuotaRequestMessage(t, body, "quota request is no longer pending")
		}
	})

	t.Run("note longer than 500 runes rejected", func(t *testing.T) {
		for _, path := range []string{
			quotaRequestApprovePath(reqTooLong.ID),
			quotaRequestRejectPath(reqTooLong.ID),
		} {
			status, body := doRequest(t, srv, http.MethodPost, path, gaGToken,
				map[string]any{"note": strings.Repeat("a", 501)})
			assertStatus(t, status, http.StatusBadRequest, body)
			assertQuotaRequestMessage(t, body, "note is too long")
		}
		assertQuotaRequestPending(t, store, reqTooLong.ID)
	})

	t.Run("empty body approve succeeds", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqEmpty.ID), gaGToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.ID != reqEmpty.ID || got.Status != model.QuotaRequestStatusApproved {
			t.Errorf("empty body approve: want id=%d approved, got %+v", reqEmpty.ID, got)
		}
		if got.ApproverUserID != gaGID || got.ApproverNote != "" || got.DecidedAt == nil {
			t.Errorf("empty body approve approver fields mismatch: %+v", got)
		}
	})

	t.Run("admin approves unrouted request", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqUnrouted.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.ID != reqUnrouted.ID || got.Status != model.QuotaRequestStatusApproved {
			t.Errorf("admin approve unrouted: want id=%d approved, got %+v", reqUnrouted.ID, got)
		}
		if got.RoutedGroupID != 0 || got.ApproverUserID != adminID {
			t.Errorf("unrouted approver: want routed=0 approver=%d, got %+v", adminID, got)
		}
	})

	t.Run("admin cannot decide own request", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqAdminOwn.ID), adminToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
		assertQuotaRequestMessage(t, body, "cannot decide own quota request")
		assertQuotaRequestPending(t, store, reqAdminOwn.ID)
	})

	t.Run("group_admin cannot decide own request", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqGAOwn.ID), gaGToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
		assertQuotaRequestMessage(t, body, "cannot decide own quota request")
		assertQuotaRequestPending(t, store, reqGAOwn.ID)
	})

	t.Run("previous-month pending is expired", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(reqExpired.ID), gaGToken, nil)
		assertStatus(t, status, http.StatusConflict, body)
		assertQuotaRequestMessage(t, body, "quota request expired")
		assertQuotaRequestPending(t, store, reqExpired.ID)
	})

	t.Run("reject succeeds and cannot be decided again", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestRejectPath(reqReject.ID), gaGToken,
			map[string]any{"note": "  not now  "})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.ID != reqReject.ID || got.Status != model.QuotaRequestStatusRejected {
			t.Errorf("reject response: want id=%d rejected, got %+v", reqReject.ID, got)
		}
		if got.ApproverUserID != gaGID || got.ApproverName != "ga-g" || got.ApproverNote != "not now" ||
			got.DecidedAt == nil {
			t.Errorf("reject approver fields mismatch: %+v", got)
		}
		for _, path := range []string{
			quotaRequestApprovePath(reqReject.ID),
			quotaRequestRejectPath(reqReject.ID),
		} {
			status, body := doRequest(t, srv, http.MethodPost, path, gaGToken, nil)
			assertStatus(t, status, http.StatusConflict, body)
			assertQuotaRequestMessage(t, body, "quota request is no longer pending")
		}
	})
}

// TestQuotaRequestApproveRuleChangedAndLimit 覆盖同意前的规则再校验与上限校验：
// 单位变化/删除月度规则/不限/目标不存在均 409 monthly quota rule changed；
// 已通过金额叠加后超上限 409 amount exceeds maximum allowed limit 且保持 pending。
func TestQuotaRequestApproveRuleChangedAndLimit(t *testing.T) {
	const ruleChangedMessage = "monthly quota rule changed"
	newPending := func(t *testing.T, initialRules, unit string, amount int64) (*stepServer, *model.QuotaRequest) {
		t.Helper()
		srv, store, adminToken := newAdminServer(t)
		setQuotaRequestUnitCost(t, store)
		g := createGroup(t, srv, adminToken, "group-rule", initialRules)
		requesterID, _ := seedUser(t, store, "requester", model.RoleUser, true)
		target := seedUserInGroup(t, store, "target", g.ID)
		req := seedQuotaRequest(t, store, target, requesterID, quotaRequestMonthKey(), unit, amount, g.ID)
		return &stepServer{srv: srv, store: store, token: adminToken, groupID: g.ID}, req
	}

	t.Run("unit changed to token", func(t *testing.T) {
		s, req := newPending(t, `[{"mode":"month","limit":100,"unit":"cost"}]`, quota.UnitCost, 10)
		setQuotaRequestGroupRules(t, s.store, s.groupID, `[{"mode":"month","limit":1000}]`)
		status, body := doRequest(t, s.srv, http.MethodPost, quotaRequestApprovePath(req.ID), s.token, nil)
		assertStatus(t, status, http.StatusConflict, body)
		assertQuotaRequestMessage(t, body, ruleChangedMessage)
		assertQuotaRequestPending(t, s.store, req.ID)
	})

	t.Run("monthly rule removed", func(t *testing.T) {
		s, req := newPending(t, `[{"mode":"month","limit":100,"unit":"cost"}]`, quota.UnitCost, 10)
		setQuotaRequestGroupRules(t, s.store, s.groupID, `[{"mode":"day","limit":1000}]`)
		status, body := doRequest(t, s.srv, http.MethodPost, quotaRequestApprovePath(req.ID), s.token, nil)
		assertStatus(t, status, http.StatusConflict, body)
		assertQuotaRequestMessage(t, body, ruleChangedMessage)
		assertQuotaRequestPending(t, s.store, req.ID)
	})

	t.Run("monthly rule becomes unlimited", func(t *testing.T) {
		s, req := newPending(t, `[{"mode":"month","limit":100,"unit":"cost"}]`, quota.UnitCost, 10)
		setQuotaRequestGroupRules(t, s.store, s.groupID, `[{"mode":"month","limit":-1,"unit":"cost"}]`)
		status, body := doRequest(t, s.srv, http.MethodPost, quotaRequestApprovePath(req.ID), s.token, nil)
		assertStatus(t, status, http.StatusConflict, body)
		assertQuotaRequestMessage(t, body, ruleChangedMessage)
		assertQuotaRequestPending(t, s.store, req.ID)
	})

	t.Run("target user missing", func(t *testing.T) {
		srv, store, adminToken := newAdminServer(t)
		setQuotaRequestUnitCost(t, store)
		g := createGroup(t, srv, adminToken, "group-missing", `[{"mode":"month","limit":100,"unit":"cost"}]`)
		requesterID, _ := seedUser(t, store, "requester", model.RoleUser, true)
		req := seedQuotaRequest(t, store, 999999, requesterID, quotaRequestMonthKey(), quota.UnitCost, 10, g.ID)
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(req.ID), adminToken, nil)
		assertStatus(t, status, http.StatusConflict, body)
		assertQuotaRequestMessage(t, body, ruleChangedMessage)
		assertQuotaRequestPending(t, store, req.ID)
	})

	t.Run("approved amounts push request over token cap", func(t *testing.T) {
		srv, store, adminToken := newAdminServer(t)
		g := createGroup(t, srv, adminToken, "group-cap",
			fmt.Sprintf(`[{"mode":"month","limit":%d}]`, quota.MaxTokenIncreaseLimit-30))
		target := seedUserInGroup(t, store, "target", g.ID)
		requesterID, _ := seedUser(t, store, "requester", model.RoleUser, true)
		month := quotaRequestMonthKey()
		// 本月已通过 token 20：当前限额 = (cap-30)+20 = cap-10。
		seedApprovedQuotaRequest(t, store, target, requesterID, month, quota.UnitToken, 20, g.ID)
		// 提交时 cap-30+20 <= cap 合法；审批时 cap-10+20 > cap 应拒绝。
		req := seedQuotaRequest(t, store, target, requesterID, month, quota.UnitToken, 20, g.ID)
		status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(req.ID), adminToken, nil)
		assertStatus(t, status, http.StatusConflict, body)
		assertQuotaRequestMessage(t, body, "amount exceeds maximum allowed limit")
		assertQuotaRequestPending(t, store, req.ID)
	})
}

// TestQuotaRequestAudit 覆盖审批成功写入审计行（资源类型/动作/资源 ID 与字段变更），
// 以及列表读接口不写审计。
func TestQuotaRequestAudit(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	setQuotaRequestUnitCost(t, store)
	g := createGroup(t, srv, adminToken, "group-audit", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	requesterID, _ := seedUser(t, store, "requester", model.RoleUser, true)
	targetID := seedUserInGroup(t, store, "target", g.ID)
	otherTargetID := seedUserInGroup(t, store, "target-other", g.ID)
	month := quotaRequestMonthKey()

	req := seedQuotaRequest(t, store, targetID, requesterID, month, quota.UnitCost, 10, g.ID)
	status, body := doRequest(t, srv, http.MethodPost, quotaRequestApprovePath(req.ID), adminToken,
		map[string]any{"note": "approved note"})
	assertStatus(t, status, http.StatusOK, body)

	rows, _, err := store.ListAdminAuditLogs(context.Background(), model.AdminAuditLogFilter{Page: 1, PageSize: 100})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	var found *model.AdminAuditLog
	count := 0
	for i := range rows {
		row := rows[i]
		if row.ResourceType == "quota_request" && row.Action == "update" && row.ResourceID == req.ID {
			count++
			if found == nil {
				found = &rows[i]
			}
		}
	}
	if count != 1 {
		t.Fatalf("quota_request update audit rows for id %d = %d, want 1; rows: %+v", req.ID, count, rows)
	}
	if found.ActorUsername != "root" {
		t.Errorf("audit actor_username: want root, got %q", found.ActorUsername)
	}
	changes := decodeAuditChanges(t, *found)
	if got := auditChangeByField(t, changes, "status")["after"]; got != model.QuotaRequestStatusApproved {
		t.Errorf("audit status after: want approved, got %v", got)
	}
	if got := auditChangeByField(t, changes, "approver_note")["after"]; got != "approved note" {
		t.Errorf("audit approver_note after: want %q, got %v", "approved note", got)
	}

	// 读接口不写审计：列表请求前后审计行总数不变。
	beforeList := len(loadAuditRows(t, store, model.AdminAuditLogFilter{Page: 1, PageSize: 100}))
	status, body = doRequest(t, srv, http.MethodGet, "/admin/quota-requests", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if afterList := len(loadAuditRows(t, store, model.AdminAuditLogFilter{Page: 1, PageSize: 100})); afterList != beforeList {
		t.Errorf("list must not write audit: before=%d after=%d", beforeList, afterList)
	}

	// 拒绝成功同样写审计（状态为 rejected）。
	reqReject := seedQuotaRequest(t, store, otherTargetID, requesterID, month, quota.UnitCost, 10, g.ID)
	status, body = doRequest(t, srv, http.MethodPost, quotaRequestRejectPath(reqReject.ID), adminToken,
		map[string]any{"note": "rejected note"})
	assertStatus(t, status, http.StatusOK, body)
	rejectRows, _, err := store.ListAdminAuditLogs(context.Background(), model.AdminAuditLogFilter{Page: 1, PageSize: 100})
	if err != nil {
		t.Fatalf("list audit logs after reject: %v", err)
	}
	var rejectFound *model.AdminAuditLog
	for i := range rejectRows {
		row := rejectRows[i]
		if row.ResourceType == "quota_request" && row.Action == "update" && row.ResourceID == reqReject.ID {
			rejectFound = &rejectRows[i]
			break
		}
	}
	if rejectFound == nil {
		t.Fatalf("missing reject audit row for id %d", reqReject.ID)
	}
	rejectChanges := decodeAuditChanges(t, *rejectFound)
	if got := auditChangeByField(t, rejectChanges, "status")["after"]; got != model.QuotaRequestStatusRejected {
		t.Errorf("reject audit status after: want rejected, got %v", got)
	}
	if got := auditChangeByField(t, rejectChanges, "approver_note")["after"]; got != "rejected note" {
		t.Errorf("reject audit approver_note after: want %q, got %v", "rejected note", got)
	}
}

// stepServer 汇总单个子测试的服务端与目标分组信息。
type stepServer struct {
	srv     *httptest.Server
	store   *model.Store
	token   string
	groupID uint
}
