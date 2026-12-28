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
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// loadAuditRows 按条件读取存储层审计行（倒序）。
func loadAuditRows(t *testing.T, store *model.Store, f model.AdminAuditLogFilter) []model.AdminAuditLog {
	t.Helper()
	rows, _, err := store.ListAdminAuditLogs(context.Background(), f)
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	return rows
}

// decodeAuditChanges 解析审计行的 changes JSON。
func decodeAuditChanges(t *testing.T, row model.AdminAuditLog) []map[string]any {
	t.Helper()
	var changes []map[string]any
	if err := json.Unmarshal([]byte(row.ChangesJSON), &changes); err != nil {
		t.Fatalf("decode changes json: %v, raw: %s", err, row.ChangesJSON)
	}
	return changes
}

// auditChangeByField 从 changes 中按字段名取出一条差异，找不到即失败。
func auditChangeByField(t *testing.T, changes []map[string]any, field string) map[string]any {
	t.Helper()
	for _, change := range changes {
		if change["field"] == field {
			return change
		}
	}
	t.Fatalf("missing audit change for field %q in %+v", field, changes)
	return nil
}

// TestAuditUserRoleChange 断言改角色写入审计行：操作者、资源标识与 role 的 before/after。
func TestAuditUserRoleChange(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	uid, _ := seedUser(t, store, "alice", model.RoleUser, true)

	status, body := doRequest(t, srv, http.MethodPut, "/admin/users/"+itoa(uid), adminToken, map[string]any{
		"role": model.RoleAdmin,
	})
	assertStatus(t, status, http.StatusOK, body)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action:       "update",
		ResourceType: "user",
		ResourceID:   uid,
	})
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ActorUsername != "root" {
		t.Errorf("actor_username = %q, want root", row.ActorUsername)
	}
	if row.Action != "update" || row.ResourceType != "user" {
		t.Errorf("action/resource_type = %q/%q", row.Action, row.ResourceType)
	}
	if row.ResourceID != uid {
		t.Errorf("resource_id = %d, want %d", row.ResourceID, uid)
	}
	if row.ResourceName != "alice" {
		t.Errorf("resource_name = %q, want alice", row.ResourceName)
	}
	if row.Method != http.MethodPut || row.Path != "/admin/users/"+itoa(uid) || row.StatusCode != http.StatusOK {
		t.Errorf("request meta = %s %s %d", row.Method, row.Path, row.StatusCode)
	}

	changes := decodeAuditChanges(t, row)
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want 1 role change", changes)
	}
	change := changes[0]
	if change["field"] != "role" || change["before"] != model.RoleUser || change["after"] != model.RoleAdmin {
		t.Errorf("role change = %+v, want before=user after=admin", change)
	}
}

// TestAuditCredentialSecretMasked 断言创建凭据的审计行不含明文密钥且以 *** 掩码。
func TestAuditCredentialSecretMasked(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/credentials", adminToken, map[string]any{
		"name": "cred-a",
		"secrets": []map[string]any{
			{"key": "Authorization", "value": "Bearer top-secret"},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[struct {
		ID   uint   `json:"id"`
		Name string `json:"name"`
	}](t, body)
	if created.ID == 0 || created.Name != "cred-a" {
		t.Fatalf("create response = %+v", created)
	}

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action:       "create",
		ResourceType: "credential",
		ResourceID:   created.ID,
	})
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ResourceName != "cred-a" {
		t.Errorf("resource_name = %q, want cred-a", row.ResourceName)
	}
	if strings.Contains(row.ChangesJSON, "top-secret") {
		t.Errorf("audit changes leaked plaintext secret: %s", row.ChangesJSON)
	}
	if !strings.Contains(row.ChangesJSON, `"***"`) {
		t.Errorf("audit changes should mask secret with ***: %s", row.ChangesJSON)
	}
}

