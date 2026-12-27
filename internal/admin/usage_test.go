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

import (
	"context"
	"encoding/csv"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// seedUsage 写入一条用量日志并同步累计日聚合（聚合查询以日聚合表为数据源）。
func seedUsage(t *testing.T, store *model.Store, userID, keyID, groupID, modelID uint, total int, createdAt time.Time) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UserID:          userID,
		APIKeyID:        keyID,
		GroupID:         groupID,
		ProviderModelID: modelID,
		Model:           "test-model",
		Provider:        "mock",
		PromptTokens:    total,
		TotalTokens:     total,
		StatusCode:      http.StatusOK,
		Latency:         42,
		CreatedAt:       createdAt,
	}
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
	if err := store.UpsertDailyUsage(context.Background(), entry); err != nil {
		t.Fatalf("upsert daily usage: %v", err)
	}
}

// seedUsageFixture 造三条不同（用户/密钥/分组/模型）组合的用量：
//
//	user1/key11/group21/model31 = 100
//	user1/key11/group21/model32 = 50
//	user2/key12/group22/model31 = 30
func seedUsageFixture(t *testing.T, store *model.Store) {
	t.Helper()
	// 以业务时区当天中午为基准：避免 UTC 零点后两分钟内 now-1min/now-2min 跨日，
	// 使「按日期聚合为一行」的断言依赖测试运行时刻。
	loc := model.BusinessLocation()
	day := time.Now().In(loc)
	now := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc)
	seedUsage(t, store, 1, 11, 21, 31, 100, now)
	seedUsage(t, store, 1, 11, 21, 32, 50, now.Add(-time.Minute))
	seedUsage(t, store, 2, 12, 22, 31, 30, now.Add(-2*time.Minute))
}

// sumTotals 汇总聚合行的 total_tokens。
func sumTotals(rows []usageSummaryRowResp) int64 {
	var sum int64
	for _, r := range rows {
		sum += r.TotalTokens
	}
	return sum
}

// TestUsageSummary_GroupByAndFilters 覆盖聚合查询各维度与过滤条件。
func TestUsageSummary_GroupByAndFilters(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedUsageFixture(t, store)

	cases := []struct {
		name        string
		query       string
		wantGroupBy string
		wantRows    int
		wantTotal   int64
	}{
		{name: "default group by date", query: "", wantGroupBy: "date", wantRows: 1, wantTotal: 180},
		{name: "group by model", query: "group_by=model", wantGroupBy: "model", wantRows: 2, wantTotal: 180},
		{name: "group by key", query: "group_by=key", wantGroupBy: "key", wantRows: 2, wantTotal: 180},
		{name: "group by user", query: "group_by=user", wantGroupBy: "user", wantRows: 2, wantTotal: 180},
		{name: "group by group", query: "group_by=group", wantGroupBy: "group", wantRows: 2, wantTotal: 180},
		{name: "filter by user", query: "user_id=1", wantGroupBy: "date", wantRows: 1, wantTotal: 150},
		{name: "filter by group", query: "group_id=22", wantGroupBy: "date", wantRows: 1, wantTotal: 30},
		{name: "filter by key", query: "api_key_id=11", wantGroupBy: "date", wantRows: 1, wantTotal: 150},
		{name: "filter by model", query: "provider_model_id=31", wantGroupBy: "date", wantRows: 1, wantTotal: 130},
		{
			name:        "date range includes today",
			query:       "start=2020-01-01&end=2099-12-31",
			wantGroupBy: "date",
			wantRows:    1,
			wantTotal:   180,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := "/admin/usage/summary"
			if tc.query != "" {
				path += "?" + tc.query
			}
			status, body := doRequest(t, srv, http.MethodGet, path, adminToken, nil)
			assertStatus(t, status, http.StatusOK, body)
			got := mustDecode[usageSummaryResp](t, body)
			if got.GroupBy != tc.wantGroupBy {
				t.Errorf("group_by want %q, got %q", tc.wantGroupBy, got.GroupBy)
			}
			if len(got.Rows) != tc.wantRows {
				t.Fatalf("aggregate row count want %d, got %d, body: %s", tc.wantRows, len(got.Rows), body)
			}
			if sum := sumTotals(got.Rows); sum != tc.wantTotal {
				t.Errorf("total_tokens sum want %d, got %d", tc.wantTotal, sum)
			}
		})
	}

	t.Run("group by model breaks down per model", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?group_by=model", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		byModel := make(map[uint]int64)
		for _, row := range mustDecode[usageSummaryResp](t, body).Rows {
			byModel[row.ProviderModelID] = row.TotalTokens
		}
		if byModel[31] != 130 || byModel[32] != 50 {
			t.Errorf("group by model summary mismatch, got %+v", byModel)
		}
	})

	t.Run("invalid group_by 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?group_by=week", adminToken, nil)
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("invalid date 400", func(t *testing.T) {
		for _, q := range []string{"start=2026/01/01", "end=bad-date"} {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?"+q, adminToken, nil)
			if status != http.StatusBadRequest {
				t.Errorf("%s want 400, got %d, body: %s", q, status, body)
			}
		}
	})
}

