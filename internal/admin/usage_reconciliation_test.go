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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// 对账报表响应结构（仅测试使用；字段名即 API 契约的 snake_case）。
type reconciliationResp struct {
	Ledger struct {
		Rows                   int64  `json:"rows"`
		CountTowardQuotaRows   int64  `json:"count_toward_quota_rows"`
		NonQuotaRows           int64  `json:"non_quota_rows"`
		TotalTokens            int64  `json:"total_tokens"`
		TotalCostPlatformNanos string `json:"total_cost_platform_nanos"`
		UnpricedRows           int64  `json:"unpriced_rows"`
	} `json:"ledger"`
	Reservations struct {
		StatusCounts struct {
			Active   int64 `json:"active"`
			Settled  int64 `json:"settled"`
			Released int64 `json:"released"`
			Expired  int64 `json:"expired"`
		} `json:"status_counts"`
		ActiveReservedAmount   int64 `json:"active_reserved_amount"`
		OvershootCount         int64 `json:"overshoot_count"`
		OvershootTotal         int64 `json:"overshoot_total"`
		SettledMissingUsageID  int64 `json:"settled_missing_usage_id"`
		SettledMissingUsageRow int64 `json:"settled_missing_usage_row"`
		ReleasedWithUsageRow   int64 `json:"released_with_usage_row"`
		ExpiredWithUsageRow    int64 `json:"expired_with_usage_row"`
		ActiveOverdue          int64 `json:"active_overdue"`
	} `json:"reservations"`
	Outbox struct {
		Pending     int64 `json:"pending"`
		Dead        int64 `json:"dead"`
		DeadSamples []struct {
			UsageID   string    `json:"usage_id"`
			Attempts  int64     `json:"attempts"`
			LastError string    `json:"last_error"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"dead_samples"`
	} `json:"outbox"`
}

// seedReconcileUsage 写入一条用量账本行；quota 为 nil 表示沿用默认（计入配额）。
func seedReconcileUsage(t *testing.T, store *model.Store, usageID string, createdAt time.Time, totalTokens int, cost int64, priceID uint, quota *bool) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UsageID:           &usageID,
		Model:             "test-model",
		TotalTokens:       totalTokens,
		PromptTokens:      totalTokens,
		CostPlatformNanos: cost,
		PriceID:           priceID,
		CountTowardQuota:  quota,
		CreatedAt:         createdAt,
	}
	if _, err := store.InsertUsageLogIdempotent(t.Context(), entry); err != nil {
		t.Fatalf("insert usage log %q: %v", usageID, err)
	}
}

// seedReconcileReservation 写入一条预占主记录与明细。
func seedReconcileReservation(t *testing.T, store *model.Store, status string, expiresAt time.Time, usageID *string, items []model.QuotaReservationItem) {
	t.Helper()
	res := &model.QuotaReservation{
		Status:     status,
		AdmittedAt: expiresAt.Add(-time.Hour),
		ExpiresAt:  expiresAt,
		UsageID:    usageID,
	}
	if err := store.CreateQuotaReservation(t.Context(), res, items); err != nil {
		t.Fatalf("create reservation %q: %v", status, err)
	}
}

// seedReconcileItem 构造一条预占明细。
func seedReconcileItem(scopeID uint, reserved, actual int64) model.QuotaReservationItem {
	return model.QuotaReservationItem{
		Scope:          model.QuotaScopeKey,
		ScopeID:        scopeID,
		Unit:           model.QuotaUnitToken,
		WindowStart:    1000,
		WindowEnd:      2000,
		ReservedAmount: reserved,
		ActualAmount:   actual,
	}
}

// seedReconcileOutbox 写入一条 outbox 记录，updated 同时作为创建时间与下次尝试时间。
func seedReconcileOutbox(t *testing.T, store *model.Store, usageID, status string, attempts int, lastError string, updated time.Time) {
	t.Helper()
	row := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        status,
		Attempts:      attempts,
		NextAttemptAt: updated,
		LastError:     lastError,
		Payload:       "{}",
		CreatedAt:     updated,
		UpdatedAt:     updated,
	}
	if err := store.InsertUsageOutbox(t.Context(), row); err != nil {
		t.Fatalf("insert outbox %q: %v", usageID, err)
	}
}

