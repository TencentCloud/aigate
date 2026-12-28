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

// 决策路由层级字段的管理面测试：关联边 tier 读写与长度校验、保存服务模型时的
// 层级引用/默认模型校验，以及导入路径的同口径校验。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aigate/internal/admin"
	"aigate/internal/dto"
	"aigate/internal/model"
)

// tierTestStrategies 接受任意策略名并原样返回配置，用于聚焦管理面校验逻辑。
type tierTestStrategies struct{}

func (tierTestStrategies) List() []dto.RouterStrategy { return nil }

func (tierTestStrategies) DeriveTargets(
	_ context.Context, _, _ string,
) ([]uint, bool, error) {
	return nil, false, nil
}

func (tierTestStrategies) ValidateConfig(
	ctx context.Context, strategy, raw string,
) (json.RawMessage, error) {
	if raw == "" {
		raw = "{}"
	}
	return json.RawMessage(raw), nil
}

func withTierTestStrategies(t *testing.T) {
	t.Helper()
	admin.SetServiceModelStrategies(tierTestStrategies{})
	t.Cleanup(func() { admin.SetServiceModelStrategies(nil) })
}

type targetTierResp struct {
	ID              uint   `json:"id"`
	ServiceModelID  uint   `json:"service_model_id"`
	ProviderModelID uint   `json:"provider_model_id"`
	Priority        int    `json:"priority"`
	Enabled         bool   `json:"enabled"`
	Tier            string `json:"tier"`
}

func tiersArgs(decisionModelID uint, defaultModelID uint) string {
	return `{"decision_model_id":` + itoa(decisionModelID) +
		`,"tiers":[{"id":"simple","name":"SIMPLE"},{"id":"complex","name":"COMPLEX"}]` +
		`,"fallback_tier":"simple","default_model_id":` + itoa(defaultModelID) + `}`
}