// TestUsageSummary_IncludesCacheTokens 断言聚合结果含 cache read/write token 列与请求数。
func TestUsageSummary_IncludesCacheTokens(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	entry := &model.LLMUsageLog{
		UserID: 7, APIKeyID: 8, GroupID: 9, ProviderModelID: 10,
		PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7,
		PromptCacheReadTokens: 3, PromptCacheWriteTokens: 4,
		StatusCode: http.StatusOK, Latency: 11,
	}
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
	if err := store.UpsertDailyUsage(context.Background(), entry); err != nil {
		t.Fatalf("upsert daily usage: %v", err)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?user_id=7", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	rows := mustDecode[usageSummaryResp](t, body).Rows
	if len(rows) != 1 {
		t.Fatalf("aggregate row count want 1, got %d, body: %s", len(rows), body)
	}
	row := rows[0]
	if row.PromptCacheReadTokens != 3 || row.PromptCacheWriteTokens != 4 {
		t.Errorf("cache token want 3/4, got %d/%d", row.PromptCacheReadTokens, row.PromptCacheWriteTokens)
	}
	if row.TotalTokens != 7 || row.PromptTokens != 5 || row.CompletionTokens != 2 || row.RequestCount != 1 {
		t.Errorf("aggregate fields mismatch, got %+v", row)
	}
}

// TestUsageSummary_DateFillMissingDays 覆盖管理面按日聚合补齐缺失日期：
// 中间缺日期补零且升序、已有日期不被覆盖、未传范围/非法范围保持原行为、其他维度不受影响。
func TestUsageSummary_DateFillMissingDays(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	day1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	day3 := time.Date(2026, 1, 3, 10, 0, 0, 0, time.UTC)
	seedUsage(t, store, 1, 11, 21, 31, 100, day1)
	seedUsage(t, store, 1, 11, 21, 31, 300, day3)

	t.Run("fills missing middle date with zero row in ascending order", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date&start=2026-01-01&end=2026-01-03", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		rows := mustDecode[usageSummaryResp](t, body).Rows
		wantDates := []string{"2026-01-01", "2026-01-02", "2026-01-03"}
		if len(rows) != len(wantDates) {
			t.Fatalf("row count want %d, got %d, body: %s", len(wantDates), len(rows), body)
		}
		for i, want := range wantDates {
			if !strings.HasPrefix(rows[i].Date, want) {
				t.Fatalf("row %d date want prefix %q, got %q", i, want, rows[i].Date)
			}
		}
		if rows[0].TotalTokens != 100 || rows[0].PromptTokens != 100 || rows[0].RequestCount != 1 {
			t.Errorf("existing day1 row overwritten: %+v", rows[0])
		}
		if rows[2].TotalTokens != 300 || rows[2].PromptTokens != 300 || rows[2].RequestCount != 1 {
			t.Errorf("existing day3 row overwritten: %+v", rows[2])
		}
		zero := rows[1]
		if zero.PromptTokens != 0 || zero.CompletionTokens != 0 || zero.TotalTokens != 0 ||
			zero.PromptCacheReadTokens != 0 || zero.PromptCacheWriteTokens != 0 || zero.RequestCount != 0 ||
			zero.UserID != 0 || zero.APIKeyID != 0 || zero.ProviderModelID != 0 ||
			zero.ServiceModelID != 0 || zero.GroupID != 0 || zero.Currency != "" ||
			zero.CostVendorNanos != "0" || zero.CostPlatformNanos != "0" || zero.MixedCurrency {
			t.Errorf("missing day row not zero-valued: %+v", zero)
		}
	})

	t.Run("single existing day stays unchanged", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date&start=2026-01-01&end=2026-01-01", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		rows := mustDecode[usageSummaryResp](t, body).Rows
		if len(rows) != 1 || rows[0].TotalTokens != 100 || rows[0].RequestCount != 1 {
			t.Fatalf("rows = %+v, want single unchanged day1 row", rows)
		}
	})

	t.Run("range without data yields zero rows for each day", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date&start=2026-01-02&end=2026-01-02", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageSummaryResp](t, body)
		if len(got.Rows) != 1 || !strings.HasPrefix(got.Rows[0].Date, "2026-01-02") ||
			got.Rows[0].TotalTokens != 0 || got.Rows[0].RequestCount != 0 {
			t.Fatalf("rows = %+v, want one zero row for 2026-01-02", got.Rows)
		}
		if got.TotalCostPlatformNanos != "0" {
			t.Errorf("total_cost_platform_nanos want 0, got %q", got.TotalCostPlatformNanos)
		}
	})

	t.Run("no explicit range keeps original behavior", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		rows := mustDecode[usageSummaryResp](t, body).Rows
		if len(rows) != 2 {
			t.Fatalf("row count want 2 (data days only), got %d, body: %s", len(rows), body)
		}
		if !strings.HasPrefix(rows[0].Date, "2026-01-01") || !strings.HasPrefix(rows[1].Date, "2026-01-03") {
			t.Fatalf("rows dates = %q/%q, want 01-01/01-03", rows[0].Date, rows[1].Date)
		}
	})

	t.Run("other dimensions are not padded", func(t *testing.T) {
		for _, groupBy := range []string{"model", "key", "user", "group"} {
			status, body := doRequest(t, srv, http.MethodGet,
				"/admin/usage/summary?group_by="+groupBy+"&start=2026-01-01&end=2026-01-03", adminToken, nil)
			assertStatus(t, status, http.StatusOK, body)
			rows := mustDecode[usageSummaryResp](t, body).Rows
			if len(rows) != 1 || sumTotals(rows) != 400 {
				t.Errorf("group_by=%s rows = %+v, want one row summing 400", groupBy, rows)
			}
		}
	})

	t.Run("negative offset timezone keeps UTC date labels", func(t *testing.T) {
		model.SetLocation(time.FixedZone("UTC-8", -8*3600))
		t.Cleanup(func() { model.SetLocation(time.UTC) })
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date&start=2026-01-01&end=2026-01-03", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		rows := mustDecode[usageSummaryResp](t, body).Rows
		wantDates := []string{"2026-01-01", "2026-01-02", "2026-01-03"}
		if len(rows) != len(wantDates) {
			t.Fatalf("row count want %d, got %d, body: %s", len(wantDates), len(rows), body)
		}
		for i, want := range wantDates {
			if !strings.HasPrefix(rows[i].Date, want) {
				t.Fatalf("row %d date want prefix %q, got %q", i, want, rows[i].Date)
			}
		}
		if rows[0].TotalTokens != 100 || rows[1].TotalTokens != 0 || rows[2].TotalTokens != 300 {
			t.Fatalf("rows tokens = %d/%d/%d, want 100/0/300", rows[0].TotalTokens, rows[1].TotalTokens, rows[2].TotalTokens)
		}
	})

	t.Run("invalid range or excessive span keeps original behavior", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date&start=2026-01-03&end=2026-01-01", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if rows := mustDecode[usageSummaryResp](t, body).Rows; len(rows) != 0 {
			t.Errorf("reversed range rows = %+v, want empty", rows)
		}
		status, body = doRequest(t, srv, http.MethodGet,
			"/admin/usage/summary?group_by=date&start=2020-01-01&end=2099-12-31", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if rows := mustDecode[usageSummaryResp](t, body).Rows; len(rows) != 2 {
			t.Errorf("excessive span row count want 2 (no expansion), got %d", len(rows))
		}
	})
}

