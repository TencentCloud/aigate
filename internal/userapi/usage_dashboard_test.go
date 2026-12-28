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
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// usageDashboardRowResp 是个人看板聚合行的测试结构。
type usageDashboardRowResp struct {
	Agent             *string `json:"agent"`
	APIKeyID          *uint   `json:"api_key_id"`
	ServiceModelID    *uint   `json:"service_model_id"`
	ServiceModelName  *string `json:"service_model_name"`
	RequestCount      int64   `json:"request_count"`
	PromptTokens      int64   `json:"prompt_tokens"`
	CompletionTokens  int64   `json:"completion_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	CostPlatformNanos string  `json:"cost_platform_nanos"`
}

// usageDashboardTotalsResp 是个人看板合计的测试结构。
type usageDashboardTotalsResp struct {
	RequestCount      int64  `json:"request_count"`
	PromptTokens      int64  `json:"prompt_tokens"`
	CompletionTokens  int64  `json:"completion_tokens"`
	TotalTokens       int64  `json:"total_tokens"`
	CostPlatformNanos string `json:"cost_platform_nanos"`
}

// usageDashboardResp 是个人看板响应的测试结构。
type usageDashboardResp struct {
	GroupBy          string                   `json:"group_by"`
	PlatformCurrency string                   `json:"platform_currency"`
	Rows             []usageDashboardRowResp  `json:"rows"`
	Totals           usageDashboardTotalsResp `json:"totals"`
}

// dashboardDay 返回固定业务日 2026-12-25 的日期标签。
func dashboardDay(t *testing.T) time.Time {
	t.Helper()
	day, err := model.ParseDateLabel("2026-12-25")
	if err != nil {
		t.Fatalf("parse date label: %v", err)
	}
	return day
}

// dashboardErrorMessage 解析统一错误体的 content message。
func dashboardErrorMessage(t *testing.T, body []byte) string {
	t.Helper()
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("decode error body: %v, body: %s", err, body)
	}
	return e.Error.Message
}

// decodeRawRows 把响应行解码为原始键值，便于断言字段出现/缺失。
func decodeRawRows(t *testing.T, body []byte) []map[string]json.RawMessage {
	t.Helper()
	var raw struct {
		Rows []map[string]json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode raw rows: %v, body: %s", err, body)
	}
	return raw.Rows
}

func TestUsageDashboard_AgentAndFields(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	uid, token := seedUser(t, store, "alice", model.RoleUser, 0, true)
	otherUID, _ := seedUser(t, store, "bob", model.RoleUser, 0, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "board-m1")
	m2 := seedServiceModelViaAPI(t, srv, adminToken, "board-m2")
	day := dashboardDay(t)
	at := day.Add(12 * time.Hour)

	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 31, Agent: "codex",
		PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, CostPlatformNanos: 300, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 2, ServiceModelID: m2, ProviderModelID: 32, Agent: "codex",
		PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30, CostPlatformNanos: 100, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 1, ServiceModelID: m2, ProviderModelID: 33, Agent: "",
		PromptTokens: 5, CompletionTokens: 0, TotalTokens: 5, CostPlatformNanos: 200, CreatedAt: at,
	})
	notCounted := model.LLMUsageLog{
		UserID: uid, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 34, Agent: "codex",
		PromptTokens: 1, TotalTokens: 1, CostPlatformNanos: 999, CreatedAt: at,
	}
	notCounted.SetCountTowardQuota(false)
	seedUsageLog(t, store, notCounted)
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: otherUID, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 35, Agent: "codex",
		PromptTokens: 1, TotalTokens: 1, CostPlatformNanos: 999, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 36, Agent: "codex",
		PromptTokens: 1, TotalTokens: 1, CostPlatformNanos: 999, CreatedAt: day.AddDate(0, 0, -1).Add(12 * time.Hour),
	})

	status, body := doRequest(t, srv, http.MethodGet,
		"/api/user/usage/dashboard?start=2026-12-25&end=2026-12-25", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageDashboardResp](t, body)
	if got.GroupBy != model.UsageBreakdownAgent {
		t.Fatalf("group_by: want %q, got %q", model.UsageBreakdownAgent, got.GroupBy)
	}
	if got.PlatformCurrency != "CNY" {
		t.Fatalf("platform_currency: want CNY, got %q", got.PlatformCurrency)
	}
	if len(got.Rows) != 2 {
		t.Fatalf("rows: want 2, got %d, response: %s", len(got.Rows), body)
	}
	codex, empty := got.Rows[0], got.Rows[1]
	if codex.Agent == nil || *codex.Agent != "codex" {
		t.Fatalf("row 0 agent: want codex, got %v", codex.Agent)
	}
	if codex.RequestCount != 2 || codex.PromptTokens != 30 || codex.CompletionTokens != 15 ||
		codex.TotalTokens != 45 || codex.CostPlatformNanos != "400" {
		t.Fatalf("codex row mismatch: %+v", codex)
	}
	if empty.Agent == nil || *empty.Agent != "" {
		t.Fatalf("row 1 agent: want empty string, got %v", empty.Agent)
	}
	if empty.RequestCount != 1 || empty.PromptTokens != 5 || empty.CompletionTokens != 0 ||
		empty.TotalTokens != 5 || empty.CostPlatformNanos != "200" {
		t.Fatalf("empty-agent row mismatch: %+v", empty)
	}
	if got.Totals.RequestCount != 3 || got.Totals.PromptTokens != 35 || got.Totals.CompletionTokens != 15 ||
		got.Totals.TotalTokens != 50 || got.Totals.CostPlatformNanos != "600" {
		t.Fatalf("totals mismatch: %+v", got.Totals)
	}

	rawRows := decodeRawRows(t, body)
	if raw, ok := rawRows[1]["agent"]; !ok || string(raw) != `""` {
		t.Fatalf("empty agent must be serialized explicitly, got %s", rawRows[1]["agent"])
	}
	text := string(body)
	for _, forbidden := range []string{`"provider_model_id"`, `"provider":`, `"model":`, `"cost_vendor_nanos"`, `"currency":`} {
		if strings.Contains(text, forbidden) {
			t.Errorf("dashboard response must not contain %s: %s", forbidden, text)
		}
	}
}

func TestUsageDashboard_GroupByKeyAndServiceModel(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	uid, token := seedUser(t, store, "alice", model.RoleUser, 0, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "board-m1")
	m2 := seedServiceModelViaAPI(t, srv, adminToken, "board-m2")
	day := dashboardDay(t)
	at := day.Add(12 * time.Hour)

	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 31, Agent: "codex",
		PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, CostPlatformNanos: 300, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 2, ServiceModelID: m2, ProviderModelID: 31, Agent: "codex",
		PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30, CostPlatformNanos: 100, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 1, ServiceModelID: m2, ProviderModelID: 32, Agent: "",
		PromptTokens: 5, TotalTokens: 5, CostPlatformNanos: 200, CreatedAt: at,
	})

	t.Run("group_by key", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?group_by=key&start=2026-12-25&end=2026-12-25", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageDashboardResp](t, body)
		if len(got.Rows) != 2 {
			t.Fatalf("rows: want 2, got %d, response: %s", len(got.Rows), body)
		}
		if got.Rows[0].APIKeyID == nil || *got.Rows[0].APIKeyID != 1 || got.Rows[0].CostPlatformNanos != "500" {
			t.Fatalf("key 1 row mismatch: %+v", got.Rows[0])
		}
		if got.Rows[1].APIKeyID == nil || *got.Rows[1].APIKeyID != 2 || got.Rows[1].CostPlatformNanos != "100" {
			t.Fatalf("key 2 row mismatch: %+v", got.Rows[1])
		}
		for _, row := range decodeRawRows(t, body) {
			if _, ok := row["agent"]; ok {
				t.Errorf("group_by=key row must not contain agent: %v", row)
			}
		}
	})

	// 再插一条无服务模型行的明细，验证名称解析兜底为空串；费用同为 300 的 m1/m2 按 id 升序。
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, APIKeyID: 9, ServiceModelID: 999, ProviderModelID: 33, Agent: "other",
		PromptTokens: 1, TotalTokens: 1, CostPlatformNanos: 50, CreatedAt: at,
	})

	t.Run("group_by service_model", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?group_by=service_model&start=2026-12-25&end=2026-12-25", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageDashboardResp](t, body)
		if len(got.Rows) != 3 {
			t.Fatalf("rows: want 3, got %d, response: %s", len(got.Rows), body)
		}
		first, second, third := got.Rows[0], got.Rows[1], got.Rows[2]
		if first.ServiceModelID == nil || *first.ServiceModelID != m1 ||
			first.ServiceModelName == nil || *first.ServiceModelName != "board-m1" {
			t.Fatalf("model row 0 mismatch: %+v", first)
		}
		if second.ServiceModelID == nil || *second.ServiceModelID != m2 ||
			second.ServiceModelName == nil || *second.ServiceModelName != "board-m2" {
			t.Fatalf("model row 1 mismatch: %+v", second)
		}
		if first.CostPlatformNanos != "300" || second.CostPlatformNanos != "300" {
			t.Fatalf("tied cost rows order mismatch: %+v / %+v", first, second)
		}
		if third.ServiceModelID == nil || *third.ServiceModelID != 999 ||
			third.ServiceModelName == nil || *third.ServiceModelName != "" || third.CostPlatformNanos != "50" {
			t.Fatalf("unknown model row mismatch: %+v", third)
		}
		for _, row := range decodeRawRows(t, body) {
			if _, ok := row["service_model_name"]; !ok {
				t.Errorf("group_by=service_model row must contain service_model_name: %v", row)
			}
			if _, ok := row["agent"]; ok {
				t.Errorf("group_by=service_model row must not contain agent: %v", row)
			}
		}
	})
}

func TestUsageDashboard_Validation(t *testing.T) {
	srv, store := newTestServer(t)
	_, token := seedUser(t, store, "alice", model.RoleUser, 0, true)

	status, body := doRequest(t, srv, http.MethodGet,
		"/api/user/usage/dashboard?group_by=model", token, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("group_by=model: want 400, got %d, response: %s", status, body)
	}
	if msg := dashboardErrorMessage(t, body); msg != "group_by must be one of agent, key, service_model" {
		t.Fatalf("group_by error message: want exact, got %q", msg)
	}

	cases := []struct {
		path    string
		wantMsg string
	}{
		{"/api/user/usage/dashboard?start=2026/01/01", "invalid start date, want YYYY-MM-DD"},
		{"/api/user/usage/dashboard?end=bad", "invalid end date, want YYYY-MM-DD"},
	}
	for _, tc := range cases {
		status, body := doRequest(t, srv, http.MethodGet, tc.path, token, nil)
		if status != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d, response: %s", tc.path, status, body)
			continue
		}
		if msg := dashboardErrorMessage(t, body); msg != tc.wantMsg {
			t.Errorf("%s: want message %q, got %q", tc.path, tc.wantMsg, msg)
		}
	}
}

func TestUsageDashboard_IsolationAndProject(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	uidA, tokenA := seedUser(t, store, "alice", model.RoleUser, 0, true)
	uidB, _ := seedUser(t, store, "bob", model.RoleUser, 0, true)
	pmID, pmToken := seedUser(t, store, "pm", model.RoleProjectAdmin, 0, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "iso-m1")
	day := dashboardDay(t)
	at := day.Add(12 * time.Hour)

	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uidA, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 71, Agent: "a",
		PromptTokens: 10, TotalTokens: 10, CostPlatformNanos: 100, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uidA, APIKeyID: 1, ServiceModelID: m1, ProviderModelID: 72, Agent: "a",
		PromptTokens: 20, TotalTokens: 20, CostPlatformNanos: 200, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uidB, APIKeyID: 2, ServiceModelID: m1, ProviderModelID: 73, Agent: "b",
		PromptTokens: 30, TotalTokens: 30, CostPlatformNanos: 300, CreatedAt: at,
	})
	pid := seedProject(t, store, "proj-a", 0)
	bindProjectAdmins(t, store, pid, pmID)
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: pid, APIKeyID: 3, ServiceModelID: m1, ProviderModelID: 74, Agent: "proj",
		PromptTokens: 40, TotalTokens: 40, CostPlatformNanos: 400, CreatedAt: at,
	})
	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: pmID, APIKeyID: 4, ServiceModelID: m1, ProviderModelID: 75, Agent: "pm",
		PromptTokens: 5, TotalTokens: 5, CostPlatformNanos: 50, CreatedAt: at,
	})

	rangeQuery := "&start=2026-12-25&end=2026-12-25"

	t.Run("ordinary user forged user_id ignored", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?user_id="+itoa(uidB)+rangeQuery, tokenA, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageDashboardResp](t, body)
		if got.Totals.TotalTokens != 30 || got.Totals.CostPlatformNanos != "300" {
			t.Fatalf("forged user_id must be ignored, got totals %+v", got.Totals)
		}
		if len(got.Rows) != 1 || got.Rows[0].Agent == nil || *got.Rows[0].Agent != "a" {
			t.Fatalf("forged user_id must return self rows, got %+v", got.Rows)
		}
	})

	t.Run("admin can target user_id", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?user_id="+itoa(uidB)+rangeQuery, adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageDashboardResp](t, body)
		if got.Totals.TotalTokens != 30 || got.Totals.CostPlatformNanos != "300" {
			t.Fatalf("admin target totals mismatch: %+v", got.Totals)
		}
		if len(got.Rows) != 1 || got.Rows[0].Agent == nil || *got.Rows[0].Agent != "b" {
			t.Fatalf("admin target rows mismatch: %+v", got.Rows)
		}
	})

	t.Run("project_admin project scope and personal fallback", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?project_id="+itoa(pid)+rangeQuery, pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageDashboardResp](t, body)
		if got.Totals.TotalTokens != 40 || got.Totals.CostPlatformNanos != "400" {
			t.Fatalf("project totals mismatch: %+v", got.Totals)
		}
		if len(got.Rows) != 1 || got.Rows[0].Agent == nil || *got.Rows[0].Agent != "proj" {
			t.Fatalf("project rows mismatch: %+v", got.Rows)
		}

		status, body = doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?start=2026-12-25&end=2026-12-25", pmToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		personal := mustDecode[usageDashboardResp](t, body)
		if personal.Totals.TotalTokens != 5 || personal.Totals.CostPlatformNanos != "50" {
			t.Fatalf("personal totals mismatch: %+v", personal.Totals)
		}
		if len(personal.Rows) != 1 || personal.Rows[0].Agent == nil || *personal.Rows[0].Agent != "pm" {
			t.Fatalf("personal rows mismatch: %+v", personal.Rows)
		}
	})

	t.Run("provider_model_id ignored", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/api/user/usage/dashboard?provider_model_id=999"+rangeQuery, tokenA, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageDashboardResp](t, body)
		if got.Totals.TotalTokens != 30 || got.Totals.CostPlatformNanos != "300" {
			t.Fatalf("provider_model_id must be ignored, got totals %+v", got.Totals)
		}
	})
}

func TestUsageLogs_QuotaSafeFields(t *testing.T) {
	srv, store := newTestServer(t)
	_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
	uid, token := seedUser(t, store, "alice", model.RoleUser, 0, true)
	m1 := seedServiceModelViaAPI(t, srv, adminToken, "safe-m1")
	day := dashboardDay(t)
	at := day.Add(12 * time.Hour)

	seedUsageLog(t, store, model.LLMUsageLog{
		UserID: uid, GroupID: 3, APIKeyID: 4, ServiceModelID: m1, ProviderModelID: 91,
		Model: "vendor-model", Provider: "vendor", Agent: "codex",
		PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
		PromptCacheReadTokens: 2, PromptCacheWriteTokens: 1,
		StatusCode: http.StatusCreated, Latency: 77,
		CostVendorNanos: 123, CostPlatformNanos: 456, CreatedAt: at,
	})
	notCounted := model.LLMUsageLog{
		UserID: uid, GroupID: 3, APIKeyID: 4, ServiceModelID: m1, ProviderModelID: 91,
		Model: "vendor-model", Provider: "vendor", Agent: "codex",
		PromptTokens: 1, TotalTokens: 1, CostVendorNanos: 999, CostPlatformNanos: 999, CreatedAt: at,
	}
	notCounted.SetCountTowardQuota(false)
	seedUsageLog(t, store, notCounted)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/usage/logs", token, nil)
	assertStatus(t, status, http.StatusOK, body)

	var raw struct {
		Logs     []map[string]json.RawMessage `json:"logs"`
		Total    int64                        `json:"total"`
		Page     int                          `json:"page"`
		PageSize int                          `json:"page_size"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode logs response: %v, response: %s", err, body)
	}
	if raw.Total != 1 {
		t.Fatalf("total: want 1 (quota-counted only), got %d, response: %s", raw.Total, body)
	}
	if len(raw.Logs) != 1 {
		t.Fatalf("logs: want 1 quota-counted row, got %d", len(raw.Logs))
	}

	wantKeys := []string{
		"id", "user_id", "group_id", "api_key_id", "service_model_id", "service_model_name",
		"agent", "prompt_tokens", "completion_tokens", "total_tokens",
		"prompt_cache_read_tokens", "prompt_cache_write_tokens",
		"status_code", "latency", "currency", "cost_platform_nanos", "created_at",
	}
	row := raw.Logs[0]
	gotKeys := make([]string, 0, len(row))
	for k := range row {
		gotKeys = append(gotKeys, k)
	}
	sort.Strings(gotKeys)
	sort.Strings(wantKeys)
	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("log keys = %v, want exactly %v", gotKeys, wantKeys)
	}
	for i := range wantKeys {
		if gotKeys[i] != wantKeys[i] {
			t.Fatalf("log keys = %v, want exactly %v", gotKeys, wantKeys)
		}
	}
	var modelName string
	if err := json.Unmarshal(row["service_model_name"], &modelName); err != nil {
		t.Fatalf("decode service_model_name: %v", err)
	}
	if modelName != "safe-m1" {
		t.Fatalf("service_model_name: want safe-m1, got %q", modelName)
	}
	var currency string
	if err := json.Unmarshal(row["currency"], &currency); err != nil {
		t.Fatalf("decode currency: %v", err)
	}
	if currency != "CNY" {
		t.Fatalf("currency: want CNY, got %q", currency)
	}
	text := string(body)
	for _, forbidden := range []string{
		`"provider_model_id"`, `"provider"`, `"model":`, `"cost_vendor_nanos"`, `"count_toward_quota"`,
	} {
		if strings.Contains(text, forbidden) {
			t.Errorf("logs response must not contain %s: %s", forbidden, text)
		}
	}
}
