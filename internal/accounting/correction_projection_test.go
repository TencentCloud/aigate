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

package accounting_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/billing"
	"aigate/internal/model"
)

// TestCorrectPriceBeforeOutboxProjection 回归浏览器 e2e 的竞态：用量已写入同步账本但 worker
// 尚未投影 outbox 时立即纠错，必须成功（原实现因缺 daily_usage_summaries 行返回错误回滚），
// 且新成本随 outbox payload 在随后投影时一次落库：日聚合与五张派生日表成本为新值、
// 行数/次数只累计一次、outbox 变 done。dead 行经重驱动后同样使用新成本。
func TestCorrectPriceBeforeOutboxProjection(t *testing.T) {
	for _, status := range []string{model.UsageOutboxPending, model.UsageOutboxDead} {
		t.Run(status, func(t *testing.T) {
			store := newTestStore(t)
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Millisecond)
			m := &model.AIModel{ModelType: model.AIModelKindUp, ModelID: "correction-outbox", URL: "https://upstream.example/v1", Currency: "CNY"}
			if err := store.CreateProviderModel(ctx, m); err != nil {
				t.Fatalf("create provider model: %v", err)
			}
			p := &model.AIModelPrice{
				ProviderModelID: m.ID,
				Currency:        "CNY",
				EffectiveAt:     now.Add(-time.Hour),
				PeakHours:       "{}",
				BaseOutputNanos: 1_000_000,
			}
			if err := store.CreateProviderModelPrice(ctx, p, nil); err != nil {
				t.Fatalf("create price: %v", err)
			}
			usageID := strings.Repeat("d", 64)
			if status == model.UsageOutboxDead {
				usageID = strings.Repeat("e", 64)
			}
			entry := model.LLMUsageLog{
				UsageID:           &usageID,
				UserID:            7,
				APIKeyID:          8,
				GroupID:           9,
				ProviderModelID:   m.ID,
				ServiceModelID:    10,
				Endpoint:          "/v1/chat/completions",
				Agent:             "agent-x",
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
				StatusCode:        200,
				Latency:           20,
				CreatedAt:         now,
			}
			entry.SetCountTowardQuota(true)
			if _, err := store.InsertUsageLogIdempotent(ctx, &entry); err != nil {
				t.Fatalf("insert usage ledger: %v", err)
			}
			payload, err := json.Marshal(&entry)
			if err != nil {
				t.Fatalf("marshal outbox payload: %v", err)
			}
			outbox := &model.UsageOutbox{
				UsageID:       usageID,
				Status:        status,
				NextAttemptAt: now.Add(-time.Minute),
				Payload:       string(payload),
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			if err := store.InsertUsageOutbox(ctx, outbox); err != nil {
				t.Fatalf("insert outbox: %v", err)
			}
			// 不建 daily_usage_summaries 行：模拟 worker 尚未投影该用量。

			if _, err := billing.CorrectPrice(ctx, store, p.ID, billing.PriceCorrection{
				PeakHours: "{}",
				Base:      billing.BasePrice{Output: 2_000_000},
			}); err != nil {
				t.Fatalf("CorrectPrice before outbox projection: %v", err)
			}
			rows, err := store.ListUsageLogsByPriceSource(ctx, p.ID, model.PricingSourceComputed, 0, 10)
			if err != nil || len(rows) != 1 || rows[0].CostVendorNanos != 200 || rows[0].CostPlatformNanos != 200 {
				t.Fatalf("ledger rows = %+v err=%v, want cost 200/200", rows, err)
			}
			var before model.UsageOutbox
			if err := store.UnscopedDB().Where("usage_id = ?", usageID).First(&before).Error; err != nil {
				t.Fatalf("read outbox before projection: %v", err)
			}
			if before.Status != status {
				t.Fatalf("outbox status = %q, want %q", before.Status, status)
			}
			var updated model.LLMUsageLog
			if err := json.Unmarshal([]byte(before.Payload), &updated); err != nil {
				t.Fatalf("unmarshal outbox payload: %v", err)
			}
			if updated.CostVendorNanos != 200 || updated.CostPlatformNanos != 200 ||
				updated.RawUserAgent != "ua-keep" || updated.ServiceModelName != "svc-keep" {
				t.Fatalf("outbox payload = %+v, want cost 200/200 with unrelated fields kept", updated)
			}
			if n := countWorkerRows(t, store, &model.DailyUsageSummary{}, ""); n != 0 {
				t.Fatalf("daily_usage_summaries before projection = %d, want 0", n)
			}

			if status == model.UsageOutboxDead {
				if n, err := store.RedriveDeadUsageOutbox(ctx, []string{usageID}); err != nil || n != 1 {
					t.Fatalf("redrive dead outbox = %d err=%v, want 1", n, err)
				}
			}
			processNow := time.Now().UTC().Add(time.Second)
			processed, dead, err := accounting.ProcessOutboxOnce(ctx, store, processNow)
			if err != nil {
				t.Fatalf("ProcessOutboxOnce: %v", err)
			}
			if processed != 1 || dead != 0 {
				t.Fatalf("ProcessOutboxOnce = (%d, %d), want (1, 0)", processed, dead)
			}
			got := readOutboxByUsageID(t, store, usageID)
			if got.Status != model.UsageOutboxDone {
				t.Fatalf("outbox status after projection = %q, want done", got.Status)
			}
			if n := countWorkerRows(t, store, &model.DailyUsageSummary{},
				"user_id = ? AND api_key_id = ? AND provider_model_id = ? AND service_model_id = ?",
				7, 8, m.ID, 10); n != 1 {
				t.Fatalf("daily_usage_summaries rows = %d, want 1", n)
			}
			var summary model.DailyUsageSummary
			if err := store.UnscopedDB().Where("user_id = ? AND api_key_id = ?", 7, 8).First(&summary).Error; err != nil {
				t.Fatalf("read daily summary: %v", err)
			}
			if summary.CostVendorNanos != 200 || summary.CostPlatformNanos != 200 ||
				summary.TotalTokens != 110 || summary.RequestCount != 1 {
				t.Fatalf("daily summary = %+v, want cost 200/200 tokens 110 requests 1", summary)
			}
			for _, table := range []string{
				"daily_usage_models",
				"daily_usage_keys",
				"daily_usage_users",
				"daily_usage_groups",
				"daily_usage_agents",
			} {
				if n := countWorkerRows(t, store, tableModel(table), ""); n != 1 {
					t.Fatalf("%s rows = %d, want 1", table, n)
				}
				var agg struct {
					CostPlatformNanos int64
					RequestCount      int64
					TotalTokens       int64
					SuccessCount      int64
				}
				if err := store.UnscopedDB().Table(table).
					Select("COALESCE(SUM(cost_platform_nanos), 0) AS cost_platform_nanos, " +
						"COALESCE(SUM(request_count), 0) AS request_count, " +
						"COALESCE(SUM(total_tokens), 0) AS total_tokens, " +
						"COALESCE(SUM(success_count), 0) AS success_count").
					Scan(&agg).Error; err != nil {
					t.Fatalf("aggregate %s: %v", table, err)
				}
				if agg.CostPlatformNanos != 200 || agg.RequestCount != 1 ||
					agg.TotalTokens != 110 || agg.SuccessCount != 1 {
					t.Fatalf("%s aggregate = %+v, want cost 200 requests 1 tokens 110 success 1", table, agg)
				}
			}

			// 再次投影不得重复累计。
			processed, dead, err = accounting.ProcessOutboxOnce(ctx, store, processNow.Add(time.Second))
			if err != nil {
				t.Fatalf("second ProcessOutboxOnce: %v", err)
			}
			if processed != 0 || dead != 0 {
				t.Fatalf("second ProcessOutboxOnce = (%d, %d), want (0, 0)", processed, dead)
			}
			var again model.DailyUsageSummary
			if err := store.UnscopedDB().Where("user_id = ? AND api_key_id = ?", 7, 8).First(&again).Error; err != nil {
				t.Fatalf("read daily summary again: %v", err)
			}
			if again.CostVendorNanos != 200 || again.CostPlatformNanos != 200 ||
				again.TotalTokens != 110 || again.RequestCount != 1 {
				t.Fatalf("daily summary after second projection = %+v, want unchanged", again)
			}
		})
	}
}

// tableModel 返回表名对应的模型实例，供 countWorkerRows 统计行数。
func tableModel(table string) any {
	switch table {
	case "daily_usage_models":
		return &model.DailyUsageModel{}
	case "daily_usage_keys":
		return &model.DailyUsageKey{}
	case "daily_usage_users":
		return &model.DailyUsageUser{}
	case "daily_usage_groups":
		return &model.DailyUsageGroup{}
	default:
		return &model.DailyUsageAgent{}
	}
}
