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

// 黑盒单测：用量看板聚合查询（直接写派生日表，不依赖写入器）。

import (
	"testing"
	"time"

	"aigate/internal/model"
)

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := model.ParseDateLabel(s)
	if err != nil {
		t.Fatalf("parse date %q: %v", s, err)
	}
	return d
}

// seedDashboard 写入覆盖多日期、多用户、多密钥、多模型、多端点与成功/失败的样本行。
func seedDashboard(t *testing.T) *model.Store {
	t.Helper()
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	d1 := mustDate(t, "2026-09-01")
	d2 := mustDate(t, "2026-09-02")
	d3 := mustDate(t, "2026-09-03")

	keys := []model.DailyUsageKey{
		{Date: d1, APIKeyID: 1, Endpoint: "/v1/chat/completions", RequestCount: 3, SuccessCount: 2, FailureCount: 1,
			PromptTokens: 100, CompletionTokens: 40, TotalTokens: 140, PromptCacheReadTokens: 10, PromptCacheWriteTokens: 5,
			LatencySumMS: 900, TimedRequests: 3, CostPlatformNanos: 500},
		{Date: d1, APIKeyID: 2, Endpoint: "/v1/responses", RequestCount: 2, SuccessCount: 2, FailureCount: 0,
			PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70,
			LatencySumMS: 400, TimedRequests: 2, CostPlatformNanos: 200},
		{Date: d2, APIKeyID: 1, Endpoint: "/v1/chat/completions", RequestCount: 4, SuccessCount: 4, FailureCount: 0,
			PromptTokens: 200, CompletionTokens: 60, TotalTokens: 260, PromptCacheReadTokens: 20, PromptCacheWriteTokens: 10,
			LatencySumMS: 1000, TimedRequests: 4, CostPlatformNanos: 800},
		{Date: d2, APIKeyID: 2, Endpoint: "", RequestCount: 1, SuccessCount: 1, FailureCount: 0,
			PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
			LatencySumMS: 100, TimedRequests: 1, CostPlatformNanos: 50},
		{Date: d3, APIKeyID: 1, Endpoint: "/v1/chat/completions", RequestCount: 1, SuccessCount: 0, FailureCount: 1,
			PromptTokens: 5, CompletionTokens: 0, TotalTokens: 5,
			LatencySumMS: 50, TimedRequests: 1, CostPlatformNanos: 25},
		{Date: d3, APIKeyID: 9, Endpoint: "/v1/responses"},
	}
	if err := db.Create(&keys).Error; err != nil {
		t.Fatalf("seed daily_usage_keys: %v", err)
	}

	users := []model.DailyUsageUser{
		{Date: d1, UserID: 0, Endpoint: "/v1/chat/completions", RequestCount: 1, SuccessCount: 1, FailureCount: 0,
			PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12, CostPlatformNanos: 30},
		{Date: d1, UserID: 7, Endpoint: "/v1/chat/completions", RequestCount: 2, SuccessCount: 1, FailureCount: 1,
			PromptTokens: 20, CompletionTokens: 8, TotalTokens: 28, CostPlatformNanos: 60},
		{Date: d2, UserID: 7, Endpoint: "/v1/responses", RequestCount: 1, SuccessCount: 1, FailureCount: 0,
			CostPlatformNanos: 40},
		{Date: d2, UserID: 8, Endpoint: "", RequestCount: 1, SuccessCount: 0, FailureCount: 1,
			CostPlatformNanos: 10},
	}
	if err := db.Create(&users).Error; err != nil {
		t.Fatalf("seed daily_usage_users: %v", err)
	}

	groups := []model.DailyUsageGroup{
		{Date: d1, GroupID: 0, Endpoint: "/v1/chat/completions", RequestCount: 2, SuccessCount: 2, FailureCount: 0,
			CostPlatformNanos: 70},
		{Date: d1, GroupID: 3, Endpoint: "/v1/chat/completions", RequestCount: 1, SuccessCount: 0, FailureCount: 1,
			CostPlatformNanos: 20},
		{Date: d2, GroupID: 3, Endpoint: "", RequestCount: 1, SuccessCount: 1, FailureCount: 0,
			CostPlatformNanos: 10},
	}
	if err := db.Create(&groups).Error; err != nil {
		t.Fatalf("seed daily_usage_groups: %v", err)
	}

	models := []model.DailyUsageModel{
		{Date: d1, ProviderModelID: 11, ServiceModelID: 21, Endpoint: "/v1/chat/completions",
			RequestCount: 2, SuccessCount: 2, FailureCount: 0,
			PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70,
			PromptCacheReadTokens: 5, PromptCacheWriteTokens: 1,
			LatencySumMS: 500, TimedRequests: 2, CostPlatformNanos: 300},
		{Date: d1, ProviderModelID: 12, ServiceModelID: 0, Endpoint: "/v1/chat/completions",
			RequestCount: 1, SuccessCount: 0, FailureCount: 1, CostPlatformNanos: 100},
		{Date: d2, ProviderModelID: 11, ServiceModelID: 21, Endpoint: "/v1/responses",
			RequestCount: 3, SuccessCount: 3, FailureCount: 0, CostPlatformNanos: 700 - 300},
		{Date: d2, ProviderModelID: 13, ServiceModelID: 22, Endpoint: "",
			RequestCount: 1, SuccessCount: 1, FailureCount: 0, CostPlatformNanos: 50},
	}
	if err := db.Create(&models).Error; err != nil {
		t.Fatalf("seed daily_usage_models: %v", err)
	}

	errs := []model.DailyUsageError{
		{Date: d1, Endpoint: "/v1/chat/completions", StatusCode: 500, RequestCount: 1},
		{Date: d1, Endpoint: "/v1/chat/completions", StatusCode: 429, RequestCount: 2},
		{Date: d2, Endpoint: "/v1/responses", StatusCode: 400, RequestCount: 3},
		{Date: d2, Endpoint: "", StatusCode: 401, RequestCount: 1},
	}
	if err := db.Create(&errs).Error; err != nil {
		t.Fatalf("seed daily_usage_errors: %v", err)
	}
	return store
}