// TestAuditKeyRotateNoToken 断言创建与轮换密钥的审计行均不出现明文 token，且轮换 changes 为空。
func TestAuditKeyRotateNoToken(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ownerID := seedOwner(t, store)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/keys", adminToken, map[string]any{
		"name":    "prod-key",
		"user_id": ownerID,
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[keyResp](t, body)
	if created.ID == 0 || created.Token == "" {
		t.Fatalf("create response missing id/token: %+v", created)
	}

	status, body = doRequest(t, srv, http.MethodPost, "/admin/keys/"+itoa(created.ID)+"/rotate", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	rotated := mustDecode[keyResp](t, body)
	if rotated.Token == "" || rotated.Token == created.Token {
		t.Fatalf("rotate response token invalid: created=%q rotated=%q", created.Token, rotated.Token)
	}

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		ResourceType: "api_key",
		ResourceID:   created.ID,
	})
	if len(rows) != 2 {
		t.Fatalf("audit rows = %d, want 2 (create + rotate)", len(rows))
	}
	byAction := make(map[string]model.AdminAuditLog, len(rows))
	for _, row := range rows {
		byAction[row.Action] = row
	}
	createRow, ok := byAction["create"]
	if !ok {
		t.Fatalf("missing create audit row: %+v", rows)
	}
	rotateRow, ok := byAction["rotate"]
	if !ok {
		t.Fatalf("missing rotate audit row: %+v", rows)
	}
	if createRow.ResourceName != "prod-key" || rotateRow.ResourceName != "prod-key" {
		t.Errorf("resource_name = %q/%q, want prod-key", createRow.ResourceName, rotateRow.ResourceName)
	}
	if strings.Contains(createRow.ChangesJSON, created.Token) {
		t.Errorf("create audit changes leaked token: %s", createRow.ChangesJSON)
	}
	if strings.Contains(rotateRow.ChangesJSON, created.Token) ||
		strings.Contains(rotateRow.ChangesJSON, rotated.Token) {
		t.Errorf("rotate audit changes leaked token: %s", rotateRow.ChangesJSON)
	}
	if rotateRow.ChangesJSON != "[]" {
		t.Errorf("rotate changes = %s, want []", rotateRow.ChangesJSON)
	}
	if len(decodeAuditChanges(t, createRow)) == 0 {
		t.Errorf("create audit changes should describe key fields: %s", createRow.ChangesJSON)
	}
}

// TestAuditKeyCreateRecordsModelRateLimits 断言创建密钥时按模型限流写进审计字段。
func TestAuditKeyCreateRecordsModelRateLimits(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ownerID := seedOwner(t, store)
	createServiceModel(t, srv, adminToken, "svc-audit")

	status, body := doRequest(t, srv, http.MethodPost, "/admin/keys", adminToken, map[string]any{
		"name":            "limited-key",
		"user_id":         ownerID,
		"model_rpm_limit": map[string]int{"svc-audit": 5},
		"model_tpm_limit": map[string]int{"svc-audit": 50},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[keyResp](t, body)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action:       "create",
		ResourceType: "api_key",
		ResourceID:   created.ID,
	})
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	change := auditChangeByField(t, decodeAuditChanges(t, rows[0]), "model_rate_limits")
	if change["before"] != nil {
		t.Errorf("model_rate_limits before = %v, want nil", change["before"])
	}
	after, ok := change["after"].([]any)
	if !ok || len(after) != 1 {
		t.Fatalf("model_rate_limits after = %#v, want one row", change["after"])
	}
	row, ok := after[0].(map[string]any)
	if !ok {
		t.Fatalf("model_rate_limits row = %#v", after[0])
	}
	if row["service_model_id"] == nil || row["rpm_limit"] != float64(5) || row["tpm_limit"] != float64(50) {
		t.Errorf("model_rate_limits row = %#v", row)
	}
}