// TestUsageLogs_PaginationAndOrder 覆盖明细查询的分页、倒序与过滤。
func TestUsageLogs_PaginationAndOrder(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	now := time.Now().UTC()
	seedUsage(t, store, 1, 11, 21, 31, 100, now)
	seedUsage(t, store, 1, 11, 21, 31, 200, now.Add(-time.Minute))
	seedUsage(t, store, 2, 12, 22, 32, 300, now.Add(-2*time.Minute))

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageLogsResp](t, body)
	if got.Total != 3 || got.Page != 1 || got.PageSize != 50 || len(got.Logs) != 3 {
		t.Fatalf("default pagination mismatch, body: %s", body)
	}
	// 时间倒序：最新的 total=100 在最前，最旧的 total=300 在最后。
	wantOrder := []int{100, 200, 300}
	for i, want := range wantOrder {
		if got.Logs[i].TotalTokens != want {
			t.Errorf("row %d total_tokens want %d (desc), got %d", i, want, got.Logs[i].TotalTokens)
		}
	}
	first := got.Logs[0]
	if first.ID == 0 || first.Model != "test-model" || first.Provider != "mock" ||
		first.UserID != 1 || first.APIKeyID != 11 || first.GroupID != 21 || first.ProviderModelID != 31 ||
		first.StatusCode != http.StatusOK || first.Latency != 42 || first.CreatedAt == "" {
		t.Errorf("log row fields mismatch, got %+v", first)
	}

	t.Run("pagination", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs?page=1&page_size=2", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		page1 := mustDecode[usageLogsResp](t, body)
		if page1.Total != 3 || len(page1.Logs) != 2 || page1.PageSize != 2 {
			t.Fatalf("page 1 mismatch, body: %s", body)
		}

		status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/logs?page=2&page_size=2", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		page2 := mustDecode[usageLogsResp](t, body)
		if page2.Total != 3 || len(page2.Logs) != 1 || page2.Logs[0].TotalTokens != 300 {
			t.Errorf("page 2 mismatch, body: %s", body)
		}
	})

	t.Run("page_size clamped to upper limit", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs?page_size=9999", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[usageLogsResp](t, body); got.PageSize != 500 {
			t.Errorf("page_size want clamped to 500, got %d", got.PageSize)
		}
	})

	t.Run("filter by user", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs?user_id=2", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageLogsResp](t, body)
		if got.Total != 1 || got.Logs[0].UserID != 2 {
			t.Errorf("filter by user mismatch, body: %s", body)
		}
	})

	t.Run("invalid pagination and date 400", func(t *testing.T) {
		for _, q := range []string{"page=0", "page=abc", "page_size=0", "start=2026/01/01", "end=oops"} {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs?"+q, adminToken, nil)
			if status != http.StatusBadRequest {
				t.Errorf("%s want 400, got %d, body: %s", q, status, body)
			}
		}
	})
}