func TestQueryUsageDashboardDateAndTotals(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "date"})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 3 || len(res.Rows) != 3 {
		t.Fatalf("row_count/len = %d/%d, want 3/3", res.RowCount, len(res.Rows))
	}
	wantDates := []string{"2026-09-01", "2026-09-02", "2026-09-03"}
	for i, row := range res.Rows {
		if row.Date == nil || *row.Date != wantDates[i] {
			t.Fatalf("row[%d].date = %v, want %s", i, row.Date, wantDates[i])
		}
		if row.ProviderModelID != nil || row.ServiceModelID != nil || row.APIKeyID != nil ||
			row.UserID != nil || row.GroupID != nil || row.Endpoint != nil {
			t.Fatalf("row[%d] should only carry date dimension: %+v", i, row)
		}
	}
	// 2026-09-01 = K1 + K2
	if got := res.Rows[0]; got.RequestCount != 5 || got.SuccessCount != 4 || got.FailureCount != 1 ||
		got.CostPlatformNanos != 700 || got.PromptTokens != 150 || got.CompletionTokens != 60 ||
		got.TotalTokens != 210 || got.PromptCacheReadTokens != 10 || got.PromptCacheWriteTokens != 5 ||
		got.LatencySumMS != 1300 || got.TimedRequests != 5 {
		t.Fatalf("row[0] metrics = %+v", got)
	}
	// Totals 覆盖全量 keys 行。
	if res.Totals.RequestCount != 11 || res.Totals.SuccessCount != 9 || res.Totals.FailureCount != 2 ||
		res.Totals.PromptTokens != 365 || res.Totals.CompletionTokens != 125 || res.Totals.TotalTokens != 490 ||
		res.Totals.CostPlatformNanos != 1575 || res.Totals.LatencySumMS != 2450 || res.Totals.TimedRequests != 11 {
		t.Fatalf("totals = %+v", res.Totals)
	}
	if res.CoverageStart == nil || *res.CoverageStart != "2026-09-01" {
		t.Fatalf("coverage_start = %v, want 2026-09-01", res.CoverageStart)
	}
	if res.StatusCodeRows == nil {
		t.Fatalf("status code rows should be non-nil empty slice")
	}
}

