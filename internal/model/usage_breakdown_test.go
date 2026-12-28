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
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"aigate/internal/model"
)

// seedLog 写入一条用量明细并返回其 ID；未指定状态码时补 200。
func seedLog(t *testing.T, store *model.Store, e model.LLMUsageLog) uint {
	t.Helper()
	if e.StatusCode == 0 {
		e.StatusCode = 200
	}
	if err := store.InsertUsageLog(context.Background(), &e); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
	return e.ID
}

// breakdownSeed 是个人看板聚合查询测试的共享夹具：
// L1/L2/L3 为命中行，另含四类应被排除的行（他人 / 显式不计配额 / 区间前一日 / 区间后一日）。
type breakdownSeed struct {
	store      *model.Store
	day1       time.Time
	day2       time.Time
	l1, l2, l3 uint
	notCounted uint
}

func newBreakdownSeed(t *testing.T) *breakdownSeed {
	t.Helper()
	store := newTestStore(t)
	day1, err := model.ParseDateLabel("2026-01-01")
	if err != nil {
		t.Fatalf("parse date: %v", err)
	}
	day2 := day1.AddDate(0, 0, 1)
	seed := &breakdownSeed{store: store, day1: day1, day2: day2}

	seed.l1 = seedLog(t, store, model.LLMUsageLog{
		UserID: 7, APIKeyID: 1, ServiceModelID: 10, Agent: "codex",
		PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, CostPlatformNanos: 300,
		CreatedAt: day1.Add(12 * time.Hour),
	})
	seed.l2 = seedLog(t, store, model.LLMUsageLog{
		UserID: 7, APIKeyID: 2, ServiceModelID: 20, Agent: "codex",
		PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30, CostPlatformNanos: 100,
		CreatedAt: day2.Add(12 * time.Hour),
	})
	seed.l3 = seedLog(t, store, model.LLMUsageLog{
		UserID: 7, APIKeyID: 1, ServiceModelID: 10, Agent: "claude",
		PromptTokens: 5, CompletionTokens: 0, TotalTokens: 5, CostPlatformNanos: 200,
		CreatedAt: day1.Add(12 * time.Hour),
	})

	// 排除项 1：他人明细。
	seedLog(t, store, model.LLMUsageLog{
		UserID: 8, APIKeyID: 1, ServiceModelID: 10, Agent: "codex",
		CostPlatformNanos: 999, CreatedAt: day1.Add(12 * time.Hour),
	})
	// 排除项 2：显式不计配额。
	notCounted := model.LLMUsageLog{
		UserID: 7, APIKeyID: 1, ServiceModelID: 10, Agent: "codex",
		CostPlatformNanos: 999, CreatedAt: day1.Add(12 * time.Hour),
	}
	notCounted.SetCountTowardQuota(false)
	seed.notCounted = seedLog(t, store, notCounted)
	// 排除项 3：区间前一日。
	seedLog(t, store, model.LLMUsageLog{
		UserID: 7, APIKeyID: 1, ServiceModelID: 10, Agent: "codex",
		CostPlatformNanos: 999, CreatedAt: day1.AddDate(0, 0, -1).Add(12 * time.Hour),
	})
	// 排除项 4：区间后一日（EndDate 含当日的上界哨兵）。
	seedLog(t, store, model.LLMUsageLog{
		UserID: 7, APIKeyID: 1, ServiceModelID: 10, Agent: "codex",
		CostPlatformNanos: 999, CreatedAt: day2.AddDate(0, 0, 1).Add(12 * time.Hour),
	})
	return seed
}

// filter 返回区间内含当日、user 7 的过滤条件。
func (s *breakdownSeed) filter() model.UsageFilter {
	return model.UsageFilter{UserID: 7, StartDate: &s.day1, EndDate: &s.day2}
}

// assertBreakdown 同时断言聚合行与合计。
func assertBreakdown(t *testing.T, got model.UserUsageBreakdown, wantRows []model.UserUsageBreakdownRow, wantTotals model.UserUsageBreakdownTotals) {
	t.Helper()
	if !reflect.DeepEqual(got.Rows, wantRows) {
		t.Fatalf("Rows = %+v, want %+v", got.Rows, wantRows)
	}
	if !reflect.DeepEqual(got.Totals, wantTotals) {
		t.Fatalf("Totals = %+v, want %+v", got.Totals, wantTotals)
	}
}

