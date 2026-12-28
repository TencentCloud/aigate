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

package queryparams_test

// 黑盒单测：用量看板查询参数解析。

import (
	"net/http/httptest"
	"testing"

	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// TestParseUsageDashboardFilterDefaults 覆盖缺省值：date、cost、desc、limit=50、offset=0。
func TestParseUsageDashboardFilterDefaults(t *testing.T) {
	f, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.GroupBy != "date" || f.Sort != "cost" || f.Order != "desc" || f.Limit != 50 || f.Offset != 0 {
		t.Fatalf("defaults = %+v, want date/cost/desc/50/0", f)
	}
	if f.StartDate != nil || f.EndDate != nil || f.ProviderModelID != nil || f.ServiceModelID != nil ||
		f.APIKeyID != nil || f.UserID != nil || f.GroupID != nil || f.Endpoint != nil {
		t.Fatalf("optional filters should default to nil, got %+v", f)
	}
}

// TestParseUsageDashboardFilterGroupByWhitelist 覆盖 group_by 白名单与非法值。
func TestParseUsageDashboardFilterGroupByWhitelist(t *testing.T) {
	for _, g := range []string{"date", "model", "key", "user", "group", "endpoint", "status_code"} {
		f, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?group_by="+g, nil))
		if err != nil {
			t.Fatalf("group_by=%s: unexpected error: %v", g, err)
		}
		if f.GroupBy != g {
			t.Fatalf("group_by=%s: got %q", g, f.GroupBy)
		}
	}
	for _, g := range []string{"hour", "unknown", "DATE"} {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?group_by="+g, nil)); err == nil {
			t.Fatalf("group_by=%s: want error", g)
		}
	}
}

// TestParseUsageDashboardFilterDates 覆盖日期解析、start>end 与非法日期。
func TestParseUsageDashboardFilterDates(t *testing.T) {
	f, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?start=2026-09-01&end=2026-09-30", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.StartDate == nil || f.EndDate == nil || f.StartDate.Format("2006-01-02") != "2026-09-01" ||
		f.EndDate.Format("2006-01-02") != "2026-09-30" {
		t.Fatalf("dates = %+v / %+v", f.StartDate, f.EndDate)
	}

	if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?start=2026-09-30&end=2026-09-01", nil)); err == nil {
		t.Fatal("start > end: want error")
	}
	if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?start=2026-09-01&end=2026-09-01", nil)); err != nil {
		t.Fatalf("equal dates should be valid: %v", err)
	}
	for _, raw := range []string{"?start=bad", "?end=bad", "?start=2026/09/01", "?end=2026-13-01"} {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x"+raw, nil)); err == nil {
			t.Fatalf("%s: want error", raw)
		}
	}
}

// TestParseUsageDashboardFilterPresenceFilters 覆盖数值过滤的指针语义（显式 0、缺失 nil、非法数字）。
func TestParseUsageDashboardFilterPresenceFilters(t *testing.T) {
	f, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?group_by=group&group_id=0", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.GroupID == nil || *f.GroupID != 0 {
		t.Fatalf("group_id=0 must produce non-nil pointer to 0, got %v", f.GroupID)
	}
	if f.UserID != nil || f.APIKeyID != nil || f.ProviderModelID != nil || f.ServiceModelID != nil {
		t.Fatalf("absent numeric filters must stay nil: %+v", f)
	}

	if f, err = queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?group_by=user&user_id=0", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if f.UserID == nil || *f.UserID != 0 {
		t.Fatalf("user_id=0 must produce non-nil pointer to 0, got %v", f.UserID)
	}

	if f, err = queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET",
		"/x?group_by=model&provider_model_id=11&service_model_id=22", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if f.ProviderModelID == nil || *f.ProviderModelID != 11 ||
		f.ServiceModelID == nil || *f.ServiceModelID != 22 {
		t.Fatalf("numeric filters not parsed: %+v", f)
	}

	if f, err = queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?group_by=key&api_key_id=3", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if f.APIKeyID == nil || *f.APIKeyID != 3 {
		t.Fatalf("api_key_id not parsed: %+v", f)
	}

	if f, err = queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?group_by=endpoint&endpoint=", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if f.Endpoint == nil || *f.Endpoint != "" {
		t.Fatalf("endpoint= must produce non-nil pointer to empty string, got %v", f.Endpoint)
	}

	for _, raw := range []string{
		"?user_id=abc", "?group_id=-1", "?api_key_id=-1", "?provider_model_id=x",
		"?service_model_id=1.5", "?user_id=", "?limit=abc", "?limit=0", "?limit=-2",
		"?offset=abc", "?offset=-1", "?sort=unknown", "?order=sideways",
	} {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x"+raw, nil)); err == nil {
			t.Fatalf("%s: want error", raw)
		}
	}
}