func TestQueryUsageDashboardUserIncludingZero(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "user"})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 3 || len(res.Rows) != 3 {
		t.Fatalf("row_count/len = %d/%d, want 3/3", res.RowCount, len(res.Rows))
	}
	var zeroRow *model.UsageDashboardRow
	for i := range res.Rows {
		row := &res.Rows[i]
		if row.UserID == nil {
			t.Fatalf("row[%d] missing user_id: %+v", i, row)
		}
		if row.Date != nil || row.ProviderModelID != nil || row.ServiceModelID != nil ||
			row.APIKeyID != nil || row.GroupID != nil || row.Endpoint != nil {
			t.Fatalf("row[%d] should only carry user dimension: %+v", i, row)
		}
		if *row.UserID == 0 {
			zeroRow = row
		}
	}
	if zeroRow == nil {
		t.Fatalf("user_id=0 row must be returned")
	}
	if zeroRow.RequestCount != 1 || zeroRow.CostPlatformNanos != 30 || zeroRow.TotalTokens != 12 {
		t.Fatalf("user_id=0 row = %+v", zeroRow)
	}

	zero := uint(0)
	filtered, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "user", UserID: &zero})
	if err != nil {
		t.Fatalf("QueryUsageDashboard filtered: %v", err)
	}
	if filtered.RowCount != 1 || len(filtered.Rows) != 1 {
		t.Fatalf("filtered row_count/len = %d/%d, want 1/1", filtered.RowCount, len(filtered.Rows))
	}
	if filtered.Rows[0].UserID == nil || *filtered.Rows[0].UserID != 0 || filtered.Rows[0].CostPlatformNanos != 30 {
		t.Fatalf("filtered row = %+v", filtered.Rows[0])
	}
	if filtered.Totals.RequestCount != 1 {
		t.Fatalf("filtered totals = %+v", filtered.Totals)
	}
}

func TestQueryUsageDashboardModelPair(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "model"})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 3 || len(res.Rows) != 3 {
		t.Fatalf("row_count/len = %d/%d, want 3/3", res.RowCount, len(res.Rows))
	}
	for i, row := range res.Rows {
		if row.ProviderModelID == nil || row.ServiceModelID == nil {
			t.Fatalf("row[%d] missing model ids: %+v", i, row)
		}
		if row.Date != nil || row.APIKeyID != nil || row.UserID != nil || row.GroupID != nil || row.Endpoint != nil {
			t.Fatalf("row[%d] should only carry model dimension: %+v", i, row)
		}
	}
	// 默认按 cost 降序：先 (11,21) 合并两个端点后 cost=700。
	first := res.Rows[0]
	if *first.ProviderModelID != 11 || *first.ServiceModelID != 21 ||
		first.RequestCount != 5 || first.SuccessCount != 5 || first.CostPlatformNanos != 700 {
		t.Fatalf("first model row = %+v", first)
	}

	providerID, serviceID := uint(11), uint(21)
	filtered, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "model", ProviderModelID: &providerID, ServiceModelID: &serviceID,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard filtered: %v", err)
	}
	if filtered.RowCount != 1 || len(filtered.Rows) != 1 || filtered.Rows[0].CostPlatformNanos != 700 {
		t.Fatalf("filtered = %+v", filtered)
	}

	unresolved := uint(0)
	unresolvedRes, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "model", ServiceModelID: &unresolved,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard service=0: %v", err)
	}
	if unresolvedRes.RowCount != 1 || len(unresolvedRes.Rows) != 1 {
		t.Fatalf("service=0 row_count = %d", unresolvedRes.RowCount)
	}
	row := unresolvedRes.Rows[0]
	if row.ServiceModelID == nil || *row.ServiceModelID != 0 || row.FailureCount != 1 || row.CostPlatformNanos != 100 {
		t.Fatalf("service=0 row = %+v", row)
	}
}

func TestQueryUsageDashboardEndpoint(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "endpoint"})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 3 || len(res.Rows) != 3 {
		t.Fatalf("row_count/len = %d/%d, want 3/3", res.RowCount, len(res.Rows))
	}
	// 默认 cost 降序：/v1/chat/completions(1325) > /v1/responses(200) > ""(50)。
	wantEndpoints := []string{"/v1/chat/completions", "/v1/responses", ""}
	for i, row := range res.Rows {
		if row.Endpoint == nil || *row.Endpoint != wantEndpoints[i] {
			t.Fatalf("row[%d].endpoint = %v, want %q", i, row.Endpoint, wantEndpoints[i])
		}
		if row.Date != nil || row.ProviderModelID != nil || row.ServiceModelID != nil ||
			row.APIKeyID != nil || row.UserID != nil || row.GroupID != nil {
			t.Fatalf("row[%d] should only carry endpoint dimension: %+v", i, row)
		}
	}
	if res.Totals.RequestCount != 11 || res.Totals.CostPlatformNanos != 1575 {
		t.Fatalf("totals = %+v", res.Totals)
	}

	empty := ""
	filtered, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "endpoint", Endpoint: &empty,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard empty endpoint: %v", err)
	}
	if filtered.RowCount != 1 || len(filtered.Rows) != 1 {
		t.Fatalf("empty endpoint row_count = %d", filtered.RowCount)
	}
	row := filtered.Rows[0]
	if row.Endpoint == nil || *row.Endpoint != "" || row.RequestCount != 1 || row.CostPlatformNanos != 50 {
		t.Fatalf("empty endpoint row = %+v", row)
	}
	if *filtered.CoverageStart != "2026-09-02" {
		t.Fatalf("empty endpoint coverage_start = %q", *filtered.CoverageStart)
	}
}

