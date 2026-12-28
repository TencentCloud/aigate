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
	"net/http"
	"testing"
	"time"

	"aigate/internal/model"
)

// dashboardEnvelope 是看板响应的通用解析结构；行与总计用 map 断言字段是否存在。
type dashboardEnvelope struct {
	GroupBy          string           `json:"group_by"`
	PlatformCurrency string           `json:"platform_currency"`
	RowCount         int              `json:"row_count"`
	CoverageStart    *string          `json:"coverage_start"`
	Rows             []map[string]any `json:"rows"`
	Totals           map[string]any   `json:"totals"`
}

// seedDashboardUsage 写入一条明细并同步派生日报，供看板聚合查询。
func seedDashboardUsage(t *testing.T, store *model.Store, entry *model.LLMUsageLog) {
	t.Helper()
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
	if err := store.UpsertUsageDailyStats(context.Background(), entry); err != nil {
		t.Fatalf("upsert usage daily stats: %v", err)
	}
}

// seedDashboardFixture 造覆盖两个日期、两个用户/密钥、未分组、两个模型组合与空端点的样本。
func seedDashboardFixture(t *testing.T, store *model.Store) {
	t.Helper()
	d1 := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 1, APIKeyID: 11, GroupID: 0, ProviderModelID: 31, ServiceModelID: 41,
		Endpoint: "/v1/chat/completions", TotalTokens: 100, StatusCode: http.StatusOK,
		Latency: 100, CostPlatformNanos: 500, CreatedAt: d2,
	})
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 1, APIKeyID: 11, GroupID: 21, ProviderModelID: 32, ServiceModelID: 42,
		Endpoint: "/v1/responses", TotalTokens: 50, StatusCode: http.StatusInternalServerError,
		Latency: 200, CostPlatformNanos: 700, CreatedAt: d1,
	})
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 2, APIKeyID: 12, GroupID: 21, ProviderModelID: 31, ServiceModelID: 41,
		Endpoint: "/v1/chat/completions", TotalTokens: 30, StatusCode: http.StatusOK,
		Latency: 100, CostPlatformNanos: 300, CreatedAt: d1,
	})
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 2, APIKeyID: 12, GroupID: 0, ProviderModelID: 32, ServiceModelID: 0,
		Endpoint: "", TotalTokens: 20, StatusCode: http.StatusOK,
		Latency: 50, CostPlatformNanos: 100, CreatedAt: d1,
	})
}

// TestUsageDashboard_DefaultDate 覆盖默认 group_by=date 的信封与指标。
func TestUsageDashboard_DefaultDate(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedDashboardFixture(t, store)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[dashboardEnvelope](t, body)
	if got.GroupBy != "date" {
		t.Errorf("group_by want date, got %q", got.GroupBy)
	}
	if got.PlatformCurrency != "CNY" {
		t.Errorf("platform_currency want CNY, got %q", got.PlatformCurrency)
	}
	if got.RowCount != 2 || len(got.Rows) != 2 {
		t.Fatalf("row_count/len = %d/%d, want 2/2, body: %s", got.RowCount, len(got.Rows), body)
	}
	if got.CoverageStart == nil || *got.CoverageStart != "2026-09-01" {
		t.Errorf("coverage_start = %v, want 2026-09-01", got.CoverageStart)
	}
	if got.Rows[0]["date"] != "2026-09-01" || got.Rows[1]["date"] != "2026-09-02" {
		t.Errorf("date rows not ascending: %+v", got.Rows)
	}
	if got.Rows[0]["request_count"] != float64(3) || got.Rows[0]["total_tokens"] != float64(100) ||
		got.Rows[0]["cost_platform_nanos"] != "1100" {
		t.Errorf("row[0] = %+v", got.Rows[0])
	}
	if got.Rows[1]["request_count"] != float64(1) || got.Rows[1]["cost_platform_nanos"] != "500" {
		t.Errorf("row[1] = %+v", got.Rows[1])
	}
	if got.Totals["request_count"] != float64(4) || got.Totals["success_count"] != float64(3) ||
		got.Totals["failure_count"] != float64(1) || got.Totals["total_tokens"] != float64(200) ||
		got.Totals["cost_platform_nanos"] != "1600" {
		t.Errorf("totals = %+v", got.Totals)
	}
}

