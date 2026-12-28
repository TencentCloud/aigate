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
	"fmt"
	"reflect"
	"testing"
	"time"

	"aigate/internal/model"
)

// mustInsertAgentSummaryCall 写入一条 Agent 调用审计行，失败即终止测试。
func mustInsertAgentSummaryCall(t *testing.T, store *model.Store, call *model.AgentCall) {
	t.Helper()
	if err := store.InsertAgentCall(testCtx(), call); err != nil {
		t.Fatalf("InsertAgentCall: %v", err)
	}
}

// TestSummarizeAgentCalls 覆盖区间汇总的计数、失败口径、排序、名称解析与空结果非 nil slice。
func TestSummarizeAgentCalls(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	alpha := mustCreateAgent(t, store, "alpha")
	beta := mustCreateAgent(t, store, "beta")

	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	start := base
	end := base.Add(24 * time.Hour)

	for _, call := range []*model.AgentCall{
		{AgentID: alpha.ID, Method: "message/send", LatencyMS: 100, CreatedAt: base.Add(time.Hour)},
		{AgentID: alpha.ID, Method: "message/send", LatencyMS: 201, CreatedAt: base.Add(2 * time.Hour)},
		{AgentID: alpha.ID, Method: "message/send", IsError: true, ErrorKind: "", StatusCode: 502, LatencyMS: 50, RequestID: "r-empty-err", CreatedAt: base.Add(3 * time.Hour)},
		{AgentID: alpha.ID, Method: "tasks/get", IsError: false, ErrorKind: "upstream_error", StatusCode: 500, LatencyMS: 300, RequestID: "r-gateway-err", CreatedAt: base.Add(4 * time.Hour)},
		// 区间右端开：恰好落在 end 的行不计入。
		{AgentID: alpha.ID, Method: "message/send", LatencyMS: 500, CreatedAt: end},
		// 其他 Agent 与未归属 Agent 的行不计入。
		{AgentID: beta.ID, Method: "message/send", LatencyMS: 10, CreatedAt: base.Add(time.Hour)},
		{AgentID: 0, Method: "message/send", LatencyMS: 10, CreatedAt: base.Add(time.Hour)},
	} {
		mustInsertAgentSummaryCall(t, store, call)
	}

	got, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{
		AgentID: alpha.ID,
		Start:   &start,
		End:     &end,
	})
	if err != nil {
		t.Fatalf("SummarizeAgentCalls: %v", err)
	}
	if got.TotalCalls != 4 || got.ErrorCalls != 2 || got.AvgLatencyMS != 163 {
		t.Fatalf("summary totals = (total=%d, errors=%d, avg=%d), want (4, 2, 163)",
			got.TotalCalls, got.ErrorCalls, got.AvgLatencyMS)
	}

	wantByMethod := []model.AgentMethodCallStat{
		{Method: "message/send", Calls: 3, Errors: 1, AvgLatencyMS: 117},
		{Method: "tasks/get", Calls: 1, Errors: 1, AvgLatencyMS: 300},
	}
	if !reflect.DeepEqual(got.ByMethod, wantByMethod) {
		t.Fatalf("ByMethod = %+v, want %+v", got.ByMethod, wantByMethod)
	}
	wantByErrorKind := []model.AgentErrorKindStat{
		{ErrorKind: "", Calls: 1},
		{ErrorKind: "upstream_error", Calls: 1},
	}
	if !reflect.DeepEqual(got.ByErrorKind, wantByErrorKind) {
		t.Fatalf("ByErrorKind = %+v, want %+v", got.ByErrorKind, wantByErrorKind)
	}

	if len(got.RecentFailures) != 2 {
		t.Fatalf("RecentFailures = %+v, want 2", got.RecentFailures)
	}
	if got.RecentFailures[0].RequestID != "r-gateway-err" || got.RecentFailures[1].RequestID != "r-empty-err" {
		t.Fatalf("RecentFailures order = (%q, %q), want (r-gateway-err, r-empty-err)",
			got.RecentFailures[0].RequestID, got.RecentFailures[1].RequestID)
	}
	if got.RecentFailures[0].ErrorKind != "upstream_error" || got.RecentFailures[0].StatusCode != 500 ||
		got.RecentFailures[0].LatencyMS != 300 || got.RecentFailures[0].Method != "tasks/get" {
		t.Errorf("gateway failure = %+v", got.RecentFailures[0])
	}
	if got.RecentFailures[1].ErrorKind != "" || got.RecentFailures[1].StatusCode != 502 ||
		got.RecentFailures[1].LatencyMS != 50 || got.RecentFailures[1].Method != "message/send" {
		t.Errorf("tool failure = %+v", got.RecentFailures[1])
	}
	for i, f := range got.RecentFailures {
		if f.CreatedAt.IsZero() {
			t.Errorf("recent failure[%d].CreatedAt is zero", i)
		}
		if f.APIKeyName != "" || f.UserName != "" || f.UserType != "" {
			t.Errorf("recent failure[%d] names = (%q, %q, %q), want empty for missing ids",
				i, f.APIKeyName, f.UserName, f.UserType)
		}
	}

	// 缺省 Start/End 不设时间边界：区间右端外的行也计入。
	unbounded, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{AgentID: alpha.ID})
	if err != nil {
		t.Fatalf("SummarizeAgentCalls(unbounded): %v", err)
	}
	if unbounded.TotalCalls != 5 {
		t.Fatalf("unbounded total = %d, want 5", unbounded.TotalCalls)
	}

	// 全空 Agent 返回零值与非 nil 空 slice。
	empty, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{AgentID: 9999})
	if err != nil {
		t.Fatalf("SummarizeAgentCalls(empty agent): %v", err)
	}
	if empty.TotalCalls != 0 || empty.ErrorCalls != 0 || empty.AvgLatencyMS != 0 {
		t.Fatalf("empty summary totals = %+v", empty)
	}
	if empty.ByMethod == nil || len(empty.ByMethod) != 0 {
		t.Errorf("empty ByMethod = %#v, want non-nil empty slice", empty.ByMethod)
	}
	if empty.ByErrorKind == nil || len(empty.ByErrorKind) != 0 {
		t.Errorf("empty ByErrorKind = %#v, want non-nil empty slice", empty.ByErrorKind)
	}
	if empty.RecentFailures == nil || len(empty.RecentFailures) != 0 {
		t.Errorf("empty RecentFailures = %#v, want non-nil empty slice", empty.RecentFailures)
	}
}

