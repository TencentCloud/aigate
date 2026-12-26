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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// newWorkerInternalTestStore 创建隔离的 SQLite Store（已建表，测试结束自动关闭）。
func newWorkerInternalTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "worker_internal.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return store
}

// TestProcessClaimedOutboxRowsRollsBackOnStaleClaim 复现租约过期重领导致的重复累加风险：
// 实例 A 在 t0 抢到行；租约到期后实例 B 在 t0+1m 重领并在处理完成时把投影落库、outbox 置 done；
// 实例 A 拿着过期 claim 继续处理时，投影事务内的 MarkUsageOutboxDone 命中 0 行返回冲突，
// 整个事务回滚。断言日汇总与五张派生日表不重复累加、UA 采样不重复计数、outbox 保持 done，
// 且实例 A 的处理不返回错误、不计 processed/dead、不改写行状态。
func TestProcessClaimedOutboxRowsRollsBackOnStaleClaim(t *testing.T) {
	store := newWorkerInternalTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	usageID := strings.Repeat("e", 64)
	entry := model.LLMUsageLog{
		UsageID:          &usageID,
		UserID:           11,
		APIKeyID:         22,
		GroupID:          33,
		ProviderModelID:  44,
		ServiceModelID:   45,
		Endpoint:         "/v1/chat/completions",
		Agent:            "agent-a",
		RawUserAgent:     "agent-ua/dup",
		PromptTokens:     10,
		CompletionTokens: 5,
		TotalTokens:      15,
		StatusCode:       200,
		CreatedAt:        now,
	}
	entry.SetCountTowardQuota(true)
	payload, err := json.Marshal(&entry)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if _, err := store.InsertUsageLogIdempotent(ctx, &entry); err != nil {
		t.Fatalf("insert usage ledger: %v", err)
	}
	outbox := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        model.UsageOutboxPending,
		NextAttemptAt: now.Add(-time.Minute),
		Payload:       string(payload),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := store.InsertUsageOutbox(ctx, outbox); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}

	// 实例 A 在 t0 抢占。
	claimA, err := store.ClaimDueUsageOutbox(ctx, now, time.Minute, 10)
	if err != nil {
		t.Fatalf("claim A: %v", err)
	}
	if len(claimA) != 1 || claimA[0].Attempts != 1 {
		t.Fatalf("claim A = %+v, want one row attempts=1", claimA)
	}
	// 租约到期后实例 B 在 t0+1m 重领同一行。
	claimB, err := store.ClaimDueUsageOutbox(ctx, now.Add(time.Minute), time.Minute, 10)
	if err != nil {
		t.Fatalf("claim B: %v", err)
	}
	if len(claimB) != 1 || claimB[0].ID != claimA[0].ID || claimB[0].Attempts != 2 {
		t.Fatalf("claim B = %+v, want same row attempts=2", claimB)
	}

	// 实例 B 先处理完成：投影落库、outbox 置 done。
	processed, dead, err := processClaimedOutboxRows(ctx, store, claimB, now.Add(time.Minute+time.Second))
	if err != nil {
		t.Fatalf("process B: %v", err)
	}
	if processed != 1 || dead != 0 {
		t.Fatalf("process B = (%d, %d), want (1, 0)", processed, dead)
	}

	// 实例 A 用过期 claim 继续处理：MarkUsageOutboxDone 命中 0 行，事务必须整体回滚。
	processed, dead, err = processClaimedOutboxRows(ctx, store, claimA, now.Add(time.Minute+2*time.Second))
	if err != nil {
		t.Fatalf("stale process A returned error, want nil: %v", err)
	}
	if processed != 0 || dead != 0 {
		t.Fatalf("stale process A = (%d, %d), want (0, 0)", processed, dead)
	}

	// outbox 保持实例 B 完成后的 done 状态，实例 A 不改写 attempts/last_error。
	var row model.UsageOutbox
	if err := store.UnscopedDB().Where("usage_id = ?", usageID).First(&row).Error; err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	if row.Status != model.UsageOutboxDone || row.Attempts != 2 || row.LastError != "" {
		t.Fatalf("outbox after stale claim = %+v, want status=done attempts=2 last_error=\"\"", row)
	}

	// 日汇总与五张派生日表必须只累计一次（未被实例 A 重复累加）。
	for _, table := range []string{
		"daily_usage_summaries",
		"daily_usage_models",
		"daily_usage_keys",
		"daily_usage_users",
		"daily_usage_groups",
		"daily_usage_agents",
	} {
		var rows int64
		if err := store.UnscopedDB().Table(table).Count(&rows).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if rows != 1 {
			t.Fatalf("%s rows = %d, want 1", table, rows)
		}
		var tokens, requests int64
		if err := store.UnscopedDB().Table(table).Select("COALESCE(SUM(total_tokens), 0)").Scan(&tokens).Error; err != nil {
			t.Fatalf("sum total_tokens %s: %v", table, err)
		}
		if err := store.UnscopedDB().Table(table).Select("COALESCE(SUM(request_count), 0)").Scan(&requests).Error; err != nil {
			t.Fatalf("sum request_count %s: %v", table, err)
		}
		if tokens != 15 || requests != 1 {
			t.Fatalf("%s tokens=%d requests=%d, want 15/1 (no duplicate accumulation)", table, tokens, requests)
		}
	}

	// UA 采样也只计一次（实例 A 的累加随事务回滚）。
	var sampleCount int64
	if err := store.UnscopedDB().Model(&model.AgentUASample{}).Count(&sampleCount).Error; err != nil {
		t.Fatalf("count agent ua samples: %v", err)
	}
	if sampleCount != 1 {
		t.Fatalf("agent_ua_samples rows = %d, want 1", sampleCount)
	}
	var sample model.AgentUASample
	if err := store.UnscopedDB().Where("user_agent = ?", "agent-ua/dup").First(&sample).Error; err != nil {
		t.Fatalf("read agent ua sample: %v", err)
	}
	if sample.RequestCount != 1 {
		t.Fatalf("agent ua sample request_count = %d, want 1", sample.RequestCount)
	}
}