// TestUsageDashboard_Dimensions 覆盖各分组维度的行字段与 0/空串显式输出。
func TestUsageDashboard_Dimensions(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedDashboardFixture(t, store)

	t.Run("model", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=model", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 3 || len(got.Rows) != 3 {
			t.Fatalf("row_count/len = %d/%d, want 3/3", got.RowCount, len(got.Rows))
		}
		foundUnresolved := false
		for _, row := range got.Rows {
			if _, ok := row["date"]; ok {
				t.Errorf("model row must not carry date: %+v", row)
			}
			provider, ok := row["provider_model_id"].(float64)
			if !ok {
				t.Fatalf("model row missing provider_model_id: %+v", row)
			}
			service, ok := row["service_model_id"].(float64)
			if !ok {
				t.Fatalf("model row missing service_model_id: %+v", row)
			}
			if provider == 32 && service == 0 {
				foundUnresolved = true
				if row["request_count"] != float64(1) || row["cost_platform_nanos"] != "100" {
					t.Errorf("unresolved model row = %+v", row)
				}
			}
		}
		if !foundUnresolved {
			t.Errorf("expected explicit service_model_id=0 row, got %+v", got.Rows)
		}
	})

	t.Run("key", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=key", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 2 || len(got.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2", got.RowCount, len(got.Rows))
		}
		for _, row := range got.Rows {
			if _, ok := row["api_key_id"].(float64); !ok {
				t.Errorf("key row missing api_key_id: %+v", row)
			}
		}
	})

	t.Run("group zero", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=group", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 2 || len(got.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2", got.RowCount, len(got.Rows))
		}
		foundZero := false
		for _, row := range got.Rows {
			groupID, ok := row["group_id"].(float64)
			if !ok {
				t.Fatalf("group row missing group_id: %+v", row)
			}
			if groupID == 0 {
				foundZero = true
				if row["request_count"] != float64(2) || row["cost_platform_nanos"] != "600" {
					t.Errorf("ungrouped row = %+v", row)
				}
			}
		}
		if !foundZero {
			t.Errorf("expected group_id=0 row, got %+v", got.Rows)
		}
	})

	t.Run("endpoint empty string", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=endpoint", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 3 || len(got.Rows) != 3 {
			t.Fatalf("row_count/len = %d/%d, want 3/3", got.RowCount, len(got.Rows))
		}
		foundEmpty := false
		for _, row := range got.Rows {
			endpoint, ok := row["endpoint"].(string)
			if !ok {
				t.Fatalf("endpoint row missing endpoint: %+v", row)
			}
			if endpoint == "" {
				foundEmpty = true
			}
		}
		if !foundEmpty {
			t.Errorf("expected empty endpoint row, got %+v", got.Rows)
		}
	})

	t.Run("status_code metrics only request_count", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=status_code", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 1 || len(got.Rows) != 1 {
			t.Fatalf("row_count/len = %d/%d, want 1/1, body: %s", got.RowCount, len(got.Rows), body)
		}
		if got.Rows[0]["status_code"] != float64(500) || got.Rows[0]["request_count"] != float64(1) {
			t.Errorf("status row[0] = %+v", got.Rows[0])
		}
		for _, row := range got.Rows {
			for _, absent := range []string{"success_count", "failure_count", "total_tokens", "cost_platform_nanos"} {
				if _, ok := row[absent]; ok {
					t.Errorf("status_code row must not carry %s: %+v", absent, row)
				}
			}
			if _, ok := row["date"].(string); !ok {
				t.Errorf("status_code row missing date: %+v", row)
			}
			if _, ok := row["endpoint"].(string); !ok {
				t.Errorf("status_code row missing endpoint: %+v", row)
			}
		}
		if len(got.Totals) != 1 || got.Totals["request_count"] != float64(1) {
			t.Errorf("status_code totals must only carry request_count, got %+v", got.Totals)
		}
	})
}