func TestServiceModelTierTargetRoundTrip(t *testing.T) {
	withTierTestStrategies(t)
	srv, _, token := newAdminServer(t)
	upA := createModel(t, srv, token, "up-tier-a", model.ModelTypeOpenAI)
	upB := createModel(t, srv, token, "up-tier-b", model.ModelTypeOpenAI)

	// 非 decision 路由写入非空 tier 只做长度校验，不校验是否属于路由层级。
	status, body := doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "simple-route", "routing_strategy": "simple-shuffle", "routing_strategy_args": "{}",
	})
	assertStatus(t, status, http.StatusCreated, body)
	svc := mustDecode[serviceModelResp](t, body)

	base := "/admin/service-models/" + itoa(svc.ID) + "/targets"
	status, body = doRequest(t, srv, http.MethodPost, base, token, map[string]any{
		"provider_model_id": upA, "priority": 0, "tier": "  simple  ",
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[targetTierResp](t, body)
	if created.Tier != "simple" {
		t.Fatalf("created tier = %q, want trimmed %q", created.Tier, "simple")
	}

	status, body = doRequest(t, srv, http.MethodGet, base, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[struct {
		Targets []targetTierResp `json:"targets"`
	}](t, body)
	if len(list.Targets) != 1 || list.Targets[0].Tier != "simple" {
		t.Fatalf("targets = %+v, want tier simple", list.Targets)
	}

	targetPath := base + "/" + itoa(created.ID)
	status, body = doRequest(t, srv, http.MethodPut, targetPath, token, map[string]any{
		"tier": "  edge  ", "priority": 2,
	})
	assertStatus(t, status, http.StatusOK, body)
	if updated := mustDecode[targetTierResp](t, body); updated.Tier != "edge" || updated.Priority != 2 {
		t.Fatalf("updated target = %+v, want tier edge priority 2", updated)
	}

	longTier := strings.Repeat("x", 65)
	status, body = doRequest(t, srv, http.MethodPost, base, token, map[string]any{
		"provider_model_id": upB, "tier": longTier,
	})
	if status != http.StatusBadRequest || decodeError(t, body).Error.Message != "tier must not exceed 64 characters" {
		t.Fatalf("long tier create = %d %s", status, body)
	}
	status, body = doRequest(t, srv, http.MethodPut, targetPath, token, map[string]any{
		"tier": longTier,
	})
	if status != http.StatusBadRequest || decodeError(t, body).Error.Message != "tier must not exceed 64 characters" {
		t.Fatalf("long tier update = %d %s", status, body)
	}
	// 被拒绝的更新不能改到已落库层级。
	status, body = doRequest(t, srv, http.MethodGet, base, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list = mustDecode[struct {
		Targets []targetTierResp `json:"targets"`
	}](t, body)
	if list.Targets[0].Tier != "edge" {
		t.Fatalf("tier after rejected update = %q, want edge", list.Targets[0].Tier)
	}
}

func TestServiceModelTierDecisionRouteValidation(t *testing.T) {
	withTierTestStrategies(t)
	srv, _, token := newAdminServer(t)
	upA := createModel(t, srv, token, "up-route-a", model.ModelTypeOpenAI)
	upB := createModel(t, srv, token, "up-route-b", model.ModelTypeOpenAI)
	upC := createModel(t, srv, token, "up-route-c", model.ModelTypeOpenAI)

	// 新建路由尚无候选边：默认模型必须为 0，配置 tiers 不算错误。
	status, body := doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "tier-route", "routing_strategy": "decision",
		"routing_strategy_args": tiersArgs(upA, 0),
	})
	assertStatus(t, status, http.StatusCreated, body)
	svc := mustDecode[serviceModelResp](t, body)

	status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "tier-route-bad-default", "routing_strategy": "decision",
		"routing_strategy_args": tiersArgs(upA, upA),
	})
	if status != http.StatusBadRequest ||
		decodeError(t, body).Error.Message != "invalid config: default_model_id must be a target of this route" {
		t.Fatalf("create with default_model_id = %d %s", status, body)
	}

	// 写边时不校验 tier 归属。
	base := "/admin/service-models/" + itoa(svc.ID) + "/targets"
	status, body = doRequest(t, srv, http.MethodPost, base, token, map[string]any{
		"provider_model_id": upA, "priority": 0, "enabled": true,
	})
	assertStatus(t, status, http.StatusCreated, body)
	target := mustDecode[targetTierResp](t, body)
	if target.Tier != "" {
		t.Fatalf("default tier = %q, want empty", target.Tier)
	}

	putRoute := func(name, args string) (int, []byte) {
		payload := map[string]any{}
		if name != "" {
			payload["name"] = name
		}
		if args != "" {
			payload["routing_strategy_args"] = args
		}
		return doRequest(t, srv, http.MethodPut, "/admin/service-models/"+itoa(svc.ID), token, payload)
	}

	// 启用中的边没标层级：保存被拒，且同一次提交的其他字段不落库。
	status, body = putRoute("renamed", tiersArgs(upA, 0))
	wantTierError := func(tier string) string {
		return fmt.Sprintf("invalid config: tier of target %d (provider_model_id %d, tier %q) is not defined",
			target.ID, upA, tier)
	}
	if status != http.StatusBadRequest || decodeError(t, body).Error.Message != wantTierError("") {
		t.Fatalf("save with unlabeled target = %d %s", status, body)
	}
	status, body = doRequest(t, srv, http.MethodGet, "/admin/service-models/"+itoa(svc.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[serviceModelResp](t, body); got.Name != "tier-route" {
		t.Fatalf("name after rejected save = %q, want tier-route", got.Name)
	}

	// 未定义层级同样被拒（写边本身仍成功）。
	status, body = doRequest(t, srv, http.MethodPut, base+"/"+itoa(target.ID), token, map[string]any{
		"tier": "gold",
	})
	assertStatus(t, status, http.StatusOK, body)
	status, body = putRoute("", tiersArgs(upA, 0))
	if status != http.StatusBadRequest || decodeError(t, body).Error.Message != wantTierError("gold") {
		t.Fatalf("save with undefined target tier = %d %s", status, body)
	}

	// 合法层级 + 禁用边可不标层级。
	status, body = doRequest(t, srv, http.MethodPut, base+"/"+itoa(target.ID), token, map[string]any{
		"tier": "simple",
	})
	assertStatus(t, status, http.StatusOK, body)
	status, body = doRequest(t, srv, http.MethodPost, base, token, map[string]any{
		"provider_model_id": upB, "priority": 1, "enabled": false, "tier": "unknown",
	})
	assertStatus(t, status, http.StatusCreated, body)
	status, body = putRoute("", tiersArgs(upA, 0))
	assertStatus(t, status, http.StatusOK, body)

	// 默认模型必须是本路由的某条边（含禁用边）。
	status, body = putRoute("", tiersArgs(upA, upC))
	if status != http.StatusBadRequest ||
		decodeError(t, body).Error.Message != "invalid config: default_model_id must be a target of this route" {
		t.Fatalf("save with non-target default = %d %s", status, body)
	}
	status, body = putRoute("", tiersArgs(upA, upB))
	assertStatus(t, status, http.StatusOK, body)

	// 无 tiers 的旧配置不触发该轮校验。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
		"name": "legacy-route", "routing_strategy": "decision",
		"routing_strategy_args": `{"decision_model_id":` + itoa(upA) + `}`,
	})
	assertStatus(t, status, http.StatusCreated, body)
	legacy := mustDecode[serviceModelResp](t, body)
	status, body = doRequest(t, srv, http.MethodPost,
		"/admin/service-models/"+itoa(legacy.ID)+"/targets", token, map[string]any{
			"provider_model_id": upA,
		})
	assertStatus(t, status, http.StatusCreated, body)
	status, body = doRequest(t, srv, http.MethodPut, "/admin/service-models/"+itoa(legacy.ID), token,
		map[string]any{"routing_strategy_args": `{"decision_model_id":` + itoa(upA) + `}`})
	assertStatus(t, status, http.StatusOK, body)
}

