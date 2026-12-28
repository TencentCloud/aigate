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
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"aigate/internal/model"
)

// outbox 投递与维护的固定参数：轮询周期 1s、每批 50、抢占租约 1m、最大尝试 10 次、
// 退避 min(5s*2^attempts-1, 5m)、维护周期 1m、配额账本与已完成 outbox 保留 7 天。
const (
	// OutboxBatchSize 是单次 ProcessOutboxOnce 最多抢占的 outbox 行数。
	OutboxBatchSize = 50
	// OutboxClaimLease 是抢占一条 outbox 行后的租约时长：期间该行不会被其它实例再次抢占。
	// 租约约束：单批（OutboxBatchSize 行）的处理时间应远小于该租约，否则租约过期后其它实例可
	// 重领同一行；届时投影事务内重读发现状态已非 pending 或 MarkUsageOutboxDone 的 pending 条件
	// 更新都会暴露 ErrUsageOutboxConflict，worker 回滚本次投影事务以避免重复累加。
	// 若未来单批耗时可能逼近租约，可改小批次或改为逐行 claim。
	OutboxClaimLease = time.Minute
	// OutboxMaxAttempts 是单条 outbox 行的最大尝试次数，达到后置为死信。
	OutboxMaxAttempts = 10
	// OutboxRetryBase 是指数退避的基准间隔。
	OutboxRetryBase = 5 * time.Second
	// OutboxRetryMax 是指数退避的封顶间隔。
	OutboxRetryMax = 5 * time.Minute
	// MaintenanceInterval 是维护清理的周期。
	MaintenanceInterval = time.Minute
	// QuotaLedgerRetention 是配额桶与终态预占的保留时长。
	QuotaLedgerRetention = 7 * 24 * time.Hour
	// UsageOutboxRetention 是已完成 outbox 行的保留时长。
	UsageOutboxRetention = 7 * 24 * time.Hour

	// outboxPollInterval 是 worker 轮询 outbox 的间隔。
	outboxPollInterval = time.Second
	// maintenanceEveryTicks 是 worker 触发维护清理的 tick 数上限。
	maintenanceEveryTicks = 60
)

// ProcessOutboxOnce 消费一批到期 outbox：抢占任务后逐条在事务内应用派生投影并标记 done。
// 单条投影失败时回滚该条事务、在事务外标记失败（累加 attempts、按指数退避重排或置死信），
// 然后继续处理本批其余行；返回本批成功条数、新置死信条数和最后一条行级错误（全部成功为 nil）。
// 若 MarkUsageOutboxDone 命中 0 行（行已被其它实例完成）则事务回滚且该行不计 processed/dead。
// 抢占失败等数据库级错误立即返回，不吞错。
func ProcessOutboxOnce(ctx context.Context, store *model.Store, now time.Time) (processed, dead int, err error) {
	if store == nil {
		return 0, 0, errors.New("process usage outbox: store is nil")
	}
	now = now.UTC()

	rows, err := store.ClaimDueUsageOutbox(ctx, now, OutboxClaimLease, OutboxBatchSize)
	if err != nil {
		return 0, 0, fmt.Errorf("process usage outbox: %w", err)
	}
	return processClaimedOutboxRows(ctx, store, rows, now)
}

// processClaimedOutboxRows 逐条处理已抢占的 outbox 行：投影成功计入 processed；投影失败在事务外
// 记录失败规则（累加 attempts、退避重排或置死信）并累加到最后一条行级错误；若投影事务内
// 发现行已非 pending/不存在或 MarkUsageOutboxDone 命中 0 行（model.ErrUsageOutboxConflict），
// 事务已回滚、行已被其它实例完成，此时不计 processed/dead、不回写失败、不列入汇总错误，只记告警。
// 数据库级标记失败立即返回。
func processClaimedOutboxRows(ctx context.Context, store *model.Store, rows []model.UsageOutbox, now time.Time) (processed, dead int, err error) {
	var lastErr error
	for _, row := range rows {
		rowErr := applyOutboxRow(ctx, store, row, now)
		if rowErr == nil {
			processed++
			continue
		}
		if errors.Is(rowErr, model.ErrUsageOutboxConflict) {
			slog.Warn("usage outbox row already completed by another worker, discarding stale claim",
				"outbox_id", row.ID, "usage_id", row.UsageID, "attempts", row.Attempts)
			continue
		}
		if markErr := markOutboxFailed(ctx, store, row, now, rowErr); markErr != nil {
			if errors.Is(markErr, model.ErrUsageOutboxConflict) {
				slog.Warn("usage outbox row completed by another worker before failure was recorded",
					"outbox_id", row.ID, "usage_id", row.UsageID, "attempts", row.Attempts, "error", rowErr)
				continue
			}
			return processed, dead, fmt.Errorf("process usage outbox %d: %w", row.ID, markErr)
		}
		lastErr = rowErr
		if row.Attempts >= OutboxMaxAttempts {
			dead++
			slog.Error("usage outbox row dead-lettered",
				"outbox_id", row.ID, "usage_id", row.UsageID, "attempts", row.Attempts, "error", rowErr)
			continue
		}
		slog.Warn("usage outbox row failed, scheduled retry",
			"outbox_id", row.ID, "usage_id", row.UsageID, "attempts", row.Attempts, "error", rowErr)
	}
	return processed, dead, lastErr
}

