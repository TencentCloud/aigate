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

package model_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"

	"aigate/internal/model"
)

// aliasServiceModel 构造带别名的下游模型（未入库）。
func aliasServiceModel(name string, aliases ...string) *model.AIModel {
	return &model.AIModel{
		Name: name, Enabled: true,
		Aliases: model.EncodeServiceModelAliases(aliases),
	}
}

// TestAutoMigrateAddsAliasesToLegacySQLite 存量 SQLite 库（无 aliases 列且已有 down 行）
// 升级时 AutoMigrate 必须能加列：旧行可读、aliases 为空串、解析结果为非 nil 空切片。
func TestAutoMigrateAddsAliasesToLegacySQLite(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "legacy.db")
	store, err := model.Open(model.DBTypeSQLite, dsn)
	if err != nil {
		t.Fatalf("open legacy store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("bootstrap migrate: %v", err)
	}
	// 退回别名特性之前的 schema：删掉 aliases 列，再写入一行存量 down 数据。
	db := store.UnscopedDB()
	if err := db.Exec("ALTER TABLE ai_model DROP COLUMN aliases").Error; err != nil {
		t.Fatalf("drop aliases column: %v", err)
	}
	if err := db.Exec(`INSERT INTO ai_model
		(model_type, enabled, protocol_type, custom_http_headers, compat_options,
		 routing_strategy_args, name, name_key, created_at, updated_at)
		VALUES ('down', 1, '', '', '', '{}', 'legacy-down', 'legacy-down',
		        '2026-01-01 00:00:00', '2026-01-01 00:00:00')`).Error; err != nil {
		t.Fatalf("insert legacy down row: %v", err)
	}

	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate legacy schema: %v", err)
	}
	rows, err := store.ListServiceModels(testCtx())
	if err != nil {
		t.Fatalf("list service models: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "legacy-down" {
		t.Fatalf("legacy rows = %+v, want only legacy-down", rows)
	}
	if rows[0].Aliases != "" {
		t.Errorf("legacy aliases = %q, want empty string", rows[0].Aliases)
	}
	if got := model.ParseServiceModelAliases(rows[0].Aliases); got == nil || len(got) != 0 {
		t.Errorf("ParseServiceModelAliases(%q) = %v, want non-nil empty slice", rows[0].Aliases, got)
	}
	// 升级后的库仍可写入带别名的下游模型。
	if err := store.CreateServiceModel(testCtx(), aliasServiceModel("fresh", "Fresh-Alias")); err != nil {
		t.Fatalf("create service model after upgrade: %v", err)
	}
}

// TestGetServiceModelByAliasLoadsFullRow 两段查询后返回的仍是完整 down 行，
// 且未命中口径不变。
func TestGetServiceModelByAliasLoadsFullRow(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	svc := aliasServiceModel("primary", "Legacy")
	svc.DisplayName = "Primary Display"
	svc.Description = "primary description"
	if err := store.CreateServiceModel(ctx, svc); err != nil {
		t.Fatalf("create service model: %v", err)
	}
	got, err := store.GetServiceModelByAlias(ctx, " LEGACY ")
	if err != nil {
		t.Fatalf("get by alias: %v", err)
	}
	if got.ID != svc.ID || got.Name != "primary" || got.DisplayName != "Primary Display" ||
		got.Description != "primary description" {
		t.Errorf("full row = %+v, want id %d and the stored display fields", got, svc.ID)
	}
	if aliases := model.ParseServiceModelAliases(got.Aliases); !slices.Equal(aliases, []string{"Legacy"}) {
		t.Errorf("full row aliases = %v, want [Legacy]", aliases)
	}
	for _, alias := range []string{"", "   ", "missing"} {
		if _, err := store.GetServiceModelByAlias(ctx, alias); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Errorf("GetServiceModelByAlias(%q): err = %v, want gorm.ErrRecordNotFound", alias, err)
		}
	}
}

