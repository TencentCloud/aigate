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
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// showbackEnvelope 是 showback JSON 响应的测试视图（rows 保留原始 JSON 以按 scope 解码）。
type showbackEnvelope struct {
	Scope       string          `json:"scope"`
	Period      string          `json:"period"`
	PeriodStart string          `json:"period_start"`
	PeriodEnd   string          `json:"period_end"`
	GeneratedAt string          `json:"generated_at"`
	Currency    string          `json:"currency"`
	Rows        json.RawMessage `json:"rows"`
}

// showbackProjectRowResp 是项目行 JSON 的测试视图。
type showbackProjectRowResp struct {
	ProjectID   uint   `json:"project_id"`
	ProjectName string `json:"project_name"`
	Cost        string `json:"cost"`
}

// showbackGroupRowResp 是组行 JSON 的测试视图。
type showbackGroupRowResp struct {
	GroupID       uint   `json:"group_id"`
	GroupName     string `json:"group_name"`
	ParentGroupID uint   `json:"parent_group_id"`
	DirectCost    string `json:"direct_cost"`
	SubtreeCost   string `json:"subtree_cost"`
}

// seedShowbackGroup 创建分组并返回实体。
func seedShowbackGroup(t *testing.T, store *model.Store, name string, parentID uint) *model.Group {
	t.Helper()
	g := &model.Group{Name: name, ParentGroupID: parentID}
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group %s: %v", name, err)
	}
	return g
}

// seedShowbackMember 创建指定分组的普通用户并返回 ID。
func seedShowbackMember(t *testing.T, store *model.Store, name string, groupID uint) uint {
	t.Helper()
	u := &model.User{
		Username: name,
		Type:     model.UserTypeUser,
		Role:     model.RoleUser,
		GroupID:  groupID,
		Enabled:  true,
	}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user %s: %v", name, err)
	}
	return u.ID
}

// seedShowbackUsage 写入一条用量明细；countTowardQuota 显式落库。
func seedShowbackUsage(
	t *testing.T,
	store *model.Store,
	userID, groupID uint,
	cost int64,
	at time.Time,
	countTowardQuota bool,
) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UserID:            userID,
		GroupID:           groupID,
		CostPlatformNanos: cost,
		CreatedAt:         at,
	}
	entry.SetCountTowardQuota(countTowardQuota)
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
}

// getShowback 发起带 token 的 GET 请求并返回响应与响应体（便于断言响应头）。
func getShowback(t *testing.T, srv *httptest.Server, token, path string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("build request %s: %v", path, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s response: %v", path, err)
	}
	return resp, raw
}

// readShowbackCSV 解析响应体中的 CSV 行。
func readShowbackCSV(t *testing.T, body []byte) [][]string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse showback csv: %v, body: %s", err, body)
	}
	return rows
}

