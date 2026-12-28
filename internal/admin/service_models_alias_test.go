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

// 下游模型别名的管理面与导入契约：创建/更新/清空/列表回显、命名空间冲突与导入校验。

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// aliasServiceModelResp 只取别名用例关心的字段；aliases 未配置时必须回显空数组而非 null。
type aliasServiceModelResp struct {
	ID      uint     `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

type aliasServiceModelListResp struct {
	ServiceModels []aliasServiceModelResp `json:"service_models"` // renamed:asserts-absence
}

// aliasServiceModelBody 构造一份带别名的合法下游模型创建请求（decision 策略的最小配置）。
func aliasServiceModelBody(name string, aliases ...string) map[string]any {
	body := serviceModelBody(name)
	body["aliases"] = aliases
	return body
}

// importAliasRow 构造一份带别名的合法下游模型导入条目。
func importAliasRow(name string, aliases ...string) map[string]any {
	row := map[string]any{
		"name":                  name,
		"routing_strategy":      "decision",
		"routing_strategy_args": `{"decision_model_id":1}`,
	}
	if len(aliases) > 0 {
		row["aliases"] = aliases
	}
	return row
}

// importAliasPayload 构造只含下游模型段的导入载荷。
func importAliasPayload(dryRun bool, rows ...map[string]any) map[string]any {
	return map[string]any{
		"dry_run":        dryRun,
		"service_models": rows, // renamed:asserts-absence
	}
}

// assertAliases 断言别名切片与期望一致。
func assertAliases(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("aliases = %v, want %v", got, want)
	}
}

// findAliasServiceModel 按名字在列表响应中查找下游模型。
func findAliasServiceModel(t *testing.T, rows []aliasServiceModelResp, name string) aliasServiceModelResp {
	t.Helper()
	for _, row := range rows {
		if row.Name == name {
			return row
		}
	}
	t.Fatalf("service model %q not found in %+v", name, rows)
	return aliasServiceModelResp{}
}

func TestServiceModelAliasCreateUpdateList(t *testing.T) {
	withStrategies(t)
	srv, _, token := newAdminServer(t)
	const path = "/admin/service-models"

	// 创建：别名 trim 后保序，响应直接回显规范化后的别名。
	status, body := doRequest(t, srv, http.MethodPost, path, token,
		aliasServiceModelBody("primary", " Legacy ", "v1/x"))
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[aliasServiceModelResp](t, body)
	assertAliases(t, created.Aliases, []string{"Legacy", "v1/x"})

	// 列表回显别名。
	status, body = doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[aliasServiceModelListResp](t, body)
	assertAliases(t, findAliasServiceModel(t, list.ServiceModels, "primary").Aliases,
		[]string{"Legacy", "v1/x"})

	resource := path + "/" + itoa(created.ID)
	// 更新：整体替换别名数组。
	status, body = doRequest(t, srv, http.MethodPut, resource, token,
		map[string]any{"aliases": []string{" Next ", "v2"}})
	assertStatus(t, status, http.StatusOK, body)
	assertAliases(t, mustDecode[aliasServiceModelResp](t, body).Aliases, []string{"Next", "v2"})

	// 空数组清空，且响应中 aliases 仍是空数组、不是 null。
	status, body = doRequest(t, srv, http.MethodPut, resource, token,
		map[string]any{"aliases": []string{}})
	assertStatus(t, status, http.StatusOK, body)
	raw := mustDecode[map[string]any](t, body)
	cleared, ok := raw["aliases"].([]any)
	if !ok || len(cleared) != 0 {
		t.Fatalf("cleared aliases = %v (%T), want a present empty array, body: %s", raw["aliases"], raw["aliases"], body)
	}

	// 不传 aliases 时保持不变：先设回一个别名，再只改 display_name。
	status, body = doRequest(t, srv, http.MethodPut, resource, token,
		map[string]any{"aliases": []string{"Kept"}})
	assertStatus(t, status, http.StatusOK, body)
	assertAliases(t, mustDecode[aliasServiceModelResp](t, body).Aliases, []string{"Kept"})
	status, body = doRequest(t, srv, http.MethodPut, resource, token,
		map[string]any{"display_name": "Renamed"})
	assertStatus(t, status, http.StatusOK, body)
	assertAliases(t, mustDecode[aliasServiceModelResp](t, body).Aliases, []string{"Kept"})
	status, body = doRequest(t, srv, http.MethodGet, path, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	assertAliases(t, findAliasServiceModel(t, mustDecode[aliasServiceModelListResp](t, body).ServiceModels,
		"primary").Aliases, []string{"Kept"})

	// 未配置的模型也回显空数组而非 null。
	status, body = doRequest(t, srv, http.MethodPost, path, token, serviceModelBody("no-aliases"))
	assertStatus(t, status, http.StatusCreated, body)
	raw = mustDecode[map[string]any](t, body)
	if empty, ok := raw["aliases"].([]any); !ok || len(empty) != 0 {
		t.Fatalf("unset aliases = %v (%T), want a present empty array, body: %s", raw["aliases"], raw["aliases"], body)
	}
}

func TestServiceModelAliasConflicts(t *testing.T) {
	withStrategies(t)
	srv, _, token := newAdminServer(t)
	const path = "/admin/service-models"

	// 停用模型同样占住命名空间。
	disabled := serviceModelBody("Disabled-One")
	disabled["enabled"] = false
	createServiceModelBody(t, srv, token, disabled)

	// 别名撞既有（停用）模型规范名 → 400 且文案含 conflicts。
	status, body := doRequest(t, srv, http.MethodPost, path, token,
		aliasServiceModelBody("candidate", "DISABLED:ONE"))
	assertStatus(t, status, http.StatusBadRequest, body)
	if !strings.Contains(string(body), "conflicts") {
		t.Fatalf("conflict body = %s, want an English conflict message", body)
	}

	// 同一数组内归一化后重复 → 400。
	status, body = doRequest(t, srv, http.MethodPost, path, token,
		aliasServiceModelBody("self-dup", "dup", " DUP "))
	assertStatus(t, status, http.StatusBadRequest, body)

	// 别名撞另一模型的别名 → 400。
	createServiceModelBody(t, srv, token, aliasServiceModelBody("holder", "Taken-Alias"))
	status, body = doRequest(t, srv, http.MethodPost, path, token,
		aliasServiceModelBody("alias-clash", "taken:alias"))
	assertStatus(t, status, http.StatusBadRequest, body)
	if !strings.Contains(string(body), "conflicts") {
		t.Fatalf("alias clash body = %s, want an English conflict message", body)
	}

	// 规范名改成另一模型的别名 → 400 且原行不变。
	other := createServiceModelBody(t, srv, token, serviceModelBody("other"))
	status, body = doRequest(t, srv, http.MethodPut, path+"/"+itoa(other.ID), token,
		map[string]any{"name": "Taken:Alias"})
	assertStatus(t, status, http.StatusBadRequest, body)
	if !strings.Contains(string(body), "conflicts") {
		t.Fatalf("rename clash body = %s, want an English conflict message", body)
	}
	status, body = doRequest(t, srv, http.MethodGet, path+"/"+itoa(other.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[aliasServiceModelResp](t, body); got.Name != "other" {
		t.Fatalf("name changed by rejected update: %+v", got)
	}
}

func TestImportServiceModelsAliases(t *testing.T) {
	withStrategies(t)
	srv, store, token := newAdminServer(t)

	payload := map[string]any{
		"service_models": []map[string]any{ // renamed:asserts-absence
			{
				"name": "import-primary", "routing_strategy": "decision",
				"routing_strategy_args": `{"decision_model_id":1}`,
				"aliases":               []string{" Legacy ", "v1/x"},
			},
			{
				"name": "bad-empty", "routing_strategy": "decision",
				"routing_strategy_args": `{"decision_model_id":1}`,
				"aliases":               []string{""},
			},
			{
				"name": "bad-duplicate", "routing_strategy": "decision",
				"routing_strategy_args": `{"decision_model_id":1}`,
				"aliases":               []string{"dup", " DUP "},
			},
		},
	}
	status, body := doRequest(t, srv, http.MethodPost, "/admin/import", token, payload)
	assertStatus(t, status, http.StatusOK, body)
	resp := mustDecode[importResp](t, body)
	if resp.Summary.Created != 1 || resp.Summary.Errors != 2 {
		t.Fatalf("summary = %+v, want created 1 / errors 2 (details=%+v)", resp.Summary, resp.Details)
	}
	if d := findDetail(t, resp, "service_model", "import-primary"); d.Action != "created" {
		t.Fatalf("valid entry detail = %+v, want created", d)
	}
	for _, name := range []string{"bad-empty", "bad-duplicate"} {
		d := findDetail(t, resp, "service_model", name)
		if d.Action != "error" || !strings.Contains(d.Message, "alias") {
			t.Fatalf("%s detail = %+v, want an English alias error", name, d)
		}
	}

	// 合法条目落库且别名可从列表读出；非法条目不落库。
	status, body = doRequest(t, srv, http.MethodGet, "/admin/service-models", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[aliasServiceModelListResp](t, body)
	if len(list.ServiceModels) != 1 {
		t.Fatalf("service models = %+v, want only import-primary", list.ServiceModels)
	}
	assertAliases(t, findAliasServiceModel(t, list.ServiceModels, "import-primary").Aliases,
		[]string{"Legacy", "v1/x"})
	services, err := store.ListServiceModels(context.Background())
	if err != nil {
		t.Fatalf("ListServiceModels: %v", err)
	}
	if len(services) != 1 || services[0].Name != "import-primary" {
		t.Fatalf("stored service models = %+v, want only import-primary", services)
	}
}

// TestImportDryRunAliasConflictsWithStoredAlias dry-run 必须校验库内别名命名空间，
// 与真实导入同口径报错，且错误详情不暴露内部哨兵。
func TestImportDryRunAliasConflictsWithStoredAlias(t *testing.T) {
	withStrategies(t)
	srv, store, token := newAdminServer(t)
	createServiceModelBody(t, srv, token, aliasServiceModelBody("holder", "Taken-Alias"))

	for _, dryRun := range []bool{true, false} {
		resp, body := runImport(t, srv, token,
			importAliasPayload(dryRun, importAliasRow("candidate", "taken:alias")))
		if resp.Summary.Created != 0 || resp.Summary.Errors != 1 {
			t.Fatalf("dry_run=%v summary = %+v, want created 0 / errors 1 (body=%s)",
				dryRun, resp.Summary, body)
		}
		d := findDetail(t, resp, "service_model", "candidate")
		if d.Action != "error" || !strings.Contains(d.Message, "conflicts") {
			t.Fatalf("dry_run=%v detail = %+v, want an English conflict error", dryRun, d)
		}
		if strings.Contains(d.Message, ": service model alias conflict") {
			t.Fatalf("dry_run=%v detail leaks the internal sentinel: %+v", dryRun, d)
		}
	}
	services, err := store.ListServiceModels(context.Background())
	if err != nil {
		t.Fatalf("ListServiceModels: %v", err)
	}
	if len(services) != 1 || services[0].Name != "holder" {
		t.Fatalf("stored service models = %+v, want only holder", services)
	}
}

// TestImportDryRunAliasConflictsWithinPayload dry-run 已计划但尚未落库的行
// 也要与后续行做同口径的命名空间校验，冲突行不得记为 created。
func TestImportDryRunAliasConflictsWithinPayload(t *testing.T) {
	withStrategies(t)

	for _, tc := range []struct {
		name    string
		second  map[string]any
		ref     string
		wantMsg string
	}{
		{
			name: "alias vs planned alias", second: importAliasRow("second", "SHARED/alias"),
			ref: "second", wantMsg: `alias "SHARED/alias" conflicts`,
		},
		{
			name: "canonical name vs planned alias", second: importAliasRow("shared:alias"),
			ref: "shared:alias", wantMsg: `name "shared-alias" conflicts`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, token := newAdminServer(t)
			rows := []map[string]any{importAliasRow("first", "Shared-Alias"), tc.second}
			resp, body := runImport(t, srv, token, importAliasPayload(true, rows...))
			if resp.Summary.Created != 1 || resp.Summary.Errors != 1 {
				t.Fatalf("summary = %+v, want created 1 / errors 1 (body=%s)", resp.Summary, body)
			}
			d := findDetail(t, resp, "service_model", tc.ref)
			if d.Action != "error" || !strings.Contains(d.Message, tc.wantMsg) {
				t.Fatalf("conflicting detail = %+v, want error with %q", d, tc.wantMsg)
			}
			if n := countDetails(resp, "service_model", "created"); n != 1 {
				t.Fatalf("created service_model details = %d, want 1 (details=%+v)", n, resp.Details)
			}

			// 同一 payload 真实导入的冲突文案必须与 dry-run 一致。
			real, body := runImport(t, srv, token, importAliasPayload(false, rows...))
			if real.Summary.Created != 1 || real.Summary.Errors != 1 {
				t.Fatalf("real import summary = %+v, want created 1 / errors 1 (body=%s)", real.Summary, body)
			}
			if got := findDetail(t, real, "service_model", tc.ref); got.Action != "error" || got.Message != d.Message {
				t.Fatalf("real import detail = %+v, want same error message as dry-run %q", got, d.Message)
			}
		})
	}
}

// TestImportDryRunValidAliasStillCreated 合法别名的 dry-run 仍按 created 计划，且不写库。
func TestImportDryRunValidAliasStillCreated(t *testing.T) {
	withStrategies(t)
	srv, store, token := newAdminServer(t)

	resp, body := runImport(t, srv, token,
		importAliasPayload(true, importAliasRow("fresh", " Fresh-Alias ")))
	if resp.Summary.Created != 1 || resp.Summary.Errors != 0 {
		t.Fatalf("summary = %+v, want created 1 / errors 0 (body=%s)", resp.Summary, body)
	}
	if d := findDetail(t, resp, "service_model", "fresh"); d.Action != "created" {
		t.Fatalf("valid entry detail = %+v, want created", d)
	}
	services, err := store.ListServiceModels(context.Background())
	if err != nil {
		t.Fatalf("ListServiceModels: %v", err)
	}
	if len(services) != 0 {
		t.Fatalf("dry-run wrote service models to db: %+v", services)
	}
}
