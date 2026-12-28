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

// 本文件补充钉住非 chat 入口对重排模型的拒绝：messages / Responses / decisions
// 都返回 no available upstream model，且不发出上游请求（chat 入口见 rerank_ingress_test.go）。

import (
	"net/http"
	"testing"
)

func TestOtherIngressesRejectRerankModel(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		body      string
		anthropic bool
	}{
		{
			name:      "messages",
			path:      "/v1/messages",
			body:      `{"model":"down-rerank","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`,
			anthropic: true,
		},
		{
			name: "responses",
			path: "/v1/responses",
			body: `{"model":"down-rerank","input":"hi"}`,
		},
		{
			name: "decisions",
			path: "/v1/decisions",
			body: `{"model":"down-rerank","input":"hello","questions":[{"type":"predicate","name":"reachable","instructions":"Is it reachable?"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))

			resp := postJSON(t, e, tc.path, token, tc.body)
			if tc.anthropic {
				if msg := assertAnthropicError(t, resp, http.StatusBadRequest, "invalid_request_error"); msg != "no available upstream model for this model" {
					t.Fatalf("error.message = %q, want %q", msg, "no available upstream model for this model")
				}
			} else if tc.path == "/v1/responses" {
				assertResponsesError(t, resp, http.StatusBadRequest,
					"no available upstream model for this model")
			} else {
				assertErrorResponse(t, resp, http.StatusBadRequest,
					"no available upstream model for this model")
			}
			if e.rec.Calls() != 0 {
				t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
			}
		})
	}
}
