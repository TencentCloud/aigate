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

package proxy

// 本文件以白盒方式覆盖配额准入的开关与预占句柄内部语义：
// fail-closed/fail-open 响应、入口错误信封、状态码沿用、估算结构、模型日预占替换与心跳。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// TestQuotaFailClosedAndFailOpenSwitch 构造 handler 并关闭 store 后调用 admitQuota：
// fail-closed 时按各入口协议写 503 + msgQuotaUnavailable；fail-open 时放行且不保留预占。
func TestQuotaFailClosedAndFailOpenSwitch(t *testing.T) {
	key := &model.APIKey{ID: 1, UserID: 1}
	resolved := &model.Resolved{ProviderModelID: 10, QuotaDay: -1, ModelID: "m"}
	body := map[string]any{
		"messages":   []any{map[string]any{"role": "user", "content": "hi"}},
		"max_tokens": float64(16),
	}

	t.Run("fail closed writes 503 in each ingress style", func(t *testing.T) {
		cases := []struct {
			name   string
			path   string
			needle string
		}{
			{name: "openai", path: "/v1/chat/completions"},
			{name: "anthropic", path: "/v1/messages", needle: `"type":"error"`},
			{name: "responses", path: "/v1/responses", needle: `"server_error"`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				store := newQuotaStateStore(t)
				if err := store.Close(); err != nil {
					t.Fatalf("close store: %v", err)
				}
				h := &Handler{store: store, quotaExceededStatus: http.StatusTooManyRequests}
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, tc.path, nil)
				st, ok := h.admitQuota(rec, req, key, resolved, body, KindChat)
				if ok || st != nil {
					t.Fatalf("admitQuota = (%+v, %v), want (nil, false)", st, ok)
				}
				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
				}
				out := rec.Body.String()
				if !strings.Contains(out, msgQuotaUnavailable) {
					t.Fatalf("body = %q, want %q", out, msgQuotaUnavailable)
				}
				if tc.needle != "" && !strings.Contains(out, tc.needle) {
					t.Fatalf("body = %q, want style marker %q", out, tc.needle)
				}
			})
		}
	})

	t.Run("fail open allows without reservations or heartbeat", func(t *testing.T) {
		store := newQuotaStateStore(t)
		if err := store.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
		h := &Handler{store: store, quotaFailOpen: true, quotaExceededStatus: http.StatusTooManyRequests}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		st, ok := h.admitQuota(rec, req, key, resolved, body, KindChat)
		if !ok || st == nil {
			t.Fatalf("admitQuota = (%+v, %v), want allowed state", st, ok)
		}
		if got := len(st.allReservations()); got != 0 {
			t.Fatalf("reservations = %d, want 0 (fail-open must not reserve)", got)
		}
		st.mu.Lock()
		stop := st.stop
		st.mu.Unlock()
		if stop != nil {
			t.Fatal("fail-open state must not start heartbeat")
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("fail-open must not write error body, got %q", rec.Body.String())
		}
	})
}

