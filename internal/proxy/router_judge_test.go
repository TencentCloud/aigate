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

// 本文件钉住「服务模型作判定模型」的运行时解析契约：
// 启用中的 down 行按其 routing_strategy 递归解析到匹配协议族的叶子 up 行，
// 停用行报既有 disabled 文案，环与深度守卫由现有解析链负责。

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
	"aigate/internal/proxy"
)

// createServiceModel 入库一个启用服务模型，指定策略与参数。
func createServiceModel(t *testing.T, store *model.Store, name, strategy, args string) *model.AIModel {
	t.Helper()
	svc := &model.AIModel{
		Name:                name,
		Enabled:             true,
		RoutingStrategy:     strategy,
		RoutingStrategyArgs: args,
	}
	if err := store.CreateServiceModel(ctx(), svc); err != nil {
		t.Fatalf("create service model %q: %v", name, err)
	}
	return svc
}

// setLLMJudge 把服务模型的 llm 策略判定模型指向指定 ID。
func setLLMJudge(t *testing.T, store *model.Store, serviceModelID, judgeID uint) {
	t.Helper()
	args := fmt.Sprintf(`{"llm_model_id":%d}`, judgeID)
	if _, err := store.UpdateServiceModel(ctx(), serviceModelID,
		map[string]any{"routing_strategy_args": args}); err != nil {
		t.Fatalf("set llm judge for service model %d: %v", serviceModelID, err)
	}
}

// TestRouteChatThroughDownServiceModel：llm 判定模型为简单策略服务模型时，解析到 chat 上游。
func TestRouteChatThroughDownServiceModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, routeChatJudgeBody))
	up := mustCreateProviderModel(t, e.store, newProviderModel("judge-chat", e.upstream.URL+"/v1"))
	down := createServiceModel(t, e.store, "judge-down", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, down.ID, up.ID, 0)

	content, err := e.handler.RouteChat(t.Context(), 0, down.ID, "sys", "user", time.Second)
	if err != nil {
		t.Fatalf("RouteChat through down service model error = %v", err)
	}
	if content != `{"choice":"candidate-a"}` {
		t.Fatalf("content = %q, want %q", content, `{"choice":"candidate-a"}`)
	}
	if got := e.rec.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
}

// TestDecideThroughDownServiceModel：decision 判定模型为简单策略服务模型时，解析到 decision 上游。
func TestDecideThroughDownServiceModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK,
		`{"model":"decider","answers":[{"type":"choice","name":"auto","choice":"x"}]}`))
	up := newProviderModel("up-decider", e.upstream.URL+"/v1")
	up.Protocols = []string{model.ModelTypeDecisions}
	up.BillingMode = model.BillingModeInputOnly
	mustCreateProviderModel(t, e.store, up)
	down := createServiceModel(t, e.store, "decide-down", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, down.ID, up.ID, 0)

	choice, err := e.handler.Decide(t.Context(), 0, down.ID, "state",
		[]proxy.DecisionOption{{Value: "x"}}, time.Second)
	if err != nil {
		t.Fatalf("Decide through down service model error = %v", err)
	}
	if choice != "x" {
		t.Fatalf("choice = %q, want x", choice)
	}
	if got := e.rec.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
}

