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

// 本文件钉住非流式记账与响应顺序：记账成功前不得写出成功响应；
// 记账失败统一 503 且不泄漏上游响应体；内部路由判定调用的记账失败让整个请求失败。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/proxy"
	"aigate/internal/quota"
)

// fakeUsageRecorder 是可配置的 UsageRecorder 桩：记录调用参数并返回预设错误。
type fakeUsageRecorder struct {
	mu          sync.Mutex
	err         error
	failFirst   bool
	calls       int
	entries     []model.LLMUsageLog
	reservation []int
}

func (f *fakeUsageRecorder) Record(
	_ context.Context,
	entry *model.LLMUsageLog,
	reservations []*quota.Reservation,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if entry != nil {
		f.entries = append(f.entries, *entry)
	}
	f.reservation = append(f.reservation, len(reservations))
	if f.failFirst && f.calls == 1 {
		return errors.New("ledger unavailable")
	}
	return f.err
}

func (f *fakeUsageRecorder) snapshot() (int, []model.LLMUsageLog) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]model.LLMUsageLog(nil), f.entries...)
}

// TestChatNonStreamingAccountingBeforeResponse 覆盖 chat 非流式：
// 记账失败 → 503 + 统一错误文案且无上游响应体；成功 → 返回上游 JSON 且记账已完成。
func TestChatNonStreamingAccountingBeforeResponse(t *testing.T) {
	run := func(t *testing.T, recErr error) (*http.Response, string, *fakeUsageRecorder) {
		t.Helper()
		rec := &fakeUsageRecorder{err: recErr}
		e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
		return resp, readBody(t, resp), rec
	}

	t.Run("failure", func(t *testing.T) {
		resp, body, rec := run(t, errors.New("ledger unavailable"))
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "Quota check temporarily unavailable") {
			t.Fatalf("body = %q, want quota unavailable message", body)
		}
		if strings.Contains(body, "chatcmpl-1") || strings.Contains(body, `"choices"`) {
			t.Fatalf("upstream response body leaked on accounting failure: %s", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 {
			t.Fatalf("Record calls = %d, want 1", calls)
		}
		if len(entries) != 1 || entries[0].StatusCode != http.StatusOK {
			t.Fatalf("recorded entries = %+v, want one entry with status 200", entries)
		}
	})

	t.Run("success", func(t *testing.T) {
		resp, body, rec := run(t, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "chatcmpl-1") || !strings.Contains(body, `"content":"hi"`) {
			t.Fatalf("body = %q, want upstream JSON", body)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 {
			t.Fatalf("Record calls/entries = %d/%d, want 1/1", calls, len(entries))
		}
		entry := entries[0]
		if entry.PromptTokens != 3 || entry.CompletionTokens != 2 || entry.TotalTokens != 5 {
			t.Fatalf("recorded usage = %+v, want 3/2/5", entry)
		}
		if entry.Endpoint != "/v1/chat/completions" || entry.ServiceModelName != "mock-a" {
			t.Fatalf("entry endpoint/model = %q/%q, want /v1/chat/completions & mock-a",
				entry.Endpoint, entry.ServiceModelName)
		}
		if entry.CreatedAt.IsZero() {
			t.Fatal("entry.CreatedAt must be set from request start")
		}
		if _, offset := entry.CreatedAt.Zone(); offset != 0 {
			t.Fatalf("entry.CreatedAt = %s, want UTC", entry.CreatedAt)
		}
	})
}

// TestDecisionNonStreamingAccountingBeforeResponse 覆盖决策入口非流式：
// 记账失败 → 503 + 错误文案且不泄漏决策上游响应体；成功 → 正常回包且记账已完成。
func TestDecisionNonStreamingAccountingBeforeResponse(t *testing.T) {
	newDecisionEnvWithRecorder := func(t *testing.T, rec proxy.UsageRecorder) (*env, string) {
		t.Helper()
		e := newEnvWithUsageRecorder(t,
			respondConstantJSON(http.StatusOK, decisionSystemOneReply), rec)
		m := newProviderModel("up-decision", e.upstream.URL+"/v1")
		m.Protocols = []string{model.ModelTypeSystemOne}
		m.BillingMode = model.BillingModeInputOnly
		mustCreateProviderModel(t, e.store, m)
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		return e, token
	}

	t.Run("failure", func(t *testing.T) {
		rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
		e, token := newDecisionEnvWithRecorder(t, rec)
		resp := e.postDecision(t, "/v1/systemone", token, decisionSystemOneRequestBody)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "Quota check temporarily unavailable") {
			t.Fatalf("body = %q, want quota unavailable message", body)
		}
		if strings.Contains(body, "noul") {
			t.Fatalf("decision upstream body leaked on accounting failure: %s", body)
		}
		if got := e.rec.Calls(); got != 1 {
			t.Fatalf("upstream calls = %d, want 1 (decision request was made)", got)
		}
		calls, entries := rec.snapshot()
		if calls != 1 || len(entries) != 1 || entries[0].StatusCode != http.StatusOK {
			t.Fatalf("recorded calls/entries = %d/%+v, want one 200 entry", calls, entries)
		}
	})

	t.Run("success", func(t *testing.T) {
		rec := &fakeUsageRecorder{}
		e, token := newDecisionEnvWithRecorder(t, rec)
		resp := e.postDecision(t, "/v1/systemone", token, decisionSystemOneRequestBody)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "noul") {
			t.Fatalf("body = %q, want decision upstream reply", body)
		}
		if calls, _ := rec.snapshot(); calls != 1 {
			t.Fatalf("Record calls = %d, want 1", calls)
		}
	})
}

