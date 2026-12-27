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

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// outbox 任务的状态迁移与清理原语：worker 通过条件 UPDATE 抢占到期任务，
// 处理成功置 done、失败按退避重排或置 dead；维护循环清理保留期外的 done 行，
// 对账入口调用 RedriveDeadUsageOutbox 重驱动死信。全部状态迁移以 pending 为起点，
// 避免并发下把已完成/已死信的行改写回中间态。

// ErrUsageOutboxConflict 表示 outbox 行已不再处于 pending（例如租约过期后被其它实例抢占并完成），
// 本次状态迁移实际命中 0 行。worker 在投影事务内遇到它必须回滚本次投影，避免派生统计重复累加。
var ErrUsageOutboxConflict = errors.New("usage outbox is no longer pending")

// ClaimDueUsageOutbox 抢占至多 limit 条到期（status='pending' 且 next_attempt_at<=now）的
// outbox 行：先按到期时间与主键升序选出候选 id，再逐条以条件 UPDATE 把 attempts 加一、
// next_attempt_at 推后一个 lease，只有更新命中一行的才视为抢占成功并返回。
// 多实例并发调用时同一行只会被其中一个成功抢占（行级条件更新保证），竞争失败的实例跳过该行。
func (s *Store) ClaimDueUsageOutbox(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]UsageOutbox, error) {
	if limit <= 0 {
		return nil, nil
	}
	now = now.UTC()

	var candidateIDs []uint
	if err := s.db.WithContext(ctx).Model(&UsageOutbox{}).
		Where("status = ? AND next_attempt_at <= ?", UsageOutboxPending, now).
		Order("next_attempt_at ASC, id ASC").
		Limit(limit).
		Pluck("id", &candidateIDs).Error; err != nil {
		return nil, fmt.Errorf("claim due usage outbox: select candidates: %w", err)
	}
	if len(candidateIDs) == 0 {
		return nil, nil
	}

	claimedIDs := make([]uint, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		res := s.db.WithContext(ctx).Model(&UsageOutbox{}).
			Where("id = ? AND status = ? AND next_attempt_at <= ?", id, UsageOutboxPending, now).
			Updates(map[string]any{
				"attempts":        gorm.Expr("attempts + 1"),
				"next_attempt_at": now.Add(lease),
				"updated_at":      now,
			})
		if res.Error != nil {
			return nil, fmt.Errorf("claim due usage outbox: claim row %d: %w", id, res.Error)
		}
		if res.RowsAffected == 1 {
			claimedIDs = append(claimedIDs, id)
		}
	}
	if len(claimedIDs) == 0 {
		return nil, nil
	}

	var rows []UsageOutbox
	if err := s.db.WithContext(ctx).Where("id IN ?", claimedIDs).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("claim due usage outbox: load claimed rows: %w", err)
	}
	byID := make(map[uint]UsageOutbox, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	claimed := make([]UsageOutbox, 0, len(claimedIDs))
	for _, id := range claimedIDs {
		if row, ok := byID[id]; ok {
			claimed = append(claimed, row)
		}
	}
	return claimed, nil
}

// MarkUsageOutboxDone 把 pending 的 outbox 行置为 done；状态迁移命中 0 行（行已被其它实例完成
// 或已不是 pending）时返回 ErrUsageOutboxConflict，调用方应在投影事务内据此回滚，不得视为成功。
func (s *Store) MarkUsageOutboxDone(ctx context.Context, id uint, now time.Time) error {
	res := s.db.WithContext(ctx).Model(&UsageOutbox{}).
		Where("id = ? AND status = ?", id, UsageOutboxPending).
		Updates(map[string]any{
			"status":     UsageOutboxDone,
			"updated_at": now.UTC(),
		})
	if res.Error != nil {
		return fmt.Errorf("mark usage outbox done: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrUsageOutboxConflict
	}
	return nil
}

// GetUsageOutboxByIDForUpdate 按主键读取 outbox 行并加行锁（MySQL SELECT ... FOR UPDATE；
// SQLite 依赖 _txlock=immediate 的单写事务串行）；行不存在返回 (UsageOutbox{}, false, nil)。
// worker 在投影事务内用它重读最新 payload 并确认状态仍为 pending。
func (s *Store) GetUsageOutboxByIDForUpdate(ctx context.Context, id uint) (UsageOutbox, bool, error) {
	return s.lockedUsageOutbox(ctx, "id = ?", id)
}

// GetUsageOutboxByUsageIDForUpdate 按 usage_id 读取 outbox 行并加行锁；行不存在返回 false。
// 价目纠错在同一事务内用它判断用量是否尚未投影并改写其 payload。
func (s *Store) GetUsageOutboxByUsageIDForUpdate(ctx context.Context, usageID string) (UsageOutbox, bool, error) {
	return s.lockedUsageOutbox(ctx, "usage_id = ?", usageID)
}

// lockedUsageOutbox 按条件读取一行 outbox 并对 MySQL 加行锁（SQLite 无行锁，靠写事务串行）。
func (s *Store) lockedUsageOutbox(ctx context.Context, cond string, arg any) (UsageOutbox, bool, error) {
	q := s.db.WithContext(ctx)
	if s.db.Dialector.Name() == "mysql" {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var row UsageOutbox
	if err := q.Where(cond, arg).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return UsageOutbox{}, false, nil
		}
		return UsageOutbox{}, false, fmt.Errorf("get usage outbox for update: %w", err)
	}
	return row, true, nil
}

