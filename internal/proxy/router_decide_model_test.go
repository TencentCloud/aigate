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

// 本文件钉住路由决策模型（decision_model_id）的运行时协议校验：
// decision_model_id 指向 ai_model 行：up 行须启用且 protocol_type 是决策协议，down 行按策略递归解析；
// 无法解析到决策协议模型时必须返回明确的协议错误，而不是把上游错误文案漏出来。

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/proxy"
)

// wantDecideProtocolMsg 是设计评审口径规定的 400 文案。
const wantDecideProtocolMsg = "decision model is not a decision-protocol model"

func assertDecideRejectsNonDecision(t *testing.T, handler *proxy.Handler, modelID uint) {
	t.Helper()
	_, err := handler.Decide(t.Context(), 0, modelID, "state",
		[]proxy.DecisionOption{{Value: "x", Description: "choice x"}}, time.Second)
	if err == nil || !strings.Contains(err.Error(), wantDecideProtocolMsg) {
		t.Fatalf("Decide(decision_model_id=%d) error = %v, want %q", modelID, err, wantDecideProtocolMsg)
	}
}

// TestDecideRejectsChatProtocolModel：chat 协议（up 行）不能当决策模型。
func TestDecideRejectsChatProtocolModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))

	// newProviderModel 默认 protocol_type=openai-completions（chat 协议）。
	pm := mustCreateProviderModel(t, e.store, newProviderModel("up-chat", e.upstream.URL+"/v1"))
	assertDecideRejectsNonDecision(t, e.handler, pm.ID)
}

// TestDecideDownstreamWithoutTargets：down 行按策略递归解析，没有可用候选时报错而不是协议错误。
func TestDecideDownstreamWithoutTargets(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))

	down := mustCreateServiceModel(t, e.store, "down-decide-candidate")
	_, err := e.handler.Decide(t.Context(), 0, down.ID, "state",
		[]proxy.DecisionOption{{Value: "x", Description: "choice x"}}, time.Second)
	if !errors.Is(err, model.ErrNoUsableTarget) {
		t.Fatalf("Decide(downstream model without targets) error = %v, want ErrNoUsableTarget", err)
	}
}

// TestDecideAcceptsDecisionProtocolModel：决策协议 up 行可以正常调用（正向对照）。
func TestDecideAcceptsDecisionProtocolModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK,
		`{"model":"decider","answers":[{"type":"choice","name":"auto","choice":"x"}]}`))
	m := newProviderModel("up-decider", e.upstream.URL+"/v1")
	m.Protocols = []string{model.ModelTypeDecisions}
	m.BillingMode = model.BillingModeInputOnly
	pm := mustCreateProviderModel(t, e.store, m)

	choice, err := e.handler.Decide(t.Context(), 0, pm.ID, "state",
		[]proxy.DecisionOption{{Value: "x", Description: "choice x"}}, time.Second)
	if err != nil {
		t.Fatalf("Decide(decision protocol model) error = %v", err)
	}
	if choice != "x" {
		t.Fatalf("choice = %q, want x", choice)
	}
}

// TestDecideUnknownModel：不存在的模型 ID 返回 NotFound，而不是协议错误。
func TestDecideUnknownModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))

	_, err := e.handler.Decide(t.Context(), 0, 999999, "state",
		[]proxy.DecisionOption{{Value: "x", Description: "choice x"}}, time.Second)
	if err == nil {
		t.Fatal("Decide(missing) 应返回错误")
	}
	if !model.IsNotFound(err) {
		t.Fatalf("Decide(missing) error = %v, want a not-found error", err)
	}
	if strings.Contains(err.Error(), wantDecideProtocolMsg) {
		t.Fatalf("Decide(missing) error = %v, must not be the protocol-mismatch message", err)
	}
}

// TestDecideRejectsDisabledModel：停用的决策协议 up 行不能当决策模型调用。
func TestDecideRejectsDisabledModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))

	m := newProviderModel("up-decider-disabled", e.upstream.URL+"/v1")
	m.Protocols = []string{model.ModelTypeDecisions}
	m.BillingMode = model.BillingModeInputOnly
	m.Enabled = false
	pm := mustCreateProviderModel(t, e.store, m)

	_, err := e.handler.Decide(t.Context(), 0, pm.ID, "state",
		[]proxy.DecisionOption{{Value: "x", Description: "choice x"}}, time.Second)
	if err == nil {
		t.Fatal("Decide(disabled model) 应返回错误")
	}
	if !strings.Contains(err.Error(), "decision model is disabled") {
		t.Fatalf("Decide(disabled model) error = %v, want a disabled-model message", err)
	}
	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("upstream calls = %d, want 0", got)
	}
}