// TestInternalRoutingAccountingFailurePropagates 覆盖内部路由判定调用的同步记账失败：
// 判定调用记账失败不能让请求继续转发或返回成功，必须以 503 失败且不泄漏上游响应。
func TestInternalRoutingAccountingFailurePropagates(t *testing.T) {
	rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
	e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
	decSrv, decRec := startUpstream(t, respondConstantJSON(http.StatusOK,
		`{"model":"decider","answers":[{"type":"choice","name":"auto","choice":"complex"}]}`))
	a := &autoEnv{env: e, decision: decSrv, decRec: decRec}

	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	strong := a.mustCreateChatModel(t, "chosen-model")
	svc := a.mustCreateService(t, "svc", decider.ID)
	a.addTieredTarget(t, svc, cheap.ID, 0, "simple")
	a.addTieredTarget(t, svc, strong.ID, 1, "complex")
	_, token := a.bindKey(t, svc.ID)

	resp := a.postChat(t, token, strings.Replace(multiTurnBody, "%s", "svc", 1), nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
	}
	if !strings.Contains(body, "Quota check temporarily unavailable") {
		t.Fatalf("body = %q, want quota unavailable message", body)
	}
	if strings.Contains(body, `"choices"`) || strings.Contains(body, "chatcmpl-1") {
		t.Fatalf("success response leaked after routing accounting failure: %s", body)
	}
	if got := decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1", got)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("forward upstream calls = %d, want 0 (must fail before forwarding)", got)
	}
	calls, entries := rec.snapshot()
	if calls != 1 || len(entries) != 1 {
		t.Fatalf("Record calls/entries = %d/%d, want 1/1", calls, len(entries))
	}
	if entries[0].CountsTowardQuota() {
		t.Fatal("routing decision call must not count toward quota")
	}
	if entries[0].ProviderModelID != decider.ID || entries[0].ServiceModelID != svc.ID {
		t.Fatalf("routing entry attribution = provider %d/service %d, want %d/%d",
			entries[0].ProviderModelID, entries[0].ServiceModelID, decider.ID, svc.ID)
	}
	if entries[0].CreatedAt.IsZero() {
		t.Fatal("routing entry.CreatedAt must be set from request start")
	}
	if _, offset := entries[0].CreatedAt.Zone(); offset != 0 {
		t.Fatalf("routing entry.CreatedAt = %s, want UTC", entries[0].CreatedAt)
	}
}

