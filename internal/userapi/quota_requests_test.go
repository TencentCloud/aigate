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

package userapi_test

// 提额申请用户面接口测试：列表与资格、提交校验、项目目标与撤回。

import (
	"context"
	"fmt"
	"net/http"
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

type monthlyIncreaseResp struct {
	Eligible       bool   `json:"eligible"`
	Unit           string `json:"unit"`
	Limit          int    `json:"limit"`
	ApprovedAmount int64  `json:"approved_amount"`
}

type quotaRequestListResp struct {
	Requests         []quotaRequestResp  `json:"requests"`
	MonthlyIncrease  monthlyIncreaseResp `json:"monthly_increase"`
	PlatformCurrency string              `json:"platform_currency"`
}

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

// currentMonthKey 返回当前业务月键（与接口口径一致）。
func currentMonthKey() string { return quota.MonthKey(time.Now()) }

// previousMonthKey 返回上一个业务月键（按业务时区从当前月减一月）。
func previousMonthKey() string {
	now := time.Now().In(model.BusinessLocation())
	return time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, now.Location()).Format("2006-01")
}

// seedPendingQuotaRequest 直接经 model 层写入一张待审批申请单。
func seedPendingQuotaRequest(
	t *testing.T,
	store *model.Store,
	targetUserID, requesterUserID uint,
	month, unit string,
	amount int64,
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
) *model.QuotaRequest {
	t.Helper()
	req := seedPendingQuotaRequest(t, store, targetUserID, requesterUserID, month, unit, amount)
	ok, err := store.ApproveQuotaRequest(context.Background(), req.ID, requesterUserID, "", time.Now())
	if err != nil {
		t.Fatalf("approve quota request: %v", err)
	}
	if !ok {
		t.Fatalf("approve quota request = false, want true")
	}
	return req
}