// TestRouteChatRejectsDownServiceModelWithWrongProtocol：
// llm 判定服务模型只有 decision 上游时无可匹配候选，报错且不发上游请求。
func TestRouteChatRejectsDownServiceModelWithWrongProtocol(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	up := newProviderModel("judge-decisions", e.upstream.URL+"/v1")
	up.Protocols = []string{model.ModelTypeDecisions}
	mustCreateProviderModel(t, e.store, up)
	down := createServiceModel(t, e.store, "judge-wrong-protocol", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, down.ID, up.ID, 0)

	_, err := e.handler.RouteChat(t.Context(), 0, down.ID, "sys", "user", time.Second)
	if !errors.Is(err, model.ErrNoUsableTarget) {
		t.Fatalf("RouteChat(wrong-protocol down) error = %v, want ErrNoUsableTarget", err)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

// TestRouteChatRejectsDisabledDownServiceModel：停用的 down 判定模型报既有 disabled 文案。
func TestRouteChatRejectsDisabledDownServiceModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	up := mustCreateProviderModel(t, e.store, newProviderModel("judge-chat-disabled", e.upstream.URL+"/v1"))
	down := createServiceModel(t, e.store, "judge-down-disabled", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, down.ID, up.ID, 0)
	if _, err := e.store.UpdateServiceModel(ctx(), down.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable service model: %v", err)
	}

	_, err := e.handler.RouteChat(t.Context(), 0, down.ID, "sys", "user", time.Second)
	if err == nil || !strings.Contains(err.Error(), wantRouteChatDisabledMsg) {
		t.Fatalf("RouteChat(disabled down) error = %v, want %q", err, wantRouteChatDisabledMsg)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

// TestDecideRejectsDisabledDownServiceModel：停用的 down 判定模型报既有 disabled 文案。
func TestDecideRejectsDisabledDownServiceModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	up := newProviderModel("decider-disabled", e.upstream.URL+"/v1")
	up.Protocols = []string{model.ModelTypeDecisions}
	up.BillingMode = model.BillingModeInputOnly
	mustCreateProviderModel(t, e.store, up)
	down := createServiceModel(t, e.store, "decide-down-disabled", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, down.ID, up.ID, 0)
	if _, err := e.store.UpdateServiceModel(ctx(), down.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable service model: %v", err)
	}

	_, err := e.handler.Decide(t.Context(), 0, down.ID, "state",
		[]proxy.DecisionOption{{Value: "x"}}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "decision model is disabled") {
		t.Fatalf("Decide(disabled down) error = %v, want decision model is disabled", err)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

// TestRouteChatRejectsSelfJudge：服务模型用自身作判定模型时，resolveJudgeModel 的
// requestingModelID 入路径与 guard.path 分支返回环错误，而不是走到深度守卫。
func TestRouteChatRejectsSelfJudge(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, routeChatJudgeBody))
	upA := mustCreateProviderModel(t, e.store, newProviderModel("self-judge-a", e.upstream.URL+"/v1"))
	upB := mustCreateProviderModel(t, e.store, newProviderModel("self-judge-b", e.upstream.URL+"/v1"))
	svc := createServiceModel(t, e.store, "self-judge", "llm", "{}")
	mustAddTarget(t, e.store, svc.ID, upA.ID, 0)
	mustAddTarget(t, e.store, svc.ID, upB.ID, 1)
	setLLMJudge(t, e.store, svc.ID, svc.ID)

	_, err := e.handler.RouteChat(t.Context(), svc.ID, svc.ID, "sys", "user", time.Second)
	if !errors.Is(err, model.ErrRoutingLoop) {
		t.Fatalf("RouteChat(self judge) error = %v, want ErrRoutingLoop", err)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

// TestDecideRejectsSelfJudge：决策判定路径同样在 requestingModelID 入路径后拒绝自指。
func TestDecideRejectsSelfJudge(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	svc := createServiceModel(t, e.store, "self-judge-decision", "simple-shuffle", "{}")

	_, err := e.handler.Decide(t.Context(), svc.ID, svc.ID, "state",
		[]proxy.DecisionOption{{Value: "x"}}, time.Second)
	if !errors.Is(err, model.ErrRoutingLoop) {
		t.Fatalf("Decide(self judge) error = %v, want ErrRoutingLoop", err)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

// TestRouteChatRejectsMutualLLMJudgeCycle：策略为 llm 的服务模型互指为判定模型时，
// 嵌套解析经 decideRoute→Select→RouteChat 读到 ctx 中的守卫路径并终止（错误被策略
// 不变量兜底为首候选，因此用日志确认环守卫命中而不是无限递归）。
func TestRouteChatRejectsMutualLLMJudgeCycle(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, routeChatJudgeBody))
	upA := mustCreateProviderModel(t, e.store, newProviderModel("judge-cycle-a-up", e.upstream.URL+"/v1"))
	upB := mustCreateProviderModel(t, e.store, newProviderModel("judge-cycle-b-up", e.upstream.URL+"/v1"))
	svcA := createServiceModel(t, e.store, "mutual-s", "llm", "{}")
	svcB := createServiceModel(t, e.store, "mutual-t", "llm", "{}")
	for _, id := range []uint{svcA.ID, svcB.ID} {
		mustAddTarget(t, e.store, id, upA.ID, 0)
		mustAddTarget(t, e.store, id, upB.ID, 1)
	}
	setLLMJudge(t, e.store, svcA.ID, svcB.ID)
	setLLMJudge(t, e.store, svcB.ID, svcA.ID)

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if _, err := e.handler.RouteChat(t.Context(), 0, svcA.ID, "sys", "user", time.Second); err != nil {
		t.Fatalf("RouteChat(mutual judge cycle) error = %v, want fallback success", err)
	}
	if !strings.Contains(logs.String(), model.ErrRoutingLoop.Error()) {
		t.Fatalf("logs = %q, want loop guard error %q", logs.String(), model.ErrRoutingLoop.Error())
	}
}

// TestRouteChatJudgeDepthLimit：服务模型链式作判定模型超过 maxRoutingDepth 时，
// 嵌套解析深度守卫在叶子解析前生效（同样经策略兜底，以日志断言深度错误）。
func TestRouteChatJudgeDepthLimit(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, routeChatJudgeBody))
	upA := mustCreateProviderModel(t, e.store, newProviderModel("judge-depth-a", e.upstream.URL+"/v1"))
	upB := mustCreateProviderModel(t, e.store, newProviderModel("judge-depth-b", e.upstream.URL+"/v1"))
	models := make([]*model.AIModel, 0, 5)
	for i := 0; i < 5; i++ {
		models = append(models, createServiceModel(t, e.store, fmt.Sprintf("judge-depth-s%d", i), "llm", "{}"))
	}
	for i := 0; i < 4; i++ {
		mustAddTarget(t, e.store, models[i].ID, upA.ID, 0)
		mustAddTarget(t, e.store, models[i].ID, upB.ID, 1)
		setLLMJudge(t, e.store, models[i].ID, models[i+1].ID)
	}

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if _, err := e.handler.RouteChat(t.Context(), 0, models[0].ID, "sys", "user", time.Second); err != nil {
		t.Fatalf("RouteChat(judge depth chain) error = %v, want fallback success", err)
	}
	if !strings.Contains(logs.String(), model.ErrRoutingDepth.Error()) {
		t.Fatalf("logs = %q, want depth guard error %q", logs.String(), model.ErrRoutingDepth.Error())
	}
}

// TestRouteChatRejectsCandidateCycle：判定服务模型沿候选边回指自身时返回环错误
// （沿用既有 resolveCandidateOrder 守卫）。
func TestRouteChatRejectsCandidateCycle(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	downA := createServiceModel(t, e.store, "judge-cycle-a", "simple-shuffle", "{}")
	downB := createServiceModel(t, e.store, "judge-cycle-b", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, downA.ID, downB.ID, 0)
	mustAddTarget(t, e.store, downB.ID, downA.ID, 0)

	_, err := e.handler.RouteChat(t.Context(), 0, downA.ID, "sys", "user", time.Second)
	if !errors.Is(err, model.ErrRoutingLoop) {
		t.Fatalf("RouteChat(judge cycle) error = %v, want ErrRoutingLoop", err)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}

// TestRouteChatThroughNestedDownCandidate：判定模型是 down 服务模型，且它自己的策略
// 选中的候选仍是 down 服务模型，最终递归解析到 chat 叶子 up 行。
func TestRouteChatThroughNestedDownCandidate(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, routeChatJudgeBody))
	up := mustCreateProviderModel(t, e.store, newProviderModel("judge-nested-chat", e.upstream.URL+"/v1"))
	inner := createServiceModel(t, e.store, "judge-inner-down", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, inner.ID, up.ID, 0)
	outer := createServiceModel(t, e.store, "judge-outer-down", "simple-shuffle", "{}")
	mustAddTarget(t, e.store, outer.ID, inner.ID, 0)

	content, err := e.handler.RouteChat(t.Context(), 0, outer.ID, "sys", "user", time.Second)
	if err != nil {
		t.Fatalf("RouteChat through nested down candidates error = %v", err)
	}
	if content != `{"choice":"candidate-a"}` {
		t.Fatalf("content = %q, want %q", content, `{"choice":"candidate-a"}`)
	}
	if got := e.rec.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1", got)
	}
}

