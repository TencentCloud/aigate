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

package model_test

import (
	"testing"
	"time"

	"aigate/internal/model"
)

// TestQuotaRequestStoreLifecycle 覆盖申请单的创建、同目标同月唯一待审批约束、
// 审批、撤回、已通过金额汇总、目标列表排序与派生状态。
func TestQuotaRequestStoreLifecycle(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	target := mustCreateUser(t, store, "request-target")
	requester := mustCreateUser(t, store, "request-requester")
	approver := mustCreateUser(t, store, "request-approver")

	ptr := func(s string) *string { return &s }

	req := &model.QuotaRequest{
		TargetUserID:    target.ID,
		RequesterUserID: requester.ID,
		Month:           "2026-12",
		Unit:            "cost",
		Amount:          100,
		Reason:          "need more",
		Status:          model.QuotaRequestStatusPending,
		PendingKey:      ptr("2026-12"),
	}
	if err := store.CreateQuotaRequest(ctx, req); err != nil {
		t.Fatalf("CreateQuotaRequest: %v", err)
	}
	if req.ID == 0 {
		t.Fatal("CreateQuotaRequest did not assign an ID")
	}

	// 同目标同月再插入一张待审批申请：唯一键冲突应可由 model.IsDuplicated 判定。
	dup := &model.QuotaRequest{
		TargetUserID:    target.ID,
		RequesterUserID: requester.ID,
		Month:           "2026-12",
		Unit:            "cost",
		Amount:          50,
		Reason:          "duplicate",
		Status:          model.QuotaRequestStatusPending,
		PendingKey:      ptr("2026-12"),
	}
	if err := store.CreateQuotaRequest(ctx, dup); err == nil {
		t.Fatal("CreateQuotaRequest(duplicate pending): expected error, got nil")
	} else if !model.IsDuplicated(err) {
		t.Fatalf("CreateQuotaRequest(duplicate pending): error %v is not reported as duplicated", err)
	}

	decidedAt := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ok, err := store.ApproveQuotaRequest(ctx, req.ID, approver.ID, "ok", decidedAt)
	if err != nil {
		t.Fatalf("ApproveQuotaRequest: %v", err)
	}
	if !ok {
		t.Fatal("ApproveQuotaRequest = false, want true")
	}

	approved, err := store.GetQuotaRequestByID(ctx, req.ID)
	if err != nil {
		t.Fatalf("GetQuotaRequestByID(approved): %v", err)
	}
	if approved.Status != model.QuotaRequestStatusApproved {
		t.Errorf("approved.Status = %q, want %q", approved.Status, model.QuotaRequestStatusApproved)
	}
	if approved.ApproverUserID != approver.ID {
		t.Errorf("approved.ApproverUserID = %d, want %d", approved.ApproverUserID, approver.ID)
	}
	if approved.ApproverNote != "ok" {
		t.Errorf("approved.ApproverNote = %q, want %q", approved.ApproverNote, "ok")
	}
	if approved.DecidedAt == nil || !approved.DecidedAt.Equal(decidedAt) {
		t.Errorf("approved.DecidedAt = %v, want %v", approved.DecidedAt, decidedAt)
	}
	if approved.PendingKey != nil {
		t.Errorf("approved.PendingKey = %v, want nil", *approved.PendingKey)
	}

	// 待审批键释放后，同目标同月可再提交一张。
	second := &model.QuotaRequest{
		TargetUserID:    target.ID,
		RequesterUserID: requester.ID,
		Month:           "2026-12",
		Unit:            "cost",
		Amount:          20,
		Reason:          "again",
		Status:          model.QuotaRequestStatusPending,
		PendingKey:      ptr("2026-12"),
	}
	if err := store.CreateQuotaRequest(ctx, second); err != nil {
		t.Fatalf("CreateQuotaRequest(second pending): %v", err)
	}

	ok, err = store.WithdrawQuotaRequest(ctx, second.ID)
	if err != nil {
		t.Fatalf("WithdrawQuotaRequest(first): %v", err)
	}
	if !ok {
		t.Fatal("WithdrawQuotaRequest(first) = false, want true")
	}
	ok, err = store.WithdrawQuotaRequest(ctx, second.ID)
	if err != nil {
		t.Fatalf("WithdrawQuotaRequest(second): %v", err)
	}
	if ok {
		t.Fatal("WithdrawQuotaRequest(second) = true, want false")
	}

	withdrawn, err := store.GetQuotaRequestByID(ctx, second.ID)
	if err != nil {
		t.Fatalf("GetQuotaRequestByID(withdrawn): %v", err)
	}
	if withdrawn.Status != model.QuotaRequestStatusWithdrawn {
		t.Errorf("withdrawn.Status = %q, want %q", withdrawn.Status, model.QuotaRequestStatusWithdrawn)
	}
	if withdrawn.PendingKey != nil {
		t.Errorf("withdrawn.PendingKey = %v, want nil", *withdrawn.PendingKey)
	}

	// 汇总只统计已通过（approved）的金额，且按目标 + 月份 + 单位精确匹配。
	for _, tc := range []struct {
		name  string
		month string
		unit  string
		want  int64
	}{
		{"exact match", "2026-12", "cost", 100},
		{"other month", "2027-01", "cost", 0},
		{"other unit", "2026-12", "token", 0},
	} {
		got, err := store.SumApprovedQuotaRequestAmount(ctx, target.ID, tc.month, tc.unit)
		if err != nil {
			t.Fatalf("SumApprovedQuotaRequestAmount(%s): %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("SumApprovedQuotaRequestAmount(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	// 目标列表按最新在前（created_at DESC, id DESC）。
	list, err := store.ListQuotaRequestsByTarget(ctx, target.ID)
	if err != nil {
		t.Fatalf("ListQuotaRequestsByTarget: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListQuotaRequestsByTarget len = %d, want 2", len(list))
	}
	if list[0].ID != second.ID || list[1].ID != req.ID {
		t.Errorf("ListQuotaRequestsByTarget IDs = [%d, %d], want [%d, %d]", list[0].ID, list[1].ID, second.ID, req.ID)
	}

	// 派生状态：仅 pending 且月份早于当前业务月时为 expired。
	for _, tc := range []struct {
		name    string
		q       model.QuotaRequest
		current string
		want    string
	}{
		{
			"pending older month",
			model.QuotaRequest{Month: "2026-12", Status: model.QuotaRequestStatusPending},
			"2027-01",
			model.QuotaRequestStatusExpired,
		},
		{
			"pending current month",
			model.QuotaRequest{Month: "2026-12", Status: model.QuotaRequestStatusPending},
			"2026-12",
			model.QuotaRequestStatusPending,
		},
		{
			"approved older month",
			model.QuotaRequest{Month: "2026-12", Status: model.QuotaRequestStatusApproved},
			"2027-01",
			model.QuotaRequestStatusApproved,
		},
	} {
		if got := tc.q.EffectiveStatus(tc.current); got != tc.want {
			t.Errorf("EffectiveStatus(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestQuotaRequestDecisionOnlyOnce 覆盖决定的条件更新：只有 pending 能被同意或拒绝，
// 已被决定的申请再次决定返回 false 且状态不变。
func TestQuotaRequestDecisionOnlyOnce(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	target := mustCreateUser(t, store, "decide-target")
	requester := mustCreateUser(t, store, "decide-requester")
	approver := mustCreateUser(t, store, "decide-approver")

	newPending := func(month string) *model.QuotaRequest {
		t.Helper()
		key := month
		req := &model.QuotaRequest{
			TargetUserID:    target.ID,
			RequesterUserID: requester.ID,
			Month:           month,
			Unit:            "token",
			Amount:          10,
			Reason:          "decide once",
			Status:          model.QuotaRequestStatusPending,
			PendingKey:      &key,
		}
		if err := store.CreateQuotaRequest(ctx, req); err != nil {
			t.Fatalf("CreateQuotaRequest(%s): %v", month, err)
		}
		return req
	}

	decidedAt := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	first := newPending("2026-12")
	if ok, err := store.ApproveQuotaRequest(ctx, first.ID, approver.ID, "ok", decidedAt); err != nil {
		t.Fatalf("ApproveQuotaRequest(first): %v", err)
	} else if !ok {
		t.Fatal("ApproveQuotaRequest(first) = false, want true")
	}
	if ok, err := store.RejectQuotaRequest(ctx, first.ID, approver.ID, "late", decidedAt); err != nil {
		t.Fatalf("RejectQuotaRequest(already approved): %v", err)
	} else if ok {
		t.Fatal("RejectQuotaRequest(already approved) = true, want false")
	}
	again, err := store.GetQuotaRequestByID(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetQuotaRequestByID(first): %v", err)
	}
	if again.Status != model.QuotaRequestStatusApproved {
		t.Errorf("status after rejected decision = %q, want %q", again.Status, model.QuotaRequestStatusApproved)
	}
	if again.ApproverNote != "ok" {
		t.Errorf("approver note after rejected decision = %q, want %q", again.ApproverNote, "ok")
	}

	// 另一张已通过的申请：同意与拒绝都应返回 false。
	second := newPending("2026-11")
	if ok, err := store.ApproveQuotaRequest(ctx, second.ID, approver.ID, "ok", decidedAt); err != nil {
		t.Fatalf("ApproveQuotaRequest(second): %v", err)
	} else if !ok {
		t.Fatal("ApproveQuotaRequest(second) = false, want true")
	}
	if ok, err := store.ApproveQuotaRequest(ctx, second.ID, approver.ID, "again", decidedAt); err != nil {
		t.Fatalf("ApproveQuotaRequest(second again): %v", err)
	} else if ok {
		t.Fatal("ApproveQuotaRequest(second again) = true, want false")
	}
	if ok, err := store.RejectQuotaRequest(ctx, second.ID, approver.ID, "again", decidedAt); err != nil {
		t.Fatalf("RejectQuotaRequest(second): %v", err)
	} else if ok {
		t.Fatal("RejectQuotaRequest(second) = true, want false")
	}
	secondNow, err := store.GetQuotaRequestByID(ctx, second.ID)
	if err != nil {
		t.Fatalf("GetQuotaRequestByID(second): %v", err)
	}
	if secondNow.Status != model.QuotaRequestStatusApproved {
		t.Errorf("second status = %q, want %q", secondNow.Status, model.QuotaRequestStatusApproved)
	}

	// 拒绝成功路径：pending → rejected，写入审批人/备注/决定时间并释放待审批键；
	// 已拒绝的申请单之后不可再同意。
	third := newPending("2026-09")
	if ok, err := store.RejectQuotaRequest(ctx, third.ID, approver.ID, "no", decidedAt); err != nil {
		t.Fatalf("RejectQuotaRequest(third): %v", err)
	} else if !ok {
		t.Fatal("RejectQuotaRequest(third) = false, want true")
	}
	if ok, err := store.ApproveQuotaRequest(ctx, third.ID, approver.ID, "late", decidedAt); err != nil {
		t.Fatalf("ApproveQuotaRequest(already rejected): %v", err)
	} else if ok {
		t.Fatal("ApproveQuotaRequest(already rejected) = true, want false")
	}
	rejected, err := store.GetQuotaRequestByID(ctx, third.ID)
	if err != nil {
		t.Fatalf("GetQuotaRequestByID(third): %v", err)
	}
	if rejected.Status != model.QuotaRequestStatusRejected {
		t.Errorf("third status = %q, want %q", rejected.Status, model.QuotaRequestStatusRejected)
	}
	if rejected.ApproverUserID != approver.ID || rejected.ApproverNote != "no" {
		t.Errorf("third approver = (%d, %q), want (%d, %q)",
			rejected.ApproverUserID, rejected.ApproverNote, approver.ID, "no")
	}
	if rejected.DecidedAt == nil || !rejected.DecidedAt.Equal(decidedAt) {
		t.Errorf("third.DecidedAt = %v, want %v", rejected.DecidedAt, decidedAt)
	}
	if rejected.PendingKey != nil {
		t.Errorf("third.PendingKey = %v, want nil", *rejected.PendingKey)
	}
}

// mustCreateUserWithRole 入库一个指定角色的启用用户。
func mustCreateUserWithRole(t *testing.T, store *model.Store, name, role string) *model.User {
	t.Helper()
	u := &model.User{Username: name, Role: role}
	if err := store.CreateUser(testCtx(), u); err != nil {
		t.Fatalf("create user %q: %v", name, err)
	}
	return u
}

// TestQuotaRequestApproverGroup 覆盖审批人分组路由：沿组链叶→根找最近一个绑定了
// 可用 group_admin（存在、启用、角色为 group_admin、非申请人本人）的分组。
func TestQuotaRequestApproverGroup(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	requester := mustCreateUser(t, store, "route-requester")

	newChain := func(name string) (parent, child *model.Group) {
		t.Helper()
		parent = mustCreateGroup(t, store, &model.Group{Name: name + "-parent"})
		child = mustCreateGroup(t, store, &model.Group{Name: name + "-child", ParentGroupID: parent.ID})
		return parent, child
	}
	bind := func(groupID uint, userIDs ...uint) {
		t.Helper()
		if err := store.ReplaceGroupAdmins(ctx, groupID, userIDs); err != nil {
			t.Fatalf("ReplaceGroupAdmins(group %d): %v", groupID, err)
		}
	}
	route := func(name string, targetGroupID, requesterID uint, want uint) {
		t.Helper()
		got, err := store.QuotaRequestApproverGroup(ctx, targetGroupID, requesterID)
		if err != nil {
			t.Fatalf("QuotaRequestApproverGroup(%s): %v", name, err)
		}
		if got != want {
			t.Errorf("QuotaRequestApproverGroup(%s) = %d, want %d", name, got, want)
		}
	}

	// 子分组无绑定、父分组有可用 group_admin → 返回父分组。
	parent, child := newChain("empty-child")
	parentAdmin := mustCreateUserWithRole(t, store, "route-parent-admin", model.RoleGroupAdmin)
	bind(parent.ID, parentAdmin.ID)
	route("child without binding", child.ID, requester.ID, parent.ID)

	// 子分组有非申请人本人的 group_admin → 返回子分组（父分组同时有绑定也不越级）。
	parent, child = newChain("child-admin")
	parentAdmin = mustCreateUserWithRole(t, store, "route-parent-admin-2", model.RoleGroupAdmin)
	childAdmin := mustCreateUserWithRole(t, store, "route-child-admin", model.RoleGroupAdmin)
	bind(parent.ID, parentAdmin.ID)
	bind(child.ID, childAdmin.ID)
	route("child with own admin", child.ID, requester.ID, child.ID)

	// 子分组只绑定了申请人本人、父分组有可用 group_admin → 返回父分组。
	parent, child = newChain("self-only")
	selfAdmin := mustCreateUserWithRole(t, store, "route-self-admin", model.RoleGroupAdmin)
	parentAdmin = mustCreateUserWithRole(t, store, "route-parent-admin-3", model.RoleGroupAdmin)
	bind(child.ID, selfAdmin.ID)
	bind(parent.ID, parentAdmin.ID)
	route("child admin is requester", child.ID, selfAdmin.ID, parent.ID)

	// 子分组绑定的管理员被禁用、角色已不是 group_admin 或用户不存在 → 跳过并继续向上。
	parent, child = newChain("invalid-child-binding")
	disabledAdmin := mustCreateUserWithRole(t, store, "route-disabled-admin", model.RoleGroupAdmin)
	if _, err := store.UpdateUser(ctx, disabledAdmin.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable admin: %v", err)
	}
	plainUser := mustCreateUserWithRole(t, store, "route-plain-user", model.RoleUser)
	parentAdmin = mustCreateUserWithRole(t, store, "route-parent-admin-4", model.RoleGroupAdmin)
	bind(child.ID, disabledAdmin.ID, plainUser.ID, 999999)
	bind(parent.ID, parentAdmin.ID)
	route("disabled or non-admin or missing binding", child.ID, requester.ID, parent.ID)

	// 整条链都无可用绑定（包括子分组管理员就是申请人本人且上层无绑定）→ 0。
	_, orphan := newChain("no-usable-binding")
	route("no usable binding", orphan.ID, requester.ID, 0)
	_, selfOnly := newChain("self-only-no-parent")
	bind(selfOnly.ID, selfAdmin.ID)
	route("only requester bound", selfOnly.ID, selfAdmin.ID, 0)

	// 目标分组无效：0 或不存在 → 0。
	route("zero group", 0, requester.ID, 0)
	route("missing group", 999999, requester.ID, 0)
}

// TestQuotaRequestLists 覆盖管理面全量列表与按路由分组列表的排序和空输入边界。
func TestQuotaRequestLists(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	requester := mustCreateUser(t, store, "lists-requester")
	targetA := mustCreateUser(t, store, "lists-target-a")
	targetB := mustCreateUser(t, store, "lists-target-b")
	groupA := mustCreateGroup(t, store, &model.Group{Name: "lists-group-a"})
	groupB := mustCreateGroup(t, store, &model.Group{Name: "lists-group-b"})

	create := func(targetID, routedGroupID uint, month string) *model.QuotaRequest {
		t.Helper()
		key := month
		req := &model.QuotaRequest{
			TargetUserID:    targetID,
			RequesterUserID: requester.ID,
			Month:           month,
			Unit:            "token",
			Amount:          10,
			Reason:          "list",
			Status:          model.QuotaRequestStatusPending,
			PendingKey:      &key,
			RoutedGroupID:   routedGroupID,
		}
		if err := store.CreateQuotaRequest(ctx, req); err != nil {
			t.Fatalf("CreateQuotaRequest(%s): %v", month, err)
		}
		return req
	}

	first := create(targetA.ID, groupA.ID, "2026-10")
	second := create(targetA.ID, groupA.ID, "2026-11")
	third := create(targetB.ID, groupB.ID, "2026-12")

	all, err := store.ListAllQuotaRequests(ctx)
	if err != nil {
		t.Fatalf("ListAllQuotaRequests: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("ListAllQuotaRequests len = %d, want 3", len(all))
	}
	if all[0].ID != third.ID || all[1].ID != second.ID || all[2].ID != first.ID {
		t.Errorf("ListAllQuotaRequests IDs = [%d, %d, %d], want [%d, %d, %d]",
			all[0].ID, all[1].ID, all[2].ID, third.ID, second.ID, first.ID)
	}

	for _, tc := range []struct {
		name     string
		groupIDs []uint
		want     []uint
	}{
		{"group A only", []uint{groupA.ID}, []uint{second.ID, first.ID}},
		{"group B only", []uint{groupB.ID}, []uint{third.ID}},
		{"both groups", []uint{groupA.ID, groupB.ID}, []uint{third.ID, second.ID, first.ID}},
		{"no matching group", []uint{999999}, nil},
	} {
		got, err := store.ListQuotaRequestsByRoutedGroups(ctx, tc.groupIDs)
		if err != nil {
			t.Fatalf("ListQuotaRequestsByRoutedGroups(%s): %v", tc.name, err)
		}
		if len(got) != len(tc.want) {
			t.Errorf("ListQuotaRequestsByRoutedGroups(%s) len = %d, want %d", tc.name, len(got), len(tc.want))
			continue
		}
		for i, wantID := range tc.want {
			if got[i].ID != wantID {
				t.Errorf("ListQuotaRequestsByRoutedGroups(%s)[%d] = %d, want %d", tc.name, i, got[i].ID, wantID)
			}
		}
	}

	// 空 groupIDs 直接返回空切片（不发 IN 查询，也不返回 nil）。
	for _, groupIDs := range [][]uint{nil, []uint{}} {
		got, err := store.ListQuotaRequestsByRoutedGroups(ctx, groupIDs)
		if err != nil {
			t.Fatalf("ListQuotaRequestsByRoutedGroups(empty): %v", err)
		}
		if got == nil {
			t.Error("ListQuotaRequestsByRoutedGroups(empty) = nil, want empty slice")
		}
		if len(got) != 0 {
			t.Errorf("ListQuotaRequestsByRoutedGroups(empty) len = %d, want 0", len(got))
		}
	}

	if _, err := store.GetQuotaRequestByID(ctx, 999999); !model.IsNotFound(err) {
		t.Errorf("GetQuotaRequestByID(missing) error = %v, want NotFound", err)
	}
}