// seedCostUsage 写入一条带金额的用量并同步日聚合：日聚合按聚合键去重累计，
// 故不同上游模型（provider_model_id）才能形成跨币种的两行。
func seedCostUsage(t *testing.T, store *model.Store, modelID uint, currency string, vendor, platform int64) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UserID:            1,
		APIKeyID:          1,
		ProviderModelID:   modelID,
		Model:             "cost-model",
		Provider:          "mock",
		TotalTokens:       10,
		StatusCode:        http.StatusOK,
		Currency:          currency,
		CostVendorNanos:   vendor,
		CostPlatformNanos: platform,
	}
	if err := store.UpsertDailyUsage(context.Background(), entry); err != nil {
		t.Fatalf("upsert daily usage: %v", err)
	}
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
}

// 聚合响应顶层带结算金额合计与结算币种。
func TestUsageSummary_IncludesCostTotals(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedCostUsage(t, store, 1, "CNY", 500_000, 500_000)
	seedCostUsage(t, store, 2, "USD", 100_000, 710_000)

	for _, groupBy := range []string{"date", "user", "group"} {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?group_by="+groupBy, adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageSummaryResp](t, body)
		if got.TotalCostPlatformNanos != "1210000" || got.PlatformCurrency != "CNY" {
			t.Fatalf("group_by=%s summary = %+v", groupBy, got)
		}
		raw := mustDecode[map[string]any](t, body)
		if raw["total_cost_platform_nanos"] != "1210000" {
			t.Fatalf("group_by=%s total_cost_platform_nanos = %#v, want string \"1210000\"", groupBy, raw["total_cost_platform_nanos"])
		}
	}

	// 过滤后合计只覆盖命中行。
	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?provider_model_id=2", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[usageSummaryResp](t, body); got.TotalCostPlatformNanos != "710000" {
		t.Fatalf("filtered total = %s, want 710000", got.TotalCostPlatformNanos)
	}
}

