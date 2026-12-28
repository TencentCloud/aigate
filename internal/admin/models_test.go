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
	"bytes"
	"context"
	"net/http"
	"reflect"
	"testing"

	"aigate/internal/model"
)

// TestCreateModel_DefaultsAndNoKeyEcho 覆盖创建默认值（quota_day=-1、enabled=true）与不回显任何密钥。
func TestCreateModel_DefaultsAndNoKeyEcho(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"provider":       "mock",
		"model_id":       "gpt-test",
		"model_name":     "GPT Test",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{"openai-completions"},
	})
	assertStatus(t, status, http.StatusCreated, body)

	got := mustDecode[modelResp](t, body)
	if got.ID == 0 {
		t.Fatalf("create response missing id, body: %s", body)
	}
	if got.QuotaDay != -1 {
		t.Errorf("quota_day default want -1, got %d", got.QuotaDay)
	}
	if !got.Enabled {
		t.Error("enabled default want true")
	}
	if got.CustomHTTPHeaders != nil {
		t.Errorf("custom_http_headers default want null, got %v", got.CustomHTTPHeaders)
	}
	if bytes.Contains(body, []byte("api_key")) || bytes.Contains(body, []byte("user_key_required")) { // renamed:asserts-absence
		t.Errorf("create response must not carry retired key fields, body: %s", body)
	}
	if len(got.CreatedAt) == 0 || len(got.UpdatedAt) == 0 {
		t.Errorf("response should contain created_at/updated_at, body: %s", body)
	}
}

// TestCreateModel_OpenAIResponsesType 覆盖管理面接受第三种上游协议 openai-responses。
func TestCreateModel_OpenAIResponsesType(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"provider":       "openai",
		"model_id":       "gpt-5-responses",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{model.ModelTypeResponses},
	})
	assertStatus(t, status, http.StatusCreated, body)

	got := mustDecode[modelResp](t, body)
	if got.firstProtocol() != "openai-responses" {
		t.Errorf("model_type want openai-responses, got %q", got.firstProtocol())
	}
}

// TestCreateModel_GeminiType 覆盖管理面接受 gemini-generate-content 上游协议。
func TestCreateModel_GeminiType(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"provider":       "google",
		"model_id":       "gemini-2.5-flash",
		"url":            "https://generativelanguage.googleapis.com/v1beta",
		"protocol_types": []string{"gemini-generate-content"},
	})
	assertStatus(t, status, http.StatusCreated, body)

	got := mustDecode[modelResp](t, body)
	if got.firstProtocol() != "gemini-generate-content" {
		t.Errorf("model_type want gemini-generate-content, got %q", got.firstProtocol())
	}
}

// TestCreateModel_CustomHeaders 覆盖 custom_http_headers 对象透传。
func TestCreateModel_CustomHeaders(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"model_id":            "gpt-headers",
		"url":                 "https://upstream.example/v1",
		"protocol_types":      []string{"openai-completions"},
		"custom_http_headers": map[string]string{"X-Trace": "on"},
	})
	assertStatus(t, status, http.StatusCreated, body)

	got := mustDecode[modelResp](t, body)
	if got.CustomHTTPHeaders["X-Trace"] != "on" {
		t.Errorf("custom_http_headers want X-Trace=on, got %v", got.CustomHTTPHeaders)
	}
}

// TestCreateModel_ExplicitZeroValues 覆盖显式 enabled=false / quota_day=0 落库（不被库默认值覆盖）。
func TestCreateModel_ExplicitZeroValues(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"model_id":       "gpt-zero",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{"openai-completions"},
		"quota_day":      0,
		"enabled":        false,
	})
	assertStatus(t, status, http.StatusCreated, body)

	got := mustDecode[modelResp](t, body)
	if got.QuotaDay != 0 {
		t.Errorf("quota_day explicit 0 should persist as 0, got %d", got.QuotaDay)
	}
	if got.Enabled {
		t.Error("enabled explicit false should persist as false")
	}

	stored, err := store.GetProviderModel(context.Background(), got.ID)
	if err != nil {
		t.Fatalf("get model: %v", err)
	}
	if stored.QuotaDay != 0 || stored.Enabled {
		t.Errorf("persisted zero values mismatch: quota_day=%d enabled=%v", stored.QuotaDay, stored.Enabled)
	}
}