// TestMessagesNonStreamingAccountingBeforeResponse 覆盖 Anthropic 入口非流式：
// 记账失败 → 503（Anthropic 错误信封）且不泄漏上游响应体；成功 → 返回转换后的消息。
func TestMessagesNonStreamingAccountingBeforeResponse(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
		e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		resp := e.postMessagesAPIKey(t, token, anthropicReq("mock-a", 64))
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "Quota check temporarily unavailable") {
			t.Fatalf("body = %q, want quota unavailable message", body)
		}
		if strings.Contains(body, "chatcmpl-1") || strings.Contains(body, `"choices"`) {
			t.Fatalf("upstream body leaked on accounting failure: %s", body)
		}
	})

	t.Run("success", func(t *testing.T) {
		rec := &fakeUsageRecorder{}
		e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		resp := e.postMessagesAPIKey(t, token, anthropicReq("mock-a", 64))
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, `"type":"message"`) || !strings.Contains(body, `"content"`) {
			t.Fatalf("body = %q, want Anthropic message envelope", body)
		}
		if calls, _ := rec.snapshot(); calls != 1 {
			t.Fatalf("Record calls = %d, want 1", calls)
		}
	})
}

// TestResponsesNonStreamingAccountingBeforeResponse 覆盖 Responses 入口非流式（chat 转换路线）：
// 记账失败 → 503 且不泄漏上游响应体；成功 → 返回 Responses JSON。
func TestResponsesNonStreamingAccountingBeforeResponse(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
		e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, "Quota check temporarily unavailable") {
			t.Fatalf("body = %q, want quota unavailable message", body)
		}
		if strings.Contains(body, "chatcmpl-1") || strings.Contains(body, `"choices"`) {
			t.Fatalf("upstream body leaked on accounting failure: %s", body)
		}
	})

	t.Run("success", func(t *testing.T) {
		rec := &fakeUsageRecorder{}
		e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%s)", resp.StatusCode, body)
		}
		if !strings.Contains(body, `"object":"response"`) {
			t.Fatalf("body = %q, want Responses object", body)
		}
		if calls, _ := rec.snapshot(); calls != 1 {
			t.Fatalf("Record calls = %d, want 1", calls)
		}
	})
}

// TestFallbackChainRoutingAccountingFailurePropagates 覆盖 fallback 链解析中的 down 候选递归路由：
// down 候选走 decision 策略时真实调用判定模型并同步记账；该次 Record 失败必须让整个请求 503
// 且在转发主候选之前中止（即使后续主请求记账本会成功，也不能继续返回 200）。
func TestFallbackChainRoutingAccountingFailurePropagates(t *testing.T) {
	rec := &fakeUsageRecorder{failFirst: true}
	e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
	decSrv, decRec := startUpstream(t, respondConstantJSON(http.StatusOK,
		`{"model":"decider","answers":[{"type":"choice","name":"auto","choice":"complex"}]}`))
	a := &autoEnv{env: e, decision: decSrv, decRec: decRec}

	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	strong := a.mustCreateChatModel(t, "chosen-model")
	// down 候选：走 decision 策略，判定调用会同步记账。
	down := a.mustCreateService(t, "down-svc", decider.ID)
	a.addTieredTarget(t, down, cheap.ID, 0, "simple")
	a.addTieredTarget(t, down, strong.ID, 1, "complex")

	// 主候选开启 fallback；keyword 规则确定性选中主候选，使 down 候选只在 fallback 链解析时被路由。
	primaryModel := mustCreateProviderModel(t, e.store, withCompat(
		newProviderModel("primary-model", e.upstream.URL+"/v1"),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	mainSvc := &model.AIModel{
		Name:                "main-svc",
		Enabled:             true,
		RoutingStrategy:     "keyword",
		RoutingStrategyArgs: fmt.Sprintf(`{"rules":[{"keywords":["deploy"],"provider_model_id":%d}]}`, primaryModel.ID),
	}
	if err := e.store.CreateServiceModel(ctx(), mainSvc); err != nil {
		t.Fatalf("create main service model: %v", err)
	}
	mustAddTarget(t, e.store, mainSvc.ID, primaryModel.ID, 0)
	mustAddTarget(t, e.store, mainSvc.ID, down.ID, 1)
	_, token := a.bindKey(t, mainSvc.ID)

	resp := e.postChat(t, token,
		`{"model":"main-svc","messages":[{"role":"user","content":"deploy this service"}]}`, nil)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, body)
	}
	if !strings.Contains(body, "Quota check temporarily unavailable") {
		t.Fatalf("body = %q, want quota unavailable message", body)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("primary upstream calls = %d, want 0 (must abort before forwarding)", got)
	}
	if got := decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1", got)
	}
	calls, entries := rec.snapshot()
	if calls != 1 {
		t.Fatalf("Record calls = %d, want 1 (only the routing decision; main request must not be billed)", calls)
	}
	if len(entries) != 1 || entries[0].CountsTowardQuota() {
		t.Fatalf("recorded entries = %+v, want one non-quota routing entry", entries)
	}
}