// TestNestedJudgeUnknownStrategyFallsBack：判定模型指向的 down 服务模型配置了未知内部策略时，
// 判定解析返回错误，外层 llm 策略按既有不变量回退首个候选。
func TestNestedJudgeUnknownStrategyFallsBack(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	cheap := mustCreateProviderModel(t, e.store, newProviderModel("unknown-judge-cheap", e.upstream.URL+"/v1"))
	chosen := mustCreateProviderModel(t, e.store, newProviderModel("unknown-judge-chosen", e.upstream.URL+"/v1"))
	judgeDown := createServiceModel(t, e.store, "judge-down-unknown-strategy", "no-such-strategy", "{}")
	mustAddTarget(t, e.store, judgeDown.ID, chosen.ID, 0)
	svc := createServiceModel(t, e.store, "svc-unknown-judge-strategy", "llm",
		fmt.Sprintf(`{"llm_model_id":%d}`, judgeDown.ID))
	mustAddTarget(t, e.store, svc.ID, cheap.ID, 0)
	mustAddTarget(t, e.store, svc.ID, chosen.ID, 1)
	key, _ := mustCreateKey(t, e.store, e.user.ID, 0)

	h := proxy.NewHandler(e.store, e.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(e.store))
	out, err := h.Preview(ctx(), svc.ID, key.ID, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "please refactor"}},
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if out.Cause != "first_candidate" {
		t.Fatalf("Cause = %q, want first_candidate", out.Cause)
	}
	if out.ProviderModelID != cheap.ID {
		t.Fatalf("ProviderModelID = %d, want %d (first candidate)", out.ProviderModelID, cheap.ID)
	}
}