// TestCreateModel_RequiredFields 覆盖必填与枚举校验（均 400 且不落库）。
func TestCreateModel_RequiredFields(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
	}{
		{
			name: "missing model_id",
			body: map[string]any{"url": "https://upstream.example/v1", "protocol_types": []string{"openai-completions"}},
		},
		{
			name: "missing url",
			body: map[string]any{"model_id": "gpt-x", "protocol_types": []string{"openai-completions"}},
		},
		{
			name: "missing model_type",
			body: map[string]any{"model_id": "gpt-x", "url": "https://upstream.example/v1"},
		},
		{
			name: "invalid model_type",
			body: map[string]any{"model_id": "gpt-x", "url": "https://upstream.example/v1", "protocol_types": []string{"gemini"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, adminToken := newAdminServer(t)
			status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, tc.body)
			assertStatus(t, status, http.StatusBadRequest, body)
			if eb := decodeError(t, body); eb.Error.Message == "" {
				t.Errorf("error response missing message, body: %s", body)
			}

			status, body = doRequest(t, srv, http.MethodGet, "/admin/provider-models", adminToken, nil)
			assertStatus(t, status, http.StatusOK, body)
			if list := mustDecode[modelListResp](t, body); len(list.Models) != 0 {
				t.Errorf("validation failure should not persist, got list %v", list.Models)
			}
		})
	}
}

// TestListAndGetModel 覆盖列表包装体与详情查询。
func TestListAndGetModel(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	firstID := createModel(t, srv, adminToken, "gpt-a", model.ModelTypeOpenAI)
	secondID := createModel(t, srv, adminToken, "claude-b", model.ModelTypeAnthropic)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/provider-models", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[modelListResp](t, body)
	if len(list.Models) != 2 {
		t.Fatalf("list want 2 entries, got %d, body: %s", len(list.Models), body)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/provider-models/"+itoa(secondID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[modelResp](t, body)
	if got.ID != secondID || got.ModelID != "claude-b" || got.firstProtocol() != model.ModelTypeAnthropic {
		t.Errorf("detail mismatch with create: %+v", got)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/provider-models/"+itoa(firstID+secondID+999), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestUpdateModel_PartialUpdate 覆盖局部更新：未出现的字段不变、零值可写。
func TestUpdateModel_PartialUpdate(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"provider":       "mock",
		"model_id":       "gpt-original",
		"model_name":     "Original",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{"openai-completions"},
		"quota_day":      100,
	})
	assertStatus(t, status, http.StatusCreated, body)
	id := mustDecode[modelResp](t, body).ID

	t.Run("rename only, rest unchanged", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(id), adminToken, map[string]any{
			"model_name": "Renamed",
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[modelResp](t, body)
		if got.ModelName != "Renamed" {
			t.Errorf("model_name want Renamed, got %q", got.ModelName)
		}
		if got.URL != "https://upstream.example/v1" || got.ModelID != "gpt-original" || got.Provider != "mock" {
			t.Errorf("unset fields should not change, got %+v", got)
		}
		if got.QuotaDay != 100 || !got.Enabled {
			t.Errorf("quota_day/enabled should not change, got quota_day=%d enabled=%v", got.QuotaDay, got.Enabled)
		}
	})

	t.Run("zero values can be written", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(id), adminToken, map[string]any{
			"enabled":   false,
			"quota_day": 0,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[modelResp](t, body)
		if got.Enabled {
			t.Error("enabled want false")
		}
		if got.QuotaDay != 0 {
			t.Errorf("quota_day want 0, got %d", got.QuotaDay)
		}
	})

	t.Run("invalid model_type 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(id), adminToken, map[string]any{
			"protocol_types": []string{"gemini"},
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("unknown id 404", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/provider-models/999999", adminToken, map[string]any{
			"model_name": "nope",
		})
		assertStatus(t, status, http.StatusNotFound, body)
	})
}