// getReconciliation 以管理员身份请求对账报表并解析响应。
func getReconciliation(t *testing.T, srv *httptest.Server, token, query string) reconciliationResp {
	t.Helper()
	path := "/admin/usage/reconciliation"
	if query != "" {
		path += "?" + query
	}
	status, body := doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	return mustDecode[reconciliationResp](t, body)
}

// TestUsageReconciliationHTTP 覆盖 GET 对账报表的 JSON 形状、计数、时间过滤与鉴权。
func TestUsageReconciliationHTTP(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	t0 := now.Add(-2 * time.Hour)

	usage1 := strings.Repeat("a", 64)
	usage3 := strings.Repeat("c", 64)
	// 账本：u1 在过滤区间内；u2 在过滤区间外但今天；u3 在更早。
	seedReconcileUsage(t, store, usage1, t0, 100, 500, 7, nil)
	quotaFalse := false
	seedReconcileUsage(t, store, strings.Repeat("b", 64), t0.Add(30*time.Minute), 40, 200, 0, &quotaFalse)
	seedReconcileUsage(t, store, usage3, t0.Add(-24*time.Hour), 10, 50, 0, nil)

	// 预占：活跃未过期（30）+ 活跃已过期（100）+ 已结算且超出 5 + 已释放无 usage_id。
	seedReconcileReservation(t, store, model.QuotaReservationActive, now.Add(time.Hour), nil,
		[]model.QuotaReservationItem{seedReconcileItem(1, 10, 0), seedReconcileItem(2, 20, 0)})
	seedReconcileReservation(t, store, model.QuotaReservationActive, now.Add(-time.Hour), nil,
		[]model.QuotaReservationItem{seedReconcileItem(3, 100, 0)})
	seedReconcileReservation(t, store, model.QuotaReservationSettled, now.Add(-time.Hour), &usage1,
		[]model.QuotaReservationItem{seedReconcileItem(4, 10, 15)})
	seedReconcileReservation(t, store, model.QuotaReservationReleased, now.Add(-time.Hour), nil, nil)

	// outbox：1 pending、1 done、2 dead。
	seedReconcileOutbox(t, store, strings.Repeat("d", 64), model.UsageOutboxPending, 0, "", now.Add(-3*time.Hour))
	seedReconcileOutbox(t, store, strings.Repeat("e", 64), model.UsageOutboxDone, 0, "", now.Add(-3*time.Hour))
	seedReconcileOutbox(t, store, strings.Repeat("f", 64), model.UsageOutboxDead, 3, "boom", now.Add(-2*time.Hour))
	seedReconcileOutbox(t, store, strings.Repeat("9", 64), model.UsageOutboxDead, 1, "err2", now.Add(-time.Hour))

	report := getReconciliation(t, srv, adminToken, "")
	assertLedger := reconciliationResp{}
	assertLedger.Ledger.Rows = 3
	assertLedger.Ledger.CountTowardQuotaRows = 2
	assertLedger.Ledger.NonQuotaRows = 1
	assertLedger.Ledger.TotalTokens = 150
	assertLedger.Ledger.TotalCostPlatformNanos = "750"
	assertLedger.Ledger.UnpricedRows = 2
	if report.Ledger != assertLedger.Ledger {
		t.Fatalf("ledger = %+v, want %+v", report.Ledger, assertLedger.Ledger)
	}
	if got := report.Reservations.StatusCounts; got.Active != 2 || got.Settled != 1 || got.Released != 1 || got.Expired != 0 {
		t.Fatalf("status_counts = %+v, want active 2 settled 1 released 1 expired 0", got)
	}
	if report.Reservations.ActiveReservedAmount != 30 ||
		report.Reservations.OvershootCount != 1 ||
		report.Reservations.OvershootTotal != 5 ||
		report.Reservations.ActiveOverdue != 1 {
		t.Fatalf("reservations = %+v", report.Reservations)
	}
	if report.Reservations.SettledMissingUsageID != 0 ||
		report.Reservations.SettledMissingUsageRow != 0 ||
		report.Reservations.ReleasedWithUsageRow != 0 ||
		report.Reservations.ExpiredWithUsageRow != 0 {
		t.Fatalf("unexpected anomalies = %+v", report.Reservations)
	}
	if report.Outbox.Pending != 1 || report.Outbox.Dead != 2 {
		t.Fatalf("outbox counts = pending %d dead %d, want 1/2", report.Outbox.Pending, report.Outbox.Dead)
	}
	if len(report.Outbox.DeadSamples) != 2 {
		t.Fatalf("dead_samples = %+v, want 2", report.Outbox.DeadSamples)
	}
	newest := report.Outbox.DeadSamples[0]
	if newest.UsageID != strings.Repeat("9", 64) || newest.Attempts != 1 || newest.LastError != "err2" ||
		!newest.UpdatedAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("newest dead sample = %+v", newest)
	}

	// 时间过滤只影响 ledger：查询 [t0, t0+15m) 只剩 u1，预占与 outbox 不变。
	q := url.Values{}
	q.Set("start", t0.Format(time.RFC3339))
	q.Set("end", t0.Add(15*time.Minute).Format(time.RFC3339))
	filtered := getReconciliation(t, srv, adminToken, q.Encode())
	if filtered.Ledger.Rows != 1 ||
		filtered.Ledger.CountTowardQuotaRows != 1 ||
		filtered.Ledger.NonQuotaRows != 0 ||
		filtered.Ledger.TotalTokens != 100 ||
		filtered.Ledger.TotalCostPlatformNanos != "500" ||
		filtered.Ledger.UnpricedRows != 0 {
		t.Fatalf("filtered ledger = %+v", filtered.Ledger)
	}
	if filtered.Reservations != report.Reservations || filtered.Outbox.Pending != report.Outbox.Pending ||
		filtered.Outbox.Dead != report.Outbox.Dead || len(filtered.Outbox.DeadSamples) != 2 {
		t.Fatalf("time range should not filter reservations/outbox: got %+v / %+v", filtered.Reservations, filtered.Outbox)
	}

	// 鉴权：无 token 401，普通用户 403。
	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/reconciliation", "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)
	_, userToken := seedUser(t, store, "alice", model.RoleUser, true)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/usage/reconciliation", userToken, nil)
	assertStatus(t, status, http.StatusForbidden, body)
}

