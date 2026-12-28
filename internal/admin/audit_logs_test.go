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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// auditLogRowResp 与 GET /admin/audit-logs 的响应行字段一一对应。
type auditLogRowResp struct {
	ID            uint             `json:"id"`
	CreatedAt     string           `json:"created_at"`
	ActorID       uint             `json:"actor_id"`
	ActorUsername string           `json:"actor_username"`
	Action        string           `json:"action"`
	ResourceType  string           `json:"resource_type"`
	ResourceID    uint             `json:"resource_id"`
	ResourceName  string           `json:"resource_name"`
	Changes       []map[string]any `json:"changes"`
	Method        string           `json:"method"`
	Path          string           `json:"path"`
	StatusCode    int              `json:"status_code"`
	ClientIP      string           `json:"client_ip"`
}

// auditLogListResp 是 GET /admin/audit-logs 的响应体。
type auditLogListResp struct {
	Logs     []auditLogRowResp `json:"logs"`
	Total    int64             `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

// seedAuditRows 直接经 model 层写入审计行（模拟历史数据）。
func seedAuditRows(t *testing.T, store *model.Store, rows []model.AdminAuditLog) {
	t.Helper()
	for i := range rows {
		if err := store.CreateAdminAuditLog(context.Background(), &rows[i]); err != nil {
			t.Fatalf("create audit row %d: %v", i, err)
		}
	}
}

// doExportRequest 发送 GET 导出请求；bearer 非空时附加 Authorization，
// 返回完整响应（含响应头）与已读出的 body。
func doExportRequest(t *testing.T, srv *httptest.Server, path, bearer string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("build request %s: %v", path, err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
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

// TestListAuditLogs 覆盖列表接口的排序、字段、筛选、分页、鉴权与非法参数。
func TestListAuditLogs(t *testing.T) {
	t.Run("empty result is an array with default pagination", func(t *testing.T) {
		srv, _, token := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodGet, "/admin/audit-logs", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		if !strings.Contains(string(body), `"logs":[]`) {
			t.Fatalf("empty logs must be [] not null, body: %s", body)
		}
		resp := mustDecode[auditLogListResp](t, body)
		if resp.Logs == nil || len(resp.Logs) != 0 || resp.Total != 0 || resp.Page != 1 || resp.PageSize != 50 {
			t.Fatalf("empty response = %+v", resp)
		}
	})

	t.Run("requires token", func(t *testing.T) {
		srv, _, _ := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodGet, "/admin/audit-logs", "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("invalid parameters", func(t *testing.T) {
		srv, _, token := newAdminServer(t)
		cases := []struct {
			query string
			msg   string
		}{
			{"page_size=0", "invalid page_size"},
			{"page=0", "invalid page"},
			{"start=2026-12-22T10:00:00Z&end=2026-12-22T09:00:00Z", "invalid time range"},
			{"start=bad", "invalid start"},
			{"end=2026/12/22", "invalid end"},
			{"actor_id=abc", "invalid actor_id"},
			{"resource_id=-1", "invalid resource_id"},
		}
		for _, tc := range cases {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/audit-logs?"+tc.query, token, nil)
			assertStatus(t, status, http.StatusBadRequest, body)
			if got := decodeError(t, body).Error.Message; got != tc.msg {
				t.Errorf("%s: message = %q, want %q", tc.query, got, tc.msg)
			}
		}
	})

	t.Run("ordering, filters, pagination and fields", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		base := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
		seedAuditRows(t, store, []model.AdminAuditLog{
			{
				CreatedAt: base, ActorID: 1, ActorUsername: "root", Action: "create",
				ResourceType: "user", ResourceID: 10, ResourceName: "alice",
				ChangesJSON: `[{"field":"username","before":null,"after":"alice"}]`,
				Method:      "POST", Path: "/admin/users", StatusCode: 200, ClientIP: "127.0.0.1",
			},
			{
				CreatedAt: base.Add(time.Hour), ActorID: 1, ActorUsername: "root", Action: "update",
				ResourceType: "user", ResourceID: 10, ResourceName: "alice",
				ChangesJSON: `[{"field":"role","before":"user","after":"admin"}]`,
				Method:      "PUT", Path: "/admin/users/10", StatusCode: 200, ClientIP: "127.0.0.1",
			},
			{
				CreatedAt: base.Add(2 * time.Hour), ActorID: 2, ActorUsername: "ops", Action: "update",
				ResourceType: "user", ResourceID: 11, ResourceName: "bob",
				ChangesJSON: "",
				Method:      "PUT", Path: "/admin/users/11", StatusCode: 200, ClientIP: "10.0.0.2",
			},
			{
				CreatedAt: base.Add(2 * time.Hour), ActorID: 1, ActorUsername: "root", Action: "update",
				ResourceType: "user", ResourceID: 10, ResourceName: "alice",
				ChangesJSON: "not-json",
				Method:      "PUT", Path: "/admin/users/10", StatusCode: 200, ClientIP: "127.0.0.1",
			},
			{
				CreatedAt: base.Add(3 * time.Hour), ActorID: 1, ActorUsername: "root", Action: "update",
				ResourceType: "api_key", ResourceID: 10, ResourceName: "prod-key",
				ChangesJSON: "[]",
				Method:      "PUT", Path: "/admin/keys/10", StatusCode: 200, ClientIP: "127.0.0.1",
			},
		})

		status, body := doRequest(t, srv, http.MethodGet, "/admin/audit-logs", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		resp := mustDecode[auditLogListResp](t, body)
		if resp.Total != 5 || resp.Page != 1 || resp.PageSize != 50 {
			t.Fatalf("pagination = %d/%d/%d, want 5/1/50", resp.Total, resp.Page, resp.PageSize)
		}
		wantOrder := []uint{5, 4, 3, 2, 1}
		if len(resp.Logs) != len(wantOrder) {
			t.Fatalf("logs len = %d, want %d", len(resp.Logs), len(wantOrder))
		}
		for i, id := range wantOrder {
			if resp.Logs[i].ID != id {
				t.Fatalf("logs[%d].id = %d, want %d (created_at desc, id desc)", i, resp.Logs[i].ID, id)
			}
			if resp.Logs[i].Changes == nil {
				t.Fatalf("logs[%d].changes must never be null", i)
			}
		}

		// 完整字段与 changes 解析。
		first := resp.Logs[len(resp.Logs)-1]
		if first.ID != 1 || first.CreatedAt == "" || first.ActorID != 1 || first.ActorUsername != "root" ||
			first.Action != "create" || first.ResourceType != "user" || first.ResourceID != 10 ||
			first.ResourceName != "alice" || first.Method != "POST" || first.Path != "/admin/users" ||
			first.StatusCode != 200 || first.ClientIP != "127.0.0.1" {
			t.Fatalf("row fields = %+v", first)
		}
		if len(first.Changes) != 1 || first.Changes[0]["field"] != "username" || first.Changes[0]["before"] != nil ||
			first.Changes[0]["after"] != "alice" {
			t.Fatalf("changes = %+v", first.Changes)
		}
		// 无效或空 changes_json 视为空数组。
		if len(resp.Logs[1].Changes) != 0 {
			t.Fatalf("invalid changes_json should decode to empty array, got %+v", resp.Logs[1].Changes)
		}
		if len(resp.Logs[2].Changes) != 0 {
			t.Fatalf("empty changes_json should decode to empty array, got %+v", resp.Logs[2].Changes)
		}

		// 组合筛选。
		status, body = doRequest(t, srv, http.MethodGet,
			"/admin/audit-logs?actor_id=1&action=update&resource_type=user&resource_id=10", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		filtered := mustDecode[auditLogListResp](t, body)
		if filtered.Total != 2 || len(filtered.Logs) != 2 || filtered.Logs[0].ID != 4 || filtered.Logs[1].ID != 2 {
			t.Fatalf("filtered response total=%d logs=%+v", filtered.Total, filtered.Logs)
		}
		if len(filtered.Logs[1].Changes) != 1 || filtered.Logs[1].Changes[0]["field"] != "role" {
			t.Fatalf("filtered changes = %+v", filtered.Logs[1].Changes)
		}

		// 分页与回显。
		status, body = doRequest(t, srv, http.MethodGet, "/admin/audit-logs?page_size=1&page=2", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		paged := mustDecode[auditLogListResp](t, body)
		if paged.Total != 5 || paged.Page != 2 || paged.PageSize != 1 || len(paged.Logs) != 1 || paged.Logs[0].ID != 4 {
			t.Fatalf("paged response = %+v", paged)
		}

		// 时间窗筛选（半开区间）。
		status, body = doRequest(t, srv, http.MethodGet,
			"/admin/audit-logs?start=2026-12-22T09:00:00Z&end=2026-12-22T10:00:00Z", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		windowed := mustDecode[auditLogListResp](t, body)
		if windowed.Total != 1 || len(windowed.Logs) != 1 || windowed.Logs[0].ID != 2 {
			t.Fatalf("windowed response = %+v", windowed)
		}
	})
}

// TestExportAuditLogs 覆盖导出接口的鉴权、非法参数先回 JSON、忽略分页、CSV 转义与筛选。
func TestExportAuditLogs(t *testing.T) {
	t.Run("requires token", func(t *testing.T) {
		srv, _, _ := newAdminServer(t)
		resp, body := doExportRequest(t, srv, "/admin/audit-logs/export", "")
		assertStatus(t, resp.StatusCode, http.StatusUnauthorized, body)
	})

	t.Run("requires admin", func(t *testing.T) {
		srv, store, _ := newAdminServer(t)
		_, groupToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
		_, userToken := seedUser(t, store, "alice", model.RoleUser, true)
		for _, token := range []string{groupToken, userToken} {
			resp, body := doExportRequest(t, srv, "/admin/audit-logs/export", token)
			assertStatus(t, resp.StatusCode, http.StatusForbidden, body)
		}
	})

	t.Run("invalid parameters return JSON before csv", func(t *testing.T) {
		srv, _, token := newAdminServer(t)
		cases := []struct {
			query string
			msg   string
		}{
			{"actor_id=abc", "invalid actor_id"},
			{"start=bad", "invalid start"},
			{"start=2026-12-22T10:00:00Z&end=2026-12-22T09:00:00Z", "invalid time range"},
		}
		for _, tc := range cases {
			resp, body := doExportRequest(t, srv, "/admin/audit-logs/export?"+tc.query, token)
			assertStatus(t, resp.StatusCode, http.StatusBadRequest, body)
			if ct := resp.Header.Get("Content-Type"); strings.Contains(ct, "text/csv") {
				t.Errorf("%s: invalid params must not write csv header, Content-Type = %q", tc.query, ct)
			}
			if got := decodeError(t, body).Error.Message; got != tc.msg {
				t.Errorf("%s: message = %q, want %q", tc.query, got, tc.msg)
			}
		}
	})

	t.Run("ignores pagination parameters", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedAuditRows(t, store, []model.AdminAuditLog{
			{
				CreatedAt: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
				ActorID:   1, ActorUsername: "root", Action: "update",
				ResourceType: "user", ResourceID: 10, ResourceName: "alice",
				Method: "PUT", Path: "/admin/users/10", StatusCode: 200, ClientIP: "127.0.0.1",
			},
		})
		resp, body := doExportRequest(t, srv, "/admin/audit-logs/export?page=0&page_size=0", token)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse csv: %v, body: %s", err, body)
		}
		if len(rows) != 2 {
			t.Fatalf("csv rows = %d, want header + 1 data row", len(rows))
		}
	})

	t.Run("streams escaped rows with filters ignored pagination", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedAuditRows(t, store, []model.AdminAuditLog{
			{
				CreatedAt: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
				ActorID:   1, ActorUsername: "root", Action: "update",
				ResourceType: "user", ResourceID: 10, ResourceName: "alice",
				ChangesJSON: `[{"field":"role","before":"user","after":"admin"}]`,
				Method:      "PUT", Path: "/admin/users/10", StatusCode: 200, ClientIP: "127.0.0.1",
			},
			{
				CreatedAt: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
				ActorID:   2, ActorUsername: "ops", Action: "create",
				ResourceType: "api_key", ResourceID: 9, ResourceName: "k, \"v\"\n审计",
				ChangesJSON: "not-json",
				Method:      "POST", Path: "/admin/keys", StatusCode: 201, ClientIP: "10.0.0.1",
			},
			{
				CreatedAt: time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC),
				ActorID:   1, ActorUsername: "root", Action: "update",
				ResourceType: "user", ResourceID: 11, ResourceName: "=sum(1,2)",
				ChangesJSON: "",
				Method:      "PUT", Path: "/admin/users/11", StatusCode: 200, ClientIP: "127.0.0.1",
			},
			{
				CreatedAt: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
				ActorID:   1, ActorUsername: "root", Action: "update",
				ResourceType: "settings", ResourceID: 0, ResourceName: "settings",
				ChangesJSON: `[{"field":"settings","before":{"a":1},"after":{"a":2,"b":[1,2]}}]`,
				Method:      "PUT", Path: "/admin/settings", StatusCode: 200, ClientIP: "127.0.0.1",
			},
		})

		resp, body := doExportRequest(t, srv, "/admin/audit-logs/export", token)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="audit-logs.csv"` {
			t.Fatalf("Content-Disposition = %q", cd)
		}

		rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse csv: %v, body: %s", err, body)
		}
		wantHeader := []string{
			"id", "created_at", "actor_id", "actor_username", "action", "resource_type",
			"resource_id", "resource_name", "changes", "method", "path", "status_code", "client_ip",
		}
		if len(rows) != 5 {
			t.Fatalf("csv rows = %d, want header + 4 data rows, body: %s", len(rows), body)
		}
		if strings.Join(rows[0], " ") != strings.Join(wantHeader, " ") {
			t.Fatalf("header = %v, want %v", rows[0], wantHeader)
		}
		// 数据行按 id 升序，与 created_at 顺序无关。
		for i, wantID := range []string{"1", "2", "3", "4"} {
			if rows[i+1][0] != wantID {
				t.Fatalf("row %d id = %q, want %q", i, rows[i+1][0], wantID)
			}
		}

		row1 := rows[1]
		if row1[1] != "2026-12-22T10:00:00Z" {
			t.Errorf("row1 created_at = %q", row1[1])
		}
		if row1[8] != `[{"field":"role","before":"user","after":"admin"}]` {
			t.Errorf("row1 changes = %q", row1[8])
		}
		row2 := rows[2]
		if row2[7] != "k, \"v\"\n审计" {
			t.Errorf("row2 resource_name = %q, want round-trip original", row2[7])
		}
		if row2[8] != "[]" {
			t.Errorf("row2 changes = %q, want []", row2[8])
		}
		row3 := rows[3]
		if row3[7] != "=sum(1,2)" {
			t.Errorf("row3 resource_name = %q, want =sum(1,2)", row3[7])
		}
		if row3[8] != "[]" {
			t.Errorf("row3 changes = %q, want []", row3[8])
		}
		row4 := rows[4]
		if row4[8] != `[{"field":"settings","before":{"a":1},"after":{"a":2,"b":[1,2]}}]` {
			t.Errorf("row4 changes = %q", row4[8])
		}

		// 组合筛选只返回第 3 行。
		resp, body = doExportRequest(t, srv,
			"/admin/audit-logs/export?action=update&resource_type=user&resource_id=11&actor_id=1", token)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		rows, err = csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse filtered csv: %v, body: %s", err, body)
		}
		if len(rows) != 2 || rows[1][0] != "3" {
			t.Fatalf("filtered rows = %v, want header + id 3", rows)
		}

		// 时间窗为半开区间：11:00 的行被 end 排除。
		resp, body = doExportRequest(t, srv,
			"/admin/audit-logs/export?start=2026-12-22T00:00:00Z&end=2026-12-22T11:00:00Z", token)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		rows, err = csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse windowed csv: %v, body: %s", err, body)
		}
		if len(rows) != 3 || rows[1][0] != "1" || rows[2][0] != "2" {
			t.Fatalf("windowed rows = %v, want header + ids 1,2", rows)
		}

		// 无匹配只返回表头行。
		resp, body = doExportRequest(t, srv, "/admin/audit-logs/export?action=delete", token)
		assertStatus(t, resp.StatusCode, http.StatusOK, body)
		rows, err = csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse empty csv: %v, body: %s", err, body)
		}
		if len(rows) != 1 {
			t.Fatalf("empty export rows = %v, want header only", rows)
		}
	})
}
