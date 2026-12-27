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

package billing_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"aigate/internal/billing"
	"aigate/internal/model"
)

// readCorrectionOutbox 按 usage_id 读取 outbox 行。
func readCorrectionOutbox(t *testing.T, raw *gorm.DB, usageID string) model.UsageOutbox {
	t.Helper()
	var outbox model.UsageOutbox
	if err := raw.Where("usage_id = ?", usageID).First(&outbox).Error; err != nil {
		t.Fatalf("read outbox %q: %v", usageID, err)
	}
	return outbox
}

// decodeOutboxUsage 把 outbox payload 解码回 LLMUsageLog 快照。
func decodeOutboxUsage(t *testing.T, payload string) model.LLMUsageLog {
	t.Helper()
	var entry model.LLMUsageLog
	if err := json.Unmarshal([]byte(payload), &entry); err != nil {
		t.Fatalf("unmarshal outbox payload: %v", err)
	}
	return entry
}

// insertCorrectionOutbox 为一条用量写入指定状态的 outbox 行，payload 为该用量的 JSON 快照。
func insertCorrectionOutbox(t *testing.T, store *model.Store, row *model.LLMUsageLog, status string, at time.Time) {
	t.Helper()
	rawPayload, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("marshal outbox payload: %v", err)
	}
	outbox := &model.UsageOutbox{
		UsageID:       *row.UsageID,
		Status:        status,
		NextAttemptAt: at,
		Payload:       string(rawPayload),
		CreatedAt:     at,
		UpdatedAt:     at,
	}
	if err := store.InsertUsageOutbox(context.Background(), outbox); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}
}

// 未投影（pending/dead）的 outbox 用量：纠错成功改写账本与 outbox payload 的成本/时段，
// 不依赖也不写入 daily_usage_summaries 与五张派生日表（不累计 delta、不产生重复计数）。
// 原实现会因缺日聚合行直接报错回滚。
func TestCorrectPrice_UpdatesUnprojectedOutboxPayloadWithoutDelta(t *testing.T) {
	for _, status := range []string{model.UsageOutboxPending, model.UsageOutboxDead} {
		t.Run(status, func(t *testing.T) {
			store, raw := newCorrectionTestStore(t)
			ctx := context.Background()
			m := createCorrectionModel(t, store, false)
			p := &model.AIModelPrice{
				ProviderModelID: m.ID,
				Currency:        "CNY",
				EffectiveAt:     time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				PeakHours:       "{}",
				BaseOutputNanos: 1_000_000,
			}
			if err := store.CreateProviderModelPrice(ctx, p, nil); err != nil {
				t.Fatalf("create price: %v", err)
			}
			created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
			usageID := strings.Repeat("5", 64)
			if status == model.UsageOutboxDead {
				usageID = strings.Repeat("6", 64)
			}
			row := &model.LLMUsageLog{
				UsageID:           &usageID,
				APIKeyID:          2,
				UserID:            1,
				ProviderModelID:   m.ID,
				ServiceModelID:    3,
				GroupID:           4,
				Endpoint:          "/v1/chat/completions",
				Agent:             "codex",
				RawUserAgent:      "ua-keep",
				ServiceModelName:  "svc-keep",
				Currency:          "CNY",
				PromptTokens:      10,
				CompletionTokens:  100,
				TotalTokens:       110,
				CostVendorNanos:   100,
				CostPlatformNanos: 100,
				PriceID:           p.ID,
				PricingPeriod:     model.PricingPeriodOffpeak,
				PricingSource:     model.PricingSourceComputed,
				FXRateMicros:      1_000_000,
				CreatedAt:         created,
			}
			row.SetCountTowardQuota(true)
			if err := store.InsertUsageLog(ctx, row); err != nil {
				t.Fatalf("insert usage: %v", err)
			}
			insertCorrectionOutbox(t, store, row, status, created)
			// 故意不建 daily_usage_summaries 行：worker 尚未投影该用量。

			res, err := billing.CorrectPrice(ctx, store, p.ID, billing.PriceCorrection{
				PeakHours: "{}",
				Base:      billing.BasePrice{Output: 2_000_000},
			})
			if err != nil {
				t.Fatalf("CorrectPrice with %s outbox: %v", status, err)
			}
			if res.AffectedUsageCount != 1 || res.SkippedUpstreamCount != 0 {
				t.Fatalf("result = %+v, want affected=1 skipped=0", res)
			}
			rows, err := store.ListUsageLogsByPriceSource(ctx, p.ID, model.PricingSourceComputed, 0, 10)
			if err != nil || len(rows) != 1 {
				t.Fatalf("usage rows = %+v err=%v", rows, err)
			}
			if rows[0].CostVendorNanos != 200 || rows[0].CostPlatformNanos != 200 ||
				rows[0].PricingPeriod != model.PricingPeriodOffpeak {
				t.Fatalf("ledger after correction = %+v, want 200/200 offpeak", rows[0])
			}
			gotOutbox := readCorrectionOutbox(t, raw, usageID)
			if gotOutbox.Status != status {
				t.Fatalf("outbox status = %q, want %q (correction must not transition it)", gotOutbox.Status, status)
			}
			entry := decodeOutboxUsage(t, gotOutbox.Payload)
			if entry.CostVendorNanos != 200 || entry.CostPlatformNanos != 200 ||
				entry.PricingPeriod != model.PricingPeriodOffpeak {
				t.Fatalf("outbox payload costs = %d/%d period=%q, want 200/200 offpeak",
					entry.CostVendorNanos, entry.CostPlatformNanos, entry.PricingPeriod)
			}
			if entry.RawUserAgent != "ua-keep" || entry.ServiceModelName != "svc-keep" ||
				entry.Currency != "CNY" || entry.TotalTokens != 110 {
				t.Fatalf("outbox payload lost unrelated fields: %+v", entry)
			}
			if entry.UsageID == nil || *entry.UsageID != usageID {
				t.Fatalf("outbox payload usage_id = %v, want %q", entry.UsageID, usageID)
			}
			if n := countRawRows(t, raw, "daily_usage_summaries"); n != 0 {
				t.Fatalf("daily_usage_summaries = %d, want 0 (unprojected usage must not accumulate delta)", n)
			}
			for _, table := range []string{
				"daily_usage_models",
				"daily_usage_keys",
				"daily_usage_users",
				"daily_usage_groups",
				"daily_usage_agents",
			} {
				if n := countRawRows(t, raw, table); n != 0 {
					t.Fatalf("%s = %d, want 0 (unprojected usage must not accumulate derived delta)", table, n)
				}
			}
		})
	}
}

