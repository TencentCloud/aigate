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

import "time"

// 配额维度取值（quota_buckets.scope / quota_reservations 相关 item 的 scope）。
const (
	QuotaScopeGlobal = "global"
	QuotaScopeGroup  = "group"
	QuotaScopeUser   = "user"
	QuotaScopeKey    = "key"
	QuotaScopeModel  = "model"
)

// 配额预占生命周期状态（quota_reservations.status）。
const (
	QuotaReservationActive   = "active"
	QuotaReservationSettled  = "settled"
	QuotaReservationReleased = "released"
	QuotaReservationExpired  = "expired"
)

// QuotaBucketKey 是配额桶的唯一键：同一维度、计量单位与窗口只对应一行；
// WindowEnd 为 0 表示窗口无上界。
type QuotaBucketKey struct {
	Scope       string
	ScopeID     uint
	Unit        string
	WindowStart int64
	WindowEnd   int64
}

// QuotaBucket 是配额桶的行锁载体：只承载维度与窗口，额度由预占项累计而来。
// 唯一键 uk_quota_buckets 保证并发准入时同一桶只会存在一行（行锁串行化检查）。
type QuotaBucket struct {
	ID          uint      `gorm:"primaryKey"`
	Scope       string    `gorm:"size:16;not null;default:'';uniqueIndex:uk_quota_buckets,priority:1"`
	ScopeID     uint      `gorm:"not null;default:0;uniqueIndex:uk_quota_buckets,priority:2"`
	Unit        string    `gorm:"size:16;not null;default:'';uniqueIndex:uk_quota_buckets,priority:3"`
	WindowStart int64     `gorm:"not null;default:0;uniqueIndex:uk_quota_buckets,priority:4"`
	WindowEnd   int64     `gorm:"not null;default:0;uniqueIndex:uk_quota_buckets,priority:5"`
	CreatedAt   time.Time `gorm:"not null"`
	UpdatedAt   time.Time `gorm:"not null"`
}

// QuotaReservation 是一次配额准入的在途预占：准入后为 active，记账时结算为 settled，
// 请求失败退回 released，超时未结算由维护任务置 expired。
type QuotaReservation struct {
	ID         uint      `gorm:"primaryKey"`
	Status     string    `gorm:"size:16;not null;default:'';index:idx_quota_reservations_status_expires_at,priority:1"`
	AdmittedAt time.Time `gorm:"not null"`
	ExpiresAt  time.Time `gorm:"not null;index:idx_quota_reservations_status_expires_at,priority:2"`
	SettledAt  *time.Time
	UsageID    *string   `gorm:"size:64"`
	CreatedAt  time.Time `gorm:"not null"`
	UpdatedAt  time.Time `gorm:"not null"`
}

// QuotaReservationItem 是预占落在各配额桶上的额度明细：ReservedAmount 是准入时申请的额度，
// ActualAmount 是结算时实际消耗的额度（未结算为 0）。
type QuotaReservationItem struct {
	ID             uint   `gorm:"primaryKey"`
	ReservationID  uint   `gorm:"not null;default:0;uniqueIndex:uk_quota_reservation_items,priority:1"`
	Scope          string `gorm:"size:16;not null;default:'';uniqueIndex:uk_quota_reservation_items,priority:2;index:idx_quota_reservation_items_bucket,priority:1"`
	ScopeID        uint   `gorm:"not null;default:0;uniqueIndex:uk_quota_reservation_items,priority:3;index:idx_quota_reservation_items_bucket,priority:2"`
	Unit           string `gorm:"size:16;not null;default:'';uniqueIndex:uk_quota_reservation_items,priority:4;index:idx_quota_reservation_items_bucket,priority:3"`
	WindowStart    int64  `gorm:"not null;default:0;uniqueIndex:uk_quota_reservation_items,priority:5;index:idx_quota_reservation_items_bucket,priority:4"`
	WindowEnd      int64  `gorm:"not null;default:0;uniqueIndex:uk_quota_reservation_items,priority:6;index:idx_quota_reservation_items_bucket,priority:5"`
	ReservedAmount int64  `gorm:"not null;default:0"`
	ActualAmount   int64  `gorm:"not null;default:0"`
}

// BucketKey 返回该明细所属的配额桶键（结算时按桶定位）。
func (i QuotaReservationItem) BucketKey() QuotaBucketKey {
	return QuotaBucketKey{
		Scope:       i.Scope,
		ScopeID:     i.ScopeID,
		Unit:        i.Unit,
		WindowStart: i.WindowStart,
		WindowEnd:   i.WindowEnd,
	}
}