func TestQueryUsageDashboardStatusCode(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "status_code", Sort: "cost", Order: "asc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 4 || len(res.StatusCodeRows) != 4 {
		t.Fatalf("row_count/len = %d/%d, want 4/4", res.RowCount, len(res.StatusCodeRows))
	}
	if len(res.Rows) != 0 {
		t.Fatalf("status_code query should not return dashboard rows: %+v", res.Rows)
	}
	want := []struct {
		date     string
		endpoint string
		status   int
		count    int64
	}{
		{"2026-09-02", "/v1/responses", 400, 3},
		{"2026-09-02", "", 401, 1},
		{"2026-09-01", "/v1/chat/completions", 429, 2},
		{"2026-09-01", "/v1/chat/completions", 500, 1},
	}
	for i, w := range want {
		row := res.StatusCodeRows[i]
		if row.Date == nil || *row.Date != w.date || row.Endpoint == nil || *row.Endpoint != w.endpoint ||
			row.StatusCode != w.status || row.RequestCount != w.count {
			t.Fatalf("status row[%d] = %+v, want %+v", i, row, w)
		}
	}
	if res.Totals.RequestCount != 7 || res.Totals.SuccessCount != 0 || res.Totals.CostPlatformNanos != 0 {
		t.Fatalf("status totals = %+v", res.Totals)
	}
	if res.CoverageStart == nil || *res.CoverageStart != "2026-09-01" {
		t.Fatalf("coverage_start = %v", res.CoverageStart)
	}

	empty := ""
	filtered, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "status_code", Endpoint: &empty,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard empty endpoint: %v", err)
	}
	if filtered.RowCount != 1 || len(filtered.StatusCodeRows) != 1 {
		t.Fatalf("filtered row_count = %d", filtered.RowCount)
	}
	row := filtered.StatusCodeRows[0]
	if *row.Date != "2026-09-02" || *row.Endpoint != "" || row.StatusCode != 401 || row.RequestCount != 1 {
		t.Fatalf("filtered status row = %+v", row)
	}
	if filtered.Totals.RequestCount != 1 {
		t.Fatalf("filtered totals = %+v", filtered.Totals)
	}
}

func TestQueryUsageDashboardPaginationAndSorting(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "date", Limit: 1, Offset: 1,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard paged: %v", err)
	}
	if res.RowCount != 3 || len(res.Rows) != 1 || *res.Rows[0].Date != "2026-09-02" {
		t.Fatalf("paged = %+v", res)
	}
	if res.Totals.RequestCount != 11 || res.Totals.CostPlatformNanos != 1575 {
		t.Fatalf("paged totals must cover full set: %+v", res.Totals)
	}

	// success_rate 升序：无请求的 key 9 视为 0 排最前，不 panic。
	asc, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "key", Sort: "success_rate", Order: "asc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard success_rate asc: %v", err)
	}
	if len(asc.Rows) != 3 {
		t.Fatalf("success_rate rows = %d", len(asc.Rows))
	}
	if asc.Rows[0].APIKeyID == nil || *asc.Rows[0].APIKeyID != 9 {
		t.Fatalf("success_rate asc first = %+v, want key 9", asc.Rows[0])
	}
	if asc.Rows[1].APIKeyID == nil || *asc.Rows[1].APIKeyID != 1 {
		t.Fatalf("success_rate asc second = %+v, want key 1", asc.Rows[1])
	}
	desc, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "key", Sort: "success_rate", Order: "desc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard success_rate desc: %v", err)
	}
	if desc.Rows[len(desc.Rows)-1].APIKeyID == nil || *desc.Rows[len(desc.Rows)-1].APIKeyID != 9 {
		t.Fatalf("success_rate desc last = %+v, want key 9", desc.Rows[len(desc.Rows)-1])
	}

	// dimension 降序：key 9 > 2 > 1。
	dim, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "key", Sort: "dimension", Order: "desc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard dimension desc: %v", err)
	}
	wantKeys := []uint{9, 2, 1}
	for i, want := range wantKeys {
		if dim.Rows[i].APIKeyID == nil || *dim.Rows[i].APIKeyID != want {
			t.Fatalf("dimension desc row[%d] = %+v, want key %d", i, dim.Rows[i], want)
		}
	}
}