// 未投影用量在 peak_hours 变化时同步改写 outbox payload 的 PricingPeriod，使后续投影口径与账本一致。
func TestCorrectPrice_PeakHoursChangeUpdatesUnprojectedOutboxPeriod(t *testing.T) {
	store, raw := newCorrectionTestStore(t)
	ctx := context.Background()
	m := createCorrectionModel(t, store, true)
	oldSchedule := `{"timezone":"UTC","windows":[{"days":[1],"start":"00:00","end":"01:00"}]}`
	newSchedule := `{"timezone":"UTC","windows":[{"days":[1],"start":"09:00","end":"12:00"}]}`
	p := &model.AIModelPrice{
		ProviderModelID: m.ID,
		Currency:        "CNY",
		EffectiveAt:     time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC),
		PeakHours:       oldSchedule,
		BaseOutputNanos: 1_000_000,
	}
	origRates := []model.AIModelPriceRate{
		{Component: "output", Period: "peak", ContextMinTokens: 0, AmountNanos: 3_000_000},
	}
	if err := store.CreateProviderModelPrice(ctx, p, origRates); err != nil {
		t.Fatalf("create price: %v", err)
	}
	created := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	usageID := strings.Repeat("7", 64)
	row := &model.LLMUsageLog{
		UsageID:           &usageID,
		APIKeyID:          1,
		UserID:            1,
		ProviderModelID:   m.ID,
		ServiceModelID:    1,
		PromptTokens:      10,
		CompletionTokens:  100,
		TotalTokens:       110,
		CostVendorNanos:   100,
		CostPlatformNanos: 100,
		PriceID:           p.ID,
		PricingPeriod:     model.PricingPeriodOffpeak,
		PricingSource:     model.PricingSourceComputed,
		FXRateMicros:      1_000_000,
		CreatedAt:         created,
	}
	row.SetCountTowardQuota(true)
	if err := store.InsertUsageLog(ctx, row); err != nil {
		t.Fatalf("insert usage: %v", err)
	}
	insertCorrectionOutbox(t, store, row, model.UsageOutboxPending, created)

	res, err := billing.CorrectPrice(ctx, store, p.ID, billing.PriceCorrection{
		PeakHours: newSchedule,
		Base:      billing.BasePrice{Output: 1_000_000},
		Rates:     []billing.Rate{{Component: "output", Period: "peak", ContextMinTokens: 0, AmountNanos: 3_000_000}},
	})
	if err != nil {
		t.Fatalf("CorrectPrice: %v", err)
	}
	if res.AffectedUsageCount != 1 || !res.PeakHoursChanged {
		t.Fatalf("result = %+v, want affected=1 peak_hours_changed=true", res)
	}
	rows, err := store.ListUsageLogsByPriceSource(ctx, p.ID, model.PricingSourceComputed, 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("usage rows = %+v err=%v", rows, err)
	}
	if rows[0].PricingPeriod != model.PricingPeriodPeak {
		t.Fatalf("ledger period = %q, want peak", rows[0].PricingPeriod)
	}
	entry := decodeOutboxUsage(t, readCorrectionOutbox(t, raw, usageID).Payload)
	if entry.PricingPeriod != rows[0].PricingPeriod ||
		entry.CostVendorNanos != rows[0].CostVendorNanos ||
		entry.CostPlatformNanos != rows[0].CostPlatformNanos {
		t.Fatalf("outbox payload = period %q costs %d/%d, want match ledger period %q costs %d/%d",
			entry.PricingPeriod, entry.CostVendorNanos, entry.CostPlatformNanos,
			rows[0].PricingPeriod, rows[0].CostVendorNanos, rows[0].CostPlatformNanos)
	}
	if n := countRawRows(t, raw, "daily_usage_summaries"); n != 0 {
		t.Fatalf("daily_usage_summaries = %d, want 0", n)
	}
}

