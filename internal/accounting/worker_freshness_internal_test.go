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

package accounting

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// seedClaimableOutboxUsage 写入一条用量账本行与对应到期 pending outbox 行，payload 为 entry 快照。
func seedClaimableOutboxUsage(t *testing.T, store *model.Store, usageID string, entry model.LLMUsageLog, at time.Time) {
	t.Helper()
	ctx := context.Background()
	entry.UsageID = &usageID
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = at
	}
	if _, err := store.InsertUsageLogIdempotent(ctx, &entry); err != nil {
		t.Fatalf("insert usage ledger %q: %v", usageID, err)
	}
	payload, err := json.Marshal(&entry)
	if err != nil {
		t.Fatalf("marshal outbox payload %q: %v", usageID, err)
	}
	outbox := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        model.UsageOutboxPending,
		NextAttemptAt: at.Add(-time.Minute),
		Payload:       string(payload),
		CreatedAt:     at,
		UpdatedAt:     at,
	}
	if err := store.InsertUsageOutbox(ctx, outbox); err != nil {
		t.Fatalf("insert outbox %q: %v", usageID, err)
	}
}

// TestApplyOutboxRowUsesFreshPayloadFromDB 构造 claim 之后 payload 被改写（模拟价目纠错在
// worker 投影事务之前更新未投影 outbox）的场景：投影必须使用 DB 中最新 payload 而非 claim 时
// 的旧 payload（成本 100→200、UA old→new），且只投影一次、outbox 置 done。
func TestApplyOutboxRowUsesFreshPayloadFromDB(t *testing.T) {
	store := newWorkerInternalTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	usageID := strings.Repeat("f", 64)

	oldEntry := model.LLMUsageLog{
		UsageID:           &usageID,
		UserID:            11,
		APIKeyID:          22,
		GroupID:           33,
		ProviderModelID:   44,
		ServiceModelID:    45,
		Endpoint:          "/v1/chat/completions",
		Agent:             "agent-a",
		RawUserAgent:      "agent-ua/old",
		Currency:          "CNY",
		PromptTokens:      10,
		CompletionTokens:  5,
		TotalTokens:       15,
		CostVendorNanos:   100,
		CostPlatformNanos: 100,
		StatusCode:        200,
		CreatedAt:         now,
	}
	oldEntry.SetCountTowardQuota(true)
	seedClaimableOutboxUsage(t, store, usageID, oldEntry, now)

	claims, err := store.ClaimDueUsageOutbox(ctx, now, time.Minute, 10)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if len(claims) != 1 || claims[0].UsageID != usageID {
		t.Fatalf("claims = %+v, want one row for %q", claims, usageID)
	}
	if !strings.Contains(claims[0].Payload, `"CostVendorNanos":100`) {
		t.Fatalf("claim payload unexpectedly fresh: %s", claims[0].Payload)
	}

	// claim 之后改写 DB 中的 outbox payload（模拟价目纠错）：旧实现会继续用 claim 时的旧 payload。
	newEntry := oldEntry
	newEntry.CostVendorNanos = 200
	newEntry.CostPlatformNanos = 200
	newEntry.RawUserAgent = "agent-ua/new"
	newPayload, err := json.Marshal(&newEntry)
	if err != nil {
		t.Fatalf("marshal new payload: %v", err)
	}
	if err := store.UpdateUsageOutboxPayload(ctx, claims[0].ID, string(newPayload), now); err != nil {
		t.Fatalf("update outbox payload: %v", err)
	}

	processed, dead, err := processClaimedOutboxRows(ctx, store, claims, now.Add(time.Second))
	if err != nil {
		t.Fatalf("process claimed rows: %v", err)
	}
	if processed != 1 || dead != 0 {
		t.Fatalf("processed/dead = (%d, %d), want (1, 0)", processed, dead)
	}

	var summary model.DailyUsageSummary
	if err := store.UnscopedDB().Where("user_id = ? AND api_key_id = ?", 11, 22).First(&summary).Error; err != nil {
		t.Fatalf("read daily usage summary: %v", err)
	}
	if summary.CostVendorNanos != 200 || summary.CostPlatformNanos != 200 || summary.RequestCount != 1 || summary.TotalTokens != 15 {
		t.Fatalf("daily summary = %+v, want cost 200/200 requests=1 tokens=15", summary)
	}
	for _, table := range []string{
		"daily_usage_models",
		"daily_usage_keys",
		"daily_usage_users",
		"daily_usage_groups",
		"daily_usage_agents",
	} {
		var cost int64
		if err := store.UnscopedDB().Table(table).Select("cost_platform_nanos").Row().Scan(&cost); err != nil {
			t.Fatalf("read %s cost: %v", table, err)
		}
		if cost != 200 {
			t.Fatalf("%s cost = %d, want 200", table, cost)
		}
	}
	var samples []model.AgentUASample
	if err := store.UnscopedDB().Where("user_agent IN ?", []string{"agent-ua/old", "agent-ua/new"}).Find(&samples).Error; err != nil {
		t.Fatalf("read agent ua samples: %v", err)
	}
	if len(samples) != 1 || samples[0].UserAgent != "agent-ua/new" || samples[0].RequestCount != 1 {
		t.Fatalf("agent ua samples = %+v, want only agent-ua/new count=1", samples)
	}
	var outbox model.UsageOutbox
	if err := store.UnscopedDB().Where("usage_id = ?", usageID).First(&outbox).Error; err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	if outbox.Status != model.UsageOutboxDone {
		t.Fatalf("outbox status = %q, want done", outbox.Status)
	}
}