func TestQueryUsageDashboardDateRangeAndEmpty(t *testing.T) {
	store := seedDashboard(t)
	d2 := mustDate(t, "2026-09-02")
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "user", StartDate: &d2, EndDate: &d2,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard range: %v", err)
	}
	if res.RowCount != 2 || len(res.Rows) != 2 {
		t.Fatalf("range rows = %d, want 2", res.RowCount)
	}
	if res.CoverageStart == nil || *res.CoverageStart != "2026-09-02" {
		t.Fatalf("range coverage_start = %v", res.CoverageStart)
	}
	if res.Totals.RequestCount != 2 || res.Totals.FailureCount != 1 {
		t.Fatalf("range totals = %+v", res.Totals)
	}

	far := mustDate(t, "2027-01-01")
	empty, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "date", StartDate: &far,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard empty: %v", err)
	}
	if empty.Rows == nil || len(empty.Rows) != 0 {
		t.Fatalf("empty rows must be non-nil empty slice: %#v", empty.Rows)
	}
	if empty.RowCount != 0 || empty.CoverageStart != nil {
		t.Fatalf("empty result row_count/coverage = %d/%v, want 0/nil", empty.RowCount, empty.CoverageStart)
	}
	if empty.Totals.RequestCount != 0 || empty.Totals.CostPlatformNanos != 0 {
		t.Fatalf("empty totals = %+v", empty.Totals)
	}

	status, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "status_code", StartDate: &far,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard status empty: %v", err)
	}
	if status.StatusCodeRows == nil || len(status.StatusCodeRows) != 0 {
		t.Fatalf("empty status rows should be non-nil empty slice: %#v", status.StatusCodeRows)
	}
	if status.CoverageStart != nil || status.RowCount != 0 {
		t.Fatalf("empty status row_count/coverage = %d/%v", status.RowCount, status.CoverageStart)
	}
}

func TestQueryUsageDashboardDateFilterUsesInclusiveEnd(t *testing.T) {
	store := seedDashboard(t)
	d1 := mustDate(t, "2026-09-01")
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "date", StartDate: &d1, EndDate: &d1,
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 1 || len(res.Rows) != 1 || *res.Rows[0].Date != "2026-09-01" {
		t.Fatalf("inclusive end filter = %+v", res.Rows)
	}
}

