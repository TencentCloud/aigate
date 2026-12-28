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

// 本文件是 llm 策略（大模型路由）的黑盒用例：
// 数据面 /v1/chat/completions 与 /v1/responses 按 chat 判定模型返回的候选键转发，
// 判定模型失败时按不变量回退首个候选；管理面预览（Preview）通过 strategyDeps 自动拿到
// Chat 能力与 LatestAsk，并同样在判定失败时回退首个候选。

import (
	"fmt"
	"net/http"
	"testing"

	"aigate/internal/billing"
	"aigate/internal/model"
	"aigate/internal/proxy"
)

// llmJudgeReply 是判定 chat 模型返回固定选择 chosen-model 的响应体。
const llmJudgeReply = `{"id":"chatcmpl","object":"chat.completion","model":"judge-model",` +
	`"choices":[{"index":0,"message":{"role":"assistant","content":"{\"choice\":\"chosen-model\"}"},` +
	`"finish_reason":"stop"}],` +
	`"usage":{"prompt_tokens":9,"completion_tokens":2,"total_tokens":11}}`

// mustCreateLLMService 入库一个启用下游名，策略为 llm，配置只给 llm_model_id。
func mustCreateLLMService(t *testing.T, e *env, name string, judgeID uint) *model.AIModel {
	t.Helper()
	svc := &model.AIModel{
		Name:                name,
		Enabled:             true,
		RoutingStrategy:     "llm",
		RoutingStrategyArgs: fmt.Sprintf(`{"llm_model_id":%d}`, judgeID),
	}
	if err := e.store.CreateServiceModel(ctx(), svc); err != nil {
		t.Fatalf("create llm service model %q: %v", name, err)
	}
	return svc
}

// llmFixtures 是一套「判定模型 + 两候选（cheap priority 0 / chosen priority 1）+ 绑定密钥」夹具。
type llmFixtures struct {
	env      *env
	svc      *model.AIModel
	key      *model.APIKey
	token    string
	judgeRec *upstreamRequest
	cheap    *model.AIModel
	chosen   *model.AIModel
}

// newLLMFixtures 新建夹具；judgeRespond 为 nil 时判定上游返回固定选择 chosen-model 的合法响应。
func newLLMFixtures(t *testing.T, judgeRespond func(http.ResponseWriter, *http.Request)) *llmFixtures {
	t.Helper()
	if judgeRespond == nil {
		judgeRespond = respondConstantJSON(http.StatusOK, llmJudgeReply)
	}
	// 转发上游每次返回的 model 字段与判定模型选择一致：okChatBody 的 choices[0].message.content 与
	// 判定回复体无关；这里只复用 newEnv 的网关装配，不关心响应体细节。
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	judgeSrv, judgeRec := startUpstream(t, judgeRespond)
	judge := mustCreateProviderModel(t, e.store, newProviderModel("judge-model", judgeSrv.URL+"/v1"))
	cheap := mustCreateProviderModel(t, e.store, newProviderModel("cheap-model", e.upstream.URL+"/v1"))
	chosen := mustCreateProviderModel(t, e.store, newProviderModel("chosen-model", e.upstream.URL+"/v1"))
	svc := mustCreateLLMService(t, e, "svc", judge.ID)
	mustAddTarget(t, e.store, svc.ID, cheap.ID, 0)
	mustAddTarget(t, e.store, svc.ID, chosen.ID, 1)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)
	return &llmFixtures{env: e, svc: svc, key: key, token: token, judgeRec: judgeRec, cheap: cheap, chosen: chosen}
}

// TestLLMStrategyRoutesByChatChoice：chat 入口经 llm 策略按判定模型返回的候选键转发。
func TestLLMStrategyRoutesByChatChoice(t *testing.T) {
	f := newLLMFixtures(t, nil)

	resp := f.env.postChat(t, f.token,
		`{"model":"svc","messages":[{"role":"user","content":"please refactor this"}]}`, nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if got := f.judgeRec.Calls(); got != 1 {
		t.Fatalf("judge calls = %d, want 1", got)
	}
	if got := f.env.rec.Body()["model"]; got != "chosen-model" {
		t.Fatalf("upstream model = %v, want chosen-model", got)
	}
	if routed := resp.Header.Get("X-AIGate-Routed-Model"); routed != "chosen-model" {
		t.Fatalf("routed header = %q, want chosen-model", routed)
	}
}

// TestLLMStrategyRoutesResponsesInput：/v1/responses 入口（input 字符串与 item 数组）经 llm 策略转发。
func TestLLMStrategyRoutesResponsesInput(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"string input", `{"model":"svc","input":"please refactor this","store":false}`},
		{"item array input", `{"model":"svc","store":false,"input":[` +
			`{"type":"function_call_output","call_id":"c","output":"x"},` +
			`{"role":"user","content":"please refactor this"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLLMFixtures(t, nil)
			resp := postJSON(t, f.env, "/v1/responses", f.token, tc.body)
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)
			if got := f.judgeRec.Calls(); got < 1 {
				t.Fatalf("judge calls = %d, want >= 1", got)
			}
			if routed := resp.Header.Get("X-AIGate-Routed-Model"); routed != "chosen-model" {
				t.Fatalf("routed header = %q, want chosen-model", routed)
			}
		})
	}
}

// TestPreviewLLMStrategyRoutesByChatChoice：管理面预览走 strategyDeps() 自动拿到 Chat 与 LatestAsk。
func TestPreviewLLMStrategyRoutesByChatChoice(t *testing.T) {
	f := newLLMFixtures(t, nil)
	h := proxy.NewHandler(f.env.store, f.env.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(f.env.store))
	out, err := h.Preview(ctx(), f.svc.ID, f.key.ID, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "please refactor"}},
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if out.Cause != "llm_route" {
		t.Fatalf("Cause = %q, want llm_route", out.Cause)
	}
	if out.ProviderModelID != f.chosen.ID {
		t.Fatalf("ProviderModelID = %d, want %d (chosen)", out.ProviderModelID, f.chosen.ID)
	}
	if got := f.judgeRec.Calls(); got != 1 {
		t.Fatalf("judge calls = %d, want 1", got)
	}
}

// TestPreviewLLMStrategyFallsBackOnJudgeFailure：判定模型 500 时预览无 error 且回退首个候选。
func TestPreviewLLMStrategyFallsBackOnJudgeFailure(t *testing.T) {
	f := newLLMFixtures(t, respondConstantJSON(http.StatusInternalServerError, `{"error":{"message":"boom"}}`))
	h := proxy.NewHandler(f.env.store, f.env.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(f.env.store))
	out, err := h.Preview(ctx(), f.svc.ID, f.key.ID, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "please refactor"}},
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if out.Cause != "first_candidate" {
		t.Fatalf("Cause = %q, want first_candidate", out.Cause)
	}
	if out.ProviderModelID != f.cheap.ID {
		t.Fatalf("ProviderModelID = %d, want %d (cheap)", out.ProviderModelID, f.cheap.ID)
	}
	if got := f.judgeRec.Calls(); got != 1 {
		t.Fatalf("judge calls = %d, want 1", got)
	}
}
