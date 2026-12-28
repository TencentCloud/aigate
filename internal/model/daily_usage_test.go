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

// statMetrics 汇总五张派生日表公共指标，便于逐表断言累加结果。
type statMetrics struct {
	RequestCount           int64
	SuccessCount           int64
	FailureCount           int64
	PromptTokens           int64
	CompletionTokens       int64
	TotalTokens            int64
	PromptCacheReadTokens  int64
	PromptCacheWriteTokens int64
	LatencySumMS           int64
	TimedRequests          int64
	CostPlatformNanos      int64
}

// dailyStatEntry 构造一条用于派生日表写入的用量明细。
func dailyStatEntry() *model.LLMUsageLog {
	return &model.LLMUsageLog{
		APIKeyID:               11,
		UserID:                 22,
		GroupID:                33,
		ProviderModelID:        44,
		ServiceModelID:         45,
		Endpoint:               "/v1/chat/completions",
		PromptTokens:           10,
		CompletionTokens:       20,
		TotalTokens:            30,
		PromptCacheReadTokens:  1,
		PromptCacheWriteTokens: 2,
		StatusCode:             200,
		Latency:                100,
		CostPlatformNanos:      500,
		CreatedAt:              time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
	}
}

// assertStats 断言指标完全一致。
func assertStats(t *testing.T, table string, got, want statMetrics) {
	t.Helper()
	if got != want {
		t.Fatalf("%s metrics = %+v, want %+v", table, got, want)
	}
}

