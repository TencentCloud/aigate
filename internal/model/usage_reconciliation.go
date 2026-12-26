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
	"fmt"
	"time"
)

// usageReconciliationDeadSampleLimit 对账报表中死信样本最多返回的条数（按 updated_at 倒序）。
const usageReconciliationDeadSampleLimit = 20

// UsageReconciliationFilter 对账报表的时间过滤条件，半开区间 [Start, End)。
// 时间区间只过滤账本行（llm_usage_logs.created_at）：预占与 outbox 是查询时刻的
// 当前状态，不按时间范围裁剪；两端为 nil 表示该侧不设限。
type UsageReconciliationFilter struct {
	Start *time.Time
	End   *time.Time
}

// UsageReconciliation 是一次对账查询的结果：账本、预占、outbox 三组，外加落在预占组内的
// 一致性异常计数。
type UsageReconciliation struct {
	Ledger       UsageReconciliationLedger       `json:"ledger"`
	Reservations UsageReconciliationReservations `json:"reservations"`
	Outbox       UsageReconciliationOutbox       `json:"outbox"`
}

// UsageReconciliationLedger 账本汇总（受查询时间范围过滤）。
type UsageReconciliationLedger struct {
	Rows                   int64 `json:"rows"`
	CountTowardQuotaRows   int64 `json:"count_toward_quota_rows"`
	NonQuotaRows           int64 `json:"non_quota_rows"`
	TotalTokens            int64 `json:"total_tokens"`
	TotalCostPlatformNanos int64 `json:"total_cost_platform_nanos,string"`
	// UnpricedRows 是 price_id=0（未选中价目/计价失败）的账本行数。
	UnpricedRows int64 `json:"unpriced_rows"`
}

// UsageReconciliationStatusCounts 预占各状态的行数。
type UsageReconciliationStatusCounts struct {
	Active   int64 `json:"active"`
	Settled  int64 `json:"settled"`
	Released int64 `json:"released"`
	Expired  int64 `json:"expired"`
}

// UsageReconciliationReservations 预占汇总与一致性异常（查询时刻的当前状态，不受时间范围影响）。
type UsageReconciliationReservations struct {
	StatusCounts UsageReconciliationStatusCounts `json:"status_counts"`
	// ActiveReservedAmount 是整单 active 且未过期预占的明细 reserved_amount 合计
	// （token 与 cost 两种单位按原值相加，仅作对账观测）。
	ActiveReservedAmount int64 `json:"active_reserved_amount"`
	// OvershootCount / OvershootTotal 统计 settled 预占明细中 actual_amount > reserved_amount
	// 的项数与总超出量（actual_amount - reserved_amount 之和）。
	OvershootCount int64 `json:"overshoot_count"`
	OvershootTotal int64 `json:"overshoot_total"`
	// 一致性异常：settled 缺 usage_id 或关联账本行；released/expired 仍关联账本行；
	// active 且 expires_at 已过但尚未被清理改写成 expired。
	SettledMissingUsageID  int64 `json:"settled_missing_usage_id"`
	SettledMissingUsageRow int64 `json:"settled_missing_usage_row"`
	ReleasedWithUsageRow   int64 `json:"released_with_usage_row"`
	ExpiredWithUsageRow    int64 `json:"expired_with_usage_row"`
	ActiveOverdue          int64 `json:"active_overdue"`
}

// UsageReconciliationOutbox 派生投影队列汇总（查询时刻的当前状态，不受时间范围影响）。
type UsageReconciliationOutbox struct {
	Pending int64 `json:"pending"`
	Dead    int64 `json:"dead"`
	// DeadSamples 按 updated_at 倒序最多返回 usageReconciliationDeadSampleLimit 条。
	DeadSamples []UsageReconciliationDeadSample `json:"dead_samples"`
}

