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

// 本文件是 /v1/responses 入口经 decision 策略路由的黑盒用例：
// 原生的 input 形态必须被识别为人类输入，从而真正向决策模型发问并按选择转发。

import (
	"net/http"
	"testing"
)

// TestResponsesIngressRoutesThroughDecisionModel：Responses 请求（input 字符串）经
// decision 策略会调用一次决策模型，并按决策模型的选择转发给对应上游。
func TestResponsesIngressRoutesThroughDecisionModel(t *testing.T) {
	a := newAutoEnv(t, nil)
	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	chosen := a.mustCreateChatModel(t, "chosen-model")
	svc := a.mustCreateService(t, "svc", decider.ID)
	a.addTieredTarget(t, svc, cheap.ID, 0, "simple")
	a.addTieredTarget(t, svc, chosen.ID, 1, "complex")
	_, token := a.bindKey(t, svc.ID)

	resp := postJSON(t, a.env, "/v1/responses", token,
		`{"model":"svc","input":"analyze this distributed system","store":false}`)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if got := a.decRec.Calls(); got != 1 {
		t.Fatalf("decision calls = %d, want 1", got)
	}
	if got := a.rec.Body()["model"]; got != "chosen-model" {
		t.Fatalf("upstream model = %v, want chosen-model", got)
	}
	if routed := resp.Header.Get("X-AIGate-Routed-Model"); routed != "chosen-model" {
		t.Fatalf("routed header = %q, want chosen-model", routed)
	}
}