// 已投影（done）的 outbox 用量仍走原有 delta 路径：daily_usage_summaries 有行时累加 delta
// 且不改写 done 行的 payload。
func TestCorrectPrice_DoneOutboxKeepsDeltaPath(t *testing.T) {
	store, raw := newCorrectionTestStore(t)
	ctx := context.Background()
	m := createCorrectionModel(t, store, false)
	p := &model.AIModelPrice{
		ProviderModelID: m.ID,
		Currency:        "CNY",
		EffectiveAt:     time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		PeakHours:       "{}",
		BaseOutputNanos: 1_000_000,
	}
	if err := store.CreateProviderModelPrice(ctx, p, nil); err != nil {
		t.Fatalf("create price: %v", err)
	}
	created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	usageID := strings.Repeat("8", 64)
	row := &model.LLMUsageLog{
		UsageID:           &usageID,
		APIKeyID:          2,
		UserID:            1,
		ProviderModelID:   m.ID,
		ServiceModelID:    3,
		PromptTokens:      10,
		CompletionTokens:  100,
		TotalTokens:       110,
		CostVendorNanos:   100,
		CostPlatformNanos: 100,
		PriceID:           p.ID,
		PricingPeriod:     model.PricingPeriodOffpeak,
		PricingSource:     model.PricingSourceComputed,
		FXRateMicros:      1_000_000,
		CreatedAt:         created,
	}
	row.SetCountTowardQuota(true)
	if err := store.InsertUsageLog(ctx, row); err != nil {
		t.Fatalf("insert usage: %v", err)
	}
	if err := store.UpsertDailyUsage(ctx, row); err != nil {
		t.Fatalf("upsert daily usage: %v", err)
	}
	insertCorrectionOutbox(t, store, row, model.UsageOutboxDone, created)

	res, err := billing.CorrectPrice(ctx, store, p.ID, billing.PriceCorrection{
		PeakHours: "{}",
		Base:      billing.BasePrice{Output: 2_000_000},
	})
	if err != nil {
		t.Fatalf("CorrectPrice with done outbox: %v", err)
	}
	if res.AffectedUsageCount != 1 {
		t.Fatalf("result = %+v, want affected=1", res)
	}
	if summary := findUsageSummary(t, store, m.ID, 3); summary.CostVendorNanos != 200 || summary.CostPlatformNanos != 200 {
		t.Fatalf("daily summary after correction = %d/%d, want 200/200", summary.CostVendorNanos, summary.CostPlatformNanos)
	}
	gotOutbox := readCorrectionOutbox(t, raw, usageID)
	if gotOutbox.Status != model.UsageOutboxDone {
		t.Fatalf("outbox status = %q, want done", gotOutbox.Status)
	}
	entry := decodeOutboxUsage(t, gotOutbox.Payload)
	if entry.CostVendorNanos != 100 || entry.CostPlatformNanos != 100 {
		t.Fatalf("done outbox payload was rewritten to %d/%d, want unchanged 100/100",
			entry.CostVendorNanos, entry.CostPlatformNanos)
	}
}