// assertUsageLogIDSet 按集合断言返回明细的 ID。
func assertUsageLogIDSet(t *testing.T, logs []model.LLMUsageLog, want []uint) {
	t.Helper()
	got := make(map[uint]bool, len(logs))
	for i := range logs {
		got[logs[i].ID] = true
	}
	if len(got) != len(want) {
		t.Fatalf("log IDs = %v, want %v", got, want)
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("log IDs = %v, missing %d", got, id)
		}
	}
}

func TestQueryUserUsageBreakdown(t *testing.T) {
	baseTotals := model.UserUsageBreakdownTotals{
		RequestCount: 3, PromptTokens: 35, CompletionTokens: 15, TotalTokens: 50, CostPlatformNanos: 600,
	}

	t.Run("agent", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		got, err := seed.store.QueryUserUsageBreakdown(testCtx(), seed.filter(), "agent")
		if err != nil {
			t.Fatalf("QueryUserUsageBreakdown(agent): %v", err)
		}
		wantRows := []model.UserUsageBreakdownRow{
			{Agent: "codex", RequestCount: 2, PromptTokens: 30, CompletionTokens: 15, TotalTokens: 45, CostPlatformNanos: 400},
			{Agent: "claude", RequestCount: 1, PromptTokens: 5, CompletionTokens: 0, TotalTokens: 5, CostPlatformNanos: 200},
		}
		assertBreakdown(t, got, wantRows, baseTotals)
	})

	t.Run("agent with empty agent participates in sorting", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		seedLog(t, seed.store, model.LLMUsageLog{
			UserID: 7, TotalTokens: 1, CostPlatformNanos: 50,
			CreatedAt: seed.day1.Add(12 * time.Hour),
		})
		got, err := seed.store.QueryUserUsageBreakdown(testCtx(), seed.filter(), "agent")
		if err != nil {
			t.Fatalf("QueryUserUsageBreakdown(agent): %v", err)
		}
		wantRows := []model.UserUsageBreakdownRow{
			{Agent: "codex", RequestCount: 2, PromptTokens: 30, CompletionTokens: 15, TotalTokens: 45, CostPlatformNanos: 400},
			{Agent: "claude", RequestCount: 1, PromptTokens: 5, CompletionTokens: 0, TotalTokens: 5, CostPlatformNanos: 200},
			{Agent: "", RequestCount: 1, PromptTokens: 0, CompletionTokens: 0, TotalTokens: 1, CostPlatformNanos: 50},
		}
		if !reflect.DeepEqual(got.Rows, wantRows) {
			t.Fatalf("Rows = %+v, want %+v", got.Rows, wantRows)
		}
		if len(got.Rows) != 3 {
			t.Fatalf("len(Rows) = %d, want 3", len(got.Rows))
		}
		if got.Rows[2].Agent != "" {
			t.Fatalf("last row Agent = %q, want empty", got.Rows[2].Agent)
		}
	})

	t.Run("key", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		got, err := seed.store.QueryUserUsageBreakdown(testCtx(), seed.filter(), "key")
		if err != nil {
			t.Fatalf("QueryUserUsageBreakdown(key): %v", err)
		}
		wantRows := []model.UserUsageBreakdownRow{
			{APIKeyID: 1, RequestCount: 2, PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20, CostPlatformNanos: 500},
			{APIKeyID: 2, RequestCount: 1, PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30, CostPlatformNanos: 100},
		}
		assertBreakdown(t, got, wantRows, baseTotals)
	})

	t.Run("service_model", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		got, err := seed.store.QueryUserUsageBreakdown(testCtx(), seed.filter(), "service_model")
		if err != nil {
			t.Fatalf("QueryUserUsageBreakdown(service_model): %v", err)
		}
		wantRows := []model.UserUsageBreakdownRow{
			{ServiceModelID: 10, RequestCount: 2, PromptTokens: 15, CompletionTokens: 5, TotalTokens: 20, CostPlatformNanos: 500},
			{ServiceModelID: 20, RequestCount: 1, PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30, CostPlatformNanos: 100},
		}
		assertBreakdown(t, got, wantRows, baseTotals)
	})

	t.Run("equal cost sorts by dimension ascending", func(t *testing.T) {
		store := newTestStore(t)
		day1, err := model.ParseDateLabel("2026-01-01")
		if err != nil {
			t.Fatalf("parse date: %v", err)
		}
		day2 := day1.AddDate(0, 0, 1)
		created := day1.Add(12 * time.Hour)

		// 一条更高费用的主序行 + 三条费用并列行（维度值彼此不同）；
		// 主序行的维度值取最大，若费用 DESC 丢失、仅按维度升序排序，其位置会不同。
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, APIKeyID: 50, ServiceModelID: 60, Agent: "zeta-prime",
			TotalTokens: 4, CostPlatformNanos: 500, CreatedAt: created,
		})
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, APIKeyID: 20, ServiceModelID: 30, Agent: "zeta",
			TotalTokens: 1, CostPlatformNanos: 100, CreatedAt: created,
		})
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, APIKeyID: 10, ServiceModelID: 20, Agent: "alpha",
			TotalTokens: 2, CostPlatformNanos: 100, CreatedAt: created,
		})
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, APIKeyID: 15, ServiceModelID: 25, Agent: "mid",
			TotalTokens: 3, CostPlatformNanos: 100, CreatedAt: created,
		})

		filter := model.UsageFilter{UserID: 7, StartDate: &day1, EndDate: &day2}
		totals := model.UserUsageBreakdownTotals{
			RequestCount: 4, PromptTokens: 0, CompletionTokens: 0, TotalTokens: 10, CostPlatformNanos: 800,
		}
		for _, tc := range []struct {
			groupBy  string
			wantRows []model.UserUsageBreakdownRow
		}{
			{
				groupBy: "agent",
				wantRows: []model.UserUsageBreakdownRow{
					{Agent: "zeta-prime", RequestCount: 1, TotalTokens: 4, CostPlatformNanos: 500},
					{Agent: "alpha", RequestCount: 1, TotalTokens: 2, CostPlatformNanos: 100},
					{Agent: "mid", RequestCount: 1, TotalTokens: 3, CostPlatformNanos: 100},
					{Agent: "zeta", RequestCount: 1, TotalTokens: 1, CostPlatformNanos: 100},
				},
			},
			{
				groupBy: "key",
				wantRows: []model.UserUsageBreakdownRow{
					{APIKeyID: 50, RequestCount: 1, TotalTokens: 4, CostPlatformNanos: 500},
					{APIKeyID: 10, RequestCount: 1, TotalTokens: 2, CostPlatformNanos: 100},
					{APIKeyID: 15, RequestCount: 1, TotalTokens: 3, CostPlatformNanos: 100},
					{APIKeyID: 20, RequestCount: 1, TotalTokens: 1, CostPlatformNanos: 100},
				},
			},
			{
				groupBy: "service_model",
				wantRows: []model.UserUsageBreakdownRow{
					{ServiceModelID: 60, RequestCount: 1, TotalTokens: 4, CostPlatformNanos: 500},
					{ServiceModelID: 20, RequestCount: 1, TotalTokens: 2, CostPlatformNanos: 100},
					{ServiceModelID: 25, RequestCount: 1, TotalTokens: 3, CostPlatformNanos: 100},
					{ServiceModelID: 30, RequestCount: 1, TotalTokens: 1, CostPlatformNanos: 100},
				},
			},
		} {
			t.Run(tc.groupBy, func(t *testing.T) {
				got, err := store.QueryUserUsageBreakdown(testCtx(), filter, tc.groupBy)
				if err != nil {
					t.Fatalf("QueryUserUsageBreakdown(%s): %v", tc.groupBy, err)
				}
				assertBreakdown(t, got, tc.wantRows, totals)
			})
		}
	})

	t.Run("date range includes both endpoint days", func(t *testing.T) {
		store := newTestStore(t)
		day1, err := model.ParseDateLabel("2026-01-01")
		if err != nil {
			t.Fatalf("parse date: %v", err)
		}
		day2 := day1.AddDate(0, 0, 1)

		// 区间内：起始日 00:00 整点、结束日 23:59:59（含首含尾）。
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, Agent: "start-day", TotalTokens: 1, CostPlatformNanos: 10, CreatedAt: day1,
		})
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, Agent: "end-day", TotalTokens: 2, CostPlatformNanos: 20,
			CreatedAt: day2.Add(23*time.Hour + 59*time.Minute + 59*time.Second),
		})
		// 区间外：起始日前一秒、结束日次日 00:00 整点。
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, Agent: "before-start", TotalTokens: 4, CostPlatformNanos: 40,
			CreatedAt: day1.Add(-time.Second),
		})
		seedLog(t, store, model.LLMUsageLog{
			UserID: 7, Agent: "after-end", TotalTokens: 8, CostPlatformNanos: 80,
			CreatedAt: day2.AddDate(0, 0, 1),
		})

		filter := model.UsageFilter{UserID: 7, StartDate: &day1, EndDate: &day2}
		got, err := store.QueryUserUsageBreakdown(testCtx(), filter, "agent")
		if err != nil {
			t.Fatalf("QueryUserUsageBreakdown(agent): %v", err)
		}
		wantRows := []model.UserUsageBreakdownRow{
			{Agent: "end-day", RequestCount: 1, PromptTokens: 0, CompletionTokens: 0, TotalTokens: 2, CostPlatformNanos: 20},
			{Agent: "start-day", RequestCount: 1, PromptTokens: 0, CompletionTokens: 0, TotalTokens: 1, CostPlatformNanos: 10},
		}
		wantTotals := model.UserUsageBreakdownTotals{
			RequestCount: 2, PromptTokens: 0, CompletionTokens: 0, TotalTokens: 3, CostPlatformNanos: 30,
		}
		assertBreakdown(t, got, wantRows, wantTotals)
	})

	t.Run("no data returns empty rows", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		f := model.UsageFilter{UserID: 9999, StartDate: &seed.day1, EndDate: &seed.day2}
		got, err := seed.store.QueryUserUsageBreakdown(testCtx(), f, "agent")
		if err != nil {
			t.Fatalf("QueryUserUsageBreakdown(agent): %v", err)
		}
		if got.Rows == nil {
			t.Fatal("Rows must be a non-nil empty slice")
		}
		if len(got.Rows) != 0 {
			t.Fatalf("len(Rows) = %d, want 0", len(got.Rows))
		}
		if !reflect.DeepEqual(got.Totals, model.UserUsageBreakdownTotals{}) {
			t.Fatalf("Totals = %+v, want zero value", got.Totals)
		}
		raw, err := json.Marshal(got.Rows)
		if err != nil {
			t.Fatalf("marshal rows: %v", err)
		}
		if string(raw) != "[]" {
			t.Fatalf("marshaled Rows = %s, want []", raw)
		}
	})

	t.Run("invalid dimension", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		if _, err := seed.store.QueryUserUsageBreakdown(testCtx(), seed.filter(), "model"); err == nil {
			t.Fatal("QueryUserUsageBreakdown(model) must return an error")
		}
	})
}

