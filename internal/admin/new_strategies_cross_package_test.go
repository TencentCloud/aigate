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

// 跨包断言：管理面（admin）+ 数据面（真实 proxy.Handler）装配下，新策略 llm 与 keyword
// 的策略目录（8 个策略、分类、字段类型与 model_mode）以及管理面创建/更新/导入的
// 校验与配置规范化均按新契约工作。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/accounting"
	"aigate/internal/admin"
	"aigate/internal/billing"
	"aigate/internal/dto"
	"aigate/internal/model"
	"aigate/internal/proxy"
)

// newRealProxyAdminServer 按 cmd/aigate 的真实装配创建管理面测试服务（注入真实策略能力）。
func newRealProxyAdminServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv, _, token := newRealProxyAdminServerWithStore(t)
	return srv, token
}

// newRealProxyAdminServerWithStore 与 newRealProxyAdminServer 相同，并返回底层 store
// （供需要直接造表的用例使用）。
func newRealProxyAdminServerWithStore(t *testing.T) (*httptest.Server, *model.Store, string) {
	t.Helper()
	store := newTestStore(t)
	usage := accounting.NewRecorder(store, nil)
	handler := proxy.NewHandler(store, usage, http.StatusTooManyRequests)
	handler.SetAutoPriceSource(billing.NewStoreSource(store))
	// 与 cmd/aigate 一致：策略目录/校验由数据面实现，经 SetServiceModelStrategies 注入。
	admin.SetServiceModelStrategies(handler)
	t.Cleanup(func() { admin.SetServiceModelStrategies(nil) })

	mux := http.NewServeMux()
	admin.Register(mux, store, billing.NewStoreSource(store), nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, token := seedAdmin(t, store)
	return srv, store, token
}

// fieldByName 取策略描述里的指定字段；找不到返回零值。
func fieldByName(s dto.RouterStrategy, key string) dto.RouterStrategyField {
	for _, f := range s.Fields {
		if f.Key == key {
			return f
		}
	}
	return dto.RouterStrategyField{}
}

// TestStrategyCatalogAndServiceModelValidationWithRealProxy 验证策略目录与新策略配置的创建/更新校验。
func TestStrategyCatalogAndServiceModelValidationWithRealProxy(t *testing.T) {
	srv, token := newRealProxyAdminServer(t)
	kwUpstream := createModel(t, srv, token, "kw-upstream", model.ModelTypeOpenAI)

	// 策略目录：8 个策略、分类、字段类型与 model_mode。
	status, body := doRequest(t, srv, http.MethodGet, "/admin/service-models/strategies", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	catalog := mustDecode[struct {
		Strategies []dto.RouterStrategy `json:"strategies"`
	}](t, body)
	if len(catalog.Strategies) != 8 {
		t.Fatalf("strategies = %d, want 8", len(catalog.Strategies))
	}
	byName := make(map[string]dto.RouterStrategy, len(catalog.Strategies))
	for _, s := range catalog.Strategies {
		byName[s.Name] = s
	}
	if got := byName["llm"].Category; got != "auto" {
		t.Errorf("llm.category = %q, want auto", got)
	}
	if got := fieldByName(byName["llm"], "llm_model_id").ModelMode; got != "chat" {
		t.Errorf("llm llm_model_id.model_mode = %q, want chat", got)
	}
	if got := fieldByName(byName["decision"], "decision_model_id").ModelMode; got != "decisions" {
		t.Errorf("decision decision_model_id.model_mode = %q, want decisions", got)
	}
	if got := byName["keyword"].Category; got != "auto" {
		t.Errorf("keyword.category = %q, want auto", got)
	}
	if got := fieldByName(byName["keyword"], "rules").Type; got != "keyword_rules" {
		t.Errorf("keyword rules.type = %q, want keyword_rules", got)
	}
	if got := byName["simple-shuffle"].Category; got != "simple" {
		t.Errorf("simple-shuffle.category = %q, want simple", got)
	}
	if got := byName["keyword"].CandidateSource; got != "derived" {
		t.Errorf("keyword.candidate_source = %q, want derived", got)
	}
	if got := byName["simple-shuffle"].CandidateSource; got == "derived" {
		t.Errorf("simple-shuffle.candidate_source = %q, want non-derived", got)
	}

	// llm 合法配置：201 且补齐默认值。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "llm-svc", "routing_strategy": "llm", "routing_strategy_args": `{"llm_model_id":1}`,
	})
	assertStatus(t, status, http.StatusCreated, body)
	llmSvc := mustDecode[serviceModelResp](t, body)
	for _, want := range []string{`"max_candidates":8`, `"max_chars":8000`, `"timeout_ms":3000`, `"cooldown_seconds":30`} {
		if !strings.Contains(llmSvc.RoutingStrategyArgs, want) {
			t.Errorf("llm routing_strategy_args = %s, want it to contain %s", llmSvc.RoutingStrategyArgs, want)
		}
	}

	// llm 缺 llm_model_id：400 且文案含 llm_model_id is required。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "llm-bad", "routing_strategy": "llm", "routing_strategy_args": `{}`,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("llm missing llm_model_id status = %d, want 400 (body=%s)", status, body)
	}
	if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, "llm_model_id is required") {
		t.Errorf("llm missing llm_model_id message = %q, want it to contain llm_model_id is required", msg)
	}

	// keyword 合法配置：201 且规范化 keywords 为 ["Refund"]。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "kw-svc", "routing_strategy": "keyword",
		"routing_strategy_args": `{"rules":[{"keywords":["Refund"," refund "],"provider_model_id":` + itoa(kwUpstream) + `}]}`,
	})
	assertStatus(t, status, http.StatusCreated, body)
	kwSvc := mustDecode[serviceModelResp](t, body)
	if !strings.Contains(kwSvc.RoutingStrategyArgs, `"keywords":["Refund"]`) {
		t.Errorf("keyword routing_strategy_args = %s, want normalized keywords [\"Refund\"]", kwSvc.RoutingStrategyArgs)
	}

	// keyword 空规则：400。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "kw-bad", "routing_strategy": "keyword", "routing_strategy_args": `{"rules":[]}`,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("keyword empty rules status = %d, want 400 (body=%s)", status, body)
	}

	// PUT：把 llm 服务改为 keyword 合法配置 → 200 且规范化。
	putPath := "/admin/service-models/" + itoa(llmSvc.ID)
	status, body = doRequest(t, srv, http.MethodPut, putPath, token, map[string]any{
		"routing_strategy":      "keyword",
		"routing_strategy_args": `{"rules":[{"keywords":[" Refund ","refund"],"provider_model_id":` + itoa(kwUpstream) + `}]}`,
	})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[serviceModelResp](t, body)
	if updated.RoutingStrategy != "keyword" {
		t.Errorf("updated routing_strategy = %q, want keyword", updated.RoutingStrategy)
	}
	if !strings.Contains(updated.RoutingStrategyArgs, `"keywords":["Refund"]`) {
		t.Errorf("updated routing_strategy_args = %s, want normalized keywords [\"Refund\"]", updated.RoutingStrategyArgs)
	}

	// PUT：非法配置 → 400。
	status, body = doRequest(t, srv, http.MethodPut, putPath, token, map[string]any{
		"routing_strategy": "keyword", "routing_strategy_args": `{"rules":[]}`,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("PUT invalid keyword config status = %d, want 400 (body=%s)", status, body)
	}
}

// TestImportAcceptsNewStrategies 验证导入路径接受 llm 与 keyword 策略配置。
func TestImportAcceptsNewStrategies(t *testing.T) {
	srv, token := newRealProxyAdminServer(t)
	kwUpstream := createModel(t, srv, token, "kw-import-upstream", model.ModelTypeOpenAI)
	payload := map[string]any{
		"dry_run": false,
		"service_models": []map[string]any{ // renamed:asserts-absence
			{"name": "llm-import", "routing_strategy": "llm", "routing_strategy_args": `{"llm_model_id":2}`},
			{"name": "keyword-import", "routing_strategy": "keyword",
				"routing_strategy_args": `{"rules":[{"keywords":["refund"],"provider_model_id":` + itoa(kwUpstream) + `}]}`},
		},
	}
	resp, _ := runImport(t, srv, token, payload)
	if d := findDetail(t, resp, "service_model", "llm-import"); d.Action != "created" {
		t.Errorf("llm-import detail = %+v, want created", d)
	}
	if d := findDetail(t, resp, "service_model", "keyword-import"); d.Action != "created" {
		t.Errorf("keyword-import detail = %+v, want created", d)
	}
}