// TestDeleteModel_CascadesBindings 覆盖删除上游模型返回 ok，且下游名与密钥绑定不受影响
// （上游与下游是两个独立实体：删上游不得动下游的可见性）。
func TestDeleteModel_CascadesBindings(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ownerID := seedOwner(t, store)
	upstreamID := createModel(t, srv, adminToken, "gpt-cascade", model.ModelTypeOpenAI)
	svc := createServiceModel(t, srv, adminToken, "Downstream-Cascade", upstreamID)

	created := createKey(t, srv, adminToken, ownerID, []map[string]any{
		{"service_model_id": svc.ID},
	})
	if len(created.Bindings) != 1 {
		t.Fatalf("bindings want 1 entry, got %d", len(created.Bindings))
	}

	// 上游仍被关联边引用 → 409；先解边再删。
	status, targetsBody := doRequest(t, srv, http.MethodGet,
		"/admin/service-models/"+itoa(svc.ID)+"/targets", adminToken, nil)
	assertStatus(t, status, http.StatusOK, targetsBody)
	if rows := mustDecode[serviceModelTargetsResp](t, targetsBody).Targets; len(rows) != 1 {
		t.Fatalf("targets = %+v, want 1", rows)
	}
	status, body := doRequest(t, srv, http.MethodDelete, "/admin/provider-models/"+itoa(upstreamID), adminToken, nil)
	if status != http.StatusConflict {
		t.Fatalf("delete referenced provider model = %d, want 409 (body=%s)", status, body)
	}
	targets := mustDecode[serviceModelTargetsResp](t, targetsBody).Targets
	status, body = doRequest(t, srv, http.MethodDelete,
		"/admin/service-models/"+itoa(svc.ID)+"/targets/"+itoa(targets[0].ID), adminToken, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete target = %d (body=%s)", status, body)
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/provider-models/"+itoa(upstreamID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if !mustDecode[okResp](t, body).OK {
		t.Errorf("delete response want ok=true, body: %s", body)
	}

	// 下游名的密钥可见性不因删上游而改变。
	status, body = doRequest(t, srv, http.MethodGet, "/admin/keys/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[keyResp](t, body); len(got.Bindings) != 1 || got.Bindings[0].ServiceModelID != svc.ID {
		t.Errorf("key bindings must survive provider model delete, got %v", got.Bindings)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/provider-models/"+itoa(upstreamID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/provider-models/"+itoa(upstreamID), adminToken, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestProviderModelResponseHasKindUp 断言 /admin/provider-models 的模型响应带 kind:"up"，
// 协议集合输出在 protocol_types 字段。
func TestProviderModelResponseHasKindUp(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	id := createModel(t, srv, adminToken, "gpt-kind", "openai-completions")

	status, body := doRequest(t, srv, http.MethodGet, "/admin/provider-models/"+itoa(id), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[modelResp](t, body)
	if got.Kind != "up" {
		t.Errorf("kind = %q, want up", got.Kind)
	}
	if got.firstProtocol() != "openai-completions" {
		t.Errorf("protocol_type = %q, want openai-completions", got.firstProtocol())
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/provider-models", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[modelListResp](t, body)
	if len(list.Models) != 1 || list.Models[0].Kind != "up" {
		t.Errorf("list models kind = %+v, want one item with kind up", list.Models)
	}
}

// TestProviderModelResponseMode 钉住上游模型响应的只读 mode 由 protocol_type 派生。
func TestProviderModelResponseMode(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	cases := map[string]string{
		model.ModelTypeOpenAI:     "chat",
		model.ModelTypeEmbeddings: "embedding",
		model.ModelTypeDecisions:  "decisions",
		model.ModelTypeSystemOne:  "decisions",
	}
	for modelType, want := range cases {
		status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
			"provider":       "mock",
			"model_id":       "mode-" + modelType,
			"model_name":     "mode-" + modelType,
			"url":            "https://upstream.example/v1",
			"protocol_types": []string{modelType},
		})
		assertStatus(t, status, http.StatusCreated, body)
		created := mustDecode[modelResp](t, body)
		if created.Mode != want {
			t.Errorf("create mode for %s = %q, want %q", modelType, created.Mode, want)
		}
		status, body = doRequest(t, srv, http.MethodGet, "/admin/provider-models/"+itoa(created.ID), adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[modelResp](t, body).Mode; got != want {
			t.Errorf("get mode for %s = %q, want %q", modelType, got, want)
		}
		// 更新（PUT）响应同样带派生 mode。
		status, body = doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(created.ID), adminToken,
			map[string]any{"model_name": "mode-" + modelType + "-renamed"})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[modelResp](t, body).Mode; got != want {
			t.Errorf("update mode for %s = %q, want %q", modelType, got, want)
		}
	}
	// 列表响应同样带 mode。
	status, body := doRequest(t, srv, http.MethodGet, "/admin/provider-models", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[modelListResp](t, body)
	if len(list.Models) != len(cases) {
		t.Fatalf("models = %d, want %d", len(list.Models), len(cases))
	}
	for _, m := range list.Models {
		if m.Mode == "" {
			t.Errorf("model %s has no mode", m.ModelID)
		}
	}
}

// TestCreateModel_ProtocolTypesList 覆盖多协议集合的创建回显（按优先级排序）与持久化。
func TestCreateModel_ProtocolTypesList(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"provider":       "openai",
		"model_id":       "gpt-multi",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{model.ModelTypeOpenAI, model.ModelTypeResponses},
	})
	assertStatus(t, status, http.StatusCreated, body)

	got := mustDecode[modelResp](t, body)
	want := []string{model.ModelTypeResponses, model.ModelTypeOpenAI}
	if !reflect.DeepEqual(got.ProtocolTypes, want) {
		t.Errorf("protocol_types = %v, want %v", got.ProtocolTypes, want)
	}
	stored, err := store.GetProviderModel(context.Background(), got.ID)
	if err != nil {
		t.Fatalf("get model: %v", err)
	}
	if !reflect.DeepEqual([]string(stored.Protocols), want) {
		t.Errorf("stored protocols = %v, want %v", stored.Protocols, want)
	}
}

// TestCreateModel_RejectsMixedProtocolFamilies 覆盖混族协议集合被拒绝。
func TestCreateModel_RejectsMixedProtocolFamilies(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"model_id":       "gpt-mixed",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{model.ModelTypeOpenAI, model.ModelTypeEmbeddings},
	})
	assertStatus(t, status, http.StatusBadRequest, body)
	if eb := decodeError(t, body); eb.Error.Message == "" {
		t.Errorf("error response missing message, body: %s", body)
	}
}