// TestAdmitQuotaKeepsQuotaExceededStatus 断言准入超限响应沿用 handler 配置的
// quotaExceededStatus（403），且无论 quotaFailOpen 开关如何都拒绝超限请求。
func TestAdmitQuotaKeepsQuotaExceededStatus(t *testing.T) {
	store := newQuotaStateStore(t)
	key := &model.APIKey{ID: 7, TokenQuotaRules: `[{"mode":"day","limit":1}]`}
	if err := store.InsertUsageLog(context.Background(), &model.LLMUsageLog{
		APIKeyID: key.ID, TotalTokens: 5, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	resolved := &model.Resolved{ProviderModelID: 1, QuotaDay: -1, ModelID: "m"}
	for _, failOpen := range []bool{false, true} {
		h := &Handler{store: store, quotaFailOpen: failOpen, quotaExceededStatus: http.StatusForbidden}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		st, ok := h.admitQuota(rec, req, key, resolved, map[string]any{"max_tokens": float64(10)}, KindChat)
		if ok || st != nil {
			t.Fatalf("failOpen=%v admitQuota = (%+v, %v), want rejected", failOpen, st, ok)
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("failOpen=%v status = %d, want 403", failOpen, rec.Code)
		}
		if out := rec.Body.String(); !strings.Contains(out, "quota exceeded") {
			t.Fatalf("failOpen=%v body = %q, want quota exceeded message", failOpen, out)
		}
	}
}

// TestEstimateTokensForKindsAndOutputCap 覆盖估算结构：chat 取 max_tokens 作为输出，
// 缺失时用默认输出预留，Responses 取 max_output_tokens；嵌入/生图/重排只有输入；
// reserveTokensFor 求和其后仍保留上限封顶与至少 1 的行为。
func TestEstimateTokensForKindsAndOutputCap(t *testing.T) {
	chatBody := map[string]any{
		"messages":   []any{map[string]any{"role": "user", "content": "hello world"}},
		"max_tokens": float64(100),
	}
	got := reserveTokenEstimateFor(KindChat, chatBody)
	if got.Output != 100 {
		t.Fatalf("chat Output = %d, want 100 (max_tokens)", got.Output)
	}
	if want := int64(estimateInputTokens(chatBody)); got.Input != want {
		t.Fatalf("chat Input = %d, want %d (estimateInputTokens)", got.Input, want)
	}
	if got.CacheRead != 0 || got.CacheWrite != 0 {
		t.Fatalf("chat cache fields = %d/%d, want 0/0", got.CacheRead, got.CacheWrite)
	}
	if total := quota.EstimateTokensTotal(got); total != int64(estimateInputTokens(chatBody)+100) {
		t.Fatalf("chat total = %d, want input+100", total)
	}

	noMax := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "hello world"}},
	}
	if got := reserveTokenEstimateFor(KindChat, noMax); got.Output != defaultOutputReserve {
		t.Fatalf("chat Output without max_tokens = %d, want %d", got.Output, defaultOutputReserve)
	}
	if defaultOutputReserve != 1024 {
		t.Fatalf("defaultOutputReserve = %d, want 1024", defaultOutputReserve)
	}

	responsesBody := map[string]any{"input": "hello", "max_output_tokens": float64(50)}
	if got := reserveTokenEstimateFor(KindChat, responsesBody); got.Output != 50 {
		t.Fatalf("responses Output = %d, want 50 (max_output_tokens)", got.Output)
	}

	emb := reserveTokenEstimateFor(KindEmbedding, map[string]any{"input": "hello"})
	if emb.Input != int64(estimateEmbeddingInputTokens(map[string]any{"input": "hello"})) {
		t.Fatalf("embedding Input = %d, want estimateEmbeddingInputTokens", emb.Input)
	}
	if emb.Output != 0 || emb.CacheRead != 0 || emb.CacheWrite != 0 {
		t.Fatalf("embedding non-input fields = %+v, want zero", emb)
	}
	img := reserveTokenEstimateFor(KindImage, map[string]any{"prompt": "a cat"})
	if img.Input != int64(estimateImageInputTokens(map[string]any{"prompt": "a cat"})) || img.Output != 0 {
		t.Fatalf("image estimate = %+v, want input only", img)
	}
	rerankBody := map[string]any{"query": "hello", "documents": []any{"world"}}
	rr := reserveTokenEstimateFor(KindRerank, rerankBody)
	if rr.Input != int64(estimateRerankInputTokens(rerankBody)) || rr.Output != 0 {
		t.Fatalf("rerank estimate = %+v, want input only", rr)
	}

	// reserveTokensFor 求和估算结构并保持既有上限封顶与至少 1 的行为。
	long := map[string]any{
		"messages":   []any{map[string]any{"role": "user", "content": strings.Repeat("x", 4000)}},
		"max_tokens": float64(4000),
	}
	if got := reserveTokensFor(KindChat, long); got != int64(estimateInputTokens(long)+4000) {
		t.Fatalf("reserveTokensFor(long) = %d, want input+4000", got)
	}
	if got := reserveTokensFor(KindChat, long, 500); got != 500 {
		t.Fatalf("reserveTokensFor(long, cap 500) = %d, want 500", got)
	}
	if got := reserveTokensFor(KindEmbedding, map[string]any{"input": ""}); got != 1 {
		t.Fatalf("reserveTokensFor(embedding empty) = %d, want at least 1", got)
	}
}