func TestUsageFilterQuotaCounted(t *testing.T) {
	t.Run("ListUsageLogs", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		f := seed.filter()

		f.QuotaCounted = true
		logs, total, err := seed.store.ListUsageLogs(testCtx(), f, 1, 50)
		if err != nil {
			t.Fatalf("ListUsageLogs(QuotaCounted=true): %v", err)
		}
		if total != 3 || len(logs) != 3 {
			t.Fatalf("QuotaCounted=true: total=%d rows=%d, want 3/3", total, len(logs))
		}
		assertUsageLogIDSet(t, logs, []uint{seed.l1, seed.l2, seed.l3})

		// QuotaCounted=false 时不追加配额过滤，返回区间内该用户全部 4 条。
		f.QuotaCounted = false
		logs, total, err = seed.store.ListUsageLogs(testCtx(), f, 1, 50)
		if err != nil {
			t.Fatalf("ListUsageLogs(QuotaCounted=false): %v", err)
		}
		if total != 4 || len(logs) != 4 {
			t.Fatalf("QuotaCounted=false: total=%d rows=%d, want 4/4", total, len(logs))
		}
		assertUsageLogIDSet(t, logs, []uint{seed.l1, seed.l2, seed.l3, seed.notCounted})
	})

	t.Run("QueryUsageSummary unaffected", func(t *testing.T) {
		seed := newBreakdownSeed(t)
		if err := seed.store.UpsertDailyUsage(testCtx(), &model.LLMUsageLog{
			UserID: 7, APIKeyID: 1, ServiceModelID: 10,
			TotalTokens: 50, CostPlatformNanos: 600,
			CreatedAt: seed.day1.Add(12 * time.Hour),
		}); err != nil {
			t.Fatalf("UpsertDailyUsage: %v", err)
		}
		rows, err := seed.store.QueryUsageSummary(testCtx(), seed.filter(), "date")
		if err != nil {
			t.Fatalf("QueryUsageSummary(date): %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("len(rows) = %d, want 1", len(rows))
		}
		if rows[0].RequestCount != 1 || rows[0].TotalTokens != 50 {
			t.Fatalf("row = %+v, want request_count=1 total_tokens=50", rows[0])
		}
	})
}