// TestUsageReconciliationHTTPBadTime 非法 start/end/区间返回 400 及既有 usage 文案。
func TestUsageReconciliationHTTPBadTime(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	cases := []struct {
		name    string
		query   string
		wantMsg string
	}{
		{name: "invalid start", query: "start=notatime", wantMsg: "invalid start"},
		{name: "invalid end", query: "end=2026-01-01T99:99:99Z", wantMsg: "invalid end"},
		{name: "invalid range", query: "start=2026-02-01&end=2026-01-01", wantMsg: "invalid time range"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/reconciliation?"+tc.query, adminToken, nil)
			assertStatus(t, status, http.StatusBadRequest, body)
			if got := decodeError(t, body).Error.Message; got != tc.wantMsg {
				t.Fatalf("error message = %q, want %q", got, tc.wantMsg)
			}
		})
	}
}

// doRawJSONRequest 发送原文请求体（用于构造非法 JSON）。
func doRawJSONRequest(t *testing.T, srv *httptest.Server, method, path, bearer, raw string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(raw))
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

// TestUsageOutboxRetryHTTP 覆盖 POST dead 重驱动的空 body、指定 usage_ids、空数组、非法 JSON、
// 未知 id 与鉴权。
func TestUsageOutboxRetryHTTP(t *testing.T) {
	const path = "/admin/usage/outbox/retry"
	deadA := strings.Repeat("a", 64)
	deadB := strings.Repeat("b", 64)

	t.Run("empty body retries all dead", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		now := time.Now().UTC()
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", now)
		seedReconcileOutbox(t, store, deadB, model.UsageOutboxDead, 2, "boom2", now)
		seedReconcileOutbox(t, store, strings.Repeat("c", 64), model.UsageOutboxPending, 0, "", now)

		status, body := doRequest(t, srv, http.MethodPost, path, token, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[struct {
			Retried int64 `json:"retried"`
		}](t, body); got.Retried != 2 {
			t.Fatalf("retried = %d, want 2", got.Retried)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 0 || report.Outbox.Pending != 3 {
			t.Fatalf("outbox after retry = dead %d pending %d, want 0/3", report.Outbox.Dead, report.Outbox.Pending)
		}
	})

	t.Run("explicit usage_ids", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		now := time.Now().UTC()
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", now)
		seedReconcileOutbox(t, store, deadB, model.UsageOutboxDead, 2, "boom2", now)
		seedReconcileOutbox(t, store, strings.Repeat("c", 64), model.UsageOutboxPending, 0, "", now)

		status, body := doRequest(t, srv, http.MethodPost, path, token, map[string]any{"usage_ids": []string{deadA}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[struct {
			Retried int64 `json:"retried"`
		}](t, body); got.Retried != 1 {
			t.Fatalf("retried = %d, want 1", got.Retried)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 1 || report.Outbox.Pending != 2 {
			t.Fatalf("outbox after retry = dead %d pending %d, want 1/2", report.Outbox.Dead, report.Outbox.Pending)
		}
	})

	t.Run("empty usage_ids array retries all", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", time.Now().UTC())

		status, body := doRequest(t, srv, http.MethodPost, path, token, map[string]any{"usage_ids": []string{}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[struct {
			Retried int64 `json:"retried"`
		}](t, body); got.Retried != 1 {
			t.Fatalf("retried = %d, want 1", got.Retried)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 0 || report.Outbox.Pending != 1 {
			t.Fatalf("outbox after retry = dead %d pending %d, want 0/1", report.Outbox.Dead, report.Outbox.Pending)
		}
	})

	t.Run("literal null body retries all", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", time.Now().UTC())

		status, body := doRawJSONRequest(t, srv, http.MethodPost, path, token, `null`)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[struct {
			Retried int64 `json:"retried"`
		}](t, body); got.Retried != 1 {
			t.Fatalf("retried = %d, want 1", got.Retried)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 0 || report.Outbox.Pending != 1 {
			t.Fatalf("outbox after retry = dead %d pending %d, want 0/1", report.Outbox.Dead, report.Outbox.Pending)
		}
	})

	t.Run("usage_ids null field retries all", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", time.Now().UTC())

		status, body := doRawJSONRequest(t, srv, http.MethodPost, path, token, `{"usage_ids":null}`)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[struct {
			Retried int64 `json:"retried"`
		}](t, body); got.Retried != 1 {
			t.Fatalf("retried = %d, want 1", got.Retried)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 0 || report.Outbox.Pending != 1 {
			t.Fatalf("outbox after retry = dead %d pending %d, want 0/1", report.Outbox.Dead, report.Outbox.Pending)
		}
	})

	t.Run("unknown usage_ids retried zero", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", time.Now().UTC())

		status, body := doRequest(t, srv, http.MethodPost, path, token, map[string]any{"usage_ids": []string{"unknown"}})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[struct {
			Retried int64 `json:"retried"`
		}](t, body); got.Retried != 0 {
			t.Fatalf("retried = %d, want 0", got.Retried)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 1 || report.Outbox.Pending != 0 {
			t.Fatalf("outbox after retry = dead %d pending %d, want 1/0", report.Outbox.Dead, report.Outbox.Pending)
		}
	})

	t.Run("invalid JSON", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		seedReconcileOutbox(t, store, deadA, model.UsageOutboxDead, 4, "boom", time.Now().UTC())

		status, body := doRawJSONRequest(t, srv, http.MethodPost, path, token, `{"usage_ids":`)
		assertStatus(t, status, http.StatusBadRequest, body)
		if got := decodeError(t, body).Error.Message; !strings.Contains(got, "invalid json body") {
			t.Fatalf("error message = %q, want prefix invalid json body", got)
		}
		report := getReconciliation(t, srv, token, "")
		if report.Outbox.Dead != 1 {
			t.Fatalf("dead after invalid JSON = %d, want 1", report.Outbox.Dead)
		}
	})

	t.Run("non-admin forbidden", func(t *testing.T) {
		srv, store, _ := newAdminServer(t)
		_, userToken := seedUser(t, store, "alice", model.RoleUser, true)
		status, body := doRequest(t, srv, http.MethodPost, path, userToken, nil)
		assertStatus(t, status, http.StatusForbidden, body)
		status, body = doRequest(t, srv, http.MethodPost, path, "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})
}
