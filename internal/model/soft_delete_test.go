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
	"testing"

	"aigate/internal/model"
)

// 软删语义：Delete 后普通查询查不到，Unscoped 能查到且 deleted_at 非哨兵值；
// 同名重建不撞唯一键。
func TestSoftDelete_SemanticsAndUniqueRecreate(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	ctx := testCtx()

	u := mustCreateUser(t, store, "soft-delete-owner")
	if err := store.DeleteUser(ctx, u.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := store.GetUserByID(ctx, u.ID); !model.IsNotFound(err) {
		t.Fatalf("deleted user readable: err = %v", err)
	}
	// 物理行仍在，且 deleted_at 不是哨兵值。
	db := openReadDB(t, dsn)
	var rows []model.User
	if err := db.Unscoped().Where("id = ?", u.ID).Find(&rows).Error; err != nil {
		t.Fatalf("unscoped find: %v", err)
	}
	if len(rows) != 1 || !rows[0].DeletedAt.Valid {
		t.Fatalf("soft-deleted user row = %+v, want 1 row with non-nil deleted_at", rows)
	}
	// 同名重建：删除 guardrail 后同名再建不撞 uk_guardrails_name。
	g := &model.Guardrail{Name: "soft-del-g", Kind: "keyword", Enabled: true, FailureMode: "fail_closed", Config: "{}"}
	if err := store.CreateGuardrail(ctx, g); err != nil {
		t.Fatalf("CreateGuardrail: %v", err)
	}
	if err := store.DeleteGuardrail(ctx, g.ID); err != nil {
		t.Fatalf("DeleteGuardrail: %v", err)
	}
	g2 := &model.Guardrail{Name: "soft-del-g", Kind: "keyword", Enabled: true, FailureMode: "fail_closed", Config: "{}"}
	if err := store.CreateGuardrail(ctx, g2); err != nil {
		t.Fatalf("recreate guardrail with same name: %v", err)
	}
}

// TestSoftDelete_VariantCopyDoesNotCarrySentinelTime 钉住变体复制不得把代表行扫描出来的
// 哨兵时间原样绑进 INSERT：SQLite 会把 time.Time 序列化成 "1970-01-01 00:00:00+00:00"，
// 与软删查询条件 deleted_at = '1970-01-01 00:00:00' 不相等，新变体立刻查不到。
// 变体必须从库里能按活跃行读回、且物理行的 deleted_at 是纯哨兵文本。
func TestSoftDelete_VariantCopyDoesNotCarrySentinelTime(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	ctx := testCtx()
	rep := mustCreatePM(t, store, "soft-del-p", "variant-m", 1, -1, true)
	created, err := store.AddProviderModelVariant(ctx, rep.ID, 2, "", true)
	if err != nil {
		t.Fatalf("AddProviderModelVariant: %v", err)
	}
	if created == nil || created.ID == rep.ID {
		t.Fatalf("variant = %+v, want a new row distinct from %d", created, rep.ID)
	}
	// 活跃行可读回（reload 走 deleted_at = 哨兵 条件）。
	got, err := store.GetProviderModel(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetProviderModel(variant): %v", err)
	}
	if got.CredentialID != 2 {
		t.Errorf("variant credential = %d, want 2", got.CredentialID)
	}
	// 物理行的 deleted_at 必须是纯哨兵文本，不能带 +00:00 偏移。
	db := openReadDB(t, dsn)
	var text string
	if err := db.Raw("SELECT CAST(deleted_at AS TEXT) FROM ai_model WHERE id = ?", created.ID).
		Scan(&text).Error; err != nil {
		t.Fatalf("read deleted_at text: %v", err)
	}
	if text != "1970-01-01 00:00:00" {
		t.Errorf("variant deleted_at text = %q, want plain sentinel", text)
	}
}

// TestSoftDelete_ReplaceRateLimitsWithLoadedRows 钉住整体替换限流时可传入「从库里读出的旧行」：
// 这些行带着旧主键与哨兵时间戳，替换时不得撞主键、也不得把哨兵时间绑进新行。
func TestSoftDelete_ReplaceRateLimitsWithLoadedRows(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	ctx := testCtx()
	svc := mustCreateServiceModel(t, store, "soft-del-rl")
	key, _ := mustCreateAPIKey(t, store, 1, svc.ID)
	if err := store.ReplaceAPIKeyModelRateLimits(ctx, key.ID, []model.APIKeyModelRateLimit{
		{ServiceModelID: svc.ID, RPMLimit: 3, TPMLimit: 300},
	}); err != nil {
		t.Fatalf("ReplaceAPIKeyModelRateLimits(seed): %v", err)
	}
	loaded, err := store.ListAPIKeyModelRateLimits(ctx, key.ID)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("ListAPIKeyModelRateLimits = (%+v, %v), want 1 row", loaded, err)
	}
	loaded[0].RPMLimit = 33
	if err := store.ReplaceAPIKeyModelRateLimits(ctx, key.ID, loaded); err != nil {
		t.Fatalf("ReplaceAPIKeyModelRateLimits(loaded rows): %v", err)
	}
	got, err := store.GetAPIKeyModelRateLimit(ctx, key.ID, svc.ID)
	if err != nil || got == nil || got.RPMLimit != 33 {
		t.Fatalf("GetAPIKeyModelRateLimit after replace = (%+v, %v), want RPMLimit 33", got, err)
	}
	db := openReadDB(t, dsn)
	var text string
	if err := db.Raw("SELECT CAST(deleted_at AS TEXT) FROM api_key_model_rate_limits WHERE api_key_id = ? AND id = ?", key.ID, got.ID).
		Scan(&text).Error; err != nil {
		t.Fatalf("read deleted_at text: %v", err)
	}
	if text != "1970-01-01 00:00:00" {
		t.Errorf("active rate limit deleted_at text = %q, want plain sentinel", text)
	}
}