// TestRouterPreviewAccountingFailureReturnsError 覆盖路由预览：判定模型调用记账失败时
// Preview 必须返回错误，不能吞掉错误后返回兜底候选的成功预览结果。
func TestRouterPreviewAccountingFailureReturnsError(t *testing.T) {
	rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
	e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
	decSrv, decRec := startUpstream(t, respondConstantJSON(http.StatusOK,
		`{"model":"decider","answers":[{"type":"choice","name":"auto","choice":"complex"}]}`))
	a := &autoEnv{env: e, decision: decSrv, decRec: decRec}

	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	strong := a.mustCreateChatModel(t, "chosen-model")
	svc := a.mustCreateService(t, "preview-svc", decider.ID)
	a.addTieredTarget(t, svc, cheap.ID, 0, "simple")
	a.addTieredTarget(t, svc, strong.ID, 1, "complex")
	key, _ := a.bindKey(t, svc.ID)

	result, err := e.handler.Preview(ctx(), svc.ID, key.ID, map[string]any{
		"model":    "preview-svc",
		"messages": []any{map[string]any{"role": "user", "content": "analyze this"}},
	})
	if err == nil {
		t.Fatalf("Preview = %+v, want error when accounting the decision call fails", result)
	}
	if got := decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1", got)
	}
	if result.ProviderModelID != 0 || result.ModelID != "" || result.Cause != "" {
		t.Fatalf("Preview result = %+v, want zero result on error", result)
	}
}

// TestAccountingOrderEntryCreatedAtFromStart 检查非流式请求的 CreatedAt 接近请求开始时刻
// （而不是记账时刻），避免长请求把用量挂到错误时间。
func TestAccountingOrderEntryCreatedAtFromStart(t *testing.T) {
	rec := &fakeUsageRecorder{}
	e := newEnvWithUsageRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond)
		respondConstantJSON(http.StatusOK, okChatBody)(w, r)
	}, rec)
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	before := time.Now().UTC()
	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	after := time.Now().UTC()

	_, entries := rec.snapshot()
	if len(entries) != 1 {
		t.Fatalf("recorded entries = %d, want 1", len(entries))
	}
	created := entries[0].CreatedAt
	if created.Before(before.Add(-time.Second)) || created.After(after) {
		t.Fatalf("CreatedAt = %s, want within [%s, %s]", created, before, after)
	}
	// 上游人为延迟 30ms：CreatedAt 必须明显早于响应返回与记账结束时刻。
	if created.After(after.Add(-20 * time.Millisecond)) {
		t.Fatalf("CreatedAt = %s must reflect request start, not completion time (%s)", created, after)
	}
}
