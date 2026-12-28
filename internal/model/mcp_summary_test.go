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

// mustInsertSummaryCall 写入一条 MCP 工具调用审计行，失败即终止测试。
func mustInsertSummaryCall(t *testing.T, store *model.Store, call *model.MCPToolCall) {
	t.Helper()
	if err := store.InsertMCPToolCall(testCtx(), call); err != nil {
		t.Fatalf("InsertMCPToolCall: %v", err)
	}
}

// TestSummarizeMCPToolCalls 覆盖区间汇总的计数、失败口径、排序、名称解析与空结果非 nil slice。
func TestSummarizeMCPToolCalls(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	github := mustCreateMCPServer(t, store, "github")
	jira := mustCreateMCPServer(t, store, "jira")

	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	start := base
	end := base.Add(24 * time.Hour)

	for _, call := range []*model.MCPToolCall{
		{MCPServerID: github.ID, ToolName: "alpha", LatencyMS: 100, CreatedAt: base.Add(time.Hour)},
		{MCPServerID: github.ID, ToolName: "alpha", LatencyMS: 201, CreatedAt: base.Add(2 * time.Hour)},
		{MCPServerID: github.ID, ToolName: "beta", IsError: true, ErrorKind: "", LatencyMS: 50, NamespacedToolName: "github-beta", RequestID: "r-tool-error", CreatedAt: base.Add(3 * time.Hour)},
		{MCPServerID: github.ID, ToolName: "alpha", ErrorKind: "forbidden", LatencyMS: 300, RequestID: "r-gateway-error", CreatedAt: base.Add(4 * time.Hour)},
		// 区间右端开：恰好落在 end 的行不计入。
		{MCPServerID: github.ID, ToolName: "alpha", LatencyMS: 500, CreatedAt: end},
		// 其他服务器与未归属服务器的行不计入。
		{MCPServerID: jira.ID, ToolName: "alpha", LatencyMS: 10, CreatedAt: base.Add(time.Hour)},
		{MCPServerID: 0, ToolName: "alpha", LatencyMS: 10, CreatedAt: base.Add(time.Hour)},
	} {
		mustInsertSummaryCall(t, store, call)
	}

	got, err := store.SummarizeMCPToolCalls(ctx, model.MCPCallSummaryFilter{
		ServerID: github.ID,
		Start:    &start,
		End:      &end,
	})
	if err != nil {
		t.Fatalf("SummarizeMCPToolCalls: %v", err)
	}
	if got.TotalCalls != 4 || got.ErrorCalls != 2 || got.AvgLatencyMS != 163 {
		t.Fatalf("summary totals = (total=%d, errors=%d, avg=%d), want (4, 2, 163)",
			got.TotalCalls, got.ErrorCalls, got.AvgLatencyMS)
	}

	wantByTool := []model.MCPToolCallStat{
		{ToolName: "alpha", Calls: 3, Errors: 1, AvgLatencyMS: 200},
		{ToolName: "beta", Calls: 1, Errors: 1, AvgLatencyMS: 50},
	}
	if !reflect.DeepEqual(got.ByTool, wantByTool) {
		t.Fatalf("ByTool = %+v, want %+v", got.ByTool, wantByTool)
	}
	wantByErrorKind := []model.MCPErrorKindStat{
		{ErrorKind: "", Calls: 1},
		{ErrorKind: "forbidden", Calls: 1},
	}
	if !reflect.DeepEqual(got.ByErrorKind, wantByErrorKind) {
		t.Fatalf("ByErrorKind = %+v, want %+v", got.ByErrorKind, wantByErrorKind)
	}

	if len(got.RecentFailures) != 2 {
		t.Fatalf("RecentFailures = %+v, want 2", got.RecentFailures)
	}
	if got.RecentFailures[0].RequestID != "r-gateway-error" || got.RecentFailures[1].RequestID != "r-tool-error" {
		t.Fatalf("RecentFailures order = (%q, %q), want (r-gateway-error, r-tool-error)",
			got.RecentFailures[0].RequestID, got.RecentFailures[1].RequestID)
	}
	if got.RecentFailures[0].ErrorKind != "forbidden" || got.RecentFailures[0].LatencyMS != 300 {
		t.Errorf("gateway failure = %+v", got.RecentFailures[0])
	}
	if got.RecentFailures[0].ToolName != "alpha" || got.RecentFailures[0].NamespacedToolName != "" {
		t.Errorf("gateway failure tool = (%q, %q)", got.RecentFailures[0].ToolName, got.RecentFailures[0].NamespacedToolName)
	}
	if got.RecentFailures[1].ErrorKind != "" || got.RecentFailures[1].LatencyMS != 50 ||
		got.RecentFailures[1].ToolName != "beta" || got.RecentFailures[1].NamespacedToolName != "github-beta" {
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
	unbounded, err := store.SummarizeMCPToolCalls(ctx, model.MCPCallSummaryFilter{ServerID: github.ID})
	if err != nil {
		t.Fatalf("SummarizeMCPToolCalls(unbounded): %v", err)
	}
	if unbounded.TotalCalls != 5 {
		t.Fatalf("unbounded total = %d, want 5", unbounded.TotalCalls)
	}

	// 全空服务器返回零值与非 nil 空 slice。
	empty, err := store.SummarizeMCPToolCalls(ctx, model.MCPCallSummaryFilter{ServerID: 9999})
	if err != nil {
		t.Fatalf("SummarizeMCPToolCalls(empty server): %v", err)
	}
	if empty.TotalCalls != 0 || empty.ErrorCalls != 0 || empty.AvgLatencyMS != 0 {
		t.Fatalf("empty summary totals = %+v", empty)
	}
	if empty.ByTool == nil || len(empty.ByTool) != 0 {
		t.Errorf("empty ByTool = %#v, want non-nil empty slice", empty.ByTool)
	}
	if empty.ByErrorKind == nil || len(empty.ByErrorKind) != 0 {
		t.Errorf("empty ByErrorKind = %#v, want non-nil empty slice", empty.ByErrorKind)
	}
	if empty.RecentFailures == nil || len(empty.RecentFailures) != 0 {
		t.Errorf("empty RecentFailures = %#v, want non-nil empty slice", empty.RecentFailures)
	}
}

// TestSummarizeMCPToolCallsRecentLimitAndNames 覆盖最近失败上限与软删除密钥/用户的名称解析。
func TestSummarizeMCPToolCallsRecentLimitAndNames(t *testing.T) {
	t.Run("recent limit and order", func(t *testing.T) {
		store := newTestStore(t)
		ctx := testCtx()
		srv := mustCreateMCPServer(t, store, "github")
		base := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 51; i++ {
			mustInsertSummaryCall(t, store, &model.MCPToolCall{
				MCPServerID: srv.ID,
				ToolName:    "alpha",
				IsError:     true,
				LatencyMS:   i,
				RequestID:   fmt.Sprintf("r-%02d", i),
				CreatedAt:   base.Add(time.Duration(i) * time.Minute),
			})
		}

		got, err := store.SummarizeMCPToolCalls(ctx, model.MCPCallSummaryFilter{ServerID: srv.ID})
		if err != nil {
			t.Fatalf("SummarizeMCPToolCalls: %v", err)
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

	t.Run("soft deleted key and user names", func(t *testing.T) {
		store := newTestStore(t)
		ctx := testCtx()
		srv := mustCreateMCPServer(t, store, "github")
		owner := mustCreateUser(t, store, "alice")
		ownerDB, err := store.GetUserByID(ctx, owner.ID)
		if err != nil {
			t.Fatalf("GetUserByID: %v", err)
		}
		if ownerDB.Type != model.UserTypeUser {
			t.Fatalf("fixture user type = %q, want %q", ownerDB.Type, model.UserTypeUser)
		}
		key, _ := mustCreateAPIKey(t, store, owner.ID)
		mustInsertSummaryCall(t, store, &model.MCPToolCall{
			MCPServerID: srv.ID,
			ToolName:    "alpha",
			ErrorKind:   "forbidden",
			APIKeyID:    key.ID,
			UserID:      owner.ID,
			RequestID:   "r-deleted",
			CreatedAt:   time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC),
		})

		// 删除用户会级联软删除其密钥；审计明细仍要显示最后的名称。
		if err := store.DeleteUser(ctx, owner.ID); err != nil {
			t.Fatalf("DeleteUser: %v", err)
		}
		got, err := store.SummarizeMCPToolCalls(ctx, model.MCPCallSummaryFilter{ServerID: srv.ID})
		if err != nil {
			t.Fatalf("SummarizeMCPToolCalls: %v", err)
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
		srv := mustCreateMCPServer(t, store, "github")
		mustInsertSummaryCall(t, store, &model.MCPToolCall{
			MCPServerID: srv.ID,
			ToolName:    "alpha",
			IsError:     true,
			APIKeyID:    987654,
			UserID:      876543,
			RequestID:   "r-missing",
			CreatedAt:   time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC),
		})

		got, err := store.SummarizeMCPToolCalls(ctx, model.MCPCallSummaryFilter{ServerID: srv.ID})
		if err != nil {
			t.Fatalf("SummarizeMCPToolCalls: %v", err)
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

// TestListMCPKeyAuthorizations 覆盖授权列表排序、allowed_tools 解码、禁用状态与软删除过滤。
func TestListMCPKeyAuthorizations(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	github := mustCreateMCPServer(t, store, "github")
	jira := mustCreateMCPServer(t, store, "jira")
	owner := mustCreateUser(t, store, "alice")
	ownerDB, err := store.GetUserByID(ctx, owner.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}

	k1, _ := mustCreateAPIKey(t, store, owner.ID)
	k2, _ := mustCreateAPIKey(t, store, owner.ID)
	k3, _ := mustCreateAPIKey(t, store, owner.ID)
	keys := []*model.APIKey{k1, k2, k3}
	names := []string{"key-empty", "key-brackets", "key-tools"}
	for i, k := range keys {
		fields := map[string]any{"name": names[i]}
		if i == 2 {
			fields["enabled"] = false
		}
		if _, err := store.UpdateAPIKey(ctx, k.ID, fields); err != nil {
			t.Fatalf("UpdateAPIKey(%s): %v", names[i], err)
		}
	}

	if err := store.ReplaceKeyMCPServers(ctx, k1.ID, []model.APIKeyMCPServer{
		{MCPServerID: github.ID, AllowedTools: ""},
		{MCPServerID: jira.ID},
	}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(k1): %v", err)
	}
	if err := store.ReplaceKeyMCPServers(ctx, k2.ID, []model.APIKeyMCPServer{
		{MCPServerID: github.ID, AllowedTools: "[]"},
	}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(k2): %v", err)
	}
	if err := store.ReplaceKeyMCPServers(ctx, k3.ID, []model.APIKeyMCPServer{
		{MCPServerID: github.ID, AllowedTools: `["echo","ping"]`},
	}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(k3): %v", err)
	}

	got, err := store.ListMCPKeyAuthorizations(ctx, github.ID)
	if err != nil {
		t.Fatalf("ListMCPKeyAuthorizations: %v", err)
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
	if got[0].AllowedTools == nil || len(got[0].AllowedTools) != 0 {
		t.Errorf("empty-string AllowedTools = %#v, want non-nil empty slice", got[0].AllowedTools)
	}
	if got[1].AllowedTools == nil || len(got[1].AllowedTools) != 0 {
		t.Errorf("[] AllowedTools = %#v, want non-nil empty slice", got[1].AllowedTools)
	}
	if !reflect.DeepEqual(got[2].AllowedTools, []string{"echo", "ping"}) {
		t.Errorf("tool-scoped AllowedTools = %#v, want [echo ping]", got[2].AllowedTools)
	}

	// 其他服务器的授权不出现在本服务器的结果里。
	jiraAuths, err := store.ListMCPKeyAuthorizations(ctx, jira.ID)
	if err != nil {
		t.Fatalf("ListMCPKeyAuthorizations(jira): %v", err)
	}
	if len(jiraAuths) != 1 || jiraAuths[0].APIKeyID != k1.ID {
		t.Fatalf("jira authorizations = %+v, want only key 1", jiraAuths)
	}

	// 非空非法 allowed_tools 属于数据错误，调用方按内部错误处理。
	if err := store.ReplaceKeyMCPServers(ctx, k2.ID, []model.APIKeyMCPServer{
		{MCPServerID: github.ID, AllowedTools: "{bad"},
	}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(k2 invalid tools): %v", err)
	}
	if _, err := store.ListMCPKeyAuthorizations(ctx, github.ID); err == nil {
		t.Fatal("ListMCPKeyAuthorizations(invalid allowed tools) = nil error, want error")
	}
	if err := store.ReplaceKeyMCPServers(ctx, k2.ID, []model.APIKeyMCPServer{
		{MCPServerID: github.ID, AllowedTools: "[]"},
	}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(k2 restore): %v", err)
	}

	// 软删除的授权（清空 k1 全部授权）不再出现；空结果返回非 nil 空 slice。
	if err := store.ReplaceKeyMCPServers(ctx, k1.ID, nil); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(k1 clear): %v", err)
	}
	got, err = store.ListMCPKeyAuthorizations(ctx, github.ID)
	if err != nil {
		t.Fatalf("ListMCPKeyAuthorizations(after clearing k1): %v", err)
	}
	if len(got) != 2 || got[0].APIKeyID != k2.ID || got[1].APIKeyID != k3.ID {
		t.Fatalf("authorizations after clearing k1 grants = %+v, want k2 then k3", got)
	}
	jiraAuths, err = store.ListMCPKeyAuthorizations(ctx, jira.ID)
	if err != nil {
		t.Fatalf("ListMCPKeyAuthorizations(jira after clearing k1): %v", err)
	}
	if jiraAuths == nil || len(jiraAuths) != 0 {
		t.Fatalf("jira authorizations after clearing k1 grants = %#v, want non-nil empty slice", jiraAuths)
	}

	// 软删除的密钥不再出现。
	if err := store.DeleteAPIKey(ctx, k2.ID); err != nil {
		t.Fatalf("DeleteAPIKey(k2): %v", err)
	}
	got, err = store.ListMCPKeyAuthorizations(ctx, github.ID)
	if err != nil {
		t.Fatalf("ListMCPKeyAuthorizations(after deleting k2): %v", err)
	}
	if len(got) != 1 || got[0].APIKeyID != k3.ID {
		t.Fatalf("authorizations after deleting k2 = %+v, want only k3", got)
	}
	if !reflect.DeepEqual(got[0].AllowedTools, []string{"echo", "ping"}) {
		t.Errorf("k3 AllowedTools after deleting k2 = %#v, want [echo ping]", got[0].AllowedTools)
	}
}
