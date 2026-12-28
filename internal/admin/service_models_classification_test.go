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

// 下游模型路由分类频率（classification_frequency）在管理面的契约：
// 创建缺省补 every_request、显式值可读写、更新为局部更新、非法值 400，
// 以及导入路径同一校验口径。

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"aigate/internal/model"
)

// TestServiceModelClassificationFrequencyDefault 验证创建时省略分类频率补 every_request，
// 响应与 GET 列表一致。
func TestServiceModelClassificationFrequencyDefault(t *testing.T) {
	withStrategies(t)
	srv, _, token := newAdminServer(t)

	created := createServiceModelBody(t, srv, token, serviceModelBody("Chat-A"))
	if created.ClassificationFrequency != "every_request" {
		t.Fatalf("created classification_frequency = %q, want every_request", created.ClassificationFrequency)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/service-models", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[serviceModelListResp](t, body)
	if len(list.ServiceModels) != 1 || list.ServiceModels[0].ClassificationFrequency != "every_request" {
		t.Fatalf("list = %+v, want classification_frequency every_request", list.ServiceModels)
	}
}

// TestServiceModelClassificationFrequencyExplicitAndUpdate 验证显式值创建后可读，
// 且 PUT 局部更新只改传了的字段。
func TestServiceModelClassificationFrequencyExplicitAndUpdate(t *testing.T) {
	withStrategies(t)
	srv, _, token := newAdminServer(t)

	payload := serviceModelBody("Chat-A")
	payload["classification_frequency"] = "per_session"
	created := createServiceModelBody(t, srv, token, payload)
	if created.ClassificationFrequency != "per_session" {
		t.Fatalf("created classification_frequency = %q, want per_session", created.ClassificationFrequency)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/service-models/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[serviceModelResp](t, body); got.ClassificationFrequency != "per_session" {
		t.Fatalf("GET classification_frequency = %q, want per_session", got.ClassificationFrequency)
	}

	// 更新其它字段时分类频率不变。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/service-models/"+itoa(created.ID), token,
		map[string]any{"display_name": "Chat A"})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[serviceModelResp](t, body); got.ClassificationFrequency != "per_session" {
		t.Fatalf("after unrelated update classification_frequency = %q, want per_session", got.ClassificationFrequency)
	}

	// 显式更新分类频率。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/service-models/"+itoa(created.ID), token,
		map[string]any{"classification_frequency": "per_message"})
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[serviceModelResp](t, body); got.ClassificationFrequency != "per_message" {
		t.Fatalf("updated classification_frequency = %q, want per_message", got.ClassificationFrequency)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/service-models/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[serviceModelResp](t, body); got.ClassificationFrequency != "per_message" {
		t.Fatalf("GET after update classification_frequency = %q, want per_message", got.ClassificationFrequency)
	}
}

// TestServiceModelClassificationFrequencyValidation 验证非法值在创建与更新都返回 400。
func TestServiceModelClassificationFrequencyValidation(t *testing.T) {
	withStrategies(t)
	srv, _, token := newAdminServer(t)

	payload := serviceModelBody("Chat-A")
	payload["classification_frequency"] = "bogus"
	status, body := doRequest(t, srv, http.MethodPost, "/admin/service-models", token, payload)
	if status != http.StatusBadRequest {
		t.Fatalf("create bogus = %d, want 400 (body=%s)", status, body)
	}
	if want := "classification_frequency must be one of every_request, per_message, per_session"; !strings.Contains(string(body), want) {
		t.Fatalf("create error body = %s, want %q", body, want)
	}

	created := createServiceModelBody(t, srv, token, serviceModelBody("Chat-B"))
	status, body = doRequest(t, srv, http.MethodPut, "/admin/service-models/"+itoa(created.ID), token,
		map[string]any{"classification_frequency": "bogus"})
	if status != http.StatusBadRequest {
		t.Fatalf("update bogus = %d, want 400 (body=%s)", status, body)
	}
	if want := "classification_frequency must be one of every_request, per_message, per_session"; !strings.Contains(string(body), want) {
		t.Fatalf("update error body = %s, want %q", body, want)
	}
}

// TestServiceModelClassificationFrequencyImport 验证导入透传该字段、缺省补默认、
// 非法值逐条报错且不落库。
func TestServiceModelClassificationFrequencyImport(t *testing.T) {
	withStrategies(t)
	srv, store, adminToken := newAdminServer(t)

	payload := map[string]any{
		"dry_run": false,
		"service_models": []map[string]any{ // renamed:asserts-absence
			{"name": "chat-session", "routing_strategy": "decision",
				"routing_strategy_args":    `{"decision_model_id":1,"tiers":[{"id":"simple","name":"SIMPLE"}],"fallback_tier":"simple"}`,
				"classification_frequency": "per_session"},
			{"name": "chat-default", "routing_strategy": "decision",
				"routing_strategy_args": `{"decision_model_id":1,"tiers":[{"id":"simple","name":"SIMPLE"}],"fallback_tier":"simple"}`},
			{"name": "chat-bogus", "routing_strategy": "decision",
				"routing_strategy_args":    `{"decision_model_id":1,"tiers":[{"id":"simple","name":"SIMPLE"}],"fallback_tier":"simple"}`,
				"classification_frequency": "bogus"},
		},
	}
	resp, _ := runImport(t, srv, adminToken, payload)
	if want := (importSummaryResp{Created: 2, Errors: 1}); resp.Summary != want {
		t.Fatalf("summary = %+v, want %+v (details=%+v)", resp.Summary, want, resp.Details)
	}
	d := findDetail(t, resp, "service_model", "chat-bogus")
	if d.Action != "error" || d.Message !=
		"classification_frequency must be one of every_request, per_message, per_session" {
		t.Fatalf("chat-bogus detail = %+v", d)
	}

	services, err := store.ListServiceModels(t.Context())
	if err != nil {
		t.Fatalf("ListServiceModels: %v", err)
	}
	got := map[string]string{}
	for _, s := range services {
		got[s.Name] = s.ClassificationFrequency
	}
	if got["chat-session"] != "per_session" || got["chat-default"] != "every_request" {
		t.Fatalf("imported classification frequencies = %+v", got)
	}
	if _, ok := got["chat-bogus"]; ok {
		t.Fatalf("invalid classification_frequency row was stored: %+v", got)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/service-models", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[serviceModelListResp](t, body)
	seen := map[string]string{}
	for _, sm := range list.ServiceModels {
		seen[sm.Name] = sm.ClassificationFrequency
	}
	if seen["chat-session"] != "per_session" || seen["chat-default"] != "every_request" {
		t.Fatalf("list classification frequencies = %+v", seen)
	}
}

// TestServiceModelClassificationFrequencyLegacyEmptyRow 验证存量行（库里分类频率为空串，
// 如升级前写入或绕开写路径直接落库）在 GET / 列表响应里规范化为 every_request。
func TestServiceModelClassificationFrequencyLegacyEmptyRow(t *testing.T) {
	srv, store, token := newAdminServer(t)

	// 经 store 落一行下游模型，再用 store 的更新把分类频率写成空串（模拟存量/绕过写路径的数据：
	// 插入时 GORM 会套列默认值，空值只能经显式更新落库）。
	legacy := &model.AIModel{
		ModelType:           model.AIModelKindDown,
		Name:                "legacy-svc",
		Enabled:             true,
		RoutingStrategy:     "simple-shuffle",
		RoutingStrategyArgs: "{}",
	}
	if err := store.CreateServiceModel(context.Background(), legacy); err != nil {
		t.Fatalf("create legacy service model: %v", err)
	}
	if _, err := store.UpdateServiceModel(context.Background(), legacy.ID,
		map[string]any{"classification_frequency": ""}); err != nil {
		t.Fatalf("blank legacy classification frequency: %v", err)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/service-models/"+itoa(legacy.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[serviceModelResp](t, body); got.ClassificationFrequency != "every_request" {
		t.Fatalf("GET legacy classification_frequency = %q, want every_request", got.ClassificationFrequency)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/service-models", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[serviceModelListResp](t, body)
	if len(list.ServiceModels) != 1 || list.ServiceModels[0].ClassificationFrequency != "every_request" {
		t.Fatalf("list legacy classification_frequency = %+v, want every_request", list.ServiceModels)
	}
}