// TestAuditProviderModelLifecycle 断言上游模型创建、更新、删除分别落审计行，
// 且 custom_http_headers 的敏感值被脱敏。
func TestAuditProviderModelLifecycle(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/provider-models", adminToken, map[string]any{
		"provider":       "mock",
		"model_id":       "audit-model",
		"model_name":     "Audit Model",
		"url":            "https://upstream.example/v1",
		"protocol_types": []string{model.ModelTypeOpenAI},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[modelResp](t, body)

	status, body = doRequest(t, srv, http.MethodPut, "/admin/provider-models/"+itoa(created.ID), adminToken, map[string]any{
		"custom_http_headers": map[string]string{"X-Tenant-Secret": "super-secret-header"},
	})
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/provider-models/"+itoa(created.ID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		ResourceType: "provider_model",
		ResourceID:   created.ID,
	})
	if len(rows) != 3 {
		t.Fatalf("audit rows = %d, want 3 (create + update + delete)", len(rows))
	}
	byAction := make(map[string]model.AdminAuditLog, len(rows))
	for _, row := range rows {
		byAction[row.Action] = row
	}
	createRow, ok := byAction["create"]
	if !ok {
		t.Fatalf("missing create audit row: %+v", rows)
	}
	updateRow, ok := byAction["update"]
	if !ok {
		t.Fatalf("missing update audit row: %+v", rows)
	}
	deleteRow, ok := byAction["delete"]
	if !ok {
		t.Fatalf("missing delete audit row: %+v", rows)
	}
	for _, row := range []model.AdminAuditLog{createRow, updateRow, deleteRow} {
		if row.ResourceType != "provider_model" || row.ResourceID != created.ID {
			t.Errorf("resource = %q/%d, want provider_model/%d", row.ResourceType, row.ResourceID, created.ID)
		}
		if row.ResourceName != "Audit Model" {
			t.Errorf("resource_name = %q, want Audit Model", row.ResourceName)
		}
	}
	if createRow.Method != http.MethodPost || updateRow.Method != http.MethodPut || deleteRow.Method != http.MethodDelete {
		t.Errorf("methods = %s/%s/%s", createRow.Method, updateRow.Method, deleteRow.Method)
	}

	createChanges := decodeAuditChanges(t, createRow)
	nameChange := auditChangeByField(t, createChanges, "model_name")
	if nameChange["before"] != nil || nameChange["after"] != "Audit Model" {
		t.Errorf("model_name change = %+v", nameChange)
	}

	updateChanges := decodeAuditChanges(t, updateRow)
	headerChange := auditChangeByField(t, updateChanges, "custom_http_headers")
	if headerChange["before"] != "***" || headerChange["after"] != "***" {
		t.Errorf("custom_http_headers change = %+v, want masked both sides", headerChange)
	}
	if strings.Contains(updateRow.ChangesJSON, "super-secret-header") {
		t.Errorf("update audit changes leaked header secret: %s", updateRow.ChangesJSON)
	}
	if deleteRow.ChangesJSON != "[]" {
		t.Errorf("delete changes = %s, want []", deleteRow.ChangesJSON)
	}
}