// UsageReconciliationDeadSample 死信样本；last_error 为最后一次投递失败的错误信息。
type UsageReconciliationDeadSample struct {
	UsageID   string    `json:"usage_id"`
	Attempts  int       `json:"attempts"`
	LastError string    `json:"last_error"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UsageReconciliation 汇总对账报表：账本行按 created_at 半开区间过滤；预占、outbox 与
// 一致性异常按查询时刻的当前状态统计（不按时间范围过滤）。所有计数与合计无行时为 0，
// 死信样本为空数组而非 null。
func (s *Store) UsageReconciliation(ctx context.Context, filter UsageReconciliationFilter) (UsageReconciliation, error) {
	var report UsageReconciliation

	ledgerQuery := s.db.WithContext(ctx).Model(&LLMUsageLog{})
	if filter.Start != nil {
		ledgerQuery = ledgerQuery.Where("created_at >= ?", filter.Start.UTC())
	}
	if filter.End != nil {
		ledgerQuery = ledgerQuery.Where("created_at < ?", filter.End.UTC())
	}
	var ledgerRow struct {
		TotalRows              int64
		CountTowardQuotaRows   int64
		NonQuotaRows           int64
		TotalTokens            int64
		TotalCostPlatformNanos int64
		UnpricedRows           int64
	}
	if err := ledgerQuery.Select(
		"COUNT(*) AS total_rows, " +
			"COALESCE(SUM(CASE WHEN count_toward_quota = 1 THEN 1 ELSE 0 END), 0) AS count_toward_quota_rows, " +
			"COALESCE(SUM(CASE WHEN count_toward_quota = 1 THEN 0 ELSE 1 END), 0) AS non_quota_rows, " +
			"COALESCE(SUM(total_tokens), 0) AS total_tokens, " +
			"COALESCE(SUM(cost_platform_nanos), 0) AS total_cost_platform_nanos, " +
			"COALESCE(SUM(CASE WHEN price_id = 0 THEN 1 ELSE 0 END), 0) AS unpriced_rows",
	).Scan(&ledgerRow).Error; err != nil {
		return report, fmt.Errorf("usage reconciliation: aggregate ledger: %w", err)
	}
	report.Ledger = UsageReconciliationLedger{
		Rows:                   ledgerRow.TotalRows,
		CountTowardQuotaRows:   ledgerRow.CountTowardQuotaRows,
		NonQuotaRows:           ledgerRow.NonQuotaRows,
		TotalTokens:            ledgerRow.TotalTokens,
		TotalCostPlatformNanos: ledgerRow.TotalCostPlatformNanos,
		UnpricedRows:           ledgerRow.UnpricedRows,
	}

	now := time.Now().UTC()
	var statusRows []struct {
		Status string
		Total  int64
	}
	if err := s.db.WithContext(ctx).Model(&QuotaReservation{}).
		Select("status, COUNT(*) AS total").Group("status").Scan(&statusRows).Error; err != nil {
		return report, fmt.Errorf("usage reconciliation: count reservations by status: %w", err)
	}
	for _, row := range statusRows {
		switch row.Status {
		case QuotaReservationActive:
			report.Reservations.StatusCounts.Active = row.Total
		case QuotaReservationSettled:
			report.Reservations.StatusCounts.Settled = row.Total
		case QuotaReservationReleased:
			report.Reservations.StatusCounts.Released = row.Total
		case QuotaReservationExpired:
			report.Reservations.StatusCounts.Expired = row.Total
		}
	}

	// 在途预占只按「整单 active 且未过期」汇总明细合计，不按桶各自维护计数。
	if err := s.db.WithContext(ctx).
		Table("quota_reservation_items AS qri").
		Joins("JOIN quota_reservations AS qr ON qr.id = qri.reservation_id").
		Where("qr.status = ? AND qr.expires_at > ?", QuotaReservationActive, now).
		Select("COALESCE(SUM(qri.reserved_amount), 0)").
		Scan(&report.Reservations.ActiveReservedAmount).Error; err != nil {
		return report, fmt.Errorf("usage reconciliation: sum active reserved: %w", err)
	}

	// 估算偏差：已结算明细中实际消耗高于预占的项数与超出总量。
	var overshoot struct {
		OvershootCount int64
		OvershootTotal int64
	}
	if err := s.db.WithContext(ctx).
		Table("quota_reservation_items AS qri").
		Joins("JOIN quota_reservations AS qr ON qr.id = qri.reservation_id").
		Where("qr.status = ? AND qri.actual_amount > qri.reserved_amount", QuotaReservationSettled).
		Select("COUNT(*) AS overshoot_count, COALESCE(SUM(qri.actual_amount - qri.reserved_amount), 0) AS overshoot_total").
		Scan(&overshoot).Error; err != nil {
		return report, fmt.Errorf("usage reconciliation: sum overshoot: %w", err)
	}
	report.Reservations.OvershootCount = overshoot.OvershootCount
	report.Reservations.OvershootTotal = overshoot.OvershootTotal

	var err error
	countReservations := func(where string, args ...any) (int64, error) {
		var n int64
		if err := s.db.WithContext(ctx).Model(&QuotaReservation{}).Where(where, args...).Count(&n).Error; err != nil {
			return 0, fmt.Errorf("usage reconciliation: count reservation anomalies: %w", err)
		}
		return n, nil
	}
	if report.Reservations.SettledMissingUsageID, err = countReservations(
		"status = ? AND (usage_id IS NULL OR usage_id = '')", QuotaReservationSettled); err != nil {
		return report, err
	}
	if report.Reservations.SettledMissingUsageRow, err = countReservations(
		"status = ? AND usage_id IS NOT NULL AND usage_id <> '' AND NOT EXISTS "+
			"(SELECT 1 FROM llm_usage_logs WHERE llm_usage_logs.usage_id = quota_reservations.usage_id)",
		QuotaReservationSettled); err != nil {
		return report, err
	}
	if report.Reservations.ReleasedWithUsageRow, err = countReservations(
		"status = ? AND usage_id IS NOT NULL AND usage_id <> '' AND EXISTS "+
			"(SELECT 1 FROM llm_usage_logs WHERE llm_usage_logs.usage_id = quota_reservations.usage_id)",
		QuotaReservationReleased); err != nil {
		return report, err
	}
	if report.Reservations.ExpiredWithUsageRow, err = countReservations(
		"status = ? AND usage_id IS NOT NULL AND usage_id <> '' AND EXISTS "+
			"(SELECT 1 FROM llm_usage_logs WHERE llm_usage_logs.usage_id = quota_reservations.usage_id)",
		QuotaReservationExpired); err != nil {
		return report, err
	}
	if report.Reservations.ActiveOverdue, err = countReservations(
		"status = ? AND expires_at <= ?", QuotaReservationActive, now); err != nil {
		return report, err
	}

	var outboxRows []struct {
		Status string
		Total  int64
	}
	if err := s.db.WithContext(ctx).Model(&UsageOutbox{}).
		Select("status, COUNT(*) AS total").Group("status").Scan(&outboxRows).Error; err != nil {
		return report, fmt.Errorf("usage reconciliation: count outbox by status: %w", err)
	}
	for _, row := range outboxRows {
		switch row.Status {
		case UsageOutboxPending:
			report.Outbox.Pending = row.Total
		case UsageOutboxDead:
			report.Outbox.Dead = row.Total
		}
	}

	var deadRows []UsageOutbox
	if err := s.db.WithContext(ctx).Model(&UsageOutbox{}).
		Where("status = ?", UsageOutboxDead).
		Order("updated_at DESC, id DESC").
		Limit(usageReconciliationDeadSampleLimit).
		Find(&deadRows).Error; err != nil {
		return report, fmt.Errorf("usage reconciliation: load dead samples: %w", err)
	}
	samples := make([]UsageReconciliationDeadSample, 0, len(deadRows))
	for _, row := range deadRows {
		samples = append(samples, UsageReconciliationDeadSample{
			UsageID:   row.UsageID,
			Attempts:  row.Attempts,
			LastError: row.LastError,
			UpdatedAt: row.UpdatedAt,
		})
	}
	report.Outbox.DeadSamples = samples
	return report, nil
}