// TestNormalizeServiceModelAliases 固定别名规范化口径：trim、保序、非法项明确报错。
func TestNormalizeServiceModelAliases(t *testing.T) {
	got, err := model.NormalizeServiceModelAliases([]string{" Legacy ", "x/y", "V2"})
	if err != nil {
		t.Fatalf("normalize aliases: %v", err)
	}
	if want := []string{"Legacy", "x/y", "V2"}; !slices.Equal(got, want) {
		t.Errorf("normalized = %v, want %v", got, want)
	}
	if empty, err := model.NormalizeServiceModelAliases(nil); err != nil || len(empty) != 0 {
		t.Errorf("normalize nil = %v, %v, want empty slice, nil", empty, err)
	}
	for _, bad := range [][]string{
		{"ok", ""},
		{"ok", "  "},
		{"ok", strings.Repeat("a", 192)},
		{"A/B", "a-b"},
		{"same", "SAME"},
	} {
		if _, err := model.NormalizeServiceModelAliases(bad); !model.IsValidationError(err) {
			t.Errorf("normalize %v: err = %v, want validation error", bad, err)
		}
	}
}

// TestParseAndEncodeServiceModelAliases 固定别名存储值的编码与容错解析口径。
func TestParseAndEncodeServiceModelAliases(t *testing.T) {
	for _, raw := range []string{"", "  ", "[]", "not-json", `{"a":1}`, `["a", 3]`} {
		got := model.ParseServiceModelAliases(raw)
		if got == nil || len(got) != 0 {
			t.Errorf("ParseServiceModelAliases(%q) = %v, want non-nil empty slice", raw, got)
		}
	}
	if got := model.EncodeServiceModelAliases(nil); got != "" {
		t.Errorf("EncodeServiceModelAliases(nil) = %q, want empty string", got)
	}
	aliases := []string{"Legacy", "x/y"}
	encoded := model.EncodeServiceModelAliases(aliases)
	if got := model.ParseServiceModelAliases(encoded); !slices.Equal(got, aliases) {
		t.Errorf("round trip = %v (raw %q), want %v", got, encoded, aliases)
	}
}

// TestServiceModelAliasCRUDAndLookup 别名随模型落库、归一化匹配、未命中返回 gorm.ErrRecordNotFound。
func TestServiceModelAliasCRUDAndLookup(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	svc := aliasServiceModel("primary", "Legacy", "x/y")
	if err := store.CreateServiceModel(ctx, svc); err != nil {
		t.Fatalf("create service model with aliases: %v", err)
	}
	if want := []string{"Legacy", "x/y"}; !slices.Equal(model.ParseServiceModelAliases(svc.Aliases), want) {
		t.Errorf("stored aliases = %q, want %v", svc.Aliases, want)
	}
	stored, err := store.GetServiceModel(ctx, svc.ID)
	if err != nil {
		t.Fatalf("get service model: %v", err)
	}
	if want := []string{"Legacy", "x/y"}; !slices.Equal(model.ParseServiceModelAliases(stored.Aliases), want) {
		t.Errorf("reloaded aliases = %q, want %v", stored.Aliases, want)
	}
	for _, alias := range []string{" legacy ", "X:y", "x/y"} {
		got, err := store.GetServiceModelByAlias(ctx, alias)
		if err != nil {
			t.Errorf("GetServiceModelByAlias(%q): %v", alias, err)
			continue
		}
		if got.ID != svc.ID {
			t.Errorf("GetServiceModelByAlias(%q) returned id %d, want %d", alias, got.ID, svc.ID)
		}
	}
	if _, err := store.GetServiceModelByAlias(ctx, "missing"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("unknown alias: err = %v, want gorm.ErrRecordNotFound", err)
	}
}

// TestLookupServiceModelByAlias 数据面解析在 name_key 未命中时按别名兜底，停用仍按未知模型处理。
func TestLookupServiceModelByAlias(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	owner := mustCreateUser(t, store, "alias-owner")
	key, _ := mustCreateAPIKey(t, store, owner.ID, 0)
	svc := aliasServiceModel("primary", "legacy")
	if err := store.CreateServiceModel(ctx, svc); err != nil {
		t.Fatalf("create service model: %v", err)
	}
	// LookupServiceModel 还会装配候选集，缺候选边时返回 ErrNoUsableTarget。
	upstream := mustCreateProviderModel(t, store, "alias-upstream")
	if err := store.CreateAIModelTarget(ctx, &model.AIModelTarget{
		RouterID: svc.ID, UpstreamID: upstream.ID, Enabled: true,
	}); err != nil {
		t.Fatalf("create target: %v", err)
	}

	got, _, err := store.LookupServiceModel(ctx, key, " LEGACY ")
	if err != nil {
		t.Fatalf("lookup by alias: %v", err)
	}
	if got.ID != svc.ID {
		t.Errorf("lookup by alias returned id %d, want %d", got.ID, svc.ID)
	}
	if _, _, err := store.LookupServiceModel(ctx, key, "missing"); !errors.Is(err, model.ErrUnknownModel) {
		t.Errorf("unknown model: err = %v, want ErrUnknownModel", err)
	}
	if _, err := store.UpdateServiceModel(ctx, svc.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable service model: %v", err)
	}
	if _, _, err := store.LookupServiceModel(ctx, key, "legacy"); !errors.Is(err, model.ErrUnknownModel) {
		t.Errorf("disabled model alias: err = %v, want ErrUnknownModel", err)
	}
}