// 同日期/用户/密钥/模型/端点两次成功请求 → 四张实体表各 1 行并累加全部指标；
// 失败表无行，旧日汇总表不写入。
func TestUpsertUsageDailyStats_AccumulatesSameDimension(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	wantDate := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	first := dailyStatEntry()
	second := dailyStatEntry()
	second.StatusCode = 201
	second.PromptTokens = 5
	second.CompletionTokens = 7
	second.TotalTokens = 12
	second.PromptCacheReadTokens = 3
	second.PromptCacheWriteTokens = 4
	second.Latency = 50
	second.CostPlatformNanos = 250
	second.CreatedAt = time.Date(2026, 12, 20, 23, 30, 0, 0, time.UTC)

	for i, e := range []*model.LLMUsageLog{first, second} {
		if err := store.UpsertUsageDailyStats(ctx, e); err != nil {
			t.Fatalf("UpsertUsageDailyStats(entry %d): %v", i, err)
		}
	}

	want := statMetrics{
		RequestCount:           2,
		SuccessCount:           2,
		FailureCount:           0,
		PromptTokens:           15,
		CompletionTokens:       27,
		TotalTokens:            42,
		PromptCacheReadTokens:  4,
		PromptCacheWriteTokens: 6,
		LatencySumMS:           150,
		TimedRequests:          2,
		CostPlatformNanos:      750,
	}

	var models []model.DailyUsageModel
	if err := db.Find(&models).Error; err != nil {
		t.Fatalf("read daily_usage_models: %v", err)
	}
	if len(models) != 1 {
		t.Fatalf("daily_usage_models rows = %d, want 1 (%+v)", len(models), models)
	}
	m := models[0]
	if !m.Date.Equal(wantDate) || m.ProviderModelID != 44 || m.ServiceModelID != 45 || m.Endpoint != "/v1/chat/completions" {
		t.Fatalf("daily_usage_models dimensions = %+v, want date %s model 44/45 endpoint /v1/chat/completions", m, wantDate)
	}
	assertStats(t, "daily_usage_models", statMetrics{
		RequestCount: m.RequestCount, SuccessCount: m.SuccessCount, FailureCount: m.FailureCount,
		PromptTokens: m.PromptTokens, CompletionTokens: m.CompletionTokens, TotalTokens: m.TotalTokens,
		PromptCacheReadTokens: m.PromptCacheReadTokens, PromptCacheWriteTokens: m.PromptCacheWriteTokens,
		LatencySumMS: m.LatencySumMS, TimedRequests: m.TimedRequests, CostPlatformNanos: m.CostPlatformNanos,
	}, want)

	var keys []model.DailyUsageKey
	if err := db.Find(&keys).Error; err != nil {
		t.Fatalf("read daily_usage_keys: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("daily_usage_keys rows = %d, want 1 (%+v)", len(keys), keys)
	}
	k := keys[0]
	if !k.Date.Equal(wantDate) || k.APIKeyID != 11 || k.Endpoint != "/v1/chat/completions" {
		t.Fatalf("daily_usage_keys dimensions = %+v", k)
	}
	assertStats(t, "daily_usage_keys", statMetrics{
		RequestCount: k.RequestCount, SuccessCount: k.SuccessCount, FailureCount: k.FailureCount,
		PromptTokens: k.PromptTokens, CompletionTokens: k.CompletionTokens, TotalTokens: k.TotalTokens,
		PromptCacheReadTokens: k.PromptCacheReadTokens, PromptCacheWriteTokens: k.PromptCacheWriteTokens,
		LatencySumMS: k.LatencySumMS, TimedRequests: k.TimedRequests, CostPlatformNanos: k.CostPlatformNanos,
	}, want)

	var users []model.DailyUsageUser
	if err := db.Find(&users).Error; err != nil {
		t.Fatalf("read daily_usage_users: %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("daily_usage_users rows = %d, want 1 (%+v)", len(users), users)
	}
	u := users[0]
	if !u.Date.Equal(wantDate) || u.UserID != 22 || u.Endpoint != "/v1/chat/completions" {
		t.Fatalf("daily_usage_users dimensions = %+v", u)
	}
	assertStats(t, "daily_usage_users", statMetrics{
		RequestCount: u.RequestCount, SuccessCount: u.SuccessCount, FailureCount: u.FailureCount,
		PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, TotalTokens: u.TotalTokens,
		PromptCacheReadTokens: u.PromptCacheReadTokens, PromptCacheWriteTokens: u.PromptCacheWriteTokens,
		LatencySumMS: u.LatencySumMS, TimedRequests: u.TimedRequests, CostPlatformNanos: u.CostPlatformNanos,
	}, want)

	var groups []model.DailyUsageGroup
	if err := db.Find(&groups).Error; err != nil {
		t.Fatalf("read daily_usage_groups: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("daily_usage_groups rows = %d, want 1 (%+v)", len(groups), groups)
	}
	g := groups[0]
	if !g.Date.Equal(wantDate) || g.GroupID != 33 || g.Endpoint != "/v1/chat/completions" {
		t.Fatalf("daily_usage_groups dimensions = %+v", g)
	}
	assertStats(t, "daily_usage_groups", statMetrics{
		RequestCount: g.RequestCount, SuccessCount: g.SuccessCount, FailureCount: g.FailureCount,
		PromptTokens: g.PromptTokens, CompletionTokens: g.CompletionTokens, TotalTokens: g.TotalTokens,
		PromptCacheReadTokens: g.PromptCacheReadTokens, PromptCacheWriteTokens: g.PromptCacheWriteTokens,
		LatencySumMS: g.LatencySumMS, TimedRequests: g.TimedRequests, CostPlatformNanos: g.CostPlatformNanos,
	}, want)

	if n := countRows(t, db, &model.DailyUsageError{}, ""); n != 0 {
		t.Fatalf("daily_usage_errors rows = %d, want 0", n)
	}
	if n := countRows(t, db, &model.DailyUsageSummary{}, ""); n != 0 {
		t.Fatalf("daily_usage_summaries rows = %d, want 0", n)
	}
}

// StatusCode=500 且 token 全 0 的请求 → 四张实体表计入 request_count=1/failure_count=1，
// daily_usage_errors 落一行 status_code=500、request_count=1。
func TestUpsertUsageDailyStats_RecordsFailureOnlyInErrors(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	wantDate := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

	entry := &model.LLMUsageLog{
		APIKeyID:        11,
		UserID:          22,
		GroupID:         33,
		ProviderModelID: 44,
		ServiceModelID:  45,
		Endpoint:        "/v1/chat/completions",
		StatusCode:      500,
		CreatedAt:       time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
	}
	if err := store.UpsertUsageDailyStats(ctx, entry); err != nil {
		t.Fatalf("UpsertUsageDailyStats: %v", err)
	}

	// 每笔记账都记录延迟（含 0 ms），timed_requests 与 request_count 一样累加。
	zero := statMetrics{RequestCount: 1, FailureCount: 1, TimedRequests: 1}
	for _, tc := range []struct {
		table string
		dest  any
	}{
		{"daily_usage_models", &model.DailyUsageModel{}},
		{"daily_usage_keys", &model.DailyUsageKey{}},
		{"daily_usage_users", &model.DailyUsageUser{}},
		{"daily_usage_groups", &model.DailyUsageGroup{}},
	} {
		if n := countRows(t, db, tc.dest, ""); n != 1 {
			t.Fatalf("%s rows = %d, want 1", tc.table, n)
		}
		var got statMetrics
		if err := db.Table(tc.table).Select(
			"request_count, success_count, failure_count, prompt_tokens, completion_tokens, total_tokens, " +
				"prompt_cache_read_tokens, prompt_cache_write_tokens, latency_sum_ms, timed_requests, cost_platform_nanos",
		).Scan(&got).Error; err != nil {
			t.Fatalf("read %s metrics: %v", tc.table, err)
		}
		assertStats(t, tc.table, got, zero)
	}

	var errRows []model.DailyUsageError
	if err := db.Find(&errRows).Error; err != nil {
		t.Fatalf("read daily_usage_errors: %v", err)
	}
	if len(errRows) != 1 {
		t.Fatalf("daily_usage_errors rows = %d, want 1 (%+v)", len(errRows), errRows)
	}
	e := errRows[0]
	if !e.Date.Equal(wantDate) || e.Endpoint != "/v1/chat/completions" || e.StatusCode != 500 || e.RequestCount != 1 {
		t.Fatalf("daily_usage_errors row = %+v, want date %s endpoint /v1/chat/completions status 500 count 1", e, wantDate)
	}
}

// 不同 endpoint 分成不同行；空串 endpoint 能正常写入并按空串查询。
func TestUpsertUsageDailyStats_SplitsEndpointsAndAcceptsEmpty(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	for _, endpoint := range []string{"/v1/chat/completions", "/v1/messages", ""} {
		entry := dailyStatEntry()
		entry.Endpoint = endpoint
		if err := store.UpsertUsageDailyStats(ctx, entry); err != nil {
			t.Fatalf("UpsertUsageDailyStats(%q): %v", endpoint, err)
		}
	}

	for _, tc := range []struct {
		table string
		dest  any
	}{
		{"daily_usage_models", &model.DailyUsageModel{}},
		{"daily_usage_keys", &model.DailyUsageKey{}},
		{"daily_usage_users", &model.DailyUsageUser{}},
		{"daily_usage_groups", &model.DailyUsageGroup{}},
	} {
		var endpoints []string
		if err := db.Model(tc.dest).Order("endpoint ASC").Pluck("endpoint", &endpoints).Error; err != nil {
			t.Fatalf("read %s endpoints: %v", tc.table, err)
		}
		want := []string{"", "/v1/chat/completions", "/v1/messages"}
		if len(endpoints) != len(want) {
			t.Fatalf("%s endpoints = %q, want %q", tc.table, endpoints, want)
		}
		for i := range want {
			if endpoints[i] != want[i] {
				t.Fatalf("%s endpoints = %q, want %q", tc.table, endpoints, want)
			}
		}
	}

	// 空串 endpoint 行能单独查到且计数为 1。
	var emptyRows []model.DailyUsageModel
	if err := db.Where("endpoint = ?", "").Find(&emptyRows).Error; err != nil {
		t.Fatalf("query empty endpoint row: %v", err)
	}
	if len(emptyRows) != 1 || emptyRows[0].RequestCount != 1 {
		t.Fatalf("empty endpoint rows = %+v, want one row with request_count=1", emptyRows)
	}
}

// 旧日汇总表 daily_usage_summaries 不由 UpsertUsageDailyStats 写入，仍只能由 UpsertDailyUsage 写入。
func TestUpsertUsageDailyStats_DoesNotWriteDailySummary(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	entry := dailyStatEntry()
	if err := store.UpsertUsageDailyStats(ctx, entry); err != nil {
		t.Fatalf("UpsertUsageDailyStats: %v", err)
	}
	if n := countRows(t, db, &model.DailyUsageSummary{}, ""); n != 0 {
		t.Fatalf("daily_usage_summaries rows after derived write = %d, want 0", n)
	}
	if n := countRows(t, db, &model.DailyUsageModel{}, ""); n != 1 {
		t.Fatalf("daily_usage_models rows = %d, want 1", n)
	}

	if err := store.UpsertDailyUsage(ctx, entry); err != nil {
		t.Fatalf("UpsertDailyUsage: %v", err)
	}
	if n := countRows(t, db, &model.DailyUsageSummary{}, ""); n != 1 {
		t.Fatalf("daily_usage_summaries rows after legacy write = %d, want 1", n)
	}
	if n := countRows(t, db, &model.DailyUsageModel{}, ""); n != 1 {
		t.Fatalf("daily_usage_models rows after legacy write = %d, want 1 (legacy method must not touch derived tables)", n)
	}
}

// 日期标签取业务时区当日；零值 CreatedAt 回落当前时刻。
func TestUpsertUsageDailyStats_DateUsesBusinessTimezone(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	loc := time.FixedZone("UTC+12", 12*60*60)
	model.SetLocation(loc)
	t.Cleanup(func() { model.SetLocation(time.UTC) })

	created := time.Date(2026, 3, 1, 23, 30, 0, 0, time.UTC)
	withCreated := dailyStatEntry()
	withCreated.ProviderModelID = 1
	withCreated.CreatedAt = created
	if err := store.UpsertUsageDailyStats(ctx, withCreated); err != nil {
		t.Fatalf("UpsertUsageDailyStats(created_at): %v", err)
	}

	zeroCreated := dailyStatEntry()
	zeroCreated.ProviderModelID = 2
	zeroCreated.CreatedAt = time.Time{}
	if err := store.UpsertUsageDailyStats(ctx, zeroCreated); err != nil {
		t.Fatalf("UpsertUsageDailyStats(zero created_at): %v", err)
	}

	var got model.DailyUsageModel
	if err := db.Where("provider_model_id = ?", 1).First(&got).Error; err != nil {
		t.Fatalf("read created_at row: %v", err)
	}
	want := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	if !got.Date.Equal(want) || got.Date.Location() != time.UTC {
		t.Fatalf("Date = %s (%s), want business-tz date label %s (UTC)", got.Date, got.Date.Location(), want)
	}

	var fallback model.DailyUsageModel
	if err := db.Where("provider_model_id = ?", 2).First(&fallback).Error; err != nil {
		t.Fatalf("read fallback row: %v", err)
	}
	if !fallback.Date.Equal(model.LocalToday()) {
		t.Fatalf("fallback Date = %s, want model.LocalToday() = %s", fallback.Date, model.LocalToday())
	}
}

// 两次失败请求按（日期, endpoint, status_code）累加 request_count，不新增行。
func TestUpsertUsageDailyStats_AccumulatesErrorsByStatus(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	for i := 0; i < 2; i++ {
		entry := &model.LLMUsageLog{
			APIKeyID: 11, UserID: 22, GroupID: 33,
			ProviderModelID: 44, ServiceModelID: 45,
			Endpoint: "/v1/chat/completions", StatusCode: 500,
			CreatedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
		}
		if err := store.UpsertUsageDailyStats(ctx, entry); err != nil {
			t.Fatalf("UpsertUsageDailyStats(%d): %v", i, err)
		}
	}
	other := &model.LLMUsageLog{
		APIKeyID: 11, UserID: 22, GroupID: 33,
		ProviderModelID: 44, ServiceModelID: 45,
		Endpoint: "/v1/chat/completions", StatusCode: 404,
		CreatedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
	}
	if err := store.UpsertUsageDailyStats(ctx, other); err != nil {
		t.Fatalf("UpsertUsageDailyStats(404): %v", err)
	}

	var errRows []model.DailyUsageError
	if err := db.Order("status_code ASC").Find(&errRows).Error; err != nil {
		t.Fatalf("read daily_usage_errors: %v", err)
	}
	if len(errRows) != 2 {
		t.Fatalf("daily_usage_errors rows = %d, want 2 (%+v)", len(errRows), errRows)
	}
	if errRows[0].StatusCode != 404 || errRows[0].RequestCount != 1 {
		t.Fatalf("errors[0] = %+v, want status 404 count 1", errRows[0])
	}
	if errRows[1].StatusCode != 500 || errRows[1].RequestCount != 2 {
		t.Fatalf("errors[1] = %+v, want status 500 count 2", errRows[1])
	}

	var modelRow model.DailyUsageModel
	if err := db.First(&modelRow).Error; err != nil {
		t.Fatalf("read daily_usage_models: %v", err)
	}
	if modelRow.RequestCount != 3 || modelRow.SuccessCount != 0 || modelRow.FailureCount != 3 {
		t.Fatalf("models row = %+v, want request_count=3/failure_count=3/success_count=0", modelRow)
	}
}

// CountsTowardQuota()==false 的内部记账不进入任何派生日表。
func TestUpsertUsageDailyStats_SkipsNonQuotaEntries(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)

	entry := dailyStatEntry()
	entry.StatusCode = 500
	entry.SetCountTowardQuota(false)
	if err := store.UpsertUsageDailyStats(testCtx(), entry); err != nil {
		t.Fatalf("UpsertUsageDailyStats: %v", err)
	}

	for _, tc := range []struct {
		table string
		dest  any
	}{
		{"daily_usage_models", &model.DailyUsageModel{}},
		{"daily_usage_keys", &model.DailyUsageKey{}},
		{"daily_usage_users", &model.DailyUsageUser{}},
		{"daily_usage_groups", &model.DailyUsageGroup{}},
		{"daily_usage_errors", &model.DailyUsageError{}},
	} {
		if n := countRows(t, db, tc.dest, ""); n != 0 {
			t.Fatalf("%s rows = %d, want 0 for non-quota entry", tc.table, n)
		}
	}
}

// Agent 维度独立聚合：按（日期, agent, endpoint）累加，不计配额的记录不参与累加。
func TestUpsertUsageDailyStats_RecordsAgentDimension(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()
	date := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	mk := func(agent string, tokens int) *model.LLMUsageLog {
		e := dailyStatEntry()
		e.Agent = agent
		e.TotalTokens = tokens
		e.CreatedAt = date
		return e
	}
	for i, e := range []*model.LLMUsageLog{
		mk("codex", 10),
		mk("codex", 5),
		mk("dsh", 7),
	} {
		if err := store.UpsertUsageDailyStats(ctx, e); err != nil {
			t.Fatalf("UpsertUsageDailyStats(entry %d): %v", i, err)
		}
	}
	nonQuota := mk("codex", 100)
	nonQuota.SetCountTowardQuota(false)
	if err := store.UpsertUsageDailyStats(ctx, nonQuota); err != nil {
		t.Fatalf("UpsertUsageDailyStats(non-quota): %v", err)
	}

	var rows []model.DailyUsageAgent
	if err := db.Order("agent ASC").Find(&rows).Error; err != nil {
		t.Fatalf("read daily_usage_agents: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("daily_usage_agents rows = %d, want 2 (%+v)", len(rows), rows)
	}
	codex, dsh := rows[0], rows[1]
	if codex.Agent != "codex" || codex.Endpoint != "/v1/chat/completions" ||
		codex.RequestCount != 2 || codex.TotalTokens != 15 {
		t.Fatalf("codex row = %+v, want request_count=2 total_tokens=15", codex)
	}
	if dsh.Agent != "dsh" || dsh.Endpoint != "/v1/chat/completions" ||
		dsh.RequestCount != 1 || dsh.TotalTokens != 7 {
		t.Fatalf("dsh row = %+v, want request_count=1 total_tokens=7", dsh)
	}
	if !codex.Date.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("codex Date = %s, want 2026-12-20 UTC", codex.Date)
	}
}