func TestQueryUsageDashboardDateEntityTableSelection(t *testing.T) {
	store := seedDashboard(t)

	t.Run("model filter", func(t *testing.T) {
		providerID := uint(11)
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", ProviderModelID: &providerID,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard: %v", err)
		}
		if res.RowCount != 2 || len(res.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2", res.RowCount, len(res.Rows))
		}
		if *res.Rows[0].Date != "2026-09-01" || res.Rows[0].RequestCount != 2 || res.Rows[0].CostPlatformNanos != 300 ||
			*res.Rows[1].Date != "2026-09-02" || res.Rows[1].RequestCount != 3 || res.Rows[1].CostPlatformNanos != 400 {
			t.Fatalf("model filter rows = %+v", res.Rows)
		}
		if res.Totals.RequestCount != 5 || res.Totals.CostPlatformNanos != 700 {
			t.Fatalf("model filter totals = %+v", res.Totals)
		}
		if res.CoverageStart == nil || *res.CoverageStart != "2026-09-01" {
			t.Fatalf("model filter coverage = %v", res.CoverageStart)
		}
	})

	t.Run("provider and service id filter", func(t *testing.T) {
		providerID, serviceID := uint(12), uint(0)
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", ProviderModelID: &providerID, ServiceModelID: &serviceID,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard: %v", err)
		}
		if res.RowCount != 1 || len(res.Rows) != 1 {
			t.Fatalf("row_count/len = %d/%d, want 1/1", res.RowCount, len(res.Rows))
		}
		row := res.Rows[0]
		if *row.Date != "2026-09-01" || row.ProviderModelID != nil || row.ServiceModelID != nil {
			t.Fatalf("model ids must not leak into date rows: %+v", row)
		}
		if row.RequestCount != 1 || row.FailureCount != 1 || row.CostPlatformNanos != 100 {
			t.Fatalf("model filter row = %+v", row)
		}
	})

	t.Run("user filter", func(t *testing.T) {
		userID := uint(7)
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", UserID: &userID,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard: %v", err)
		}
		if res.RowCount != 2 || len(res.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2", res.RowCount, len(res.Rows))
		}
		if *res.Rows[0].Date != "2026-09-01" || res.Rows[0].RequestCount != 2 || res.Rows[0].CostPlatformNanos != 60 ||
			*res.Rows[1].Date != "2026-09-02" || res.Rows[1].RequestCount != 1 || res.Rows[1].CostPlatformNanos != 40 {
			t.Fatalf("user filter rows = %+v", res.Rows)
		}
		if res.Totals.RequestCount != 3 || res.Totals.CostPlatformNanos != 100 {
			t.Fatalf("user filter totals = %+v", res.Totals)
		}
		if res.Rows[0].UserID != nil {
			t.Fatalf("user id must not leak into date rows: %+v", res.Rows[0])
		}
	})

	t.Run("group filter", func(t *testing.T) {
		groupID := uint(3)
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", GroupID: &groupID,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard: %v", err)
		}
		if res.RowCount != 2 || len(res.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2", res.RowCount, len(res.Rows))
		}
		if *res.Rows[0].Date != "2026-09-01" || res.Rows[0].RequestCount != 1 || res.Rows[0].CostPlatformNanos != 20 ||
			*res.Rows[1].Date != "2026-09-02" || res.Rows[1].RequestCount != 1 || res.Rows[1].CostPlatformNanos != 10 {
			t.Fatalf("group filter rows = %+v", res.Rows)
		}
		if res.Totals.RequestCount != 2 || res.Totals.CostPlatformNanos != 30 {
			t.Fatalf("group filter totals = %+v", res.Totals)
		}
		if res.Rows[0].GroupID != nil {
			t.Fatalf("group id must not leak into date rows: %+v", res.Rows[0])
		}

		ungrouped := uint(0)
		zeroRes, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", GroupID: &ungrouped,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard group=0: %v", err)
		}
		if zeroRes.RowCount != 1 || len(zeroRes.Rows) != 1 ||
			zeroRes.Rows[0].RequestCount != 2 || zeroRes.Rows[0].CostPlatformNanos != 70 {
			t.Fatalf("group=0 rows = %+v", zeroRes.Rows)
		}
	})

	t.Run("key filter", func(t *testing.T) {
		keyID := uint(2)
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", APIKeyID: &keyID,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard: %v", err)
		}
		if res.RowCount != 2 || len(res.Rows) != 2 ||
			res.Rows[0].RequestCount != 2 || res.Rows[1].RequestCount != 1 ||
			res.Totals.CostPlatformNanos != 250 {
			t.Fatalf("key filter rows=%+v totals=%+v", res.Rows, res.Totals)
		}
	})
}

func TestQueryUsageDashboardGroupGrouping(t *testing.T) {
	store := seedDashboard(t)
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "group"})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	if res.RowCount != 2 || len(res.Rows) != 2 {
		t.Fatalf("row_count/len = %d/%d, want 2/2", res.RowCount, len(res.Rows))
	}
	// 默认 cost 降序：group 0 (70) 在 group 3 (30) 之前。
	want := []struct {
		id    uint
		count int64
		cost  int64
	}{
		{0, 2, 70},
		{3, 2, 30},
	}
	for i, w := range want {
		row := res.Rows[i]
		if row.GroupID == nil || *row.GroupID != w.id || row.RequestCount != w.count || row.CostPlatformNanos != w.cost {
			t.Fatalf("group row[%d] = %+v, want %+v", i, row, w)
		}
		if row.Date != nil || row.UserID != nil || row.APIKeyID != nil || row.ProviderModelID != nil ||
			row.ServiceModelID != nil || row.Endpoint != nil {
			t.Fatalf("group row[%d] should only carry group dimension: %+v", i, row)
		}
	}
	if res.Totals.RequestCount != 4 || res.Totals.CostPlatformNanos != 100 {
		t.Fatalf("group totals = %+v", res.Totals)
	}
	if res.CoverageStart == nil || *res.CoverageStart != "2026-09-01" {
		t.Fatalf("group coverage = %v", res.CoverageStart)
	}

	group3 := uint(3)
	filtered, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "group", GroupID: &group3})
	if err != nil {
		t.Fatalf("QueryUsageDashboard group=3: %v", err)
	}
	if filtered.RowCount != 1 || len(filtered.Rows) != 1 ||
		filtered.Rows[0].RequestCount != 2 || filtered.Rows[0].CostPlatformNanos != 30 {
		t.Fatalf("group=3 rows = %+v", filtered.Rows)
	}
}

