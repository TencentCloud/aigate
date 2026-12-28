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
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/model"
)

// newWorkerTestStoreAt 创建隔离 SQLite Store 并返回 DSN，便于另开连接/Store 测试并发抢占。
func newWorkerTestStoreAt(t *testing.T) (*model.Store, string) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "worker.db")
	store := openWorkerTestStore(t, dsn)
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return store, dsn
}

// openWorkerTestStore 打开指向指定 DSN 的 Store，测试结束自动关闭。
func openWorkerTestStore(t *testing.T, dsn string) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// mustInsertOutbox 写入一条用量账本行与对应 outbox 行，payload 为 entry 的 JSON 快照，
// 与 Recorder 落库的形态一致。
func mustInsertOutbox(
	t *testing.T,
	store *model.Store,
	usageID string,
	entry model.LLMUsageLog,
	next time.Time,
) model.UsageOutbox {
	t.Helper()
	ctx := context.Background()
	entry.UsageID = &usageID
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	payload, err := json.Marshal(&entry)
	if err != nil {
		t.Fatalf("marshal outbox payload: %v", err)
	}
	if _, err := store.InsertUsageLogIdempotent(ctx, &entry); err != nil {
		t.Fatalf("insert usage ledger %q: %v", usageID, err)
	}
	outbox := model.UsageOutbox{
		UsageID:       usageID,
		Status:        model.UsageOutboxPending,
		Attempts:      0,
		NextAttemptAt: next,
		Payload:       string(payload),
		CreatedAt:     next,
		UpdatedAt:     next,
	}
	if err := store.InsertUsageOutbox(ctx, &outbox); err != nil {
		t.Fatalf("insert usage outbox %q: %v", usageID, err)
	}
	return outbox
}

// readOutboxByUsageID 按 usage_id 读取 outbox 行以断言状态。
func readOutboxByUsageID(t *testing.T, store *model.Store, usageID string) model.UsageOutbox {
	t.Helper()
	var row model.UsageOutbox
	if err := store.UnscopedDB().Where("usage_id = ?", usageID).First(&row).Error; err != nil {
		t.Fatalf("read outbox %q: %v", usageID, err)
	}
	return row
}

// countWorkerRows 统计表行数（where 为空时统计全表）。
func countWorkerRows(t *testing.T, store *model.Store, dest any, where string, args ...any) int64 {
	t.Helper()
	q := store.UnscopedDB().Model(dest)
	if where != "" {
		q = q.Where(where, args...)
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		t.Fatalf("count rows (%s): %v", where, err)
	}
	return n
}

// quotaReservationItem 构造一条落在指定桶上的预占明细。
func quotaReservationItem(key model.QuotaBucketKey, reserved int64) model.QuotaReservationItem {
	return model.QuotaReservationItem{
		Scope:          key.Scope,
		ScopeID:        key.ScopeID,
		Unit:           key.Unit,
		WindowStart:    key.WindowStart,
		WindowEnd:      key.WindowEnd,
		ReservedAmount: reserved,
	}
}

// wantOutboxBackoff 按约定公式独立计算第 attempts 次失败后的重试间隔：
// min(OutboxRetryBase * 2^(attempts-1), OutboxRetryMax)。
func wantOutboxBackoff(attempts int) time.Duration {
	delay := accounting.OutboxRetryBase
	for i := 1; i < attempts; i++ {
		if delay >= accounting.OutboxRetryMax {
			return accounting.OutboxRetryMax
		}
		delay *= 2
	}
	if delay > accounting.OutboxRetryMax {
		return accounting.OutboxRetryMax
	}
	return delay
}