// TestAuditProviderGroupPriceAndVariant 断言模型组价目的建/纠错/删与组变体新建的审计资源身份与变化摘要。
func TestAuditProviderGroupPriceAndVariant(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	c1 := createCredential(t, srv, adminToken, "grp-audit-1", []map[string]any{
		headerSecret("api_key", "sk-grp-audit-1"),
	}, nil)
	c2 := createCredential(t, srv, adminToken, "grp-audit-2", []map[string]any{
		headerSecret("api_key", "sk-grp-audit-2"),
	}, nil)

	status, raw := doRequest(t, srv, http.MethodPost, "/admin/provider-model-groups", adminToken,
		createGroupReqForModel("audit-group", []uint{c1.ID}))
	assertStatus(t, status, http.StatusCreated, raw)
	groupModels := mustDecode[modelGroupResp](t, raw).Models
	if len(groupModels) != 1 {
		t.Fatalf("group models = %+v", groupModels)
	}
	repID := groupModels[0].ID

	groupRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "create", ResourceType: "provider_model_group", ResourceID: repID,
	})
	if len(groupRows) != 1 {
		t.Fatalf("group audit rows = %d, want 1", len(groupRows))
	}
	if groupRows[0].ResourceName != "openai/audit-group" {
		t.Errorf("group resource_name = %q, want openai/audit-group", groupRows[0].ResourceName)
	}

	effective := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	priceBody := map[string]any{
		"effective_at": effective, "currency": "USD", "peak_hours": "{}",
		"base": map[string]any{
			"input_nanos": "1", "output_nanos": "2", "cache_read_nanos": "0", "cache_write_nanos": "0",
		},
		"rates": []map[string]any{},
	}
	groupPricesPath := "/admin/provider-model-groups/" + itoa(repID) + "/prices"
	status, raw = doRequest(t, srv, http.MethodPost, groupPricesPath, adminToken, priceBody)
	assertStatus(t, status, http.StatusCreated, raw)

	status, raw = doRequest(t, srv, http.MethodGet, "/admin/provider-models/"+itoa(repID)+"/prices", adminToken, nil)
	assertStatus(t, status, http.StatusOK, raw)
	priceID := mustDecode[priceListResp](t, raw).Prices[0].ID
	if priceID == 0 {
		t.Fatalf("created group price id = 0")
	}

	createPriceRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "create", ResourceType: "provider_model_group_price", ResourceID: repID,
	})
	if len(createPriceRows) != 1 {
		t.Fatalf("group price create audit rows = %d, want 1", len(createPriceRows))
	}
	priceChange := auditChangeByField(t, decodeAuditChanges(t, createPriceRows[0]), "price_id")
	if priceChange["after"] != float64(priceID) {
		t.Errorf("price_id change = %+v, want %d", priceChange, priceID)
	}

	correctPath := groupPricesPath + "/" + itoa(priceID) + "/correct"
	status, raw = doRequest(t, srv, http.MethodPost, correctPath, adminToken, map[string]any{
		"peak_hours": "{}",
		"base": map[string]any{
			"input_nanos": "3", "output_nanos": "4", "cache_write_nanos": "0", "cache_read_nanos": "0",
		},
		"rates": []map[string]any{},
	})
	assertStatus(t, status, http.StatusOK, raw)

	correctRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "correct", ResourceType: "provider_model_group_price", ResourceID: repID,
	})
	if len(correctRows) != 1 {
		t.Fatalf("group price correct audit rows = %d, want 1", len(correctRows))
	}
	correctChanges := decodeAuditChanges(t, correctRows[0])
	if change := auditChangeByField(t, correctChanges, "price_id"); change["after"] != float64(priceID) {
		t.Errorf("price_id correct change = %+v, want after %d", change, priceID)
	}
	if change := auditChangeByField(t, correctChanges, "base"); change["before"] == nil || change["after"] == nil {
		t.Errorf("base change = %+v, want before and after", change)
	}

	status, raw = doRequest(t, srv, http.MethodDelete, groupPricesPath+"/"+itoa(priceID), adminToken, nil)
	assertStatus(t, status, http.StatusOK, raw)

	deleteRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "delete", ResourceType: "provider_model_group_price", ResourceID: repID,
	})
	if len(deleteRows) != 1 {
		t.Fatalf("group price delete audit rows = %d, want 1", len(deleteRows))
	}
	deleteChange := auditChangeByField(t, decodeAuditChanges(t, deleteRows[0]), "price_id")
	if deleteChange["before"] != float64(priceID) {
		t.Errorf("price_id delete change = %+v, want before %d", deleteChange, priceID)
	}

	status, raw = doRequest(t, srv, http.MethodPost, "/admin/provider-model-groups/"+itoa(repID)+"/variants", adminToken,
		map[string]any{"credential_id": c2.ID})
	assertStatus(t, status, http.StatusCreated, raw)
	variant := mustDecode[struct {
		Model modelResp `json:"model"`
	}](t, raw).Model

	variantRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "create", ResourceType: "provider_model", ResourceID: variant.ID,
	})
	if len(variantRows) != 1 {
		t.Fatalf("variant audit rows = %d, want 1", len(variantRows))
	}
	if variantRows[0].ResourceName != variant.ModelName {
		t.Errorf("variant resource_name = %q, want %q", variantRows[0].ResourceName, variant.ModelName)
	}
}