func TestServiceModelTierImport(t *testing.T) {
	t.Run("valid real and dry-run", func(t *testing.T) {
		for _, dryRun := range []bool{false, true} {
			withTierTestStrategies(t)
			srv, store, token := newAdminServer(t)
			upA := createModel(t, srv, token, "up-import-a", model.ModelTypeOpenAI)
			args := `{"decision_model_id":` + itoa(upA) +
				`,"tiers":[{"id":"simple","name":"SIMPLE"},{"id":"complex","name":"COMPLEX"}]` +
				`,"fallback_tier":"simple","default_model_id":` + itoa(upA) + `}`
			resp, _ := runImport(t, srv, token, map[string]any{
				"dry_run": dryRun,
				"service_models": []map[string]any{ // renamed:asserts-absence
					{"name": "import-tiered", "routing_strategy": "decision", "routing_strategy_args": args},
				},
				"targets": []map[string]any{
					{"service_model": "import-tiered", "provider": "mock", "model_id": "up-import-a",
						"priority": 0, "enabled": true, "tier": "  simple  "},
				},
			})
			if want := (importSummaryResp{Created: 2}); resp.Summary != want {
				t.Fatalf("dryRun=%v summary = %+v, want %+v (details=%+v)",
					dryRun, resp.Summary, want, resp.Details)
			}
			services, err := store.ListServiceModels(context.Background())
			if err != nil {
				t.Fatalf("ListServiceModels: %v", err)
			}
			svc := findServiceModel(services, "import-tiered")
			if dryRun {
				if svc != nil {
					t.Fatalf("dry run persisted service model: %+v", svc)
				}
				continue
			}
			if svc == nil {
				t.Fatalf("service model not persisted")
			}
			targets, err := store.ListAIModelTargets(context.Background(), svc.ID)
			if err != nil || len(targets) != 1 {
				t.Fatalf("targets = %+v, err = %v", targets, err)
			}
			if targets[0].Tier != "simple" {
				t.Fatalf("imported target tier = %q, want simple", targets[0].Tier)
			}
		}
	})

	t.Run("undefined tier rejected real and dry-run", func(t *testing.T) {
		for _, dryRun := range []bool{false, true} {
			withTierTestStrategies(t)
			srv, store, token := newAdminServer(t)
			upA := createModel(t, srv, token, "up-import-b", model.ModelTypeOpenAI)
			args := `{"decision_model_id":` + itoa(upA) + `,` +
				`"tiers":[{"id":"simple","name":"SIMPLE"}],"fallback_tier":"simple"}`
			resp, _ := runImport(t, srv, token, map[string]any{
				"dry_run": dryRun,
				"service_models": []map[string]any{ // renamed:asserts-absence
					{"name": "import-bad-tier", "routing_strategy": "decision", "routing_strategy_args": args},
				},
				"targets": []map[string]any{
					{"service_model": "import-bad-tier", "provider": "mock", "model_id": "up-import-b",
						"tier": "missing"},
				},
			})
			d := findDetail(t, resp, "service_model", "import-bad-tier")
			if d.Action != "error" ||
				d.Message != fmt.Sprintf("invalid config: tier of target 0 (provider_model_id %s, tier %q) is not defined",
					itoa(upA), "missing") {
				t.Fatalf("dryRun=%v detail = %+v", dryRun, d)
			}
			services, err := store.ListServiceModels(context.Background())
			if err != nil {
				t.Fatalf("ListServiceModels: %v", err)
			}
			if findServiceModel(services, "import-bad-tier") != nil {
				t.Fatalf("dryRun=%v persisted bad service model", dryRun)
			}
		}
	})

	t.Run("default model must be imported target", func(t *testing.T) {
		for _, dryRun := range []bool{false, true} {
			withTierTestStrategies(t)
			srv, store, token := newAdminServer(t)
			upA := createModel(t, srv, token, "up-import-c", model.ModelTypeOpenAI)
			args := `{"decision_model_id":` + itoa(upA) +
				`,"tiers":[{"id":"simple","name":"SIMPLE"}],"fallback_tier":"simple","default_model_id":999999}`
			resp, _ := runImport(t, srv, token, map[string]any{
				"dry_run": dryRun,
				"service_models": []map[string]any{ // renamed:asserts-absence
					{"name": "import-bad-default", "routing_strategy": "decision", "routing_strategy_args": args},
				},
				"targets": []map[string]any{
					{"service_model": "import-bad-default", "provider": "mock", "model_id": "up-import-c",
						"tier": "simple"},
				},
			})
			d := findDetail(t, resp, "service_model", "import-bad-default")
			if d.Action != "error" ||
				d.Message != "invalid config: default_model_id must be a target of this route" {
				t.Fatalf("dryRun=%v detail = %+v", dryRun, d)
			}
			services, err := store.ListServiceModels(context.Background())
			if err != nil {
				t.Fatalf("ListServiceModels: %v", err)
			}
			if findServiceModel(services, "import-bad-default") != nil {
				t.Fatalf("dryRun=%v persisted bad default service model", dryRun)
			}
		}
	})

	t.Run("import target tier length", func(t *testing.T) {
		withTierTestStrategies(t)
		srv, store, token := newAdminServer(t)
		createModel(t, srv, token, "up-import-d", model.ModelTypeOpenAI)
		resp, _ := runImport(t, srv, token, map[string]any{
			"dry_run": false,
			"service_models": []map[string]any{ // renamed:asserts-absence
				{"name": "import-simple", "routing_strategy": "simple-shuffle", "routing_strategy_args": "{}"},
			},
			"targets": []map[string]any{
				{"service_model": "import-simple", "provider": "mock", "model_id": "up-import-d",
					"tier": strings.Repeat("y", 65)},
			},
		})
		d := findDetail(t, resp, "target", "import-simple→mock/up-import-d")
		if d.Action != "error" || d.Message != "tier must not exceed 64 characters" {
			t.Fatalf("target detail = %+v", d)
		}
		services, err := store.ListServiceModels(context.Background())
		if err != nil {
			t.Fatalf("ListServiceModels: %v", err)
		}
		svc := findServiceModel(services, "import-simple")
		if svc == nil {
			t.Fatalf("service model not persisted")
		}
		targets, err := store.ListAIModelTargets(context.Background(), svc.ID)
		if err != nil || len(targets) != 0 {
			t.Fatalf("targets = %+v, err = %v", targets, err)
		}
	})

	t.Run("target only import allows undefined tier until route save", func(t *testing.T) {
		withTierTestStrategies(t)
		srv, store, token := newAdminServer(t)
		upA := createModel(t, srv, token, "up-import-e", model.ModelTypeOpenAI)
		createModel(t, srv, token, "up-import-f", model.ModelTypeOpenAI)
		status, body := doRequest(t, srv, http.MethodPost, "/admin/service-models", token, map[string]any{
			"name": "import-target-route", "routing_strategy": "decision",
			"routing_strategy_args": tiersArgs(upA, 0),
		})
		assertStatus(t, status, http.StatusCreated, body)
		resp, _ := runImport(t, srv, token, map[string]any{
			"dry_run": false,
			"targets": []map[string]any{
				{"service_model": "import-target-route", "provider": "mock", "model_id": "up-import-e",
					"tier": "missing"},
				{"service_model": "import-target-route", "provider": "mock", "model_id": "up-import-f",
					"tier": ""},
			},
		})
		for _, ref := range []string{"import-target-route→mock/up-import-e", "import-target-route→mock/up-import-f"} {
			if d := findDetail(t, resp, "target", ref); d.Action != "created" {
				t.Fatalf("target detail %s = %+v, want created", ref, d)
			}
		}
		services, err := store.ListServiceModels(context.Background())
		if err != nil {
			t.Fatalf("ListServiceModels: %v", err)
		}
		svc := findServiceModel(services, "import-target-route")
		if svc == nil {
			t.Fatalf("route not persisted")
		}
		targets, err := store.ListAIModelTargets(context.Background(), svc.ID)
		if err != nil {
			t.Fatalf("ListAIModelTargets: %v", err)
		}
		if len(targets) != 2 {
			t.Fatalf("targets = %+v, want 2 imported targets", targets)
		}
		// 层级归属只在保存服务模型时校验。
		status, body = doRequest(t, srv, http.MethodPut, "/admin/service-models/"+itoa(svc.ID), token,
			map[string]any{"routing_strategy_args": tiersArgs(upA, 0)})
		if status != http.StatusBadRequest || !strings.Contains(string(body), "is not defined") {
			t.Fatalf("save route with unlabeled targets = %d %s", status, body)
		}
	})
}