// TestProcessOutboxOnceAppliesProjections 验证计入配额的 outbox 任务被投影到日汇总与
// 五张派生日表并记录 UA 采样；不计配额的条目只记录 UA 采样、不写日汇总与日表。
func TestProcessOutboxOnceAppliesProjections(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)

	countedID := strings.Repeat("a", 64)
	countedEntry := model.LLMUsageLog{
		UserID:           11,
		APIKeyID:         22,
		GroupID:          33,
		ProviderModelID:  44,
		ServiceModelID:   45,
		Endpoint:         "/v1/chat/completions",
		ServiceModelName: "svc-model",
		Agent:            "agent-a",
		RawUserAgent:     "agent-ua/1.0",
		PromptTokens:     10,
		CompletionTokens: 5,
		TotalTokens:      15,
		StatusCode:       200,
		Latency:          123,
		CreatedAt:        now,
	}
	countedEntry.SetCountTowardQuota(true)
	mustInsertOutbox(t, store, countedID, countedEntry, now.Add(-time.Minute))

	processed, dead, err := accounting.ProcessOutboxOnce(ctx, store, now)
	if err != nil {
		t.Fatalf("ProcessOutboxOnce counted: %v", err)
	}
	if processed != 1 || dead != 0 {
		t.Fatalf("ProcessOutboxOnce counted = (%d, %d), want (1, 0)", processed, dead)
	}
	if got := readOutboxByUsageID(t, store, countedID); got.Status != model.UsageOutboxDone {
		t.Fatalf("counted outbox status = %q, want done", got.Status)
	}
	if n := countWorkerRows(t, store, &model.DailyUsageSummary{}, "user_id = ? AND api_key_id = ?", 11, 22); n != 1 {
		t.Fatalf("daily_usage_summaries rows = %d, want 1", n)
	}
	var summary model.DailyUsageSummary
	if err := store.UnscopedDB().Where("user_id = ? AND api_key_id = ?", 11, 22).First(&summary).Error; err != nil {
		t.Fatalf("read daily usage summary: %v", err)
	}
	if summary.TotalTokens != 15 || summary.RequestCount != 1 {
		t.Fatalf("daily summary = %+v, want total_tokens=15 request_count=1", summary)
	}
	for name, dest := range map[string]any{
		"daily_usage_models": &model.DailyUsageModel{},
		"daily_usage_keys":   &model.DailyUsageKey{},
		"daily_usage_users":  &model.DailyUsageUser{},
		"daily_usage_groups": &model.DailyUsageGroup{},
		"daily_usage_agents": &model.DailyUsageAgent{},
	} {
		if n := countWorkerRows(t, store, dest, ""); n != 1 {
			t.Fatalf("%s rows = %d, want 1", name, n)
		}
	}
	var sample model.AgentUASample
	if err := store.UnscopedDB().Where("user_agent = ?", "agent-ua/1.0").First(&sample).Error; err != nil {
		t.Fatalf("read agent ua sample: %v", err)
	}
	if sample.RequestCount != 1 {
		t.Fatalf("agent ua sample request_count = %d, want 1", sample.RequestCount)
	}

	// CountTowardQuota=false：只记 UA 采样，不写任何日汇总/日表。
	uncountedID := strings.Repeat("b", 64)
	uncountedEntry := model.LLMUsageLog{
		UserID:       12,
		APIKeyID:     23,
		GroupID:      34,
		Endpoint:     "/v1/chat/completions",
		Agent:        "agent-b",
		RawUserAgent: "agent-ua/internal",
		TotalTokens:  7,
		PromptTokens: 7,
		StatusCode:   200,
		CreatedAt:    now,
	}
	uncountedEntry.SetCountTowardQuota(false)
	mustInsertOutbox(t, store, uncountedID, uncountedEntry, now.Add(-time.Minute))

	processed, dead, err = accounting.ProcessOutboxOnce(ctx, store, now)
	if err != nil {
		t.Fatalf("ProcessOutboxOnce uncounted: %v", err)
	}
	if processed != 1 || dead != 0 {
		t.Fatalf("ProcessOutboxOnce uncounted = (%d, %d), want (1, 0)", processed, dead)
	}
	if got := readOutboxByUsageID(t, store, uncountedID); got.Status != model.UsageOutboxDone {
		t.Fatalf("uncounted outbox status = %q, want done", got.Status)
	}
	if n := countWorkerRows(t, store, &model.DailyUsageSummary{}, ""); n != 1 {
		t.Fatalf("daily_usage_summaries rows after uncounted = %d, want 1", n)
	}
	for name, dest := range map[string]any{
		"daily_usage_models": &model.DailyUsageModel{},
		"daily_usage_keys":   &model.DailyUsageKey{},
		"daily_usage_users":  &model.DailyUsageUser{},
		"daily_usage_groups": &model.DailyUsageGroup{},
		"daily_usage_agents": &model.DailyUsageAgent{},
	} {
		if n := countWorkerRows(t, store, dest, ""); n != 1 {
			t.Fatalf("%s rows after uncounted = %d, want 1", name, n)
		}
	}
	if n := countWorkerRows(t, store, &model.AgentUASample{}, ""); n != 2 {
		t.Fatalf("agent_ua_samples rows = %d, want 2", n)
	}
	var uncountedSample model.AgentUASample
	if err := store.UnscopedDB().Where("user_agent = ?", "agent-ua/internal").First(&uncountedSample).Error; err != nil {
		t.Fatalf("read uncounted agent ua sample: %v", err)
	}
}