// TestAuditProviderGroupUpdateVariantID 断言以变体行 ID 更新模型组时，
// 审计只记录实际改动的组级字段，不产生虚假的 url/credential_id/enabled 差异。
func TestAuditProviderGroupUpdateVariantID(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	c1 := createCredential(t, srv, adminToken, "grp-update-1", []map[string]any{
		headerSecret("api_key", "[REDACTED]"),
	}, nil)
	c2 := createCredential(t, srv, adminToken, "grp-update-2", []map[string]any{
		headerSecret("api_key", "[REDACTED]"),
	}, nil)

	status, raw := doRequest(t, srv, http.MethodPost, "/admin/provider-model-groups", adminToken,
		createGroupReqForModel("audit-group-update", []uint{c1.ID}))
	assertStatus(t, status, http.StatusCreated, raw)
	rep := mustDecode[modelGroupResp](t, raw).Models[0]

	status, raw = doRequest(t, srv, http.MethodPost, "/admin/provider-model-groups/"+itoa(rep.ID)+"/variants", adminToken,
		map[string]any{
			"credential_id": c2.ID,
			"url":           "https://variant.example/v1",
			"enabled":       false,
		})
	assertStatus(t, status, http.StatusCreated, raw)
	variant := mustDecode[struct {
		Model modelResp `json:"model"`
	}](t, raw).Model
	if variant.URL == rep.URL || variant.CredentialID == rep.CredentialID || variant.Enabled == rep.Enabled {
		t.Fatalf("variant did not differ from representative: variant=%+v rep=%+v", variant, rep)
	}

	status, raw = doRequest(t, srv, http.MethodPut, "/admin/provider-model-groups/"+itoa(variant.ID), adminToken,
		map[string]any{"model_name": "Renamed Group"})
	assertStatus(t, status, http.StatusOK, raw)
	for _, m := range mustDecode[modelGroupResp](t, raw).Models {
		if m.ModelName != "Renamed Group" {
			t.Errorf("model_name = %q, want Renamed Group", m.ModelName)
		}
	}

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "update", ResourceType: "provider_model_group", ResourceID: variant.ID,
	})
	if len(rows) != 1 {
		t.Fatalf("update audit rows = %d, want 1", len(rows))
	}
	changes := decodeAuditChanges(t, rows[0])
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want only model_name", changes)
	}
	if change := changes[0]; change["field"] != "model_name" || change["before"] != "GPT Group" || change["after"] != "Renamed Group" {
		t.Errorf("model_name change = %+v, want before=GPT Group after=Renamed Group", change)
	}
}

// TestAuditServiceTargetUpdate 断言更新服务模型关联边时记录目标资源与实际变化字段。
func TestAuditServiceTargetUpdate(t *testing.T) {
	withStrategies(t)
	srv, store, token := newAdminServer(t)
	svc := createServiceModelBody(t, srv, token, serviceModelBody("svc-audit"))
	upA := createModel(t, srv, token, "up-audit-a", model.ModelTypeOpenAI)

	base := "/admin/service-models/" + itoa(svc.ID) + "/targets"
	status, body := doRequest(t, srv, http.MethodPost, base, token, map[string]any{
		"provider_model_id": upA,
		"priority":          10,
	})
	assertStatus(t, status, http.StatusCreated, body)
	target := mustDecode[serviceModelTargetResp](t, body)

	status, body = doRequest(t, srv, http.MethodPut, base+"/"+itoa(target.ID), token, map[string]any{
		"priority": 1,
		"enabled":  false,
	})
	assertStatus(t, status, http.StatusOK, body)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "update", ResourceType: "service_model_target", ResourceID: target.ID,
	})
	if len(rows) != 1 {
		t.Fatalf("target update audit rows = %d, want 1", len(rows))
	}
	changes := decodeAuditChanges(t, rows[0])
	priority := auditChangeByField(t, changes, "priority")
	if priority["before"] != float64(10) || priority["after"] != float64(1) {
		t.Errorf("priority change = %+v, want 10 -> 1", priority)
	}
	enabled := auditChangeByField(t, changes, "enabled")
	if enabled["before"] != true || enabled["after"] != false {
		t.Errorf("enabled change = %+v, want true -> false", enabled)
	}
}