// 有 UsageID 但无 outbox 行（旧数据或 done 行已清理）仍按 legacy 路径要求 daily_usage_summaries 行，
// 缺行时整体回滚，不掩盖数据不一致。
func TestCorrectPrice_UsageIDWithoutOutboxStillRequiresDailySummary(t *testing.T) {
	store, raw := newCorrectionTestStore(t)
	ctx := context.Background()
	m := createCorrectionModel(t, store, false)
	p := &model.AIModelPrice{
		ProviderModelID: m.ID,
		Currency:        "CNY",
		EffectiveAt:     time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		PeakHours:       "{}",
		BaseOutputNanos: 1_000_000,
	}
	if err := store.CreateProviderModelPrice(ctx, p, nil); err != nil {
		t.Fatalf("create price: %v", err)
	}
	usageID := strings.Repeat("9", 64)
	row := &model.LLMUsageLog{
		UsageID:           &usageID,
		APIKeyID:          2,
		UserID:            1,
		ProviderModelID:   m.ID,
		ServiceModelID:    3,
		PromptTokens:      10,
		CompletionTokens:  100,
		TotalTokens:       110,
		CostVendorNanos:   100,
		CostPlatformNanos: 100,
		PriceID:           p.ID,
		PricingPeriod:     model.PricingPeriodOffpeak,
		PricingSource:     model.PricingSourceComputed,
		FXRateMicros:      1_000_000,
		CreatedAt:         time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC),
	}
	row.SetCountTowardQuota(true)
	if err := store.InsertUsageLog(ctx, row); err != nil {
		t.Fatalf("insert usage: %v", err)
	}
	// 无 outbox 行也无 daily_usage_summaries 行。

	if _, err := billing.CorrectPrice(ctx, store, p.ID, billing.PriceCorrection{
		PeakHours: "{}",
		Base:      billing.BasePrice{Output: 2_000_000},
	}); err == nil {
		t.Fatal("CorrectPrice must fail when legacy usage has no daily summary row")
	}
	rows, err := store.ListUsageLogsByPriceSource(ctx, p.ID, model.PricingSourceComputed, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].CostVendorNanos != 100 || rows[0].CostPlatformNanos != 100 {
		t.Fatalf("usage changed after rollback: %+v err=%v", rows, err)
	}
	if n := countRawRows(t, raw, "ai_model_price_corrections"); n != 0 {
		t.Fatalf("ai_model_price_corrections = %d, want 0", n)
	}
}

// ResyncPriceUsage 复用同一重算逻辑：未投影的 pending outbox 用量只改写 payload 成本、
// 不要求也不写入 daily_usage_summaries。
func TestResyncPriceUsage_UpdatesUnprojectedOutboxPayload(t *testing.T) {
	store, raw := newCorrectionTestStore(t)
	ctx := context.Background()
	m := createCorrectionModel(t, store, false)
	p := &model.AIModelPrice{
		ProviderModelID: m.ID,
		Currency:        "CNY",
		EffectiveAt:     time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		PeakHours:       "{}",
		BaseOutputNanos: 2_000_000,
	}
	if err := store.CreateProviderModelPrice(ctx, p, nil); err != nil {
		t.Fatalf("create price: %v", err)
	}
	created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	usageID := strings.Repeat("a", 64)
	row := &model.LLMUsageLog{
		UsageID:           &usageID,
		APIKeyID:          2,
		UserID:            1,
		ProviderModelID:   m.ID,
		ServiceModelID:    3,
		PromptTokens:      10,
		CompletionTokens:  100,
		TotalTokens:       110,
		CostVendorNanos:   100,
		CostPlatformNanos: 100,
		PriceID:           p.ID,
		PricingPeriod:     model.PricingPeriodOffpeak,
		PricingSource:     model.PricingSourceComputed,
		FXRateMicros:      1_000_000,
		CreatedAt:         created,
	}
	row.SetCountTowardQuota(true)
	if err := store.InsertUsageLog(ctx, row); err != nil {
		t.Fatalf("insert usage: %v", err)
	}
	insertCorrectionOutbox(t, store, row, model.UsageOutboxPending, created)

	resynced, err := billing.ResyncPriceUsage(ctx, store, p.ID, false)
	if err != nil {
		t.Fatalf("ResyncPriceUsage: %v", err)
	}
	if resynced != 1 {
		t.Fatalf("resynced = %d, want 1", resynced)
	}
	rows, err := store.ListUsageLogsByPriceSource(ctx, p.ID, model.PricingSourceComputed, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].CostVendorNanos != 200 || rows[0].CostPlatformNanos != 200 {
		t.Fatalf("usage rows = %+v err=%v, want 200/200", rows, err)
	}
	gotOutbox := readCorrectionOutbox(t, raw, usageID)
	if gotOutbox.Status != model.UsageOutboxPending {
		t.Fatalf("outbox status = %q, want pending", gotOutbox.Status)
	}
	entry := decodeOutboxUsage(t, gotOutbox.Payload)
	if entry.CostVendorNanos != 200 || entry.CostPlatformNanos != 200 {
		t.Fatalf("outbox payload costs = %d/%d, want 200/200", entry.CostVendorNanos, entry.CostPlatformNanos)
	}
	if n := countRawRows(t, raw, "daily_usage_summaries"); n != 0 {
		t.Fatalf("daily_usage_summaries = %d, want 0", n)
	}
}