// TestReserveTargetModelReplacementAndHeartbeat 覆盖 reserveTargetModel：
// 首次追加预占时启动心跳；切换时只替换模型日预占（通用预占不动、旧预占 released 且不再参与结算）；
// 新目标模型日配额不足返回 Exceeded 并释放旧预占；不限模型日时只保留通用预占且重复调用幂等。
func TestReserveTargetModelReplacementAndHeartbeat(t *testing.T) {
	t.Run("starts heartbeat on first reservation", func(t *testing.T) {
		store := newQuotaStateStore(t)
		st := &quotaState{store: store}
		target := &model.Resolved{ProviderModelID: 201, QuotaDay: 1000}
		status, err := st.reserveTargetModel(context.Background(), store, target,
			billing.Tokens{Output: 8}, time.Now().UTC())
		if err != nil || status.Exceeded {
			t.Fatalf("reserveTargetModel = (%+v, %v), want allowed", status, err)
		}
		if got := len(st.allReservations()); got != 1 {
			t.Fatalf("reservations = %d, want 1", got)
		}
		st.mu.Lock()
		stop := st.stop
		st.mu.Unlock()
		if stop == nil {
			t.Fatal("heartbeat was not started when fallback added the first reservation")
		}
		st.refundUnsettled()
	})

	t.Run("replaces only model daily reservation", func(t *testing.T) {
		store := newQuotaStateStore(t)
		ctxbg := context.Background()
		now := time.Now().UTC()
		st := &quotaState{store: store}
		general := newActiveQuotaReservation(t, store, 42)
		st.addReservation(general)

		targetA := &model.Resolved{ProviderModelID: 101, QuotaDay: 1000}
		status, err := st.reserveTargetModel(ctxbg, store, targetA, billing.Tokens{Output: 10}, now)
		if err != nil || status.Exceeded {
			t.Fatalf("reserve target A = (%+v, %v), want allowed", status, err)
		}
		st.mu.Lock()
		modelA := st.modelDaily
		st.mu.Unlock()
		if modelA == nil {
			t.Fatal("modelDaily reservation not recorded after target A")
		}
		if got := len(st.allReservations()); got != 2 {
			t.Fatalf("reservations = %d, want 2 (general + model A)", got)
		}

		targetB := &model.Resolved{ProviderModelID: 102, QuotaDay: 1000}
		status, err = st.reserveTargetModel(ctxbg, store, targetB, billing.Tokens{Output: 10}, now)
		if err != nil || status.Exceeded {
			t.Fatalf("reserve target B = (%+v, %v), want allowed", status, err)
		}
		st.mu.Lock()
		modelB := st.modelDaily
		st.mu.Unlock()
		if modelB == nil || modelB.ID == modelA.ID {
			t.Fatalf("modelDaily reservation = %+v, want a new reservation replacing %d", modelB, modelA.ID)
		}
		if got := quotaReservationStatus(t, store, modelA.ID); got != model.QuotaReservationReleased {
			t.Fatalf("old model reservation status = %q, want released", got)
		}
		if got := quotaReservationStatus(t, store, modelB.ID); got != model.QuotaReservationActive {
			t.Fatalf("new model reservation status = %q, want active", got)
		}
		res := st.allReservations()
		if len(res) != 2 || res[0].ID != general.ID || res[1].ID != modelB.ID {
			t.Fatalf("reservations = %+v, want only general + new model", reservationIDs(res))
		}

		// 新目标模型日配额不足：返回 Exceeded，旧目标模型日预占释放、通用预占保留。
		usage := &model.LLMUsageLog{
			UserID: 1, ProviderModelID: 103, TotalTokens: 5, CreatedAt: now,
		}
		usage.SetCountTowardQuota(true)
		if err := store.InsertUsageLog(ctxbg, usage); err != nil {
			t.Fatalf("seed model usage: %v", err)
		}
		targetC := &model.Resolved{ProviderModelID: 103, QuotaDay: 1}
		status, err = st.reserveTargetModel(ctxbg, store, targetC, billing.Tokens{Output: 10}, now)
		if err != nil {
			t.Fatalf("reserve target C error = %v, want Exceeded status", err)
		}
		if !status.Exceeded {
			t.Fatalf("reserve target C status = %+v, want Exceeded", status)
		}
		st.mu.Lock()
		modelDaily := st.modelDaily
		st.mu.Unlock()
		if modelDaily != nil {
			t.Fatalf("modelDaily = %+v, want nil after skipped target", modelDaily)
		}
		if got := quotaReservationStatus(t, store, modelB.ID); got != model.QuotaReservationReleased {
			t.Fatalf("previous model reservation status = %q, want released", got)
		}
		res = st.allReservations()
		if len(res) != 1 || res[0].ID != general.ID {
			t.Fatalf("reservations = %+v, want only general", reservationIDs(res))
		}
		if got := quotaReservationStatus(t, store, general.ID); got != model.QuotaReservationActive {
			t.Fatalf("general status = %q, want active (must remain untouched)", got)
		}

		// 目标不限模型日：释放旧模型日预占后无新预占；重复调用幂等。
		targetD := &model.Resolved{ProviderModelID: 104, QuotaDay: -1}
		for i := 0; i < 2; i++ {
			status, err = st.reserveTargetModel(ctxbg, store, targetD, billing.Tokens{Output: 10}, now)
			if err != nil || status.Exceeded {
				t.Fatalf("reserve unlimited target #%d = (%+v, %v), want allowed", i, status, err)
			}
			if res := st.allReservations(); len(res) != 1 || res[0].ID != general.ID {
				t.Fatalf("reservations #%d = %+v, want only general", i, reservationIDs(res))
			}
		}

		st.refundUnsettled()
		if got := quotaReservationStatus(t, store, general.ID); got != model.QuotaReservationReleased {
			t.Fatalf("general status after refund = %q, want released", got)
		}
	})
}

// reservationIDs 提取预占句柄主键列表用于失败信息。
func reservationIDs(reservations []*quota.Reservation) []uint {
	ids := make([]uint, 0, len(reservations))
	for _, r := range reservations {
		if r != nil {
			ids = append(ids, r.ID)
		}
	}
	return ids
}