// TestServiceModelAliasNamespaceConflicts 别名与规范名/别名构成同一命名空间，软删行不参与。
func TestServiceModelAliasNamespaceConflicts(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	// 别名撞自身规范名。
	if err := store.CreateServiceModel(ctx, aliasServiceModel("self", "Self")); !errors.Is(err, model.ErrServiceModelConflict) {
		t.Errorf("alias vs own name: err = %v, want ErrServiceModelConflict", err)
	}
	// 别名撞另一模型规范名（停用行同样占用命名空间）。
	disabled := &model.AIModel{Name: "disabled-one", Enabled: false}
	if err := store.CreateServiceModel(ctx, disabled); err != nil {
		t.Fatalf("create disabled service model: %v", err)
	}
	if err := store.CreateServiceModel(ctx, aliasServiceModel("third", "DISABLED:one")); !errors.Is(err, model.ErrServiceModelConflict) {
		t.Errorf("alias vs disabled name: err = %v, want ErrServiceModelConflict", err)
	} else if !model.IsValidationError(err) {
		t.Errorf("conflict err = %v, want validation error too", err)
	}
	// 别名撞另一模型别名。
	withAlias := aliasServiceModel("owner", "taken-alias")
	if err := store.CreateServiceModel(ctx, withAlias); err != nil {
		t.Fatalf("create service model with alias: %v", err)
	}
	if err := store.CreateServiceModel(ctx, aliasServiceModel("fourth", "Taken/Alias")); !errors.Is(err, model.ErrServiceModelConflict) {
		t.Errorf("alias vs alias: err = %v, want ErrServiceModelConflict", err)
	}

	// 软删后别名既不阻止注册，也不再被查找。
	if err := store.DeleteServiceModel(ctx, withAlias.ID); err != nil {
		t.Fatalf("delete service model: %v", err)
	}
	if _, err := store.GetServiceModelByAlias(ctx, "taken-alias"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("soft-deleted alias: err = %v, want gorm.ErrRecordNotFound", err)
	}
	fresh := aliasServiceModel("fifth", "taken-alias")
	if err := store.CreateServiceModel(ctx, fresh); err != nil {
		t.Fatalf("reuse soft-deleted alias: %v", err)
	}
	got, err := store.GetServiceModelByAlias(ctx, "taken-alias")
	if err != nil || got.ID != fresh.ID {
		t.Errorf("reused alias lookup = %v, %v, want id %d", got, err, fresh.ID)
	}
}

