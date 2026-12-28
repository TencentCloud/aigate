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

package admin_test

import (
	"net/http"
	"strings"
	"testing"

	"aigate/internal/model"
)

// 重排模型未显式给出 billing_mode 时默认 input_only，并由协议推导 mode=rerank。
func TestCreateModel_CohereRerankDefaultsInputOnlyAndMode(t *testing.T) {
	srv, _, token := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", token, map[string]any{
		"provider": "mock", "model_id": "rerank-model", "model_name": "Rerank Model",
		"url": "https://api.example.com/v1", "protocol_types": []string{"cohere-rerank"},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[modelResp](t, body)
	if created.firstProtocol() != "cohere-rerank" {
		t.Fatalf("model_type = %q, want cohere-rerank", created.firstProtocol())
	}
	if created.Mode != "rerank" {
		t.Fatalf("mode = %q, want rerank", created.Mode)
	}
	if created.BillingMode != model.BillingModeInputOnly {
		t.Fatalf("billing_mode = %q, want input_only", created.BillingMode)
	}
}

// 管理面 model_type 白名单与错误文案纳入重排协议，更新路径也接受它。
func TestValidModelType_CohereRerank(t *testing.T) {
	srv, _, token := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", token, map[string]any{
		"model_id": "rerank-invalid", "url": "https://api.example.com/v1",
		"protocol_types": []string{"bogus-model-type"},
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	if !strings.Contains(string(body), "cohere-rerank") {
		t.Fatalf("error must list cohere-rerank: %s", body)
	}

	id := createModel(t, srv, token, "rerank-updatable", model.ModelTypeOpenAI)
	status, body = doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(id), token,
		map[string]any{"protocol_types": []string{"cohere-rerank"}})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[modelResp](t, body)
	if updated.firstProtocol() != "cohere-rerank" || updated.Mode != "rerank" {
		t.Fatalf("updated = (%q, %q), want (cohere-rerank, rerank)", updated.firstProtocol(), updated.Mode)
	}
}