// TestUsageDashboard_FiltersAndPagination 覆盖实体过滤、空端点过滤与 limit 不影响总计。
func TestUsageDashboard_FiltersAndPagination(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedDashboardFixture(t, store)

	t.Run("group_id=0 filters ungrouped", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_id=0", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 2 || len(got.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2", got.RowCount, len(got.Rows))
		}
		if got.Totals["request_count"] != float64(2) || got.Totals["total_tokens"] != float64(120) ||
			got.Totals["cost_platform_nanos"] != "600" {
			t.Errorf("group_id=0 totals = %+v", got.Totals)
		}
	})

	t.Run("group_by=group with group_id=0", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=group&group_id=0", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 1 || len(got.Rows) != 1 {
			t.Fatalf("row_count/len = %d/%d, want 1/1", got.RowCount, len(got.Rows))
		}
		if got.Rows[0]["group_id"] != float64(0) || got.Rows[0]["request_count"] != float64(2) {
			t.Errorf("ungrouped row = %+v", got.Rows[0])
		}
	})

	t.Run("empty endpoint filter", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?endpoint=", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 1 || got.Totals["request_count"] != float64(1) ||
			got.Totals["total_tokens"] != float64(20) {
			t.Errorf("empty endpoint result = %+v", got)
		}
	})

	t.Run("limit only shrinks rows not totals", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=key&limit=1", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 2 || len(got.Rows) != 1 {
			t.Fatalf("row_count/len = %d/%d, want 2/1", got.RowCount, len(got.Rows))
		}
		if got.Totals["request_count"] != float64(4) || got.Totals["total_tokens"] != float64(200) ||
			got.Totals["cost_platform_nanos"] != "1600" {
			t.Errorf("paged totals must cover full set, got %+v", got.Totals)
		}
	})

	t.Run("offset returns next row", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=key&limit=1&offset=1", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if len(got.Rows) != 1 || got.Rows[0]["api_key_id"] != float64(12) {
			t.Errorf("offset row = %+v", got.Rows)
		}
	})
}

// TestUsageDashboard_BadRequests 覆盖参数错误映射为 400。
func TestUsageDashboard_BadRequests(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	seedDashboardFixture(t, store)

	queries := []string{
		"start=2026-09-02&end=2026-09-01",
		"start=bad",
		"group_by=week",
		"group_by=key&group_id=0",
		"group_by=key&provider_model_id=31",
		"group_by=user&api_key_id=1",
		"api_key_id=11&user_id=1",
		"group_id=abc",
		"group_id=",
		"limit=0",
		"sort=unknown",
	}
	for _, q := range queries {
		t.Run(q, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?"+q, adminToken, nil)
			assertStatus(t, status, http.StatusBadRequest, body)
			if decodeError(t, body).Error.Message == "" {
				t.Errorf("error body should carry an English message, got %s", body)
			}
		})
	}
}

// TestUsageDashboard_Auth 覆盖未登录 401 与普通用户 403。
func TestUsageDashboard_Auth(t *testing.T) {
	srv, store := newTestServer(t)
	_, userToken := seedUser(t, store, "alice", model.RoleUser, true)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard", "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)

	status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard", userToken, nil)
	assertStatus(t, status, http.StatusForbidden, body)
}

// TestUsageDashboard_PlatformCurrencyAndEmpty 覆盖币种取设置值，以及无数据时的空态形状。
func TestUsageDashboard_PlatformCurrencyAndEmpty(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"platform_currency": "usd",
	})
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	raw := mustDecode[map[string]any](t, body)
	if raw["platform_currency"] != "USD" {
		t.Errorf("platform_currency want USD, got %#v", raw["platform_currency"])
	}
	rows, ok := raw["rows"].([]any)
	if !ok || len(rows) != 0 {
		t.Errorf("empty rows want [], got %#v", raw["rows"])
	}
	if coverage, ok := raw["coverage_start"]; !ok || coverage != nil {
		t.Errorf("coverage_start want null key present, got present=%v value=%#v", ok, coverage)
	}
	if _, ok := raw["totals"].(map[string]any); !ok {
		t.Errorf("totals should be an object, got %#v", raw["totals"])
	}
	got := mustDecode[dashboardEnvelope](t, body)
	if got.GroupBy != "date" || got.RowCount != 0 {
		t.Errorf("empty envelope = %+v", got)
	}
	if got.Totals["request_count"] != float64(0) || got.Totals["cost_platform_nanos"] != "0" {
		t.Errorf("empty totals = %+v", got.Totals)
	}
}