// TestUpdateServiceModelAliasConflicts 改名撞别名被拒绝，单独更新别名成功并持久化。
func TestUpdateServiceModelAliasConflicts(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	owner := aliasServiceModel("owner", "taken-alias")
	if err := store.CreateServiceModel(ctx, owner); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	target := aliasServiceModel("target", "old-alias")
	if err := store.CreateServiceModel(ctx, target); err != nil {
		t.Fatalf("create target: %v", err)
	}

	if _, err := store.UpdateServiceModel(ctx, target.ID, map[string]any{"name": "Taken:Alias"}); !errors.Is(err, model.ErrServiceModelConflict) {
		t.Errorf("rename to existing alias: err = %v, want ErrServiceModelConflict", err)
	}
	unchanged, err := store.GetServiceModel(ctx, target.ID)
	if err != nil {
		t.Fatalf("get after rejected rename: %v", err)
	}
	if unchanged.Name != "target" || unchanged.NameKey != "target" {
		t.Errorf("rejected rename changed row: %q / %q", unchanged.Name, unchanged.NameKey)
	}

	updated, err := store.UpdateServiceModel(ctx, target.ID,
		map[string]any{"aliases": model.EncodeServiceModelAliases([]string{" new:alias ", "second"})})
	if err != nil {
		t.Fatalf("update aliases: %v", err)
	}
	if want := []string{"new:alias", "second"}; !slices.Equal(model.ParseServiceModelAliases(updated.Aliases), want) {
		t.Errorf("updated aliases = %q, want %v", updated.Aliases, want)
	}
	if _, err := store.GetServiceModelByAlias(ctx, "old-alias"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("replaced alias: err = %v, want gorm.ErrRecordNotFound", err)
	}
	got, err := store.GetServiceModelByAlias(ctx, "NEW-ALIAS")
	if err != nil || got.ID != target.ID {
		t.Errorf("new alias lookup = %v, %v, want id %d", got, err, target.ID)
	}

	// 更新别名撞其他模型的别名、或别名自身非法，都要拒绝且不改动行。
	for _, bad := range []map[string]any{
		{"aliases": model.EncodeServiceModelAliases([]string{"taken-alias"})},
		{"aliases": model.EncodeServiceModelAliases([]string{""})},
		{"aliases": float64(7)},
	} {
		if _, err := store.UpdateServiceModel(ctx, target.ID, bad); err == nil {
			t.Errorf("update %v: want error", bad)
		}
	}
	after, err := store.GetServiceModel(ctx, target.ID)
	if err != nil {
		t.Fatalf("get after rejected updates: %v", err)
	}
	if want := []string{"new:alias", "second"}; !slices.Equal(model.ParseServiceModelAliases(after.Aliases), want) {
		t.Errorf("rejected updates changed aliases to %q", after.Aliases)
	}

	// 空数组清空别名；不涉及 name/aliases 的更新保持别名不变。
	cleared, err := store.UpdateServiceModel(ctx, target.ID, map[string]any{"aliases": model.EncodeServiceModelAliases(nil)})
	if err != nil {
		t.Fatalf("clear aliases: %v", err)
	}
	if got := model.ParseServiceModelAliases(cleared.Aliases); len(got) != 0 {
		t.Errorf("cleared aliases = %v, want empty", got)
	}
	refreshed := aliasServiceModel("refreshed", "kept-alias")
	if err := store.CreateServiceModel(ctx, refreshed); err != nil {
		t.Fatalf("create refreshed: %v", err)
	}
	if _, err := store.UpdateServiceModel(ctx, refreshed.ID, map[string]any{"description": "changed"}); err != nil {
		t.Fatalf("update unrelated field: %v", err)
	}
	after, err = store.GetServiceModel(ctx, refreshed.ID)
	if err != nil {
		t.Fatalf("get after unrelated update: %v", err)
	}
	if got := model.ParseServiceModelAliases(after.Aliases); !slices.Equal(got, []string{"kept-alias"}) {
		t.Errorf("unrelated update changed aliases to %v", got)
	}
}

// TestAutoServiceModelSkipsWhenAliasTaken 自动生成实例撞既有别名时沿用 Skipped 语义。
func TestAutoServiceModelSkipsWhenAliasTaken(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	provider, modelID := "test-provider", "auto-model"
	manual := aliasServiceModel("manual", model.AutoServiceModelName(provider, modelID))
	if err := store.CreateServiceModel(ctx, manual); err != nil {
		t.Fatalf("create manual service model: %v", err)
	}
	mustCreateProviderModel(t, store, modelID)

	res, err := store.EnsureAutoServiceModelForGroup(ctx, provider, modelID)
	if err != nil {
		t.Fatalf("ensure auto service model: %v", err)
	}
	if !res.Skipped || res.Created || res.ServiceModel != nil {
		t.Errorf("ensure result = %+v, want Skipped only", res)
	}
	rows, err := store.ListServiceModels(ctx)
	if err != nil {
		t.Fatalf("list service models: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != manual.ID {
		t.Errorf("service models = %v, want only manual id %d", rows, manual.ID)
	}

	preview, err := store.PreviewAutoEnsure(ctx, provider, modelID)
	if err != nil {
		t.Fatalf("preview auto ensure: %v", err)
	}
	if !preview.Skipped || preview.Created {
		t.Errorf("preview result = %+v, want Skipped only", preview)
	}
}
