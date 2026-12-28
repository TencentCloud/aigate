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
	"time"

	"aigate/internal/model"
)

// 四张派生日表按各自唯一键累加成本增量；不匹配的行跳过并计入 skipped，旧日汇总不受影响。
func TestApplyUsageDailyCostDeltas_UpdatesMatchingDerivedRows(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	date := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	entry := dailyStatEntry()
	entry.CreatedAt = date
	entry.CostPlatformNanos = 10
	entry.Agent = "codex"
	if err := store.UpsertDailyUsage(ctx, entry); err != nil {
		t.Fatalf("UpsertDailyUsage: %v", err)
	}
	if err := store.UpsertUsageDailyStats(ctx, entry); err != nil {
		t.Fatalf("UpsertUsageDailyStats: %v", err)
	}

	deltas := []model.UsageDailyCostDelta{
		{Table: "models", Date: date, ProviderModelID: 44, ServiceModelID: 45, Endpoint: entry.Endpoint, PlatformNanos: 5},
		{Table: "keys", Date: date, APIKeyID: 11, Endpoint: entry.Endpoint, PlatformNanos: 6},
		{Table: "users", Date: date, UserID: 22, Endpoint: entry.Endpoint, PlatformNanos: 7},
		{Table: "groups", Date: date, GroupID: 33, Endpoint: entry.Endpoint, PlatformNanos: 8},
		{Table: "agents", Date: date, Agent: "codex", Endpoint: entry.Endpoint, PlatformNanos: 9},
	}
	skipped, err := store.ApplyUsageDailyCostDeltas(ctx, deltas)
	if err != nil {
		t.Fatalf("ApplyUsageDailyCostDeltas: %v", err)
	}
	if skipped != 0 {
		t.Fatalf("skipped = %d, want 0", skipped)
	}

	assertCost := func(table, where string, args []any, want int64) {
		t.Helper()
		var got int64
		if err := db.Table(table).Where(where, args...).Select("cost_platform_nanos").Scan(&got).Error; err != nil {
			t.Fatalf("read %s cost: %v", table, err)
		}
		if got != want {
			t.Fatalf("%s cost_platform_nanos = %d, want %d (%s)", table, got, want, where)
		}
	}
	assertCost("daily_usage_models", "provider_model_id = ? AND service_model_id = ? AND endpoint = ?", []any{44, 45, entry.Endpoint}, 15)
	assertCost("daily_usage_keys", "api_key_id = ? AND endpoint = ?", []any{11, entry.Endpoint}, 16)
	assertCost("daily_usage_users", "user_id = ? AND endpoint = ?", []any{22, entry.Endpoint}, 17)
	assertCost("daily_usage_groups", "group_id = ? AND endpoint = ?", []any{33, entry.Endpoint}, 18)
	assertCost("daily_usage_agents", "agent = ? AND endpoint = ?", []any{"codex", entry.Endpoint}, 19)
	assertCost("daily_usage_summaries", "user_id = ? AND api_key_id = ? AND provider_model_id = ? AND service_model_id = ?", []any{22, 11, 44, 45}, 10)

	// 维度不匹配的增量命中 0 行：计入 skipped 并继续。
	skipped, err = store.ApplyUsageDailyCostDeltas(ctx, []model.UsageDailyCostDelta{
		{Table: "models", Date: date, ProviderModelID: 44, ServiceModelID: 45, Endpoint: "/v1/missing", PlatformNanos: 9},
		{Table: "keys", Date: date, APIKeyID: 11, Endpoint: entry.Endpoint, PlatformNanos: 4},
		{Table: "agents", Date: date, Agent: "missing", Endpoint: entry.Endpoint, PlatformNanos: 4},
	})
	if err != nil {
		t.Fatalf("ApplyUsageDailyCostDeltas(missing): %v", err)
	}
	if skipped != 2 {
		t.Fatalf("skipped = %d, want 2", skipped)
	}
	assertCost("daily_usage_keys", "api_key_id = ? AND endpoint = ?", []any{11, entry.Endpoint}, 20)
	var missingAgents int64
	if err := db.Table("daily_usage_agents").Where("agent = ?", "missing").Count(&missingAgents).Error; err != nil {
		t.Fatalf("count missing agent rows: %v", err)
	}
	if missingAgents != 0 {
		t.Fatalf("daily_usage_agents rows for missing agent = %d, want 0", missingAgents)
	}
}

// 未知表名或 SQL 执行失败返回 error，不静默忽略。
func TestApplyUsageDailyCostDeltas_ReturnsError(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	date := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	if _, err := store.ApplyUsageDailyCostDeltas(ctx, []model.UsageDailyCostDelta{
		{Table: "unknown", Date: date, PlatformNanos: 1},
	}); err == nil {
		t.Fatal("unknown table must return error")
	}

	if err := db.Exec("DROP TABLE daily_usage_models").Error; err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if _, err := store.ApplyUsageDailyCostDeltas(ctx, []model.UsageDailyCostDelta{
		{Table: "models", Date: date, ProviderModelID: 1, Endpoint: "", PlatformNanos: 1},
	}); err == nil {
		t.Fatal("missing derived table must return error")
	}
}

// 零增量等价于无操作，不计入 skipped。
func TestApplyUsageDailyCostDeltas_SkipsZeroDelta(t *testing.T) {
	store, _ := newTestStoreAt(t)
	skipped, err := store.ApplyUsageDailyCostDeltas(testCtx(), []model.UsageDailyCostDelta{
		{Table: "models", Date: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	})
	if err != nil {
		t.Fatalf("ApplyUsageDailyCostDeltas: %v", err)
	}
	if skipped != 0 {
		t.Fatalf("skipped = %d, want 0", skipped)
	}
}