// TestProcessOutboxOnceFailureRetriesAndDead 验证非法 payload 每次失败都累加 attempts、
// 按公式推后 next_attempt_at 并保持 pending，尝试到上限后置 dead 且写 last_error；
// 死信重驱动为 pending、修正 payload 后可成功投递。
func TestProcessOutboxOnceFailureRetriesAndDead(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	usageID := strings.Repeat("c", 64)
	now := time.Now().UTC().Truncate(time.Millisecond)

	entry := model.LLMUsageLog{UsageID: &usageID, UserID: 1, CreatedAt: now}
	if _, err := store.InsertUsageLogIdempotent(ctx, &entry); err != nil {
		t.Fatalf("insert usage ledger: %v", err)
	}
	badOutbox := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        model.UsageOutboxPending,
		Attempts:      0,
		NextAttemptAt: now.Add(-time.Minute),
		Payload:       "{not-json",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := store.InsertUsageOutbox(ctx, badOutbox); err != nil {
		t.Fatalf("insert bad outbox: %v", err)
	}

	for i := 1; i <= accounting.OutboxMaxAttempts; i++ {
		processed, dead, err := accounting.ProcessOutboxOnce(ctx, store, now)
		if processed != 0 {
			t.Fatalf("attempt %d processed = %d, want 0", i, processed)
		}
		if err == nil {
			t.Fatalf("attempt %d: expected error for invalid payload", i)
		}
		got := readOutboxByUsageID(t, store, usageID)
		if got.Attempts != i {
			t.Fatalf("attempt %d attempts = %d, want %d", i, got.Attempts, i)
		}
		if got.LastError == "" {
			t.Fatalf("attempt %d last_error is empty", i)
		}
		wantNext := now.Add(wantOutboxBackoff(i))
		if !got.NextAttemptAt.Equal(wantNext) {
			t.Fatalf("attempt %d next_attempt_at = %v, want %v", i, got.NextAttemptAt, wantNext)
		}
		if i >= accounting.OutboxMaxAttempts {
			if dead != 1 {
				t.Fatalf("attempt %d dead = %d, want 1", i, dead)
			}
			if got.Status != model.UsageOutboxDead {
				t.Fatalf("attempt %d status = %q, want dead", i, got.Status)
			}
		} else {
			if dead != 0 {
				t.Fatalf("attempt %d dead = %d, want 0", i, dead)
			}
			if got.Status != model.UsageOutboxPending {
				t.Fatalf("attempt %d status = %q, want pending", i, got.Status)
			}
		}
		now = wantNext
	}

	retried, err := store.RedriveDeadUsageOutbox(ctx, []string{usageID})
	if err != nil {
		t.Fatalf("RedriveDeadUsageOutbox: %v", err)
	}
	if retried != 1 {
		t.Fatalf("RedriveDeadUsageOutbox = %d, want 1", retried)
	}
	got := readOutboxByUsageID(t, store, usageID)
	if got.Status != model.UsageOutboxPending || got.Attempts != 0 {
		t.Fatalf("redriven outbox = %+v, want pending attempts=0", got)
	}

	// 修正 payload 后重驱动可成功投递。
	validEntry := model.LLMUsageLog{
		UsageID:      &usageID,
		UserID:       1,
		Endpoint:     "/v1/chat/completions",
		Agent:        "agent-r",
		RawUserAgent: "ua-r",
		PromptTokens: 3,
		TotalTokens:  3,
		StatusCode:   200,
		CreatedAt:    time.Now().UTC(),
	}
	validEntry.SetCountTowardQuota(true)
	payload, err := json.Marshal(&validEntry)
	if err != nil {
		t.Fatalf("marshal valid payload: %v", err)
	}
	if err := store.UnscopedDB().Model(&model.UsageOutbox{}).
		Where("usage_id = ?", usageID).
		Update("payload", string(payload)).Error; err != nil {
		t.Fatalf("fix outbox payload: %v", err)
	}
	processed, dead, err := accounting.ProcessOutboxOnce(ctx, store, time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatalf("ProcessOutboxOnce after redrive: %v", err)
	}
	if processed != 1 || dead != 0 {
		t.Fatalf("ProcessOutboxOnce after redrive = (%d, %d), want (1, 0)", processed, dead)
	}
	if got := readOutboxByUsageID(t, store, usageID); got.Status != model.UsageOutboxDone {
		t.Fatalf("outbox status after redrive = %q, want done", got.Status)
	}
}

