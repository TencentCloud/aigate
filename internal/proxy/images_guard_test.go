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

// 本文件钉住协议族守卫全集：chat / messages / responses / decisions 四个入口
// 拿到生图模型（openai-images）都必须 400 且零上游请求。
//
// 正常路由下非 chat 族候选会在 candidatesForKind 阶段被挡成 no available upstream model
// （这与嵌入守卫用例同口径）；协议守卫（prepareForward / responses_ingress / decision_ingress）
// 是候选过滤之外的第二道防线，其文案由同包白盒用例
// TestImageGuard_PrepareForwardRejectsImageFamily 钉住。

import (
	"net/http"
	"strings"
	"testing"

	"aigate/internal/model"
)

// newImageGuardEnv 构造一个只绑定生图模型（openai-images）的密钥。
func newImageGuardEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t, respondConstantJSON(http.StatusOK, `{"object":"list","data":[]}`))
	m := newProviderModel("up-image", e.upstream.URL+"/v1")
	m.ProtocolType = model.ModelTypeImages
	m.BillingMode = model.BillingModeInputOnly
	mustCreateProviderModel(t, e.store, m)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	return e, token
}

// TestImageFamilyGuards 覆盖四个非生图入口：都返回 400，且上游零请求。
func TestImageFamilyGuards(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
	}{
		{
			name: "chat",
			path: "/v1/chat/completions",
			body: `{"model":"up-image","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "messages",
			path: "/v1/messages",
			body: `{"model":"up-image","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "responses",
			path: "/v1/responses",
			body: `{"model":"up-image","input":"hi"}`,
		},
		{
			name: "decisions",
			path: "/v1/decisions",
			body: `{"model":"up-image","input":"hello","questions":[{"type":"predicate","name":"reachable","instructions":"Is it reachable?"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, token := newImageGuardEnv(t)

			resp := postJSON(t, e, tc.path, token, tc.body)
			assertStatus(t, resp, http.StatusBadRequest)
			if out := readBody(t, resp); !strings.Contains(out, "model") {
				t.Fatalf("body = %s, want a model-type error message", out)
			}
			if e.rec.Calls() != 0 {
				t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
			}
		})
	}
}
