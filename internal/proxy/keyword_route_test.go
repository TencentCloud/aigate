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

// 本文件是 keyword 策略（关键字路由）的黑盒用例：
// 数据面 /v1/chat/completions 与 /v1/responses 按最新人类消息的关键字命中规则转发，
// 未命中回退候选序首个候选（按 priority 排序）。

import (
	"fmt"
	"net/http"
	"testing"

	"aigate/internal/model"
)

// mustCreateKeywordService 入库一个启用下游名，策略为 keyword，配置为 args。
func mustCreateKeywordService(t *testing.T, e *env, name, args string) *model.AIModel {
	t.Helper()
	svc := &model.AIModel{
		Name:                name,
		Enabled:             true,
		RoutingStrategy:     "keyword",
		RoutingStrategyArgs: args,
	}
	if err := e.store.CreateServiceModel(ctx(), svc); err != nil {
		t.Fatalf("create keyword service model %q: %v", name, err)
	}
	return svc
}

// keywordFixtures 是一套「两候选（cheap priority 0 / strong priority 1）+ keyword 规则（refund → strong）+ 绑定密钥」夹具。
type keywordFixtures struct {
	env    *env
	svc    *model.AIModel
	key    *model.APIKey
	token  string
	cheap  *model.AIModel
	strong *model.AIModel
}

// newKeywordFixtures 新建夹具。
func newKeywordFixtures(t *testing.T) *keywordFixtures {
	t.Helper()
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	cheap := mustCreateProviderModel(t, e.store, newProviderModel("cheap", e.upstream.URL+"/v1"))
	strong := mustCreateProviderModel(t, e.store, newProviderModel("strong", e.upstream.URL+"/v1"))
	args := fmt.Sprintf(`{"rules":[{"keywords":["refund"],"provider_model_id":%d}]}`, strong.ID)
	svc := mustCreateKeywordService(t, e, "svc", args)
	mustAddTarget(t, e.store, svc.ID, cheap.ID, 0)
	mustAddTarget(t, e.store, svc.ID, strong.ID, 1)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)
	return &keywordFixtures{env: e, svc: svc, key: key, token: token, cheap: cheap, strong: strong}
}

// TestKeywordStrategyRoutesByKeyword：chat 入口命中规则时转发到规则目标，未命中时回退首个候选。
func TestKeywordStrategyRoutesByKeyword(t *testing.T) {
	f := newKeywordFixtures(t)

	resp := f.env.postChat(t, f.token,
		`{"model":"svc","messages":[{"role":"user","content":"please refund my order"}]}`, nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if got := f.env.rec.Body()["model"]; got != "strong" {
		t.Fatalf("upstream model (match) = %v, want strong", got)
	}

	resp = f.env.postChat(t, f.token,
		`{"model":"svc","messages":[{"role":"user","content":"tell me a joke"}]}`, nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if got := f.env.rec.Body()["model"]; got != "cheap" {
		t.Fatalf("upstream model (no match) = %v, want cheap", got)
	}
}

// TestKeywordStrategyRoutesResponsesInput：/v1/responses 入口（input 字符串与 item 数组）经 keyword 策略转发到规则目标。
func TestKeywordStrategyRoutesResponsesInput(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"string input", `{"model":"svc","input":"please refund my order","store":false}`},
		{"item array input", `{"model":"svc","store":false,"input":[` +
			`{"type":"function_call_output","call_id":"c","output":"x"},` +
			`{"role":"user","content":"please refund my order"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeywordFixtures(t)
			resp := postJSON(t, f.env, "/v1/responses", f.token, tc.body)
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)
			if routed := resp.Header.Get("X-AIGate-Routed-Model"); routed != "strong" {
				t.Fatalf("routed header = %q, want strong", routed)
			}
		})
	}
}