// TestProcessOutboxClaimExclusive 验证同一 due 行被两个 Store 并发抢占时只有一个拿到，
// 总数恒为 1，且 DB 中 attempts 只增加一次。
func TestProcessOutboxClaimExclusive(t *testing.T) {
	store, dsn := newWorkerTestStoreAt(t)
	other := openWorkerTestStore(t, dsn)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	usageID := strings.Repeat("d", 64)

	row := &model.UsageOutbox{
		UsageID:       usageID,
		Status:        model.UsageOutboxPending,
		NextAttemptAt: now.Add(-time.Minute),
		Payload:       "{}",
	}
	if err := store.InsertUsageOutbox(ctx, row); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}

	stores := []*model.Store{store, other}
	results := make([][]model.UsageOutbox, len(stores))
	errs := make([]error, len(stores))
	var wg sync.WaitGroup
	for i := range stores {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = stores[i].ClaimDueUsageOutbox(ctx, now, time.Minute, accounting.OutboxBatchSize)
		}(i)
	}
	wg.Wait()

	total := 0
	for i := range stores {
		if errs[i] != nil {
			t.Fatalf("claim goroutine %d: %v", i, errs[i])
		}
		total += len(results[i])
	}
	if total != 1 {
		t.Fatalf("total claimed = %d, want 1", total)
	}
	got := readOutboxByUsageID(t, store, usageID)
	if got.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", got.Attempts)
	}
}