// TestNestedSlowJudgeBoundedByTimeout：外层 llm 策略的 timeout_ms 覆盖 down 判定模型的
// 嵌套解析与其内部判定调用；内部判定很慢时，外层在期限内失败并回退首个候选。
func TestNestedSlowJudgeBoundedByTimeout(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, llmJudgeReply))
	slowSrv, slowRec := startUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl","object":"chat.completion","model":"slow-judge",` +
			`"choices":[{"index":0,"message":{"role":"assistant","content":"{\"choice\":\"judge-b\"}"},` +
			`"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	})
	slowJudge := mustCreateProviderModel(t, e.store, newProviderModel("slow-judge", slowSrv.URL+"/v1"))
	judgeA := mustCreateProviderModel(t, e.store, newProviderModel("judge-a", e.upstream.URL+"/v1"))
	judgeB := mustCreateProviderModel(t, e.store, newProviderModel("judge-b", e.upstream.URL+"/v1"))
	judgeDown := createServiceModel(t, e.store, "judge-down-slow", "llm",
		fmt.Sprintf(`{"llm_model_id":%d,"timeout_ms":5000}`, slowJudge.ID))
	mustAddTarget(t, e.store, judgeDown.ID, judgeA.ID, 0)
	mustAddTarget(t, e.store, judgeDown.ID, judgeB.ID, 1)
	cheap := mustCreateProviderModel(t, e.store, newProviderModel("slow-judge-cheap", e.upstream.URL+"/v1"))
	chosen := mustCreateProviderModel(t, e.store, newProviderModel("chosen-model", e.upstream.URL+"/v1"))
	svc := createServiceModel(t, e.store, "svc-slow-judge", "llm",
		fmt.Sprintf(`{"llm_model_id":%d,"timeout_ms":50}`, judgeDown.ID))
	mustAddTarget(t, e.store, svc.ID, cheap.ID, 0)
	mustAddTarget(t, e.store, svc.ID, chosen.ID, 1)
	key, _ := mustCreateKey(t, e.store, e.user.ID, 0)

	h := proxy.NewHandler(e.store, e.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(e.store))
	start := time.Now()
	out, err := h.Preview(ctx(), svc.ID, key.ID, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "please refactor"}},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if out.Cause != "first_candidate" {
		t.Fatalf("Cause = %q, want first_candidate (timeout fallback)", out.Cause)
	}
	if out.ProviderModelID != cheap.ID {
		t.Fatalf("ProviderModelID = %d, want %d (first candidate)", out.ProviderModelID, cheap.ID)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("Preview elapsed = %v, want bounded by outer timeout_ms (50ms)", elapsed)
	}
	if got := slowRec.Calls(); got != 1 {
		t.Fatalf("slow nested judge calls = %d, want 1", got)
	}
}

// TestDisabledUpJudgeKeepsProtocolErrorPrecedence：停用的 up 判定模型仍先报协议族错误，
// 保持改造前的错误优先级；停用的 down 模型则报 disabled（覆盖见各 RejectsDisabledDown 用例）。
func TestDisabledUpJudgeKeepsProtocolErrorPrecedence(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))

	decisionUp := newProviderModel("disabled-decision-up", e.upstream.URL+"/v1")
	decisionUp.Protocols = []string{model.ModelTypeDecisions}
	decisionUp.Enabled = false
	decisionUp = mustCreateProviderModel(t, e.store, decisionUp)
	if _, err := e.handler.RouteChat(t.Context(), 0, decisionUp.ID, "sys", "user", time.Second); err == nil ||
		!strings.Contains(err.Error(), wantRouteChatProtocolMsg) {
		t.Fatalf("RouteChat(disabled non-chat up) error = %v, want %q", err, wantRouteChatProtocolMsg)
	}

	chatUp := newProviderModel("disabled-chat-up", e.upstream.URL+"/v1")
	chatUp.Enabled = false
	chatUp = mustCreateProviderModel(t, e.store, chatUp)
	if _, err := e.handler.Decide(t.Context(), 0, chatUp.ID, "state",
		[]proxy.DecisionOption{{Value: "x"}}, time.Second); err == nil ||
		!strings.Contains(err.Error(), wantDecideProtocolMsg) {
		t.Fatalf("Decide(disabled non-decision up) error = %v, want %q", err, wantDecideProtocolMsg)
	}
}
