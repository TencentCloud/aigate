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

//go:build e2e

package e2e

// 同步记账、配额并发预占与对账接口的真实二进制端到端用例：
//   - TestE2E_UsageLedgerBeforeSuccessTerminal：成功终态到达客户端时账本行已存在
//     （非流式读响应后立即查库；流式读到 data: [DONE] 后不等后续即查库）；
//   - TestE2E_QuotaConcurrencyNoOversell：限额 20 的密钥配额下两个并发请求只放行一个；
//   - TestE2E_UsageReconciliationAndRetry：对账计数与数据库一致、死信重驱动与管理员鉴权。

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// e2eUsageCount 执行一条返回单个整数的断言查询；失败直接终止当前测试。
func e2eUsageCount(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q failed: %v", query, err)
	}
	return n
}

// deadSeedOutboxPayload 是一份可被 worker 正常反序列化并处理的 LLMUsageLog payload
// （JSON 键为 Go 字段名）：显式 count_toward_quota=false 让投影只走 UA 采样与 done 标记，
// 不累加日汇总，避免影响后续用例的数据；空 UA 时 UA 采样直接返回。
const deadSeedOutboxPayload = `{"CountTowardQuota":false,"CreatedAt":"2026-12-27T00:00:00Z","TotalTokens":0}`