// 非 model 维度跨币种时 cost_vendor_nanos 置 0 且 mixed_currency=true；
// group_by=model 时行币种唯一，模型币种金额保留。
func TestUsageSummary_MixedCurrencyFlag(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedCostUsage(t, store, 1, "CNY", 500_000, 500_000)
	seedCostUsage(t, store, 2, "USD", 100_000, 710_000)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?group_by=date", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	rows := mustDecode[usageSummaryResp](t, body).Rows
	if len(rows) != 1 || !rows[0].MixedCurrency {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].CostVendorNanos != "0" || rows[0].CostPlatformNanos != "1210000" {
		t.Fatalf("mixed row costs = %s/%s, want 0/1210000", rows[0].CostVendorNanos, rows[0].CostPlatformNanos)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/summary?group_by=model", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	byModel := make(map[uint]usageSummaryRowResp)
	for _, row := range mustDecode[usageSummaryResp](t, body).Rows {
		byModel[row.ProviderModelID] = row
	}
	if r := byModel[1]; r.Currency != "CNY" || r.CostVendorNanos != "500000" || r.MixedCurrency {
		t.Errorf("model 1 row = %+v", r)
	}
	if r := byModel[2]; r.Currency != "USD" || r.CostVendorNanos != "100000" || r.MixedCurrency {
		t.Errorf("model 2 row = %+v", r)
	}
}

// 明细行带两列金额，币种取平台结算币种（明细表不冗余币种）。
func TestUsageLogs_IncludesCostColumns(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedCostUsage(t, store, 1, "USD", 100_000, 710_000)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	logs := mustDecode[usageLogsResp](t, body).Logs
	if len(logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(logs))
	}
	row := logs[0]
	if row.Currency != "CNY" || row.CostVendorNanos != "100000" || row.CostPlatformNanos != "710000" {
		t.Fatalf("log row = %+v", row)
	}
	raw := mustDecode[map[string]any](t, body)
	rawRow := raw["logs"].([]any)[0].(map[string]any)
	if rawRow["cost_vendor_nanos"] != "100000" || rawRow["cost_platform_nanos"] != "710000" {
		t.Fatalf("nanos fields must be JSON strings, got %#v/%#v", rawRow["cost_vendor_nanos"], rawRow["cost_platform_nanos"])
	}
}

// CSV 表头与管理面明细 JSON 字段一一对应，金额列在 created_at 之前。
func TestUsageExport_HeaderHasCostColumns(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedCostUsage(t, store, 1, "USD", 100_000, 710_000)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/export?format=csv", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	want := "status_code,latency,cost_vendor_nanos,cost_platform_nanos,created_at"
	if !strings.HasSuffix(lines[0], want) {
		t.Fatalf("csv header = %s, want suffix %s", lines[0], want)
	}
	if len(lines) != 2 {
		t.Fatalf("csv rows = %q, want header + 1 record", lines)
	}
	if !strings.Contains(lines[1], ",100000,710000,") {
		t.Fatalf("csv data row lacks cost columns: %s", lines[1])
	}

	t.Run("json export mirrors cost columns", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/export?format=json", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[struct {
			Logs []usageLogResp `json:"logs"`
		}](t, body)
		if len(got.Logs) != 1 {
			t.Fatalf("json export logs = %d, want 1", len(got.Logs))
		}
		if row := got.Logs[0]; row.CostPlatformNanos != "710000" || row.Currency != "CNY" {
			t.Fatalf("json export row = %+v", row)
		}
	})
}

// TestUsageExportColumns 钉住导出的模型维度列：CSV 表头与 JSON 明细都带
// provider_model_id 与 service_model_id 两列，且旧列名 ai_model_id 不再出现。 // renamed:asserts-absence
func TestUsageExportColumns(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	entry := &model.LLMUsageLog{
		UserID: 1, APIKeyID: 2, GroupID: 3,
		ProviderModelID: 41, ServiceModelID: 42,
		Model: "upstream-a", Provider: "mock", TotalTokens: 10,
		StatusCode: http.StatusOK, CreatedAt: time.Now().UTC(),
	}
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/export?format=csv", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	rows, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	header := rows[0]
	idx := make(map[string]int, len(header))
	for i, name := range header {
		idx[name] = i
	}
	providerCol, ok := idx["provider_model_id"]
	if !ok {
		t.Fatalf("csv header lacks provider_model_id: %v", header)
	}
	serviceCol, ok := idx["service_model_id"]
	if !ok {
		t.Fatalf("csv header lacks service_model_id: %v", header)
	}
	if _, legacy := idx["ai_model_id"]; legacy { // renamed:asserts-absence
		t.Fatalf("csv header still carries the legacy ai_model_id column: %v", header) // renamed:asserts-absence
	}
	if len(rows) != 2 {
		t.Fatalf("csv rows = %d, want header + 1 record", len(rows))
	}
	if got := rows[1][providerCol]; got != "41" {
		t.Fatalf("provider_model_id column = %q, want 41", got)
	}
	if got := rows[1][serviceCol]; got != "42" {
		t.Fatalf("service_model_id column = %q, want 42", got)
	}

	t.Run("json export carries both dimensions", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/export?format=json", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[struct {
			Logs []usageLogResp `json:"logs"`
		}](t, body)
		if len(got.Logs) != 1 {
			t.Fatalf("json export logs = %d, want 1", len(got.Logs))
		}
		if row := got.Logs[0]; row.ProviderModelID != 41 || row.ServiceModelID != 42 {
			t.Fatalf("json export dimensions = %d/%d, want 41/42", row.ProviderModelID, row.ServiceModelID)
		}
	})
}