// TestAuditImportDryRunAndReal 断言 dry_run 导入不落审计行，真实导入落一条 import 审计行。
func TestAuditImportDryRunAndReal(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	body := map[string]any{
		"dry_run":     true,
		"user_groups": []map[string]any{{"name": "g1"}},
	}

	status, raw := doRequest(t, srv, http.MethodPost, "/admin/import", adminToken, body)
	assertStatus(t, status, http.StatusOK, raw)
	if rows := loadAuditRows(t, store, model.AdminAuditLogFilter{}); len(rows) != 0 {
		t.Fatalf("dry-run import wrote %d audit rows, want 0", len(rows))
	}

	body["dry_run"] = false
	status, raw = doRequest(t, srv, http.MethodPost, "/admin/import", adminToken, body)
	assertStatus(t, status, http.StatusOK, raw)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{Action: "import", ResourceType: "import"})
	if len(rows) != 1 {
		t.Fatalf("import audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Method != http.MethodPost || row.Path != "/admin/import" || row.StatusCode != http.StatusOK {
		t.Errorf("import row request meta = %s %s %d", row.Method, row.Path, row.StatusCode)
	}
	if row.ResourceID != 0 || row.ResourceName != "import" {
		t.Errorf("import resource = %d/%q, want 0/import", row.ResourceID, row.ResourceName)
	}
	changes := decodeAuditChanges(t, row)
	for field, want := range map[string]float64{"created": 1, "skipped": 0, "errors": 0} {
		change := auditChangeByField(t, changes, field)
		if change["after"] != want {
			t.Errorf("%s after = %#v, want %v", field, change["after"], want)
		}
	}
	refs, ok := auditChangeByField(t, changes, "created_refs")["after"].([]any)
	if !ok || len(refs) != 1 || refs[0] != "group:g1" {
		t.Errorf("created_refs = %#v, want [group:g1]", refs)
	}
}

// TestAuditGuardrailBindingUpdate 断言护栏创建与绑定替换的审计资源身份及变更摘要。
func TestAuditGuardrailBindingUpdate(t *testing.T) {
	srv, store, token, _ := newGuardrailServer(t)
	created := createGuardrail(t, srv, token, keywordBody("audit-bind"))

	createRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "create", ResourceType: "guardrail", ResourceID: created.ID,
	})
	if len(createRows) != 1 {
		t.Fatalf("guardrail create audit rows = %d, want 1", len(createRows))
	}
	if createRows[0].ResourceName != "audit-bind" {
		t.Errorf("create resource_name = %q, want audit-bind", createRows[0].ResourceName)
	}
	if change := auditChangeByField(t, decodeAuditChanges(t, createRows[0]), "name"); change["before"] != nil || change["after"] != "audit-bind" {
		t.Errorf("create name change = %+v, want nil -> audit-bind", change)
	}

	bindPath := "/admin/guardrails/" + itoa(created.ID) + "/bindings"
	status, raw := doRequest(t, srv, http.MethodPut, bindPath, token, map[string]any{
		"bindings": []map[string]any{{"scope": "site"}},
	})
	assertStatus(t, status, http.StatusOK, raw)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "update", ResourceType: "guardrail_binding", ResourceID: created.ID,
	})
	if len(rows) != 1 {
		t.Fatalf("guardrail binding audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Method != http.MethodPut || row.Path != bindPath || row.StatusCode != http.StatusOK {
		t.Errorf("binding request meta = %s %s %d", row.Method, row.Path, row.StatusCode)
	}
	if row.ResourceName != "audit-bind" {
		t.Errorf("binding resource_name = %q, want audit-bind", row.ResourceName)
	}
	if change := auditChangeByField(t, decodeAuditChanges(t, row), "bindings"); change["after"] != float64(1) {
		t.Errorf("bindings change = %+v, want after 1", change)
	}

	delPath := "/admin/guardrails/" + itoa(created.ID)
	status, raw = doRequest(t, srv, http.MethodDelete, delPath, token, nil)
	assertStatus(t, status, http.StatusOK, raw)
	deleteRows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "delete", ResourceType: "guardrail", ResourceID: created.ID,
	})
	if len(deleteRows) != 1 {
		t.Fatalf("guardrail delete audit rows = %d, want 1", len(deleteRows))
	}
	if deleteRows[0].ResourceName != "audit-bind" {
		t.Errorf("delete resource_name = %q, want audit-bind", deleteRows[0].ResourceName)
	}
}

