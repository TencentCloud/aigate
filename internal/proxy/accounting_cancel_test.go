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

package proxy_test

// 本文件以真实 HTTP 服务、真实 Recorder 与真实配额预占回归取消语义：
//   - 客户端侧流式中途请求 ctx 被取消后，已产生的用量仍入账、outbox 落库、预占结算为 settled；
//   - background:true 经 cancel 端点取消后台任务后，同样必须入账并结算预占，而不是退回。

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/model"
)

// cancelOnFirstWriteWriter 在首个响应字节写出时取消服务端请求 ctx，模拟客户端断开。
type cancelOnFirstWriteWriter struct {
	http.ResponseWriter
	cancel context.CancelFunc
	once   sync.Once
}

func (w *cancelOnFirstWriteWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.once.Do(w.cancel)
	}
	return n, err
}

func (w *cancelOnFirstWriteWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// cancelOnFirstStreamWrite 在首个响应字节写出时取消请求 ctx 的中间件。
func cancelOnFirstStreamWrite() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			next.ServeHTTP(&cancelOnFirstWriteWriter{ResponseWriter: w, cancel: cancel}, r.WithContext(ctx))
		})
	}
}

// TestResponsesStreamClientCancelStillAccountsAndSettles 覆盖客户端侧流式取消：
// 上游先送出带 usage 的 chunk，取消发生在客户端已收到首个事件之后；已产生的 token
// 必须落账本行与 outbox，并把准入预占结算为 settled（带 usage_id），不得按 released 退回。
func TestResponsesStreamClientCancelStillAccountsAndSettles(t *testing.T) {
	stopUpstream := make(chan struct{})
	t.Cleanup(func() { close(stopUpstream) })
	const (
		chunk1 = `data: {"id":"chatcmpl-c","object":"chat.completion.chunk","choices":[` +
			`{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}],` +
			`"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}` + "\n\n"
		chunk2 = `data: {"id":"chatcmpl-c","object":"chat.completion.chunk","choices":[` +
			`{"index":0,"delta":{"content":"!"},"finish_reason":null}]}` + "\n\n"
	)
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, chunk1)
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = io.WriteString(w, chunk2)
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-stopUpstream:
		}
	}, cancelOnFirstStreamWrite())
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
		"token_quota_rules": `[{"mode":"day","limit":100000}]`,
	}); err != nil {
		t.Fatalf("update key quota rules: %v", err)
	}
	e.client.Timeout = 5 * time.Second

	resp := e.postResponses(t, token, `{"model":"mock-a","stream":true,"input":"hi"}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readBody(t, resp)
	if !strings.Contains(stream, "response.failed") {
		t.Fatalf("canceled stream must end with response.failed, got:\n%s", stream)
	}

	row := responsesLatestUsage(t, e)
	if row.UsageID == nil || *row.UsageID == "" {
		t.Fatal("ledger row must carry a usage id")
	}
	if row.PromptTokens != 5 || row.CompletionTokens != 3 || row.TotalTokens != 8 {
		t.Fatalf("usage tokens = %+v, want 5/3/8 from upstream chunk", row)
	}
	if row.StatusCode != http.StatusBadGateway {
		t.Fatalf("usage status_code = %d, want 502 for canceled stream", row.StatusCode)
	}
	read := openReadDB(t, e.dsn)
	if n := countRows(t, read, &model.LLMUsageLog{}); n != 1 {
		t.Fatalf("llm_usage_logs rows = %d, want 1", n)
	}
	if n := countRows(t, read, &model.UsageOutbox{}); n != 1 {
		t.Fatalf("usage_outbox rows = %d, want 1", n)
	}
	rows := quotaReservations(t, e)
	if len(rows) != 1 || rows[0].Status != model.QuotaReservationSettled {
		t.Fatalf("quota reservations = %+v, want exactly one settled row", rows)
	}
	if rows[0].UsageID == nil || *rows[0].UsageID != *row.UsageID {
		t.Fatalf("reservation usage_id = %v, want %q", rows[0].UsageID, *row.UsageID)
	}
}

// TestResponseBackgroundCancelStillAccountsAndSettles 覆盖后台任务被 cancel 端点取消：
// 后台流式上游经取消中断后，记账仍须落库并把转移后的预占结算为 settled（带 usage_id）。
func TestResponseBackgroundCancelStillAccountsAndSettles(t *testing.T) {
	entered := make(chan struct{})
	var enteredOnce sync.Once
	stopUpstream := make(chan struct{})
	t.Cleanup(func() { close(stopUpstream) })
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		enteredOnce.Do(func() { close(entered) })
		select {
		case <-r.Context().Done():
		case <-stopUpstream:
		}
	})
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
		"token_quota_rules": `[{"mode":"day","limit":100000}]`,
	}); err != nil {
		t.Fatalf("update key quota rules: %v", err)
	}

	resp := e.postResponses(t, token,
		`{"model":"mock-a","input":"hi","background":true,"stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	out := decodeResponsesBody(t, readBody(t, resp))
	id, _ := out["id"].(string)
	if !strings.HasPrefix(id, "resp_") {
		t.Fatalf("background response id = %q, want resp_ prefix", id)
	}
	select {
	case <-entered:
	case <-time.After(responsesPollTimeout):
		t.Fatalf("background task did not reach upstream within %s", responsesPollTimeout)
	}
	assertStatus(t, e.cancelResponse(t, token, id), http.StatusOK)

	rows := waitNoActiveQuotaReservations(t, e)
	if len(rows) != 1 || rows[0].Status != model.QuotaReservationSettled {
		t.Fatalf("quota reservations = %+v, want exactly one settled row after background cancel", rows)
	}
	read := openReadDB(t, e.dsn)
	if n := countRows(t, read, &model.LLMUsageLog{}); n != 1 {
		t.Fatalf("llm_usage_logs rows = %d, want 1 after background cancel", n)
	}
	if n := countRows(t, read, &model.UsageOutbox{}); n != 1 {
		t.Fatalf("usage_outbox rows = %d, want 1 after background cancel", n)
	}
	row := responsesLatestUsage(t, e)
	if row.APIKeyID != key.ID || row.UsageID == nil || *row.UsageID == "" {
		t.Fatalf("usage row key/usage_id = %d/%v, want key %d with usage id", row.APIKeyID, row.UsageID, key.ID)
	}
	if rows[0].UsageID == nil || *rows[0].UsageID != *row.UsageID {
		t.Fatalf("reservation usage_id = %v, want %q", rows[0].UsageID, *row.UsageID)
	}
}