// TestRunMaintenanceOnce 验证维护清理：过期 active 预占改写为 expired；旧窗口桶、
// 旧终态预占（含明细）与旧 done outbox 被删除；未来桶与未过期数据保留。
func TestRunMaintenanceOnce(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	old := now.Add(-8 * 24 * time.Hour)
	recent := now.Add(-time.Hour)

	expiredActive := &model.QuotaReservation{
		Status:     model.QuotaReservationActive,
		AdmittedAt: old,
		ExpiresAt:  now.Add(-time.Minute),
		CreatedAt:  old,
		UpdatedAt:  old,
	}
	if err := store.CreateQuotaReservation(ctx, expiredActive, nil); err != nil {
		t.Fatalf("create expired active reservation: %v", err)
	}
	liveActive := &model.QuotaReservation{
		Status:     model.QuotaReservationActive,
		AdmittedAt: recent,
		ExpiresAt:  now.Add(time.Hour),
		CreatedAt:  recent,
		UpdatedAt:  recent,
	}
	if err := store.CreateQuotaReservation(ctx, liveActive, nil); err != nil {
		t.Fatalf("create live active reservation: %v", err)
	}

	oldKey := model.QuotaBucketKey{
		Scope:       model.QuotaScopeUser,
		ScopeID:     70,
		Unit:        model.QuotaUnitToken,
		WindowStart: old.Unix() - 3600,
		WindowEnd:   old.Unix(),
	}
	futureKey := model.QuotaBucketKey{
		Scope:       model.QuotaScopeUser,
		ScopeID:     71,
		Unit:        model.QuotaUnitToken,
		WindowStart: now.Unix(),
		WindowEnd:   now.Add(24 * time.Hour).Unix(),
	}
	if err := store.EnsureQuotaBuckets(ctx, []model.QuotaBucketKey{oldKey, futureKey}); err != nil {
		t.Fatalf("ensure quota buckets: %v", err)
	}

	oldTerminal := &model.QuotaReservation{
		Status:     model.QuotaReservationSettled,
		AdmittedAt: old,
		ExpiresAt:  old,
		CreatedAt:  old,
		UpdatedAt:  old,
	}
	if err := store.CreateQuotaReservation(ctx, oldTerminal, []model.QuotaReservationItem{quotaReservationItem(oldKey, 50)}); err != nil {
		t.Fatalf("create old terminal reservation: %v", err)
	}
	recentTerminal := &model.QuotaReservation{
		Status:     model.QuotaReservationReleased,
		AdmittedAt: recent,
		ExpiresAt:  recent,
		CreatedAt:  recent,
		UpdatedAt:  recent,
	}
	if err := store.CreateQuotaReservation(ctx, recentTerminal, nil); err != nil {
		t.Fatalf("create recent terminal reservation: %v", err)
	}

	outboxRows := []*model.UsageOutbox{
		{UsageID: strings.Repeat("1", 64), Status: model.UsageOutboxDone, NextAttemptAt: old, Payload: "{}", CreatedAt: old, UpdatedAt: old},
		{UsageID: strings.Repeat("2", 64), Status: model.UsageOutboxDone, NextAttemptAt: recent, Payload: "{}", CreatedAt: recent, UpdatedAt: recent},
		{UsageID: strings.Repeat("3", 64), Status: model.UsageOutboxPending, NextAttemptAt: old, Payload: "{}", CreatedAt: old, UpdatedAt: old},
		{UsageID: strings.Repeat("4", 64), Status: model.UsageOutboxDead, NextAttemptAt: old, Payload: "{}", CreatedAt: old, UpdatedAt: old},
	}
	for _, r := range outboxRows {
		if err := store.InsertUsageOutbox(ctx, r); err != nil {
			t.Fatalf("insert outbox %q: %v", r.UsageID, err)
		}
	}

	if err := accounting.RunMaintenanceOnce(ctx, store, now); err != nil {
		t.Fatalf("RunMaintenanceOnce: %v", err)
	}

	if got := reservationRow(t, store, expiredActive.ID); got.Status != model.QuotaReservationExpired {
		t.Fatalf("expired active reservation status = %q, want expired", got.Status)
	}
	if got := reservationRow(t, store, liveActive.ID); got.Status != model.QuotaReservationActive {
		t.Fatalf("live active reservation status = %q, want active", got.Status)
	}
	if n := countWorkerRows(t, store, &model.QuotaReservation{}, "id = ?", oldTerminal.ID); n != 0 {
		t.Fatalf("old terminal reservation rows = %d, want 0", n)
	}
	if n := countWorkerRows(t, store, &model.QuotaReservationItem{}, "reservation_id = ?", oldTerminal.ID); n != 0 {
		t.Fatalf("old terminal reservation item rows = %d, want 0", n)
	}
	if got := reservationRow(t, store, recentTerminal.ID); got.Status != model.QuotaReservationReleased {
		t.Fatalf("recent terminal reservation status = %q, want released", got.Status)
	}
	if n := countWorkerRows(t, store, &model.QuotaBucket{}, "window_end = ?", oldKey.WindowEnd); n != 0 {
		t.Fatalf("old bucket rows = %d, want 0", n)
	}
	if n := countWorkerRows(t, store, &model.QuotaBucket{}, "window_end = ?", futureKey.WindowEnd); n != 1 {
		t.Fatalf("future bucket rows = %d, want 1", n)
	}
	for _, tc := range []struct {
		name string
		id   uint
		want int64
	}{
		{"old done", outboxRows[0].ID, 0},
		{"recent done", outboxRows[1].ID, 1},
		{"old pending", outboxRows[2].ID, 1},
		{"old dead", outboxRows[3].ID, 1},
	} {
		if n := countWorkerRows(t, store, &model.UsageOutbox{}, "id = ?", tc.id); n != tc.want {
			t.Fatalf("%s outbox rows = %d, want %d", tc.name, n, tc.want)
		}
	}
}