// TestAuditGuardrailTemplateInstantiate 断言模板实例化的审计动作、模板 id 与数量摘要。
func TestAuditGuardrailTemplateInstantiate(t *testing.T) {
	srv, store, token, _ := newGuardrailServer(t)
	path := "/admin/guardrails/templates/baseline-pii-protection/instantiate"
	status, raw := doRequest(t, srv, http.MethodPost, path, token,
		map[string]any{"name_prefix": "audit-tpl-"})
	assertStatus(t, status, http.StatusOK, raw)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "instantiate", ResourceType: "guardrail_template",
	})
	if len(rows) != 1 {
		t.Fatalf("template instantiate audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ResourceName != "baseline-pii-protection" {
		t.Errorf("template resource_name = %q, want baseline-pii-protection", row.ResourceName)
	}
	changes := decodeAuditChanges(t, row)
	if change := auditChangeByField(t, changes, "created"); change["after"] != float64(3) {
		t.Errorf("created = %+v, want 3", change)
	}
	if change := auditChangeByField(t, changes, "skipped"); change["after"] != float64(0) {
		t.Errorf("skipped = %+v, want 0", change)
	}
	names, ok := auditChangeByField(t, changes, "created_names")["after"].([]any)
	if !ok || len(names) != 3 {
		t.Errorf("created_names = %#v, want 3 names", names)
	}
}

// TestAuditPartialFailureRecorded 断言护栏更新已落库但绑定替换失败（非 2xx）时仍保留审计记录。
//
// 引擎 Reload 失败同样只能由存储不可用触发，且 setAudit 位于 UpdateGuardrail 之后、
// Reload 与绑定替换之前；这里用夹具可稳定构造的绑定替换失败路径覆盖该“部分成功仍记账”语义。
func TestAuditPartialFailureRecorded(t *testing.T) {
	srv, store, token, _ := newGuardrailServer(t)
	created := createGuardrail(t, srv, token, keywordBody("audit-partial"))

	status, raw := doRequest(t, srv, http.MethodPut, "/admin/guardrails/"+itoa(created.ID), token,
		map[string]any{
			"config": map[string]any{
				"words": []map[string]any{{"action": "block", "value": "fresh"}},
			},
			"bindings": []map[string]any{{"scope": "bogus"}},
		})
	assertStatus(t, status, http.StatusBadRequest, raw)

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action: "update", ResourceType: "guardrail", ResourceID: created.ID,
	})
	if len(rows) != 1 {
		t.Fatalf("partial-success audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.StatusCode != http.StatusBadRequest {
		t.Errorf("status_code = %d, want 400", row.StatusCode)
	}
	if row.ResourceName != "audit-partial" {
		t.Errorf("resource_name = %q, want audit-partial", row.ResourceName)
	}
	changes := decodeAuditChanges(t, row)
	if change := auditChangeByField(t, changes, "config"); change["before"] == change["after"] {
		t.Errorf("config change = %+v, want distinct before/after", change)
	}
}