// TestSummarizeAgentCallsRangeLimitNames 覆盖最近失败上限、半开区间边界、软删除名称解析与物理缺失 ID。
func TestSummarizeAgentCallsRangeLimitNames(t *testing.T) {
	t.Run("recent limit and order", func(t *testing.T) {
		store := newTestStore(t)
		ctx := testCtx()
		agent := mustCreateAgent(t, store, "alpha")
		base := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 51; i++ {
			mustInsertAgentSummaryCall(t, store, &model.AgentCall{
				AgentID:   agent.ID,
				Method:    "message/send",
				IsError:   true,
				LatencyMS: i,
				RequestID: fmt.Sprintf("r-%02d", i),
				CreatedAt: base.Add(time.Duration(i) * time.Minute),
			})
		}

		got, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{AgentID: agent.ID})
		if err != nil {
			t.Fatalf("SummarizeAgentCalls: %v", err)
		}
		if got.TotalCalls != 51 || got.ErrorCalls != 51 {
			t.Fatalf("summary totals = (total=%d, errors=%d), want (51, 51)", got.TotalCalls, got.ErrorCalls)
		}
		if len(got.RecentFailures) != 50 {
			t.Fatalf("RecentFailures length = %d, want 50", len(got.RecentFailures))
		}
		if got.RecentFailures[0].RequestID != "r-50" {
			t.Errorf("newest recent failure = %q, want r-50", got.RecentFailures[0].RequestID)
		}
		if got.RecentFailures[len(got.RecentFailures)-1].RequestID != "r-01" {
			t.Errorf("oldest returned failure = %q, want r-01", got.RecentFailures[len(got.RecentFailures)-1].RequestID)
		}
		for i := 1; i < len(got.RecentFailures); i++ {
			if !got.RecentFailures[i-1].CreatedAt.After(got.RecentFailures[i].CreatedAt) {
				t.Fatalf("RecentFailures not ordered by created_at DESC at %d: %v then %v",
					i, got.RecentFailures[i-1].CreatedAt, got.RecentFailures[i].CreatedAt)
			}
		}
	})

	t.Run("half-open range and success records excluded", func(t *testing.T) {
		store := newTestStore(t)
		ctx := testCtx()
		agent := mustCreateAgent(t, store, "alpha")
		base := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
		start := base.Add(time.Hour)
		end := base.Add(3 * time.Hour)
		for _, call := range []*model.AgentCall{
			{AgentID: agent.ID, Method: "message/send", IsError: true, ErrorKind: "invalid_card", RequestID: "r-before-start", CreatedAt: start.Add(-time.Minute)},
			{AgentID: agent.ID, Method: "message/send", IsError: true, ErrorKind: "upstream_error", RequestID: "r-at-start", CreatedAt: start},
			{AgentID: agent.ID, Method: "message/send", IsError: true, ErrorKind: "upstream_error", RequestID: "r-at-end", CreatedAt: end},
			{AgentID: agent.ID, Method: "message/send", IsError: true, ErrorKind: "upstream_error", RequestID: "r-after-end", CreatedAt: end.Add(time.Minute)},
			{AgentID: agent.ID, Method: "message/send", RequestID: "r-success", CreatedAt: base.Add(2 * time.Hour)},
		} {
			mustInsertAgentSummaryCall(t, store, call)
		}

		got, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{
			AgentID: agent.ID,
			Start:   &start,
			End:     &end,
		})
		if err != nil {
			t.Fatalf("SummarizeAgentCalls: %v", err)
		}
		if got.TotalCalls != 2 || got.ErrorCalls != 1 {
			t.Fatalf("summary totals = (total=%d, errors=%d), want (2, 1)", got.TotalCalls, got.ErrorCalls)
		}
		if len(got.RecentFailures) != 1 || got.RecentFailures[0].RequestID != "r-at-start" {
			t.Fatalf("RecentFailures = %+v, want only r-at-start", got.RecentFailures)
		}
		for _, f := range got.RecentFailures {
			if f.RequestID == "r-success" || f.RequestID == "r-at-end" {
				t.Errorf("RecentFailures leaked out-of-range or success row: %+v", f)
			}
		}
	})

	t.Run("soft deleted key and user names", func(t *testing.T) {
		store := newTestStore(t)
		ctx := testCtx()
		agent := mustCreateAgent(t, store, "alpha")
		owner := mustCreateUser(t, store, "alice")
		ownerDB, err := store.GetUserByID(ctx, owner.ID)
		if err != nil {
			t.Fatalf("GetUserByID: %v", err)
		}
		if ownerDB.Type != model.UserTypeUser {
			t.Fatalf("fixture user type = %q, want %q", ownerDB.Type, model.UserTypeUser)
		}
		key, _ := mustCreateAPIKey(t, store, owner.ID)
		mustInsertAgentSummaryCall(t, store, &model.AgentCall{
			AgentID:   agent.ID,
			Method:    "message/send",
			IsError:   true,
			ErrorKind: "upstream_error",
			APIKeyID:  key.ID,
			UserID:    owner.ID,
			RequestID: "r-deleted",
			CreatedAt: time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC),
		})

		// 删除用户会级联软删除其密钥；审计明细仍要显示最后的名称。
		if err := store.DeleteUser(ctx, owner.ID); err != nil {
			t.Fatalf("DeleteUser: %v", err)
		}
		got, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{AgentID: agent.ID})
		if err != nil {
			t.Fatalf("SummarizeAgentCalls: %v", err)
		}
		if got.TotalCalls != 1 || got.ErrorCalls != 1 {
			t.Fatalf("summary totals = (total=%d, errors=%d), want (1, 1)", got.TotalCalls, got.ErrorCalls)
		}
		if len(got.RecentFailures) != 1 {
			t.Fatalf("RecentFailures = %+v, want 1", got.RecentFailures)
		}
		f := got.RecentFailures[0]
		if f.APIKeyID != key.ID || f.UserID != owner.ID {
			t.Errorf("failure ids = (%d, %d), want (%d, %d)", f.APIKeyID, f.UserID, key.ID, owner.ID)
		}
		if f.APIKeyName != key.Name || f.UserName != ownerDB.Username || f.UserType != ownerDB.Type {
			t.Errorf("soft deleted names = (%q, %q, %q), want (%q, %q, %q)",
				f.APIKeyName, f.UserName, f.UserType, key.Name, ownerDB.Username, ownerDB.Type)
		}
	})

	t.Run("missing ids", func(t *testing.T) {
		store := newTestStore(t)
		ctx := testCtx()
		agent := mustCreateAgent(t, store, "alpha")
		mustInsertAgentSummaryCall(t, store, &model.AgentCall{
			AgentID:   agent.ID,
			Method:    "message/send",
			IsError:   true,
			APIKeyID:  987654,
			UserID:    876543,
			RequestID: "r-missing",
			CreatedAt: time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC),
		})

		got, err := store.SummarizeAgentCalls(ctx, model.AgentCallSummaryFilter{AgentID: agent.ID})
		if err != nil {
			t.Fatalf("SummarizeAgentCalls: %v", err)
		}
		if len(got.RecentFailures) != 1 {
			t.Fatalf("RecentFailures = %+v, want 1", got.RecentFailures)
		}
		f := got.RecentFailures[0]
		if f.APIKeyID != 987654 || f.UserID != 876543 {
			t.Errorf("failure ids = (%d, %d), want (987654, 876543)", f.APIKeyID, f.UserID)
		}
		if f.APIKeyName != "" || f.UserName != "" || f.UserType != "" {
			t.Errorf("missing ids resolved to names = (%q, %q, %q), want empty strings",
				f.APIKeyName, f.UserName, f.UserType)
		}
	})
}