// applyOutboxRow 在投影事务内先对 outbox 行加锁并重读最新行（MySQL SELECT ... FOR UPDATE；
// SQLite 写事务串行），确认仍为 pending 后按最新 payload 解析 LLMUsageLog 快照并应用全部
// 派生投影、标记 outbox 为 done：这样与价目纠错在同一事务语义下串行，不会用 claim 时的旧
// payload 覆盖新成本。行已非 pending/不存在、投影失败或 MarkUsageOutboxDone 命中 0 行
// （ErrUsageOutboxConflict）时整个事务回滚，投影写入与状态迁移均不生效，之后由调用方在事务外处理。
func applyOutboxRow(ctx context.Context, store *model.Store, row model.UsageOutbox, now time.Time) error {
	err := store.WithTxRetry(ctx, 3, func(tx *model.Store) error {
		latest, found, err := tx.GetUsageOutboxByIDForUpdate(ctx, row.ID)
		if err != nil {
			return fmt.Errorf("lock usage outbox: %w", err)
		}
		if !found || latest.Status != model.UsageOutboxPending {
			return model.ErrUsageOutboxConflict
		}
		var entry model.LLMUsageLog
		if err := json.Unmarshal([]byte(latest.Payload), &entry); err != nil {
			return fmt.Errorf("unmarshal outbox payload: %w", err)
		}
		if err := tx.RecordAgentUASample(ctx, entry.RawUserAgent, entry.CreatedAt); err != nil {
			return fmt.Errorf("record agent ua sample: %w", err)
		}
		if entry.CountsTowardQuota() {
			if err := tx.UpsertUsageDailyStats(ctx, &entry); err != nil {
				return fmt.Errorf("upsert usage daily stats: %w", err)
			}
			if entry.TotalTokens > 0 {
				if err := tx.UpsertDailyUsage(ctx, &entry); err != nil {
					return fmt.Errorf("upsert daily usage: %w", err)
				}
			}
		}
		if err := tx.MarkUsageOutboxDone(ctx, latest.ID, now); err != nil {
			return fmt.Errorf("mark usage outbox done: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("apply usage outbox %d: %w", row.ID, err)
	}
	return nil
}

// markOutboxFailed 在事务外应用失败规则：第 attempts 次失败后的重试间隔为
// min(OutboxRetryBase * 2^(attempts-1), OutboxRetryMax)，达到最大尝试次数置为死信。
func markOutboxFailed(ctx context.Context, store *model.Store, row model.UsageOutbox, now time.Time, cause error) error {
	dead := row.Attempts >= OutboxMaxAttempts
	nextAttemptAt := now.Add(outboxRetryDelay(row.Attempts))
	if err := store.MarkUsageOutboxFailed(ctx, row.ID, cause.Error(), nextAttemptAt, dead, now); err != nil {
		return fmt.Errorf("mark usage outbox failed: %w", err)
	}
	return nil
}

// outboxRetryDelay 计算第 attempts 次尝试失败后的退避间隔；循环先判定封顶再倍增，
// 避免 attempts 很大时整数溢出。
func outboxRetryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	delay := OutboxRetryBase
	for i := 1; i < attempts; i++ {
		if delay >= OutboxRetryMax {
			return OutboxRetryMax
		}
		delay *= 2
	}
	if delay > OutboxRetryMax {
		return OutboxRetryMax
	}
	return delay
}

// RunMaintenanceOnce 执行一次维护清理：把过期 active 预占扫描为 expired，清理保留期外的
// 配额桶、终态预占及明细与已完成 outbox 行。任一数据库错误都包装返回。
func RunMaintenanceOnce(ctx context.Context, store *model.Store, now time.Time) error {
	if store == nil {
		return errors.New("run maintenance: store is nil")
	}
	now = now.UTC()

	if _, err := store.ExpireQuotaReservations(ctx, now); err != nil {
		return fmt.Errorf("run maintenance: expire quota reservations: %w", err)
	}
	ledgerBefore := now.Add(-QuotaLedgerRetention)
	if err := store.PruneQuotaLedger(ctx, ledgerBefore, ledgerBefore); err != nil {
		return fmt.Errorf("run maintenance: prune quota ledger: %w", err)
	}
	if _, err := store.PruneDoneUsageOutbox(ctx, now.Add(-UsageOutboxRetention)); err != nil {
		return fmt.Errorf("run maintenance: prune done usage outbox: %w", err)
	}
	return nil
}

// Worker 是 outbox 投影与维护清理的后台执行器：每 1s 处理一批到期任务，
// 每 60 个 tick 或到达维护周期时执行一次维护清理。
type Worker struct {
	store *model.Store

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu        sync.Mutex
	started   bool
	startOnce sync.Once
	stopOnce  sync.Once
}

// NewWorker 创建 worker；后台循环在 Start 之后运行，Stop 取消其后台 ctx 并等待退出。
func NewWorker(store *model.Store) *Worker {
	ctx, cancel := context.WithCancel(context.Background())
	return &Worker{
		store:  store,
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
}

// Start 启动后台循环（重复调用为空操作）。
func (w *Worker) Start() {
	w.startOnce.Do(func() {
		w.mu.Lock()
		w.started = true
		w.mu.Unlock()
		go w.loop()
	})
}

// Stop 取消后台 ctx 并等待循环退出；ctx 到期仍未退出时直接返回。重复调用幂等：
// 首次调用完成取消与等待，之后立即返回；从未 Start 的 Worker 调用 Stop 也不会阻塞。
func (w *Worker) Stop(ctx context.Context) {
	w.stopOnce.Do(func() {
		w.cancel()
		w.mu.Lock()
		started := w.started
		w.mu.Unlock()
		if !started {
			return
		}
		select {
		case <-w.done:
		case <-ctx.Done():
		}
	})
}

// loop 是后台循环：启动即处理一次到期任务（不计入维护 tick 计数），之后按 1s ticker
// 轮询并在到期时执行维护。
func (w *Worker) loop() {
	defer close(w.done)
	if w.ctx.Err() != nil {
		return
	}
	ticker := time.NewTicker(outboxPollInterval)
	defer ticker.Stop()

	w.processOnce(time.Now().UTC())
	ticks := 0
	lastMaintenance := time.Now().UTC()
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
			w.tick(&ticks, &lastMaintenance)
		}
	}
}

// processOnce 处理一批到期 outbox，失败只记告警；ctx 已取消（正在停止）时不输出误导性错误日志。
func (w *Worker) processOnce(now time.Time) {
	if _, _, err := ProcessOutboxOnce(w.ctx, w.store, now); err != nil && w.ctx.Err() == nil {
		slog.Warn("process usage outbox failed", "error", err)
	}
}

// tick 处理一批 outbox；累计 tick 达到 60 次或距上次维护已满一个维护周期时执行维护清理。
// 处理/维护失败只记告警；ctx 已取消（正在停止）时不输出误导性错误日志。
func (w *Worker) tick(ticks *int, lastMaintenance *time.Time) {
	if w.ctx.Err() != nil {
		return
	}
	now := time.Now().UTC()
	w.processOnce(now)
	*ticks = *ticks + 1
	if *ticks >= maintenanceEveryTicks || now.Sub(*lastMaintenance) >= MaintenanceInterval {
		*lastMaintenance = now
		*ticks = 0
		if err := RunMaintenanceOnce(w.ctx, w.store, now); err != nil && w.ctx.Err() == nil {
			slog.Warn("run usage maintenance failed", "error", err)
		}
	}
}