// TestParseUsageDashboardFilterLimit 覆盖 limit 上限截断与 offset 解析。
func TestParseUsageDashboardFilterLimit(t *testing.T) {
	f, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?limit=501&offset=7", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.Limit != 500 {
		t.Fatalf("limit = %d, want truncated to 500", f.Limit)
	}
	if f.Offset != 7 {
		t.Fatalf("offset = %d, want 7", f.Offset)
	}
	f, err = queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?limit=1&offset=0", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.Limit != 1 || f.Offset != 0 {
		t.Fatalf("limit/offset = %d/%d, want 1/0", f.Limit, f.Offset)
	}
	for _, sort := range []string{"cost", "requests", "tokens", "success_rate", "dimension"} {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?sort="+sort, nil)); err != nil {
			t.Fatalf("sort=%s: unexpected error: %v", sort, err)
		}
	}
	for _, order := range []string{"asc", "desc"} {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x?order="+order, nil)); err != nil {
			t.Fatalf("order=%s: unexpected error: %v", order, err)
		}
	}
}

// TestParseUsageDashboardFilterCombinations 覆盖单表过滤组合规则。
func TestParseUsageDashboardFilterCombinations(t *testing.T) {
	valid := []string{
		"?group_by=date&endpoint=/v1/responses",
		"?group_by=date&group_id=0&endpoint=",
		"?group_by=date&provider_model_id=1&service_model_id=0",
		"?group_by=date&user_id=0",
		"?group_by=date&api_key_id=0",
		"?group_by=model&provider_model_id=1&service_model_id=2&endpoint=/v1/responses",
		"?group_by=key&api_key_id=0&endpoint=",
		"?group_by=user&user_id=0",
		"?group_by=group&group_id=0",
		"?group_by=endpoint&endpoint=",
		"?group_by=status_code&start=2026-09-01&end=2026-09-30&endpoint=&limit=20&offset=5",
	}
	for _, raw := range valid {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x"+raw, nil)); err != nil {
			t.Fatalf("%s: unexpected error: %v", raw, err)
		}
	}
	invalid := []string{
		"?group_by=key&provider_model_id=1",
		"?group_by=key&group_id=0",
		"?group_by=model&user_id=1",
		"?group_by=model&group_id=0",
		"?group_by=user&api_key_id=1",
		"?group_by=group&provider_model_id=1",
		"?group_by=group&user_id=0",
		"?group_by=date&api_key_id=1&group_id=0",
		"?group_by=date&user_id=0&provider_model_id=1",
		"?group_by=endpoint&user_id=0",
		"?group_by=endpoint&service_model_id=0",
		"?group_by=status_code&user_id=0",
		"?group_by=status_code&api_key_id=1",
		"?group_by=status_code&group_id=0",
	}
	for _, raw := range invalid {
		if _, err := queryparams.ParseUsageDashboardFilter(httptest.NewRequest("GET", "/x"+raw, nil)); err == nil {
			t.Fatalf("%s: want error", raw)
		}
	}
}

// 确保模型包导出类型可被外部包引用（编译期约束）。
var _ model.UsageDashboardFilter