func TestQueryUsageDashboardStatusCodeOrdering(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	d1 := mustDate(t, "2026-09-01")
	d2 := mustDate(t, "2026-09-02")
	rows := []model.DailyUsageError{
		{Date: d1, Endpoint: "/v1/chat/completions", StatusCode: 500, RequestCount: 1},
		{Date: d2, Endpoint: "/v1/chat/completions", StatusCode: 500, RequestCount: 2},
		{Date: d1, Endpoint: "/v1/responses", StatusCode: 500, RequestCount: 4},
		{Date: d2, Endpoint: "", StatusCode: 500, RequestCount: 8},
		{Date: d1, Endpoint: "/v1/chat/completions", StatusCode: 400, RequestCount: 16},
		{Date: d1, Endpoint: "/v1/chat/completions", StatusCode: 502, RequestCount: 32},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed daily_usage_errors: %v", err)
	}
	res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "status_code", Sort: "cost", Order: "desc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard: %v", err)
	}
	want := []struct {
		date     string
		endpoint string
		status   int
		count    int64
	}{
		{"2026-09-01", "/v1/chat/completions", 400, 16},
		{"2026-09-01", "/v1/chat/completions", 500, 1},
		{"2026-09-01", "/v1/responses", 500, 4},
		{"2026-09-02", "", 500, 8},
		{"2026-09-02", "/v1/chat/completions", 500, 2},
		{"2026-09-01", "/v1/chat/completions", 502, 32},
	}
	if res.RowCount != len(want) || len(res.StatusCodeRows) != len(want) {
		t.Fatalf("row_count/len = %d/%d, want %d", res.RowCount, len(res.StatusCodeRows), len(want))
	}
	for i, w := range want {
		row := res.StatusCodeRows[i]
		if row.Date == nil || *row.Date != w.date || row.Endpoint == nil || *row.Endpoint != w.endpoint ||
			row.StatusCode != w.status || row.RequestCount != w.count {
			t.Fatalf("status row[%d] = %+v, want %+v", i, row, w)
		}
	}
}

func TestQueryUsageDashboardSuccessRateUsesAggregates(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	d1 := mustDate(t, "2026-09-01")
	d2 := mustDate(t, "2026-09-02")
	rows := []model.DailyUsageKey{
		// key 1: 10/10 与 0/1 → 聚合成功率 10/11≈0.909
		{Date: d1, APIKeyID: 1, Endpoint: "", RequestCount: 10, SuccessCount: 10},
		{Date: d2, APIKeyID: 1, Endpoint: "", RequestCount: 1, SuccessCount: 0},
		// key 2: 0/1 与 2/2 → 聚合成功率 2/3≈0.667
		{Date: d1, APIKeyID: 2, Endpoint: "", RequestCount: 1, SuccessCount: 0},
		{Date: d2, APIKeyID: 2, Endpoint: "", RequestCount: 2, SuccessCount: 2},
		// key 3: 1/4 与 1/1 → 聚合成功率 2/5=0.4
		{Date: d1, APIKeyID: 3, Endpoint: "", RequestCount: 4, SuccessCount: 1},
		{Date: d2, APIKeyID: 3, Endpoint: "", RequestCount: 1, SuccessCount: 1},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed daily_usage_keys: %v", err)
	}
	asc, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "key", Sort: "success_rate", Order: "asc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard asc: %v", err)
	}
	wantAsc := []uint{3, 2, 1}
	if len(asc.Rows) != len(wantAsc) {
		t.Fatalf("asc rows = %d, want %d", len(asc.Rows), len(wantAsc))
	}
	for i, want := range wantAsc {
		if asc.Rows[i].APIKeyID == nil || *asc.Rows[i].APIKeyID != want {
			t.Fatalf("asc row[%d] = %+v, want key %d", i, asc.Rows[i], want)
		}
	}
	desc, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
		GroupBy: "key", Sort: "success_rate", Order: "desc",
	})
	if err != nil {
		t.Fatalf("QueryUsageDashboard desc: %v", err)
	}
	wantDesc := []uint{1, 2, 3}
	for i, want := range wantDesc {
		if desc.Rows[i].APIKeyID == nil || *desc.Rows[i].APIKeyID != want {
			t.Fatalf("desc row[%d] = %+v, want key %d", i, desc.Rows[i], want)
		}
	}
}