// CorrectPriceGroup 走同一单变体重算逻辑：组内未投影的 pending outbox 用量在缺日聚行时也能纠错，
// payload 成本被改写且不累计 delta。
func TestCorrectPriceGroup_UpdatesUnprojectedOutboxPayload(t *testing.T) {
	store, raw := newCorrectionTestStore(t)
	ctx := context.Background()
	rows := []model.AIModel{
		{Provider: "p", ModelID: "group-outbox", ModelName: "m", URL: "https://up.example/v1", CredentialID: 1, ModelType: model.AIModelKindUp, Protocols: []string{"openai-completions"}, QuotaDay: -1, Enabled: true},
		{Provider: "p", ModelID: "group-outbox", ModelName: "m", URL: "https://up.example/v1", CredentialID: 2, ModelType: model.AIModelKindUp, Protocols: []string{"openai-completions"}, QuotaDay: -1, Enabled: true},
	}
	if err := store.CreateProviderModelGroup(ctx, rows, nil); err != nil {
		t.Fatalf("CreateProviderModelGroup: %v", err)
	}
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if _, err := store.CreateProviderModelPriceGroup(ctx, rows[0].ID, model.AIModelPrice{
		Currency: "CNY", EffectiveAt: at, PeakHours: "{}", BaseOutputNanos: 1_000_000,
	}, nil); err != nil {
		t.Fatalf("CreateProviderModelPriceGroup: %v", err)
	}
	snaps, err := store.ListProviderModelPriceSnapshots(ctx, rows[1].ID)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("variant snapshots = %+v err=%v", snaps, err)
	}
	priceID := snaps[0].Price.ID
	created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	usageID := strings.Repeat("b", 64)
	row := &model.LLMUsageLog{
		UsageID:           &usageID,
		APIKeyID:          11,
		UserID:            2,
		ProviderModelID:   rows[1].ID,
		ServiceModelID:    21,
		PromptTokens:      10,
		CompletionTokens:  100,
		TotalTokens:       110,
		CostVendorNanos:   100,
		CostPlatformNanos: 100,
		PriceID:           priceID,
		PricingPeriod:     model.PricingPeriodOffpeak,
		PricingSource:     model.PricingSourceComputed,
		FXRateMicros:      1_000_000,
		CreatedAt:         created,
	}
	row.SetCountTowardQuota(true)
	if err := store.InsertUsageLog(ctx, row); err != nil {
		t.Fatalf("insert usage: %v", err)
	}
	insertCorrectionOutbox(t, store, row, model.UsageOutboxPending, created)

	res, err := billing.CorrectPriceGroup(ctx, store, rows[0].ID, priceID, billing.PriceCorrection{
		PeakHours: "{}",
		Base:      billing.BasePrice{Output: 2_000_000},
	})
	if err != nil {
		t.Fatalf("CorrectPriceGroup: %v", err)
	}
	if res.AffectedUsageCount != 1 || len(res.PriceIDs) != 2 {
		t.Fatalf("group result = %+v, want affected=1 price_ids=2", res)
	}
	gotOutbox := readCorrectionOutbox(t, raw, usageID)
	if gotOutbox.Status != model.UsageOutboxPending {
		t.Fatalf("outbox status = %q, want pending", gotOutbox.Status)
	}
	entry := decodeOutboxUsage(t, gotOutbox.Payload)
	if entry.CostVendorNanos != 200 || entry.CostPlatformNanos != 200 {
		t.Fatalf("outbox payload costs = %d/%d, want 200/200", entry.CostVendorNanos, entry.CostPlatformNanos)
	}
	if n := countRawRows(t, raw, "daily_usage_summaries"); n != 0 {
		t.Fatalf("daily_usage_summaries = %d, want 0", n)
	}
}