// TestUsageLogsAndExportIncludeAgent 钉住用量明细与导出都透出 Agent 维度：
// 明细列表取到 agent，CSV 的 agent 列紧跟 provider，JSON 导出一致。
func TestUsageLogsAndExportIncludeAgent(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	entry := &model.LLMUsageLog{
		UserID: 1, APIKeyID: 2, GroupID: 3,
		ProviderModelID: 41, ServiceModelID: 42,
		Model: "upstream-a", Provider: "mock", Agent: "dsh", TotalTokens: 10,
		StatusCode: http.StatusOK, CreatedAt: time.Now().UTC(),
	}
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/logs", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	logs := mustDecode[usageLogsResp](t, body).Logs
	if len(logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(logs))
	}
	if logs[0].Agent != "dsh" {
		t.Fatalf("log agent = %q, want dsh", logs[0].Agent)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/export?format=csv", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	rows, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("csv rows = %d, want header + 1 record", len(rows))
	}
	header := rows[0]
	agentCol := -1
	for i, name := range header {
		if name == "agent" {
			if i != len(header)-1 && header[i-1] != "provider" {
				t.Fatalf("agent column at %d is not right after provider: %v", i, header)
			}
			agentCol = i
		}
	}
	if agentCol < 0 {
		t.Fatalf("csv header lacks agent column: %v", header)
	}
	if got := rows[1][agentCol]; got != "dsh" {
		t.Fatalf("csv agent column = %q, want dsh", got)
	}

	t.Run("json export carries agent", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/export?format=json", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageLogsResp](t, body)
		if len(got.Logs) != 1 {
			t.Fatalf("json export logs = %d, want 1", len(got.Logs))
		}
		if got.Logs[0].Agent != "dsh" {
			t.Fatalf("json export agent = %q, want dsh", got.Logs[0].Agent)
		}
	})
}

func TestUsageSummary_IncludeDescendants(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := &model.Group{Name: "root"}
	if err := store.CreateGroup(context.Background(), root); err != nil {
		t.Fatalf("create root: %v", err)
	}
	child := &model.Group{Name: "child", ParentGroupID: root.ID}
	removed := &model.Group{Name: "removed", ParentGroupID: root.ID}
	sibling := &model.Group{Name: "sibling"}
	for _, g := range []*model.Group{child, removed, sibling} {
		if err := store.CreateGroup(context.Background(), g); err != nil {
			t.Fatalf("create group: %v", err)
		}
	}
	now := time.Now().UTC()
	seedUsage(t, store, 1, 11, root.ID, 31, 10, now)
	seedUsage(t, store, 1, 12, child.ID, 32, 20, now)
	seedUsage(t, store, 1, 13, removed.ID, 33, 30, now)
	seedUsage(t, store, 1, 14, sibling.ID, 34, 40, now)
	if err := store.DeleteGroup(context.Background(), removed.ID); err != nil {
		t.Fatalf("delete group: %v", err)
	}

	cases := []struct {
		name  string
		query string
		want  int64
	}{
		{name: "direct", query: "group_id=" + itoa(root.ID), want: 10},
		{name: "subtree includes soft-deleted descendant", query: "group_id=" + itoa(root.ID) + "&include_descendants=true", want: 60},
		{name: "unknown group is empty", query: "group_id=999999&include_descendants=true", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?"+tc.query, adminToken, nil)
			assertStatus(t, status, http.StatusOK, body)
			got := mustDecode[usageSummaryResp](t, body)
			if sum := sumTotals(got.Rows); sum != tc.want {
				t.Fatalf("total_tokens = %d, want %d (body: %s)", sum, tc.want, body)
			}
		})
	}

	for _, query := range []string{
		"include_descendants=true",
		"group_id=" + itoa(root.ID) + "&include_descendants=maybe",
	} {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/summary?"+query, adminToken, nil)
		if status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (body: %s)", query, status, body)
		}
	}
}