func TestQueryUsageDashboard_AgentDimension(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	d1 := mustDate(t, "2026-09-01")
	d2 := mustDate(t, "2026-09-02")
	rows := []model.DailyUsageAgent{
		{Date: d1, Agent: "dsh", Endpoint: "/v1/chat/completions", RequestCount: 2, TotalTokens: 30},
		{Date: d1, Agent: "codex", Endpoint: "/v1/chat/completions", RequestCount: 1, TotalTokens: 10},
		{Date: d2, Agent: "dsh", Endpoint: "/v1/chat/completions", RequestCount: 1, TotalTokens: 5},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed daily_usage_agents: %v", err)
	}

	t.Run("group by agent", func(t *testing.T) {
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{GroupBy: "agent"})
		if err != nil {
			t.Fatalf("QueryUsageDashboard agent: %v", err)
		}
		if res.RowCount != 2 || len(res.Rows) != 2 {
			t.Fatalf("agent row_count/len = %d/%d, want 2/2", res.RowCount, len(res.Rows))
		}
		got := map[string]model.UsageDashboardRow{}
		for i, row := range res.Rows {
			if row.Agent == nil {
				t.Fatalf("row[%d] missing agent dimension: %+v", i, row)
			}
			got[*row.Agent] = row
		}
		if dsh, ok := got["dsh"]; !ok || dsh.RequestCount != 3 || dsh.TotalTokens != 35 {
			t.Fatalf("dsh row = %+v, want request_count=3 total_tokens=35", got["dsh"])
		}
		if codex, ok := got["codex"]; !ok || codex.RequestCount != 1 || codex.TotalTokens != 10 {
			t.Fatalf("codex row = %+v, want request_count=1 total_tokens=10", got["codex"])
		}
		if res.Totals.RequestCount != 4 || res.Totals.TotalTokens != 45 {
			t.Fatalf("agent totals = %+v, want request_count=4 total_tokens=45", res.Totals)
		}
	})

	t.Run("date trend filtered by agent", func(t *testing.T) {
		dsh := "dsh"
		res, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "date", Agent: &dsh,
		})
		if err != nil {
			t.Fatalf("QueryUsageDashboard date+agent: %v", err)
		}
		if res.RowCount != 2 || len(res.Rows) != 2 {
			t.Fatalf("date+agent row_count/len = %d/%d, want 2/2", res.RowCount, len(res.Rows))
		}
		if *res.Rows[0].Date != "2026-09-01" || res.Rows[0].RequestCount != 2 || res.Rows[0].TotalTokens != 30 ||
			*res.Rows[1].Date != "2026-09-02" || res.Rows[1].RequestCount != 1 || res.Rows[1].TotalTokens != 5 {
			t.Fatalf("date+agent rows = %+v", res.Rows)
		}
		if res.Rows[0].Agent != nil {
			t.Fatalf("date row must not carry agent dimension: %+v", res.Rows[0])
		}
		if res.Totals.RequestCount != 3 || res.Totals.TotalTokens != 35 {
			t.Fatalf("date+agent totals = %+v, want request_count=3 total_tokens=35", res.Totals)
		}
	})

	t.Run("agent filter rejected for other dimensions", func(t *testing.T) {
		dsh := "dsh"
		_, err := store.QueryUsageDashboard(testCtx(), model.UsageDashboardFilter{
			GroupBy: "key", Agent: &dsh,
		})
		if err == nil || !model.IsValidationError(err) {
			t.Fatalf("group_by=key with agent error = %v, want validation error", err)
		}
	})
}