// bindGroupAdmin 为分组绑定一个可用 group_admin（供路由断言使用）。
func bindGroupAdmin(t *testing.T, store *model.Store, groupID uint) {
	t.Helper()
	adminID, _ := seedUser(t, store, "group-admin-"+itoa(groupID), model.RoleGroupAdmin, groupID, true)
	if err := store.ReplaceGroupAdmins(context.Background(), groupID, []uint{adminID}); err != nil {
		t.Fatalf("replace group admins: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 用例
// ---------------------------------------------------------------------------

// TestQuotaRequestListAndEligibility 覆盖列表与月度可提额资格：
// 空列表、默认/自定义平台币种、已通过追加叠加、祖先 cap 不参与资格、上月 pending 派生 expired。
func TestQuotaRequestListAndEligibility(t *testing.T) {
	srv, store := newTestServer(t)
	gid := seedGroup(t, store, "team-month", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	uid, token := seedUser(t, store, "alice", model.RoleUser, gid, true)
	month := currentMonthKey()

	// 初始：无申请（空数组而非 null）、可提额、平台币种默认 CNY。
	status, body := doRequest(t, srv, http.MethodGet, "/api/user/quota-requests", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[quotaRequestListResp](t, body)
	if got.Requests == nil || len(got.Requests) != 0 {
		t.Fatalf("requests: want non-nil empty slice, got %#v", got.Requests)
	}
	wantIncrease := monthlyIncreaseResp{Eligible: true, Unit: "cost", Limit: 100, ApprovedAmount: 0}
	if got.MonthlyIncrease != wantIncrease {
		t.Errorf("monthly_increase: want %+v, got %+v", wantIncrease, got.MonthlyIncrease)
	}
	if got.PlatformCurrency != "CNY" {
		t.Errorf("platform_currency: want CNY, got %q", got.PlatformCurrency)
	}

	// 平台币种取自 settings.platform_currency。
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"platform_currency": "JPY"}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/quota-requests", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[quotaRequestListResp](t, body); got.PlatformCurrency != "JPY" {
		t.Errorf("platform_currency: want JPY after settings update, got %q", got.PlatformCurrency)
	}

	// 本月已通过 cost 30：limit 130、approved_amount 30，列表含该条申请与名称字段。
	approved := seedApprovedQuotaRequest(t, store, uid, uid, month, quota.UnitCost, 30)
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/quota-requests", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[quotaRequestListResp](t, body)
	wantIncrease = monthlyIncreaseResp{Eligible: true, Unit: "cost", Limit: 130, ApprovedAmount: 30}
	if got.MonthlyIncrease != wantIncrease {
		t.Errorf("monthly_increase: want %+v, got %+v", wantIncrease, got.MonthlyIncrease)
	}
	if len(got.Requests) != 1 {
		t.Fatalf("requests: want 1, got %d, response: %s", len(got.Requests), body)
	}
	item := got.Requests[0]
	if item.ID != approved.ID || item.TargetUserID != uid || item.TargetType != "user" ||
		item.TargetName != "alice" || item.RequesterUserID != uid || item.RequesterName != "alice" {
		t.Errorf("request identity mismatch, got %+v", item)
	}
	if item.Month != month || item.Unit != "cost" || item.Amount != 30 || item.Reason != "seed" ||
		item.Status != "approved" {
		t.Errorf("request fields mismatch, got %+v", item)
	}
	if item.RoutedGroupID != 0 || item.RoutedGroupName != "" {
		t.Errorf("routed group: want 0/empty, got %d/%q", item.RoutedGroupID, item.RoutedGroupName)
	}
	if item.ApproverUserID != uid || item.ApproverName != "alice" || item.DecidedAt == nil || item.CreatedAt == "" {
		t.Errorf("approver/time fields mismatch, got %+v", item)
	}

	// 上月 pending 记录：列表含所有状态，过期按当前业务月派生为 expired。
	expired := seedPendingQuotaRequest(t, store, uid, uid, previousMonthKey(), quota.UnitCost, 10)
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/quota-requests", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[quotaRequestListResp](t, body)
	if len(got.Requests) != 2 {
		t.Fatalf("requests: want 2, got %d, response: %s", len(got.Requests), body)
	}
	byID := make(map[uint]quotaRequestResp, len(got.Requests))
	for _, r := range got.Requests {
		byID[r.ID] = r
	}
	if r, ok := byID[expired.ID]; !ok || r.Status != "expired" {
		t.Errorf("previous-month pending: want status expired, got %+v (found=%v)", r, ok)
	}
	if r, ok := byID[approved.ID]; !ok || r.Status != "approved" {
		t.Errorf("current-month approved: want status approved, got %+v (found=%v)", r, ok)
	}

	t.Run("ancestor cap only is not eligible", func(t *testing.T) {
		srv, store := newTestServer(t)
		parent := &model.Group{
			Name:                "cap-parent",
			MemberTokenQuotaCap: `[{"mode":"month","limit":500,"unit":"cost"}]`,
		}
		if err := store.CreateGroup(context.Background(), parent); err != nil {
			t.Fatalf("create parent group: %v", err)
		}
		child := &model.Group{Name: "cap-child", ParentGroupID: parent.ID}
		if err := store.CreateGroup(context.Background(), child); err != nil {
			t.Fatalf("create child group: %v", err)
		}
		_, token := seedUser(t, store, "bob", model.RoleUser, child.ID, true)

		status, body := doRequest(t, srv, http.MethodGet, "/api/user/quota-requests", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[quotaRequestListResp](t, body); got.MonthlyIncrease.Eligible {
			t.Errorf("ancestor member_token_quota_cap must not grant eligibility, got %+v", got.MonthlyIncrease)
		}
	})
}

// TestQuotaRequestCreateValidation 覆盖提交校验顺序与文案、成功创建、重复提交冲突，
// 以及 ?user_id= 不被接受为代提交目标。
func TestQuotaRequestCreateValidation(t *testing.T) {
	srv, store := newTestServer(t)
	const basePath = "/api/user/quota-requests"

	costGroup := seedGroup(t, store, "team-cost", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	bindGroupAdmin(t, store, costGroup)
	uidValid, tokenValid := seedUser(t, store, "alice", model.RoleUser, costGroup, true)

	dayGroup := seedGroup(t, store, "team-day", `[{"mode":"day","limit":1000}]`)
	_, tokenDayOnly := seedUser(t, store, "dave", model.RoleUser, dayGroup, true)

	unlimitedGroup := seedGroup(t, store, "team-unlimited", `[{"mode":"month","limit":-1,"unit":"cost"}]`)
	_, tokenUnlimited := seedUser(t, store, "erin", model.RoleUser, unlimitedGroup, true)

	tokenGroup := seedGroup(t, store, "team-token",
		fmt.Sprintf(`[{"mode":"month","limit":%d}]`, quota.MaxTokenIncreaseLimit-10))
	_, tokenTokenCap := seedUser(t, store, "frank", model.RoleUser, tokenGroup, true)

	paID, paToken := seedUser(t, store, "proj-admin", model.RoleProjectAdmin, 0, true)
	projectID := seedProject(t, store, "proj-a", costGroup)
	bindProjectAdmins(t, store, projectID, paID)
	otherProjectID := seedProject(t, store, "proj-b", costGroup)

	cases := []struct {
		name         string
		token        string
		path         string
		body         any
		wantStatus   int
		wantMessage  string
		wantContains string
	}{
		{
			name: "zero amount", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": 0, "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantMessage: "amount must be positive",
		},
		{
			name: "negative amount", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": -1, "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantMessage: "amount must be positive",
		},
		{
			name: "missing reason", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": 10, "reason": ""},
			wantStatus: http.StatusBadRequest, wantMessage: "reason is required",
		},
		{
			name: "blank reason", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": 10, "reason": "   "},
			wantStatus: http.StatusBadRequest, wantMessage: "reason is required",
		},
		{
			name: "reason too long", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": 10, "reason": strings.Repeat("a", 501)},
			wantStatus: http.StatusBadRequest, wantMessage: "reason is too long",
		},
		{
			name: "no monthly rule", token: tokenDayOnly, path: basePath,
			body:       map[string]any{"amount": 10, "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantMessage: "target has no monthly quota rule",
		},
		{
			name: "unlimited monthly rule", token: tokenUnlimited, path: basePath,
			body:       map[string]any{"amount": 10, "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantMessage: "monthly quota is unlimited",
		},
		{
			name: "cost exceeds cap", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": int64(quota.MaxCostLimit), "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantMessage: "amount exceeds maximum allowed limit",
		},
		{
			name: "token exceeds cap", token: tokenTokenCap, path: basePath,
			body:       map[string]any{"amount": 20, "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantMessage: "amount exceeds maximum allowed limit",
		},
		{
			name: "non-integer amount rejected", token: tokenValid, path: basePath,
			body:       map[string]any{"amount": 1.5, "reason": "need more"},
			wantStatus: http.StatusBadRequest, wantContains: "invalid json body",
		},
		{
			name: "unbound project", token: paToken, path: basePath + "?project_id=" + itoa(otherProjectID),
			body:       map[string]any{"amount": 10, "reason": "need more"},
			wantStatus: http.StatusNotFound, wantMessage: "project not found",
		},
		{
			name: "regular user with project_id", token: tokenValid, path: basePath + "?project_id=" + itoa(projectID),
			body:       map[string]any{"amount": 10, "reason": "need more"},
			wantStatus: http.StatusForbidden, wantMessage: "insufficient role",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPost, tc.path, tc.token, tc.body)
			assertStatus(t, status, tc.wantStatus, body)
			msg := mustDecode[errBodyResp](t, body).Error.Message
			if tc.wantMessage != "" && msg != tc.wantMessage {
				t.Errorf("error message: want %q, got %q", tc.wantMessage, msg)
			}
			if tc.wantContains != "" && !strings.Contains(msg, tc.wantContains) {
				t.Errorf("error message: want to contain %q, got %q", tc.wantContains, msg)
			}
		})
	}

	t.Run("success and duplicate", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPost, basePath, tokenValid,
			map[string]any{"amount": 10, "reason": "  need more quota  "})
		assertStatus(t, status, http.StatusCreated, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.Month != currentMonthKey() {
			t.Errorf("month: want %s, got %q", currentMonthKey(), got.Month)
		}
		if got.Unit != "cost" || got.Amount != 10 || got.Status != "pending" {
			t.Errorf("unit/amount/status mismatch, got %+v", got)
		}
		if got.Reason != "need more quota" {
			t.Errorf("reason: want trimmed %q, got %q", "need more quota", got.Reason)
		}
		if got.TargetUserID != uidValid || got.RequesterUserID != uidValid {
			t.Errorf("target/requester: want self %d, got target=%d requester=%d",
				uidValid, got.TargetUserID, got.RequesterUserID)
		}
		if got.TargetType != "user" || got.TargetName != "alice" || got.RequesterName != "alice" {
			t.Errorf("name fields mismatch, got %+v", got)
		}
		if got.RoutedGroupID != costGroup || got.RoutedGroupName != "team-cost" {
			t.Errorf("routed group: want %d/team-cost, got %d/%q",
				costGroup, got.RoutedGroupID, got.RoutedGroupName)
		}
		if got.ApproverUserID != 0 || got.ApproverName != "" || got.ApproverNote != "" || got.DecidedAt != nil {
			t.Errorf("approver fields should be empty for fresh request, got %+v", got)
		}
		if got.CreatedAt == "" {
			t.Errorf("created_at should be set, got %+v", got)
		}

		// 同目标同月再次提交：唯一索引兜底映射 409。
		status, body = doRequest(t, srv, http.MethodPost, basePath, tokenValid,
			map[string]any{"amount": 5, "reason": "again"})
		assertStatus(t, status, http.StatusConflict, body)
		if msg := mustDecode[errBodyResp](t, body).Error.Message; msg !=
			"a pending quota request already exists for this target this month" {
			t.Errorf("conflict message mismatch: %q", msg)
		}
	})

	t.Run("reason length counts runes", func(t *testing.T) {
		gid := seedGroup(t, store, "team-runes", `[{"mode":"month","limit":10,"unit":"cost"}]`)
		_, token := seedUser(t, store, "grace", model.RoleUser, gid, true)
		longReason := strings.Repeat("额", 500)
		status, body := doRequest(t, srv, http.MethodPost, basePath, token,
			map[string]any{"amount": 1, "reason": longReason})
		assertStatus(t, status, http.StatusCreated, body)
		if got := mustDecode[quotaRequestResp](t, body); got.Reason != longReason {
			t.Errorf("reason: want 500 runes preserved, got %q", got.Reason)
		}
	})

	t.Run("user_id is not honored as target", func(t *testing.T) {
		// 管理员携带 ?user_id= 仍只为自己提交。
		adminGroup := seedGroup(t, store, "team-admin-self", `[{"mode":"month","limit":100,"unit":"cost"}]`)
		adminID, adminToken := seedUser(t, store, "root-self", model.RoleAdmin, adminGroup, true)
		status, body := doRequest(t, srv, http.MethodPost, basePath+"?user_id="+itoa(uidValid), adminToken,
			map[string]any{"amount": 10, "reason": "self"})
		assertStatus(t, status, http.StatusCreated, body)
		got := mustDecode[quotaRequestResp](t, body)
		if got.TargetUserID != adminID || got.RequesterUserID != adminID {
			t.Errorf("admin with user_id must still target self (%d), got target=%d requester=%d",
				adminID, got.TargetUserID, got.RequesterUserID)
		}

		// 普通用户携带 ?user_id= 同样只为自己提交。
		userGroup := seedGroup(t, store, "team-user-self", `[{"mode":"month","limit":100,"unit":"cost"}]`)
		userID, userToken := seedUser(t, store, "henry-self", model.RoleUser, userGroup, true)
		status, body = doRequest(t, srv, http.MethodPost, basePath+"?user_id="+itoa(adminID), userToken,
			map[string]any{"amount": 10, "reason": "self"})
		assertStatus(t, status, http.StatusCreated, body)
		got = mustDecode[quotaRequestResp](t, body)
		if got.TargetUserID != userID || got.RequesterUserID != userID {
			t.Errorf("user with user_id must still target self (%d), got target=%d requester=%d",
				userID, got.TargetUserID, got.RequesterUserID)
		}

		// 管理员的 user_id 参数未被当作代提交目标：其名下仅有自己的那张申请。
		status, body = doRequest(t, srv, http.MethodGet, basePath+"?user_id="+itoa(adminID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		list := mustDecode[quotaRequestListResp](t, body)
		if len(list.Requests) != 1 || list.Requests[0].TargetUserID != adminID {
			t.Errorf("admin must only have own request, got %+v", list.Requests)
		}
	})
}

// TestQuotaRequestProjectTarget 覆盖项目目标提交：绑定项目成功并按项目分组路由、
// 非绑定项目 404，以及解绑后不可查看但原提交人仍可撤回。
func TestQuotaRequestProjectTarget(t *testing.T) {
	srv, store := newTestServer(t)
	gid := seedGroup(t, store, "team-project", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	bindGroupAdmin(t, store, gid)
	paID, paToken := seedUser(t, store, "proj-admin", model.RoleProjectAdmin, 0, true)
	projectID := seedProject(t, store, "proj-a", gid)
	bindProjectAdmins(t, store, projectID, paID)
	otherProjectID := seedProject(t, store, "proj-b", gid)

	// 项目管理员为绑定项目提交成功：目标为项目，路由用项目所在分组。
	status, body := doRequest(t, srv, http.MethodPost, "/api/user/quota-requests?project_id="+itoa(projectID), paToken,
		map[string]any{"amount": 50, "reason": "project needs more"})
	assertStatus(t, status, http.StatusCreated, body)
	got := mustDecode[quotaRequestResp](t, body)
	if got.TargetUserID != projectID || got.TargetType != "project" || got.TargetName != "proj-a" {
		t.Errorf("target: want project %d/proj-a, got %+v", projectID, got)
	}
	if got.RequesterUserID != paID || got.RequesterName != "proj-admin" {
		t.Errorf("requester: want %d/proj-admin, got %+v", paID, got)
	}
	if got.RoutedGroupID != gid || got.RoutedGroupName != "team-project" {
		t.Errorf("routed group: want %d/team-project, got %d/%q", gid, got.RoutedGroupID, got.RoutedGroupName)
	}
	if got.Unit != "cost" || got.Amount != 50 || got.Status != "pending" || got.Month != currentMonthKey() {
		t.Errorf("request fields mismatch, got %+v", got)
	}

	// 非绑定项目：不能提交，也不能查看。
	for _, tc := range []struct {
		method string
		body   any
	}{
		{method: http.MethodPost, body: map[string]any{"amount": 10, "reason": "x"}},
		{method: http.MethodGet},
	} {
		status, body := doRequest(t, srv, tc.method, "/api/user/quota-requests?project_id="+itoa(otherProjectID), paToken, tc.body)
		assertStatus(t, status, http.StatusNotFound, body)
		if msg := mustDecode[errBodyResp](t, body).Error.Message; msg != "project not found" {
			t.Errorf("%s unbound project message: want project not found, got %q", tc.method, msg)
		}
	}

	// 绑定仍在时可按项目查看列表与资格。
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/quota-requests?project_id="+itoa(projectID), paToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[quotaRequestListResp](t, body)
	if len(list.Requests) != 1 || list.Requests[0].ID != got.ID {
		t.Errorf("project list: want the submitted request only, got %+v", list.Requests)
	}
	wantIncrease := monthlyIncreaseResp{Eligible: true, Unit: "cost", Limit: 100}
	if list.MonthlyIncrease != wantIncrease {
		t.Errorf("project monthly_increase: want %+v, got %+v", wantIncrease, list.MonthlyIncrease)
	}

	// 提交后清空项目管理员绑定：查看 404，但原提交人仍可撤回自己提交的那张。
	if err := store.ReplaceProjectAdmins(context.Background(), projectID, nil); err != nil {
		t.Fatalf("clear project admins: %v", err)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/quota-requests?project_id="+itoa(projectID), paToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/quota-requests/"+itoa(got.ID)+"/withdraw", paToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	withdrawn := mustDecode[quotaRequestResp](t, body)
	if withdrawn.ID != got.ID || withdrawn.Status != "withdrawn" {
		t.Errorf("withdraw response: want id=%d status=withdrawn, got %+v", got.ID, withdrawn)
	}
	if withdrawn.TargetUserID != projectID || withdrawn.TargetType != "project" || withdrawn.TargetName != "proj-a" {
		t.Errorf("withdrawn target fields mismatch, got %+v", withdrawn)
	}
}

// TestQuotaRequestWithdraw 覆盖撤回：非法 id 400、他人/不存在 404、非 pending 409、
// 上月 pending 409 expired、成功撤回返回重读后的 withdrawn 单。
func TestQuotaRequestWithdraw(t *testing.T) {
	srv, store := newTestServer(t)
	gid := seedGroup(t, store, "team-month", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	aliceID, aliceToken := seedUser(t, store, "alice", model.RoleUser, gid, true)
	_, bobToken := seedUser(t, store, "bob", model.RoleUser, gid, true)
	withdrawPath := func(id uint) string {
		return "/api/user/quota-requests/" + itoa(id) + "/withdraw"
	}
	create := func() quotaRequestResp {
		t.Helper()
		status, body := doRequest(t, srv, http.MethodPost, "/api/user/quota-requests", aliceToken,
			map[string]any{"amount": 10, "reason": "need more"})
		assertStatus(t, status, http.StatusCreated, body)
		return mustDecode[quotaRequestResp](t, body)
	}

	first := create()

	// 非法 id → 400。
	for _, path := range []string{"/api/user/quota-requests/abc/withdraw", "/api/user/quota-requests/0/withdraw"} {
		status, body := doRequest(t, srv, http.MethodPost, path, aliceToken, nil)
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := mustDecode[errBodyResp](t, body).Error.Message; msg != "invalid quota request id" {
			t.Errorf("invalid id message: want invalid quota request id, got %q", msg)
		}
	}

	// 他人撤回与不存在的 id 统一 404。
	status, body := doRequest(t, srv, http.MethodPost, withdrawPath(first.ID), bobToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := mustDecode[errBodyResp](t, body).Error.Message; msg != "quota request not found" {
		t.Errorf("other user withdraw message: want quota request not found, got %q", msg)
	}
	status, body = doRequest(t, srv, http.MethodPost, withdrawPath(first.ID+1000), aliceToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)

	// 本人撤回成功：响应与库内均为 withdrawn，且不写审批人与决定时间。
	status, body = doRequest(t, srv, http.MethodPost, withdrawPath(first.ID), aliceToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[quotaRequestResp](t, body)
	if got.ID != first.ID || got.Status != "withdrawn" {
		t.Errorf("withdraw response: want id=%d status=withdrawn, got %+v", first.ID, got)
	}
	if got.ApproverUserID != 0 || got.ApproverName != "" || got.DecidedAt != nil {
		t.Errorf("withdraw must not write approver fields, got %+v", got)
	}
	stored, err := store.GetQuotaRequestByID(context.Background(), first.ID)
	if err != nil {
		t.Fatalf("get withdrawn request: %v", err)
	}
	if stored.Status != model.QuotaRequestStatusWithdrawn || stored.PendingKey != nil ||
		stored.ApproverUserID != 0 || stored.DecidedAt != nil {
		t.Errorf("stored withdrawn request mismatch, got %+v", stored)
	}

	// 已撤回再次撤回：409 no longer pending。
	status, body = doRequest(t, srv, http.MethodPost, withdrawPath(first.ID), aliceToken, nil)
	assertStatus(t, status, http.StatusConflict, body)
	if msg := mustDecode[errBodyResp](t, body).Error.Message; msg != "quota request is no longer pending" {
		t.Errorf("withdraw again message: want quota request is no longer pending, got %q", msg)
	}

	// 已通过（非 pending）不可撤回：409 no longer pending。
	second := create()
	ok, err := store.ApproveQuotaRequest(context.Background(), second.ID, aliceID, "", time.Now())
	if err != nil || !ok {
		t.Fatalf("approve second request: ok=%v err=%v", ok, err)
	}
	status, body = doRequest(t, srv, http.MethodPost, withdrawPath(second.ID), aliceToken, nil)
	assertStatus(t, status, http.StatusConflict, body)
	if msg := mustDecode[errBodyResp](t, body).Error.Message; msg != "quota request is no longer pending" {
		t.Errorf("withdraw approved message: want quota request is no longer pending, got %q", msg)
	}

	// 上月 pending（派生 expired）不可撤回：409 expired。
	previous := seedPendingQuotaRequest(t, store, aliceID, aliceID, previousMonthKey(), quota.UnitCost, 10)
	status, body = doRequest(t, srv, http.MethodPost, withdrawPath(previous.ID), aliceToken, nil)
	assertStatus(t, status, http.StatusConflict, body)
	if msg := mustDecode[errBodyResp](t, body).Error.Message; msg != "quota request expired" {
		t.Errorf("withdraw expired message: want quota request expired, got %q", msg)
	}
}