// TestWorkerStartStop 验证 Worker 启动后能处理一条到期 outbox，Stop 在规定时间内返回且
// 可重复调用；Stop 之后后台循环不再处理新任务。
func TestWorkerStartStop(t *testing.T) {
	store := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	usageID := strings.Repeat("f", 64)
	mustInsertOutbox(t, store, usageID, model.LLMUsageLog{
		UserID:       5,
		APIKeyID:     6,
		Endpoint:     "/v1/chat/completions",
		Agent:        "agent-w",
		RawUserAgent: "agent-ua/worker",
		PromptTokens: 4,
		TotalTokens:  4,
		StatusCode:   200,
		CreatedAt:    now,
	}, now.Add(-time.Minute))

	worker := accounting.NewWorker(store)
	worker.Start()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := readOutboxByUsageID(t, store, usageID); got.Status == model.UsageOutboxDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker did not process due outbox in time")
		}
		time.Sleep(10 * time.Millisecond)
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	worker.Stop(stopCtx)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Stop took %v, want prompt return", elapsed)
	}

	// 重复 Stop 立即返回。
	againCtx, cancelAgain := context.WithTimeout(context.Background(), time.Second)
	defer cancelAgain()
	start = time.Now()
	worker.Stop(againCtx)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("second Stop took %v, want immediate return", elapsed)
	}

	// Stop 之后后台循环已退出：新插入的到期任务不会被处理。
	secondID := strings.Repeat("9", 64)
	mustInsertOutbox(t, store, secondID, model.LLMUsageLog{
		UserID:    6,
		Endpoint:  "/v1/chat/completions",
		CreatedAt: time.Now().UTC(),
	}, time.Now().UTC().Add(-time.Minute))
	time.Sleep(1200 * time.Millisecond)
	if got := readOutboxByUsageID(t, store, secondID); got.Status != model.UsageOutboxPending {
		t.Fatalf("outbox processed after Stop: %+v", got)
	}

	// 未启动的 Worker 调用 Stop 也不阻塞。
	neverStarted := accounting.NewWorker(store)
	neverCtx, cancelNever := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancelNever()
	start = time.Now()
	neverStarted.Stop(neverCtx)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Stop before Start took %v, want immediate return", elapsed)
	}
}