// TestUpdateModel_ProtocolTypesUpdate 覆盖 PUT 更新协议集合。
func TestUpdateModel_ProtocolTypesUpdate(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	id := createModel(t, srv, adminToken, "gpt-update-protocols", model.ModelTypeOpenAI)

	status, body := doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(id), adminToken, map[string]any{
		"protocol_types": []string{model.ModelTypeOpenAI, model.ModelTypeAnthropic},
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[modelResp](t, body)
	want := []string{model.ModelTypeAnthropic, model.ModelTypeOpenAI}
	if !reflect.DeepEqual(got.ProtocolTypes, want) {
		t.Errorf("protocol_types = %v, want %v", got.ProtocolTypes, want)
	}
}

// TestModelWrite_MixedCaseModelTypeIgnored 覆盖旧单值 model_type 不再作为协议字段写入。
func TestModelWrite_MixedCaseModelTypeIgnored(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"model_id":   "gpt-old-field",
		"url":        "https://upstream.example/v1",
		"model_type": model.ModelTypeResponses,
	})
	assertStatus(t, status, http.StatusBadRequest, body)

	id := createModel(t, srv, adminToken, "gpt-old-field-2", model.ModelTypeOpenAI)
	status, body = doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(id), adminToken, map[string]any{
		"model_type": model.ModelTypeResponses,
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[modelResp](t, body)
	if !reflect.DeepEqual(got.ProtocolTypes, []string{model.ModelTypeOpenAI}) {
		t.Errorf("protocol_types = %v, want unchanged [%s]", got.ProtocolTypes, model.ModelTypeOpenAI)
	}
}
