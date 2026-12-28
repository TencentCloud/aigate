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

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// TestUsage_UserIsolation 覆盖 user 角色的行级隔离：只能看到自己，伪造 user_id 被忽略。
func TestUsage_UserIsolation(t *testing.T) {
	srv, store := newTestServer(t)
	uidA, tokenA, uidB, _ := seedTwoUsersUsage(t, store)

	t.Run("logs return only self", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/logs", tokenA, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageLogsResp](t, body)
		if got.Total != 2 {
			t.Fatalf("total: want 2 (self only), got %d, response: %s", got.Total, body)
		}
		for _, l := range got.Logs {
			if l.UserID != uidA {
				t.Errorf("should not return another user's data, got user_id=%d", l.UserID)
			}
		}
	})

	t.Run("forged user_id ignored", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/logs?user_id="+itoa(uidB), tokenA, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageLogsResp](t, body)
		if got.Total != 2 {
			t.Errorf("forged user_id should be ignored, total: want 2, got %d", got.Total)
		}
		for _, l := range got.Logs {
			if l.UserID != uidA {
				t.Errorf("should not return another user's data, got user_id=%d", l.UserID)
			}
		}
	})

	t.Run("summary returns only self", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/summary?group_by=user", tokenA, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageSummaryResp](t, body)
		var total int64
		for _, row := range got.Rows {
			if row.UserID != uidA {
				t.Errorf("summary should not include another user, got user_id=%d", row.UserID)
			}
			total += row.TotalTokens
		}
		if total != 150 {
			t.Errorf("own usage total: want 150, got %d", total)
		}
	})
}

// TestUsage_AdminCanQueryAnyUser 覆盖管理员可查询任意用户，缺省查询自己。
func TestUsage_AdminCanQueryAnyUser(t *testing.T) {
	srv, store := newTestServer(t)
	_, _, uidB, _ := seedTwoUsersUsage(t, store)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/logs?user_id="+itoa(uidB), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageLogsResp](t, body)
	if got.Total != 1 {
		t.Fatalf("admin query another's logs total: want 1, got %d, response: %s", got.Total, body)
	}
	if got.Logs[0].UserID != uidB {
		t.Errorf("should return target user %d data, got %d", uidB, got.Logs[0].UserID)
	}

	t.Run("defaults to querying self", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/logs", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[usageLogsResp](t, body); got.Total != 0 {
			t.Errorf("admin with no usage should default to self (0 rows), got %d", got.Total)
		}
	})
}

// TestUsage_ByModel 覆盖 /api/user/usage/by-model：固定按模型聚合。
func TestUsage_ByModel(t *testing.T) {
	srv, store := newTestServer(t)
	_, tokenA, _, _ := seedTwoUsersUsage(t, store)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/by-model", tokenA, nil)
	assertStatus(t, status, http.StatusOK, body)

	got := mustDecode[usageSummaryResp](t, body)
	if got.GroupBy != "model" {
		t.Errorf("group_by: want model, got %q", got.GroupBy)
	}
	if len(got.Rows) != 2 {
		t.Fatalf("by-model aggregate rows: want 2, got %d, response: %s", len(got.Rows), body)
	}
	byModel := make(map[uint]int64)
	for _, row := range got.Rows {
		byModel[row.ProviderModelID] = row.TotalTokens
	}
	if byModel[31] != 100 || byModel[32] != 50 {
		t.Errorf("by-model summary mismatch, got %+v", byModel)
	}
}

// TestUsage_InvalidDate400 覆盖 start/end 解析失败返回 400，合法区间正常返回。
func TestUsage_InvalidDate400(t *testing.T) {
	srv, store := newTestServer(t)
	_, tokenA, _, _ := seedTwoUsersUsage(t, store)

	invalids := []string{
		"/api/user/usage/summary?start=2026/01/01",
		"/api/user/usage/logs?end=bad",
		"/api/user/usage/by-model?start=20260101",
	}
	for _, path := range invalids {
		status, body := doRequest(t, srv, http.MethodGet, path, tokenA, nil)
		if status != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d, response: %s", path, status, body)
		}
	}

	status, body := doRequest(
		t,
		srv,
		http.MethodGet,
		"/api/user/usage/logs?start=2020-01-01&end=2099-12-31",
		tokenA,
		nil,
	)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[usageLogsResp](t, body); got.Total != 2 {
		t.Errorf("valid range should return own 2 logs, got %d", got.Total)
	}
}

// TestUsage_RequiresToken 覆盖用量接口鉴权：无 token 401。
func TestUsage_RequiresToken(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{
		"/api/user/usage/summary",
		"/api/user/usage/logs",
		"/api/user/usage/by-model",
	} {
		status, body := doRequest(t, srv, http.MethodGet, path, "", nil)
		if status != http.StatusUnauthorized {
			t.Errorf("%s: want 401, got %d, response: %s", path, status, body)
		}
	}
}