// seedDeadOutboxRow 直接向 usage_outbox 插入一条超过重试上限的 dead 行，
// 用于验证重驱动接口的真实状态迁移（e2e 正常路径不会产生死信）。
func seedDeadOutboxRow(t *testing.T, db *sql.DB, usageID string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := db.Exec(
		`INSERT INTO usage_outbox
		   (usage_id, status, attempts, next_attempt_at, last_error, payload, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		usageID, "dead", 10, now.Add(-time.Hour), "seeded dead row for e2e retry",
		deadSeedOutboxPayload, now, now,
	); err != nil {
		t.Fatalf("seed dead usage_outbox row usage_id=%s: %v", usageID, err)
	}
}

// waitForOutboxRowReprocessed 等待被重驱动的 seed 行离开 dead 并被 worker 以合法 payload
// 处理为 done：重驱动先置回 pending/attempts=0，worker 领取并完成后 attempts 为 1，均小于
// seed 的 attempts=10。轮询避免与 worker 的处理周期竞态。
func waitForOutboxRowReprocessed(t *testing.T, db *sql.DB, usageID string) {
	t.Helper()
	waitFor(t, fmt.Sprintf("seeded outbox row %s leaves dead and is reprocessed", usageID), 2*usagePollTimeout, func() error {
		var status string
		var attempts int
		err := db.QueryRow(`SELECT status, attempts FROM usage_outbox WHERE usage_id = ?`, usageID).
			Scan(&status, &attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("seeded outbox row is missing")
		}
		if err != nil {
			return err
		}
		if status == "dead" {
			return fmt.Errorf("row is still dead")
		}
		if attempts >= 10 {
			return fmt.Errorf("attempts = %d, want < 10 after redrive", attempts)
		}
		if status != "done" {
			return fmt.Errorf("status = %q, want done after processing the valid payload", status)
		}
		return nil
	})
}

// TestE2E_UsageLedgerBeforeSuccessTerminal 验证「成功请求终态前同步入账」：
// 账本行在成功响应体/成功流式终态到达客户端时已经提交，不需要任何轮询等待。
func TestE2E_UsageLedgerBeforeSuccessTerminal(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	mock := newUpstreamMock(kindOpenAI)
	t.Cleanup(mock.Close)

	gw := startGateway(t, bin, dsn)
	db := openE2EDB(t, dsn)
	waitFor(t, "database reachable", usagePollTimeout, db.Ping)

	_, serviceModelID, downstreamName := newDownstream(
		t, gw.baseURL, openAIModelID, mock.URL()+"/v1", "openai-completions", nil)
	owner := createUser(t, gw.baseURL, "e2e-ledger-owner", 0)

	assertLedgerRow := func(t *testing.T, keyID int64) {
		t.Helper()
		if got := e2eUsageCount(t, db, `SELECT COUNT(*) FROM llm_usage_logs WHERE api_key_id = ?`, keyID); got != 1 {
			t.Fatalf("llm_usage_logs rows for api_key_id=%d = %d, want 1 (ledger must be committed before the success terminal)",
				keyID, got)
		}
		var total, statusCode int
		var usageID sql.NullString
		if err := db.QueryRow(
			`SELECT total_tokens, status_code, usage_id FROM llm_usage_logs WHERE api_key_id = ?`,
			keyID,
		).Scan(&total, &statusCode, &usageID); err != nil {
			t.Fatalf("select the ledger row of api_key_id=%d: %v", keyID, err)
		}
		if total != 18 || statusCode != http.StatusOK {
			t.Errorf("ledger row = total_tokens %d status_code %d, want 18/%d", total, statusCode, http.StatusOK)
		}
		if !usageID.Valid || len(usageID.String) != 64 {
			t.Errorf("ledger row usage_id = %q, want a 64-hex accounting id", usageID.String)
		}
		if usageID.Valid && usageID.String != "" {
			if got := e2eUsageCount(t, db,
				`SELECT COUNT(*) FROM usage_outbox WHERE usage_id = ?`, usageID.String); got != 1 {
				t.Errorf("usage_outbox rows for usage_id=%s = %d, want 1", usageID.String, got)
			}
		}
	}

	t.Run("non-streaming response body is written after the ledger commit", func(t *testing.T) {
		key := createKey(t, gw.baseURL, map[string]any{
			"name": "e2e-ledger-nonstream", "user_id": owner.ID,
			"bindings": []map[string]any{{"service_model_id": serviceModelID}},
		})
		status, body := postChatCompletion(t, gw.baseURL, key.Token, map[string]any{
			"model":    downstreamName,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		if status != http.StatusOK {
			t.Fatalf("non-streaming request expected 200, got %d, response: %s", status, body)
		}
		// 不轮询：响应体一到，账本行与 outbox 行必须已经在库里。
		assertLedgerRow(t, key.ID)
	})

	t.Run("streaming success terminal data: [DONE] is emitted only after the ledger commit", func(t *testing.T) {
		key := createKey(t, gw.baseURL, map[string]any{
			"name": "e2e-ledger-stream", "user_id": owner.ID,
			"bindings": []map[string]any{{"service_model_id": serviceModelID}},
		})
		payload := mustJSON(t, map[string]any{
			"model":    downstreamName,
			"stream":   true,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		req, err := http.NewRequest(http.MethodPost, gw.baseURL+"/v1/chat/completions", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("build streaming request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+key.Token)
		req.Header.Set("Content-Type", "application/json")
		// 关闭透明压缩，保证读到的是网关即时刷出的原始 SSE 行。
		req.Header.Set("Accept-Encoding", "identity")

		resp, err := e2eHTTPClient.Do(req)
		if err != nil {
			t.Fatalf("streaming request failed: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("streaming request expected 200, got %d, response: %s", resp.StatusCode, body)
		}

		reader := bufio.NewReader(resp.Body)
		seenTerminal := false
		for {
			line, readErr := reader.ReadString('\n')
			if strings.TrimSpace(line) == "data: [DONE]" {
				seenTerminal = true
				// 客户端刚读到成功终态、响应体仍打开时立刻查库：账本行必须已存在。
				assertLedgerRow(t, key.ID)
				break
			}
			if readErr != nil {
				t.Fatalf("stream ended before data: [DONE] (error: %v)", readErr)
			}
		}
		if !seenTerminal {
			t.Fatal("stream ended without the data: [DONE] success terminal")
		}
		// 排空并关闭响应体，确保服务端收尾完成。
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatalf("drain streaming response: %v", err)
		}
	})
}

// TestE2E_QuotaConcurrencyNoOversell 验证限额 20 的密钥配额下两个并发请求只放行一个：
// 无论时序如何，第一个请求的预占/入账都会让第二个请求的「已用 + 在途预占 + 估算」超过 20。
func TestE2E_QuotaConcurrencyNoOversell(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	mock := newUpstreamMock(kindOpenAI)
	t.Cleanup(mock.Close)

	gw := startGateway(t, bin, dsn)
	db := openE2EDB(t, dsn)
	waitFor(t, "database reachable", usagePollTimeout, db.Ping)

	_, serviceModelID, downstreamName := newDownstream(
		t, gw.baseURL, openAIModelID, mock.URL()+"/v1", "openai-completions", nil)
	owner := createUser(t, gw.baseURL, "e2e-quota-race-owner", 0)
	key := createKey(t, gw.baseURL, map[string]any{
		"name": "e2e-quota-race", "user_id": owner.ID,
		"token_quota_rules": `[{"mode":"day","limit":20}]`,
		"bindings":          []map[string]any{{"service_model_id": serviceModelID}},
	})

	// max_tokens=10 → 估算约 11 tokens；首请求实际记入 18 tokens。
	// 限额 20：无论两个请求是并发准入还是先后完成，都只能放行一个。
	payload := mustJSON(t, map[string]any{
		"model":      downstreamName,
		"max_tokens": 10,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	})

	type outcome struct {
		status int
		body   []byte
		err    error
	}
	start := make(chan struct{})
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req, err := http.NewRequest(http.MethodPost, gw.baseURL+"/v1/chat/completions", bytes.NewReader(payload))
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			req.Header.Set("Authorization", "Bearer "+key.Token)
			req.Header.Set("Content-Type", "application/json")
			resp, err := e2eHTTPClient.Do(req)
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				outcomes <- outcome{err: readErr}
				return
			}
			outcomes <- outcome{status: resp.StatusCode, body: body}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	var okCount, rejectedCount int
	for o := range outcomes {
		if o.err != nil {
			t.Fatalf("a concurrent request failed at the transport level: %v", o.err)
		}
		switch o.status {
		case http.StatusOK:
			okCount++
		case http.StatusTooManyRequests:
			rejectedCount++
			if !bytes.Contains(o.body, []byte("Key token quota exceeded")) {
				t.Errorf("the rejected request should contain %q, response: %s",
					"Key token quota exceeded", o.body)
			}
		default:
			t.Errorf("unexpected status %d from the concurrent request, response: %s", o.status, o.body)
		}
	}
	if okCount != 1 || rejectedCount != 1 {
		t.Fatalf("two concurrent requests under a 20-token key quota (estimate ~11, actual 18) must admit one and reject one; got %d OK, %d 429",
			okCount, rejectedCount)
	}
	if got := e2eUsageCount(t, db,
		`SELECT COUNT(*) FROM llm_usage_logs WHERE api_key_id = ?`, key.ID); got != 1 {
		t.Errorf("llm_usage_logs rows for the racy key = %d, want exactly 1 (no oversell)", got)
	}
	if got := e2eUsageCount(t, db,
		`SELECT COALESCE(SUM(total_tokens), 0) FROM llm_usage_logs WHERE api_key_id = ?`, key.ID); got != 18 {
		t.Errorf("total_tokens booked for the racy key = %d, want 18", got)
	}
}

// TestE2E_UsageReconciliationAndRetry 验证对账接口的计数与数据库一致，
// 死信重驱动接口在空死信时返回 0 且不影响账本，以及两个端点都要求管理员鉴权。
func TestE2E_UsageReconciliationAndRetry(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	mock := newUpstreamMock(kindOpenAI)
	t.Cleanup(mock.Close)

	gw := startGateway(t, bin, dsn)
	db := openE2EDB(t, dsn)
	waitFor(t, "database reachable", usagePollTimeout, db.Ping)

	_, serviceModelID, downstreamName := newDownstream(
		t, gw.baseURL, openAIModelID, mock.URL()+"/v1", "openai-completions", nil)
	owner := createUser(t, gw.baseURL, "e2e-recon-owner", 0)
	key := createKey(t, gw.baseURL, map[string]any{
		"name": "e2e-recon-key", "user_id": owner.ID,
		"bindings": []map[string]any{{"service_model_id": serviceModelID}},
	})
	status, body := postChatCompletion(t, gw.baseURL, key.Token, map[string]any{
		"model":    downstreamName,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if status != http.StatusOK {
		t.Fatalf("the reconciliation fixture request expected 200, got %d, response: %s", status, body)
	}

	reconPath := gw.baseURL + "/admin/usage/reconciliation"
	retryPath := gw.baseURL + "/admin/usage/outbox/retry"

	t.Run("GET reconciliation counts match the database", func(t *testing.T) {
		var report struct {
			Ledger struct {
				Rows        int64 `json:"rows"`
				TotalTokens int64 `json:"total_tokens"`
				Unpriced    int64 `json:"unpriced_rows"`
			} `json:"ledger"`
			Reservations struct {
				StatusCounts map[string]int64 `json:"status_counts"`
			} `json:"reservations"`
			Outbox struct {
				Pending int64 `json:"pending"`
				Dead    int64 `json:"dead"`
			} `json:"outbox"`
		}
		count := func(query string, args ...any) (int64, error) {
			var n int64
			if err := db.QueryRow(query, args...).Scan(&n); err != nil {
				return 0, err
			}
			return n, nil
		}
		// outbox worker 每秒领取/推进 pending 行，API 与直连数据库是两次独立采样；
		// 计数短暂不一致时重试，直到两边在同一稳定状态上精确相等。
		waitFor(t, "reconciliation counts match the database", 2*usagePollTimeout, func() error {
			status, body := doRequest(t, http.MethodGet, reconPath, adminToken, nil)
			if status != http.StatusOK {
				return fmt.Errorf("GET /admin/usage/reconciliation returned %d: %s", status, body)
			}
			if err := json.Unmarshal(body, &report); err != nil {
				return fmt.Errorf("decode reconciliation response: %w (body=%s)", err, body)
			}

			var mismatches []string
			check := func(name string, got, want int64) {
				if got != want {
					mismatches = append(mismatches, fmt.Sprintf("%s = %d, want %d", name, got, want))
				}
			}
			wantRows, err := count(`SELECT COUNT(*) FROM llm_usage_logs`)
			if err != nil {
				return err
			}
			check("ledger.rows", report.Ledger.Rows, wantRows)
			wantTokens, err := count(`SELECT COALESCE(SUM(total_tokens), 0) FROM llm_usage_logs`)
			if err != nil {
				return err
			}
			check("ledger.total_tokens", report.Ledger.TotalTokens, wantTokens)
			wantUnpriced, err := count(`SELECT COUNT(*) FROM llm_usage_logs WHERE price_id = 0`)
			if err != nil {
				return err
			}
			check("ledger.unpriced_rows", report.Ledger.Unpriced, wantUnpriced)
			for _, st := range []string{"active", "settled", "released", "expired"} {
				want, err := count(`SELECT COUNT(*) FROM quota_reservations WHERE status = ?`, st)
				if err != nil {
					return err
				}
				check("reservations.status_counts."+st, report.Reservations.StatusCounts[st], want)
			}
			wantPending, err := count(`SELECT COUNT(*) FROM usage_outbox WHERE status = 'pending'`)
			if err != nil {
				return err
			}
			check("outbox.pending", report.Outbox.Pending, wantPending)
			wantDead, err := count(`SELECT COUNT(*) FROM usage_outbox WHERE status = 'dead'`)
			if err != nil {
				return err
			}
			check("outbox.dead", report.Outbox.Dead, wantDead)
			if len(mismatches) > 0 {
				return fmt.Errorf("%s", strings.Join(mismatches, "; "))
			}
			return nil
		})
	})

	t.Run("both endpoints require an admin token", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
		}{
			{http.MethodGet, reconPath},
			{http.MethodPost, retryPath},
		}
		for _, tc := range cases {
			status, body := doRequest(t, tc.method, tc.path, "", nil)
			if status != http.StatusUnauthorized {
				t.Errorf("%s %s without a token expected 401, got %d, response: %s", tc.method, tc.path, status, body)
			}
			status, body = doRequest(t, tc.method, tc.path, owner.Token, nil)
			if status != http.StatusForbidden {
				t.Errorf("%s %s with a user token expected 403, got %d, response: %s", tc.method, tc.path, status, body)
			}
		}
	})

	t.Run("POST outbox/retry with an empty body re-drives a seeded dead row", func(t *testing.T) {
		seedUsageID := strings.Repeat("e", 64)
		seedDeadOutboxRow(t, db, seedUsageID)
		if got := e2eUsageCount(t, db, `SELECT COUNT(*) FROM usage_outbox WHERE status = 'dead'`); got != 1 {
			t.Fatalf("dead outbox rows after seeding = %d, want 1", got)
		}

		status, body := doRequest(t, http.MethodPost, retryPath, adminToken, nil)
		if status != http.StatusOK {
			t.Fatalf("POST /admin/usage/outbox/retry expected 200, got %d, response: %s", status, body)
		}
		var resp struct {
			Retried int64 `json:"retried"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatalf("decode retry response: %v, response: %s", err, body)
		}
		if resp.Retried != 1 {
			t.Errorf("retried = %d, want 1 (the seeded dead row)", resp.Retried)
		}
		if got := e2eUsageCount(t, db, `SELECT COUNT(*) FROM usage_outbox WHERE status = 'dead'`); got != 0 {
			t.Errorf("dead outbox rows after retry = %d, want 0", got)
		}
		waitForOutboxRowReprocessed(t, db, seedUsageID)
	})

	t.Run("POST outbox/retry with usage_ids null re-drives a seeded dead row", func(t *testing.T) {
		seedUsageID := strings.Repeat("f", 64)
		seedDeadOutboxRow(t, db, seedUsageID)
		if got := e2eUsageCount(t, db, `SELECT COUNT(*) FROM usage_outbox WHERE status = 'dead'`); got != 1 {
			t.Fatalf("dead outbox rows after the second seeding = %d, want 1", got)
		}

		status, body := doRequest(t, http.MethodPost, retryPath, adminToken, []byte(`{"usage_ids":null}`))
		if status != http.StatusOK {
			t.Fatalf("POST /admin/usage/outbox/retry (usage_ids null) expected 200, got %d, response: %s", status, body)
		}
		var resp struct {
			Retried int64 `json:"retried"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatalf("decode retry response: %v, response: %s", err, body)
		}
		if resp.Retried != 1 {
			t.Errorf("retried = %d, want 1 (the seeded dead row)", resp.Retried)
		}
		if got := e2eUsageCount(t, db, `SELECT COUNT(*) FROM usage_outbox WHERE status = 'dead'`); got != 0 {
			t.Errorf("dead outbox rows after retry = %d, want 0", got)
		}
		waitForOutboxRowReprocessed(t, db, seedUsageID)
	})

	t.Run("POST outbox/retry with an unknown usage_id retries zero", func(t *testing.T) {
		status, body := doRequest(t, http.MethodPost, retryPath, adminToken,
			[]byte(`{"usage_ids":["0000000000000000000000000000000000000000000000000000000000000000"]}`))
		if status != http.StatusOK {
			t.Fatalf("scoped POST /admin/usage/outbox/retry expected 200, got %d, response: %s", status, body)
		}
		var resp struct {
			Retried int64 `json:"retried"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatalf("decode scoped retry response: %v, response: %s", err, body)
		}
		if resp.Retried != 0 {
			t.Errorf("scoped retried = %d, want 0", resp.Retried)
		}
	})
}