// TestProcessClaimedOutboxRowsSkipsNonPendingOrMissingRow 验证投影事务内重读发现行已非 pending
// 或不存在时按冲突跳过：不投影任何派生数据、不累加 UA、不返回错误、不改变行状态。
func TestProcessClaimedOutboxRowsSkipsNonPendingOrMissingRow(t *testing.T) {
	for _, tc := range []string{"done", "dead", "missing"} {
		t.Run(tc, func(t *testing.T) {
			store := newWorkerInternalTestStore(t)
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Millisecond)
			usageID := strings.Repeat("c", 64)
			entry := model.LLMUsageLog{
				UsageID:           &usageID,
				UserID:            1,
				APIKeyID:          2,
				GroupID:           3,
				ProviderModelID:   4,
				ServiceModelID:    5,
				Endpoint:          "/v1/chat/completions",
				Agent:             "agent-b",
				RawUserAgent:      "agent-ua/stale",
				PromptTokens:      10,
				CompletionTokens:  5,
				TotalTokens:       15,
				CostVendorNanos:   100,
				CostPlatformNanos: 100,
				StatusCode:        200,
				CreatedAt:         now,
			}
			entry.SetCountTowardQuota(true)
			seedClaimableOutboxUsage(t, store, usageID, entry, now)

			claims, err := store.ClaimDueUsageOutbox(ctx, now, time.Minute, 10)
			if err != nil || len(claims) != 1 {
				t.Fatalf("claim = %+v err=%v, want one row", claims, err)
			}
			switch tc {
			case "done":
				if err := store.MarkUsageOutboxDone(ctx, claims[0].ID, now); err != nil {
					t.Fatalf("mark done: %v", err)
				}
			case "dead":
				if err := store.MarkUsageOutboxFailed(ctx, claims[0].ID, "dead", now, true, now); err != nil {
					t.Fatalf("mark dead: %v", err)
				}
			case "missing":
				if err := store.UnscopedDB().Where("id = ?", claims[0].ID).Delete(&model.UsageOutbox{}).Error; err != nil {
					t.Fatalf("delete outbox: %v", err)
				}
			}

			processed, dead, err := processClaimedOutboxRows(ctx, store, claims, now.Add(time.Second))
			if err != nil {
				t.Fatalf("process claimed rows returned error, want nil: %v", err)
			}
			if processed != 0 || dead != 0 {
				t.Fatalf("processed/dead = (%d, %d), want (0, 0)", processed, dead)
			}
			for _, table := range []string{
				"daily_usage_summaries",
				"daily_usage_models",
				"daily_usage_keys",
				"daily_usage_users",
				"daily_usage_groups",
				"daily_usage_agents",
				"agent_ua_samples",
			} {
				var n int64
				if err := store.UnscopedDB().Table(table).Count(&n).Error; err != nil {
					t.Fatalf("count %s: %v", table, err)
				}
				if n != 0 {
					t.Fatalf("%s rows = %d, want 0 (non-pending row must not be projected)", table, n)
				}
			}
			var rowCount int64
			if err := store.UnscopedDB().Model(&model.UsageOutbox{}).Where("usage_id = ?", usageID).Count(&rowCount).Error; err != nil {
				t.Fatalf("count outbox: %v", err)
			}
			switch tc {
			case "done":
				if rowCount != 1 {
					t.Fatalf("outbox rows = %d, want 1", rowCount)
				}
				var row model.UsageOutbox
				if err := store.UnscopedDB().Where("usage_id = ?", usageID).First(&row).Error; err != nil {
					t.Fatalf("read outbox: %v", err)
				}
				if row.Status != model.UsageOutboxDone {
					t.Fatalf("outbox status = %q, want done", row.Status)
				}
			case "dead":
				if rowCount != 1 {
					t.Fatalf("outbox rows = %d, want 1", rowCount)
				}
				var row model.UsageOutbox
				if err := store.UnscopedDB().Where("usage_id = ?", usageID).First(&row).Error; err != nil {
					t.Fatalf("read outbox: %v", err)
				}
				if row.Status != model.UsageOutboxDead {
					t.Fatalf("outbox status = %q, want dead", row.Status)
				}
			case "missing":
				if rowCount != 0 {
					t.Fatalf("outbox rows = %d, want 0", rowCount)
				}
			}
		})
	}
}