// TestListAgentKeyAuthorizations 覆盖授权列表排序、禁用状态、软删除过滤与所有者名称解析。
func TestListAgentKeyAuthorizations(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	alpha := mustCreateAgent(t, store, "alpha")
	beta := mustCreateAgent(t, store, "beta")
	gamma := mustCreateAgent(t, store, "gamma")
	owner := mustCreateUser(t, store, "alice")
	ownerDB, err := store.GetUserByID(ctx, owner.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}

	k1, _ := mustCreateAPIKey(t, store, owner.ID)
	k2, _ := mustCreateAPIKey(t, store, owner.ID)
	k3, _ := mustCreateAPIKey(t, store, owner.ID)
	keys := []*model.APIKey{k1, k2, k3}
	names := []string{"key-one", "key-two", "key-three"}
	for i, k := range keys {
		fields := map[string]any{"name": names[i]}
		if i == 2 {
			fields["enabled"] = false
		}
		if _, err := store.UpdateAPIKey(ctx, k.ID, fields); err != nil {
			t.Fatalf("UpdateAPIKey(%s): %v", names[i], err)
		}
	}
	for _, k := range keys {
		if err := store.ReplaceKeyAgents(ctx, k.ID, []model.APIKeyAgent{{AgentID: alpha.ID}}); err != nil {
			t.Fatalf("ReplaceKeyAgents(%d): %v", k.ID, err)
		}
	}

	got, err := store.ListAgentKeyAuthorizations(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListAgentKeyAuthorizations: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("authorizations = %+v, want 3", got)
	}
	for i, auth := range got {
		if auth.APIKeyID != keys[i].ID {
			t.Errorf("authorization[%d].APIKeyID = %d, want %d", i, auth.APIKeyID, keys[i].ID)
		}
		if auth.APIKeyName != names[i] {
			t.Errorf("authorization[%d].APIKeyName = %q, want %q", i, auth.APIKeyName, names[i])
		}
		if auth.APIKeyPrefix != keys[i].ProxyTokenPrefix {
			t.Errorf("authorization[%d].APIKeyPrefix = %q, want %q", i, auth.APIKeyPrefix, keys[i].ProxyTokenPrefix)
		}
		if auth.APIKeyEnabled != (i != 2) {
			t.Errorf("authorization[%d].APIKeyEnabled = %v, want %v", i, auth.APIKeyEnabled, i != 2)
		}
		if auth.UserID != owner.ID {
			t.Errorf("authorization[%d].UserID = %d, want %d", i, auth.UserID, owner.ID)
		}
		if auth.UserName != ownerDB.Username {
			t.Errorf("authorization[%d].UserName = %q, want %q", i, auth.UserName, ownerDB.Username)
		}
		if auth.UserType != ownerDB.Type {
			t.Errorf("authorization[%d].UserType = %q, want %q", i, auth.UserType, ownerDB.Type)
		}
	}

	// 空授权列表返回非 nil 空 slice。
	empty, err := store.ListAgentKeyAuthorizations(ctx, gamma.ID)
	if err != nil {
		t.Fatalf("ListAgentKeyAuthorizations(gamma): %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("gamma authorizations = %#v, want non-nil empty slice", empty)
	}

	// 其他 Agent 的授权不出现在本 Agent 的结果里。
	betaKey, _ := mustCreateAPIKey(t, store, owner.ID)
	if _, err := store.UpdateAPIKey(ctx, betaKey.ID, map[string]any{"name": "key-beta"}); err != nil {
		t.Fatalf("UpdateAPIKey(key-beta): %v", err)
	}
	if err := store.ReplaceKeyAgents(ctx, betaKey.ID, []model.APIKeyAgent{{AgentID: beta.ID}}); err != nil {
		t.Fatalf("ReplaceKeyAgents(betaKey): %v", err)
	}
	got, err = store.ListAgentKeyAuthorizations(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListAgentKeyAuthorizations(after beta grant): %v", err)
	}
	if len(got) != 3 || got[0].APIKeyID != k1.ID || got[1].APIKeyID != k2.ID || got[2].APIKeyID != k3.ID {
		t.Fatalf("alpha authorizations after beta grant = %+v, want k1,k2,k3", got)
	}

	// 软删除的授权（清空 k1 全部授权）不再出现。
	if err := store.ReplaceKeyAgents(ctx, k1.ID, nil); err != nil {
		t.Fatalf("ReplaceKeyAgents(k1 clear): %v", err)
	}
	got, err = store.ListAgentKeyAuthorizations(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListAgentKeyAuthorizations(after clearing k1): %v", err)
	}
	if len(got) != 2 || got[0].APIKeyID != k2.ID || got[1].APIKeyID != k3.ID {
		t.Fatalf("authorizations after clearing k1 grants = %+v, want k2 then k3", got)
	}

	// 软删除的密钥不再出现。
	if err := store.DeleteAPIKey(ctx, k2.ID); err != nil {
		t.Fatalf("DeleteAPIKey(k2): %v", err)
	}
	got, err = store.ListAgentKeyAuthorizations(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListAgentKeyAuthorizations(after deleting k2): %v", err)
	}
	if len(got) != 1 || got[0].APIKeyID != k3.ID {
		t.Fatalf("authorizations after deleting k2 = %+v, want only k3", got)
	}
	if got[0].APIKeyEnabled {
		t.Errorf("k3 APIKeyEnabled = true, want false")
	}

	// 软删除用户仍能取到所有者名称；物理缺失用户 ID 名称为空串。
	ghost := mustCreateUser(t, store, "ghost")
	ghostDB, err := store.GetUserByID(ctx, ghost.ID)
	if err != nil {
		t.Fatalf("GetUserByID(ghost): %v", err)
	}
	if err := store.DeleteUser(ctx, ghost.ID); err != nil {
		t.Fatalf("DeleteUser(ghost): %v", err)
	}
	ghostKey, _ := mustCreateAPIKey(t, store, ghost.ID)
	if _, err := store.UpdateAPIKey(ctx, ghostKey.ID, map[string]any{"name": "key-ghost"}); err != nil {
		t.Fatalf("UpdateAPIKey(key-ghost): %v", err)
	}
	if err := store.ReplaceKeyAgents(ctx, ghostKey.ID, []model.APIKeyAgent{{AgentID: alpha.ID}}); err != nil {
		t.Fatalf("ReplaceKeyAgents(ghostKey): %v", err)
	}
	missingKey, _ := mustCreateAPIKey(t, store, 876543)
	if _, err := store.UpdateAPIKey(ctx, missingKey.ID, map[string]any{"name": "key-missing"}); err != nil {
		t.Fatalf("UpdateAPIKey(key-missing): %v", err)
	}
	if err := store.ReplaceKeyAgents(ctx, missingKey.ID, []model.APIKeyAgent{{AgentID: alpha.ID}}); err != nil {
		t.Fatalf("ReplaceKeyAgents(missingKey): %v", err)
	}

	got, err = store.ListAgentKeyAuthorizations(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListAgentKeyAuthorizations(final): %v", err)
	}
	if len(got) != 3 || got[0].APIKeyID != k3.ID || got[1].APIKeyID != ghostKey.ID || got[2].APIKeyID != missingKey.ID {
		t.Fatalf("final authorizations = %+v, want k3, ghost, missing", got)
	}
	if ghostAuth := got[1]; ghostAuth.APIKeyName != "key-ghost" ||
		ghostAuth.APIKeyPrefix != ghostKey.ProxyTokenPrefix || !ghostAuth.APIKeyEnabled ||
		ghostAuth.UserID != ghost.ID || ghostAuth.UserName != ghostDB.Username || ghostAuth.UserType != ghostDB.Type {
		t.Errorf("soft deleted owner authorization = %+v, want name %q / type %q",
			ghostAuth, ghostDB.Username, ghostDB.Type)
	}
	if missingAuth := got[2]; missingAuth.APIKeyName != "key-missing" ||
		missingAuth.UserID != 876543 || missingAuth.UserName != "" || missingAuth.UserType != "" {
		t.Errorf("missing owner authorization = %+v, want empty owner name and type", missingAuth)
	}
}