// TestFinOpsShowbackAPI 覆盖月度 showback 的 JSON/CSV 导出、参数校验与鉴权。
func TestFinOpsShowbackAPI(t *testing.T) {
	prev := model.BusinessLocation()
	model.SetLocation(time.UTC)
	t.Cleanup(func() { model.SetLocation(prev) })

	srv, store, token := newAdminServer(t)
	p1 := seedProject(t, store, "p1")
	seedProject(t, store, "p2")
	p3 := seedProject(t, store, "p3")
	g1 := seedShowbackGroup(t, store, "g1", 0)
	g2 := seedShowbackGroup(t, store, "g2", g1.ID)
	g3 := seedShowbackGroup(t, store, "g3", 0)
	u2 := seedShowbackMember(t, store, "u2", g2.ID)
	u3 := seedShowbackMember(t, store, "u3", g3.ID)
	dec := func(day int) time.Time {
		return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC)
	}
	// p1 合计 5e9（含一条不计配额行）；p3 用于验证非整元金额格式化；p2 无用量。
	seedShowbackUsage(t, store, p1, 0, 4_000_000_000, dec(10), true)
	seedShowbackUsage(t, store, p1, 0, 1_000_000_000, dec(11), false)
	seedShowbackUsage(t, store, p3, 0, 3_456_789_000, dec(12), true)
	seedShowbackUsage(t, store, u2, g2.ID, 3_000_000_000, dec(13), true)
	seedShowbackUsage(t, store, u3, g3.ID, 2_000_000_000, dec(14), true)

	t.Run("project JSON", func(t *testing.T) {
		resp, body := getShowback(t, srv, token, "/admin/finops/showback?scope=project&period=2026-12")
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}
		env := mustDecode[showbackEnvelope](t, body)
		if env.Scope != "project" || env.Period != "2026-12" {
			t.Fatalf("scope/period = %q/%q, want project/2026-12", env.Scope, env.Period)
		}
		if env.PeriodStart != "2026-12-01T00:00:00Z" || env.PeriodEnd != "2027-01-01T00:00:00Z" {
			t.Fatalf("period_start/period_end = %q/%q", env.PeriodStart, env.PeriodEnd)
		}
		if env.Currency != "CNY" {
			t.Fatalf("currency = %q, want CNY", env.Currency)
		}
		if !strings.HasSuffix(env.GeneratedAt, "Z") {
			t.Fatalf("generated_at = %q, want UTC RFC3339", env.GeneratedAt)
		}
		if _, err := time.Parse(time.RFC3339, env.GeneratedAt); err != nil {
			t.Fatalf("parse generated_at %q: %v", env.GeneratedAt, err)
		}
		var rows []showbackProjectRowResp
		if err := json.Unmarshal(env.Rows, &rows); err != nil {
			t.Fatalf("decode project rows %s: %v", env.Rows, err)
		}
		want := []showbackProjectRowResp{
			{ProjectID: p1, ProjectName: "p1", Cost: "5.000000000"},
			{ProjectID: p3, ProjectName: "p3", Cost: "3.456789000"},
		}
		if !reflect.DeepEqual(rows, want) {
			t.Fatalf("rows = %+v, want %+v", rows, want)
		}
	})

	t.Run("group JSON", func(t *testing.T) {
		resp, body := getShowback(t, srv, token, "/admin/finops/showback?scope=group&period=2026-12")
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		env := mustDecode[showbackEnvelope](t, body)
		if env.Scope != "group" || env.Period != "2026-12" {
			t.Fatalf("scope/period = %q/%q, want group/2026-12", env.Scope, env.Period)
		}
		var rows []showbackGroupRowResp
		if err := json.Unmarshal(env.Rows, &rows); err != nil {
			t.Fatalf("decode group rows %s: %v", env.Rows, err)
		}
		want := []showbackGroupRowResp{
			{GroupID: g1.ID, GroupName: "g1", ParentGroupID: 0, DirectCost: "0.000000000", SubtreeCost: "3.000000000"},
			{GroupID: g2.ID, GroupName: "g2", ParentGroupID: g1.ID, DirectCost: "3.000000000", SubtreeCost: "3.000000000"},
			{GroupID: g3.ID, GroupName: "g3", ParentGroupID: 0, DirectCost: "2.000000000", SubtreeCost: "2.000000000"},
			{GroupID: 0, GroupName: "未归属", ParentGroupID: 0, DirectCost: "8.456789000", SubtreeCost: "8.456789000"},
		}
		if !reflect.DeepEqual(rows, want) {
			t.Fatalf("rows = %+v, want %+v", rows, want)
		}
		if len(rows) == 0 || rows[len(rows)-1].GroupName != "未归属" {
			t.Fatalf("未归属行必须在最后，rows = %+v", rows)
		}
	})

	t.Run("empty rows encode as []", func(t *testing.T) {
		for _, scope := range []string{"project", "group"} {
			resp, body := getShowback(t, srv, token, "/admin/finops/showback?scope="+scope+"&period=2026-11")
			assertStatus(t, resp.StatusCode, http.StatusOK, body)
			if !strings.Contains(string(body), `"rows":[]`) {
				t.Fatalf("%s empty rows must encode as [], body: %s", scope, body)
			}
		}
	})

	t.Run("project CSV", func(t *testing.T) {
		resp, body := getShowback(t, srv, token, "/admin/finops/showback?scope=project&period=2026-12&format=csv")
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="showback-projects-2026-12.csv"` {
			t.Fatalf("Content-Disposition = %q", cd)
		}
		rows := readShowbackCSV(t, body)
		wantHeader := []string{"period", "period_start", "period_end", "generated_at", "project_id", "project_name", "currency", "cost"}
		if len(rows) != 3 {
			t.Fatalf("csv rows = %d, want header + 2 data rows, body: %s", len(rows), body)
		}
		if !reflect.DeepEqual(rows[0], wantHeader) {
			t.Fatalf("header = %v, want %v", rows[0], wantHeader)
		}
		if rows[1][3] != rows[2][3] {
			t.Fatalf("generated_at must repeat across rows: %v", rows)
		}
		if _, err := time.Parse(time.RFC3339, rows[1][3]); err != nil {
			t.Fatalf("parse generated_at %q: %v", rows[1][3], err)
		}
		wantRows := [][]string{
			{"2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", rows[1][3], itoa(p1), "p1", "CNY", "5.000000000"},
			{"2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", rows[1][3], itoa(p3), "p3", "CNY", "3.456789000"},
		}
		if !reflect.DeepEqual(rows[1:], wantRows) {
			t.Fatalf("data rows = %v, want %v", rows[1:], wantRows)
		}
	})

	t.Run("group CSV", func(t *testing.T) {
		resp, body := getShowback(t, srv, token, "/admin/finops/showback?scope=group&period=2026-12&format=csv")
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="showback-groups-2026-12.csv"` {
			t.Fatalf("Content-Disposition = %q", cd)
		}
		rows := readShowbackCSV(t, body)
		wantHeader := []string{"period", "period_start", "period_end", "generated_at", "group_id", "group_name", "parent_group_id", "currency", "direct_cost", "subtree_cost"}
		if len(rows) != 5 {
			t.Fatalf("csv rows = %d, want header + 4 data rows, body: %s", len(rows), body)
		}
		if !reflect.DeepEqual(rows[0], wantHeader) {
			t.Fatalf("header = %v, want %v", rows[0], wantHeader)
		}
		gen := rows[1][3]
		if _, err := time.Parse(time.RFC3339, gen); err != nil {
			t.Fatalf("parse generated_at %q: %v", gen, err)
		}
		wantRows := [][]string{
			{"2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", gen, itoa(g1.ID), "g1", "0", "CNY", "0.000000000", "3.000000000"},
			{"2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", gen, itoa(g2.ID), "g2", itoa(g1.ID), "CNY", "3.000000000", "3.000000000"},
			{"2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", gen, itoa(g3.ID), "g3", "0", "CNY", "2.000000000", "2.000000000"},
			{"2026-12", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", gen, "0", "未归属", "0", "CNY", "8.456789000", "8.456789000"},
		}
		if !reflect.DeepEqual(rows[1:], wantRows) {
			t.Fatalf("data rows = %v, want %v", rows[1:], wantRows)
		}
	})

	t.Run("validation errors are JSON 400 before any download headers", func(t *testing.T) {
		cases := []struct {
			name    string
			path    string
			wantMsg string
		}{
			{"missing scope", "/admin/finops/showback?period=2026-12", "scope must be project or group"},
			{"invalid scope", "/admin/finops/showback?scope=team&period=2026-12", "scope must be project or group"},
			{"invalid period", "/admin/finops/showback?scope=project&period=2026-13", "period must be YYYY-MM"},
			{"invalid format", "/admin/finops/showback?scope=project&period=2026-12&format=xml", "format must be json or csv"},
			{"scope checked first", "/admin/finops/showback?period=2026-13&format=xml", "scope must be project or group"},
			{"period checked before format", "/admin/finops/showback?scope=project&period=2026-13&format=xml", "period must be YYYY-MM"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resp, body := getShowback(t, srv, token, tc.path)
				assertStatus(t, resp.StatusCode, http.StatusBadRequest, body)
				if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
					t.Fatalf("Content-Type = %q, want application/json, body: %s", ct, body)
				}
				if cd := resp.Header.Get("Content-Disposition"); cd != "" {
					t.Fatalf("Content-Disposition = %q, want empty", cd)
				}
				got := decodeError(t, body)
				if got.Error.Message != tc.wantMsg {
					t.Fatalf("error.message = %q, want %q", got.Error.Message, tc.wantMsg)
				}
			})
		}
	})

	t.Run("missing token unauthorized", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/finops/showback?scope=project&period=2026-12", "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})
}