// TestUsage_SummaryCarriesCostTotal 验证用户面汇总也给出平台结算币种金额合计：
// 行内金额已是结算币种，跨模型可相加；合计与设置里的平台币种一并返回。
func TestUsage_SummaryCarriesCostTotal(t *testing.T) {
	srv, store := newTestServer(t)
	uidA, tokenA := seedUser(t, store, "alice", model.RoleUser, 0, true)
	now := time.Now().UTC()
	// 两行分别属于同一天；金额落在日聚合表（配额与报表的同一数据源）。
	for _, c := range []int64{1_000_000_000, 500_000_000} {
		if err := store.UpsertDailyUsage(context.Background(), &model.LLMUsageLog{
			UserID: uidA, APIKeyID: 11, ProviderModelID: 31, TotalTokens: 10,
			CostPlatformNanos: c, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed daily usage: %v", err)
		}
	}

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/summary?group_by=date", tokenA, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageSummaryResp](t, body)
	if got.TotalCost != "1500000000" {
		t.Fatalf("total_cost_platform_nanos: want \"1500000000\", got %q, response: %s", got.TotalCost, body)
	}
	raw := mustDecode[map[string]any](t, body)
	if raw["total_cost_platform_nanos"] != "1500000000" {
		t.Fatalf("total_cost_platform_nanos must be JSON string, got %#v", raw["total_cost_platform_nanos"])
	}
	if got.Platform != "CNY" {
		t.Fatalf("platform_currency: want CNY, got %q", got.Platform)
	}
}

// TestUsage_SummaryDateFill 覆盖用户面按日聚合补齐缺失日期：
// 显式合法区间补齐零值行且按日期升序、已有日期不重复；非 date 维度与非法/超长区间保持原行为。
func TestUsage_SummaryDateFill(t *testing.T) {
	srv, store := newTestServer(t)
	uid, token := seedUser(t, store, "alice", model.RoleUser, 0, true)
	day1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	day3 := time.Date(2026, 1, 3, 10, 0, 0, 0, time.UTC)
	seedUsage(t, store, uid, 11, 0, 31, 100, day1)
	seedUsage(t, store, uid, 11, 0, 31, 300, day3)

	assertDates := func(t *testing.T, rows []usageSummaryRowResp, wantDates []string) {
		t.Helper()
		if len(rows) != len(wantDates) {
			t.Fatalf("row count want %d, got %d: %+v", len(wantDates), len(rows), rows)
		}
		for i, want := range wantDates {
			if !strings.HasPrefix(rows[i].Date, want) {
				t.Fatalf("row %d date want prefix %q, got %q", i, want, rows[i].Date)
			}
		}
	}

	t.Run("fills missing middle date", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/summary?group_by=date&start=2026-01-01&end=2026-01-03", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		rows := mustDecode[usageSummaryResp](t, body).Rows
		assertDates(t, rows, []string{"2026-01-01", "2026-01-02", "2026-01-03"})
		if rows[0].TotalTokens != 100 || rows[1].TotalTokens != 0 || rows[2].TotalTokens != 300 {
			t.Fatalf("rows tokens = %d/%d/%d, want 100/0/300", rows[0].TotalTokens, rows[1].TotalTokens, rows[2].TotalTokens)
		}
	})

	t.Run("negative offset timezone keeps UTC date labels", func(t *testing.T) {
		model.SetLocation(time.FixedZone("UTC-4", -4*3600))
		t.Cleanup(func() { model.SetLocation(time.UTC) })
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/summary?group_by=date&start=2026-01-01&end=2026-01-03", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		assertDates(t, mustDecode[usageSummaryResp](t, body).Rows,
			[]string{"2026-01-01", "2026-01-02", "2026-01-03"})
	})

	t.Run("other dimensions are not padded", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/summary?group_by=model&start=2026-01-01&end=2026-01-03", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		rows := mustDecode[usageSummaryResp](t, body).Rows
		if len(rows) != 1 || rows[0].ProviderModelID != 31 || rows[0].Date != "" {
			t.Fatalf("group_by=model rows = %+v, want one model row without date", rows)
		}
	})

	t.Run("missing endpoint keeps data rows", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/summary?group_by=date&start=2026-01-01", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		assertDates(t, mustDecode[usageSummaryResp](t, body).Rows,
			[]string{"2026-01-01", "2026-01-03"})
	})

	t.Run("reversed or excessive span keeps data rows", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/summary?group_by=date&start=2026-01-03&end=2026-01-01", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		if rows := mustDecode[usageSummaryResp](t, body).Rows; len(rows) != 0 {
			t.Fatalf("reversed span rows = %+v, want empty", rows)
		}
		status, body = doRequest(t, srv, http.MethodGet,
			"/api/user/usage/summary?group_by=date&start=2020-01-01&end=2099-12-31", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		assertDates(t, mustDecode[usageSummaryResp](t, body).Rows,
			[]string{"2026-01-01", "2026-01-03"})
	})
}