// TestUsageDashboard_AgentFilter 覆盖 agent 分组、agent 过滤、按天走势与非法组合。
func TestUsageDashboard_AgentFilter(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	d1 := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 1, APIKeyID: 11, Agent: "dsh", Endpoint: "/v1/chat/completions",
		TotalTokens: 30, StatusCode: http.StatusOK, CreatedAt: d1,
	})
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 2, APIKeyID: 12, Agent: "codex", Endpoint: "/v1/chat/completions",
		TotalTokens: 10, StatusCode: http.StatusOK, CreatedAt: d1,
	})
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 1, APIKeyID: 11, Agent: "", Endpoint: "/v1/responses",
		TotalTokens: 7, StatusCode: http.StatusOK, CreatedAt: d2,
	})
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		UserID: 1, APIKeyID: 11, Agent: "dsh", Endpoint: "/v1/responses",
		TotalTokens: 5, StatusCode: http.StatusOK, CreatedAt: d2,
	})

	t.Run("group by agent includes empty bucket", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=agent", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 3 || len(got.Rows) != 3 {
			t.Fatalf("row_count/len = %d/%d, want 3/3, body: %s", got.RowCount, len(got.Rows), body)
		}
		agents := map[string]map[string]any{}
		for _, row := range got.Rows {
			agent, ok := row["agent"].(string)
			if !ok {
				t.Fatalf("agent row missing agent field: %+v", row)
			}
			agents[agent] = row
		}
		if row, ok := agents[""]; !ok || row["request_count"] != float64(1) || row["total_tokens"] != float64(7) {
			t.Fatalf("empty agent bucket = %+v, want explicit '' bucket with request_count=1 total_tokens=7", agents[""])
		}
		if row := agents["dsh"]; row == nil || row["request_count"] != float64(2) || row["total_tokens"] != float64(35) {
			t.Fatalf("dsh row = %+v, want request_count=2 total_tokens=35", row)
		}
		if row := agents["codex"]; row == nil || row["request_count"] != float64(1) || row["total_tokens"] != float64(10) {
			t.Fatalf("codex row = %+v, want request_count=1 total_tokens=10", row)
		}
	})

	t.Run("date trend filtered by agent", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=date&agent=dsh", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 2 || len(got.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2, body: %s", got.RowCount, len(got.Rows), body)
		}
		if got.Rows[0]["date"] != "2026-09-01" || got.Rows[0]["request_count"] != float64(1) ||
			got.Rows[0]["total_tokens"] != float64(30) ||
			got.Rows[1]["date"] != "2026-09-02" || got.Rows[1]["request_count"] != float64(1) ||
			got.Rows[1]["total_tokens"] != float64(5) {
			t.Fatalf("date rows = %+v", got.Rows)
		}
		if _, ok := got.Rows[0]["agent"]; ok {
			t.Errorf("date row must not carry agent dimension: %+v", got.Rows[0])
		}
		if got.Totals["request_count"] != float64(2) || got.Totals["total_tokens"] != float64(35) {
			t.Errorf("totals = %+v, want request_count=2 total_tokens=35", got.Totals)
		}
	})

	t.Run("agent filter with empty string", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=agent&agent=", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 1 || len(got.Rows) != 1 {
			t.Fatalf("row_count/len = %d/%d, want 1/1, body: %s", got.RowCount, len(got.Rows), body)
		}
		if got.Rows[0]["agent"] != "" || got.Rows[0]["request_count"] != float64(1) ||
			got.Rows[0]["total_tokens"] != float64(7) {
			t.Fatalf("empty agent row = %+v", got.Rows[0])
		}
	})

	t.Run("group by agent with endpoint filter", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?group_by=agent&endpoint=/v1/chat/completions", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[dashboardEnvelope](t, body)
		if got.RowCount != 2 || len(got.Rows) != 2 {
			t.Fatalf("row_count/len = %d/%d, want 2/2, body: %s", got.RowCount, len(got.Rows), body)
		}
		if got.Totals["request_count"] != float64(2) || got.Totals["total_tokens"] != float64(40) {
			t.Fatalf("endpoint filtered totals = %+v, want request_count=2 total_tokens=40", got.Totals)
		}
		for _, row := range got.Rows {
			if agent, ok := row["agent"].(string); !ok || (agent != "dsh" && agent != "codex") {
				t.Errorf("unexpected endpoint filtered row: %+v", row)
			}
		}
	})

	t.Run("agent filter rejected for key and endpoint", func(t *testing.T) {
		for _, q := range []string{"group_by=key&agent=dsh", "group_by=endpoint&agent=dsh"} {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/dashboard?"+q, adminToken, nil)
			assertStatus(t, status, http.StatusBadRequest, body)
			if decodeError(t, body).Error.Message == "" {
				t.Errorf("%s: error body should carry an English message, got %s", q, body)
			}
		}
	})
}