// UpdateUsageOutboxPayload 改写未投影（pending/dead）outbox 行的 payload 快照；
// 命中 0 行（已 done 或被并发完成）返回 ErrUsageOutboxConflict，调用方应回滚事务。
// MySQL 对值未变化的 UPDATE 返回 RowsAffected=0，需再查存在性判定，避免幂等改写误报冲突。
func (s *Store) UpdateUsageOutboxPayload(ctx context.Context, id uint, payload string, now time.Time) error {
	q := s.db.WithContext(ctx).Model(&UsageOutbox{}).
		Where("id = ? AND status IN ?", id, []string{UsageOutboxPending, UsageOutboxDead})
	res := q.Updates(map[string]any{
		"payload":    payload,
		"updated_at": now.UTC(),
	})
	if res.Error != nil {
		return fmt.Errorf("update usage outbox payload: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		var count int64
		if err := s.db.WithContext(ctx).Model(&UsageOutbox{}).
			Where("id = ? AND status IN ?", id, []string{UsageOutboxPending, UsageOutboxDead}).
			Count(&count).Error; err != nil {
			return fmt.Errorf("update usage outbox payload: check outbox %d: %w", id, err)
		}
		if count == 0 {
			return ErrUsageOutboxConflict
		}
	}
	return nil
}

// MarkUsageOutboxFailed 记录一次处理失败：写入 last_error，按 nextAttemptAt 重排，
// dead=true 时置为死信（status=dead）；dead=false 时仍为 pending。仅 pending 行可迁移，
// 命中 0 行（行已被其它实例完成或已不是 pending）时返回 ErrUsageOutboxConflict 且不改写任何状态。
func (s *Store) MarkUsageOutboxFailed(ctx context.Context, id uint, message string, nextAttemptAt time.Time, dead bool, now time.Time) error {
	status := UsageOutboxPending
	if dead {
		status = UsageOutboxDead
	}
	res := s.db.WithContext(ctx).Model(&UsageOutbox{}).
		Where("id = ? AND status = ?", id, UsageOutboxPending).
		Updates(map[string]any{
			"status":          status,
			"last_error":      message,
			"next_attempt_at": nextAttemptAt.UTC(),
			"updated_at":      now.UTC(),
		})
	if res.Error != nil {
		return fmt.Errorf("mark usage outbox failed: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrUsageOutboxConflict
	}
	return nil
}

// PruneDoneUsageOutbox 删除 status='done' 且 updated_at 早于 before 的 outbox 行，返回删除行数。
func (s *Store) PruneDoneUsageOutbox(ctx context.Context, before time.Time) (int64, error) {
	res := s.db.WithContext(ctx).
		Where("status = ? AND updated_at < ?", UsageOutboxDone, before.UTC()).
		Delete(&UsageOutbox{})
	if res.Error != nil {
		return 0, fmt.Errorf("prune done usage outbox: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// RedriveDeadUsageOutbox 重驱动死信：usageIDs 为空表示全部 dead 行，否则只匹配指定 usage_id。
// 将命中的 dead 行置回 pending、attempts 清零、next_attempt_at 设为当前时刻，返回受影响行数。
func (s *Store) RedriveDeadUsageOutbox(ctx context.Context, usageIDs []string) (int64, error) {
	now := time.Now().UTC()
	q := s.db.WithContext(ctx).Model(&UsageOutbox{}).Where("status = ?", UsageOutboxDead)
	if len(usageIDs) > 0 {
		q = q.Where("usage_id IN ?", usageIDs)
	}
	res := q.Updates(map[string]any{
		"status":          UsageOutboxPending,
		"attempts":        0,
		"next_attempt_at": now,
		"updated_at":      now,
	})
	if res.Error != nil {
		return 0, fmt.Errorf("redrive dead usage outbox: %w", res.Error)
	}
	return res.RowsAffected, nil
}
