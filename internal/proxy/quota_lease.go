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

// 本文件承载一次请求的配额预占句柄：句柄经 context 挂载，记账点取全部预占交给
// 同步记账入口结算，入口 defer 兜底退回未结算的预占；后台任务接手时经 transfer 转移所有权。
// 心跳按预占 TTL 的 1/3 续租，失败只告警（由租约到期释放兜底）。

package proxy

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// quotaStateKey 是请求 scoped 预占句柄的 context 键（空结构体避免跨包冲突）。
type quotaStateKey struct{}

// withQuotaState 把本次请求的预占句柄挂到 context 上。
func withQuotaState(ctx context.Context, st *quotaState) context.Context {
	return context.WithValue(ctx, quotaStateKey{}, st)
}

// quotaStateFromContext 读取预占句柄；未挂载返回 nil。
func quotaStateFromContext(ctx context.Context) *quotaState {
	st, _ := ctx.Value(quotaStateKey{}).(*quotaState)
	return st
}

// quotaState 是一次请求的配额预占句柄；所有字段的读写都在 mu 内完成。
// store 构造时一次性注入、之后只读；nil 时退回/续租均为 no-op。
type quotaState struct {
	store        *model.Store
	mu           sync.Mutex
	reservations []*quota.Reservation
	settled      bool
	transferred  bool
	stop         chan struct{}
	stopOnce     sync.Once
}

// allReservations 返回当前预占列表的副本（无预占时为 nil）。
func (s *quotaState) allReservations() []*quota.Reservation {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reservations) == 0 {
		return nil
	}
	return append([]*quota.Reservation(nil), s.reservations...)
}

// addReservation 登记一条预占（准入阶段调用，nil 忽略）。
func (s *quotaState) addReservation(r *quota.Reservation) {
	if s == nil || r == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reservations = append(s.reservations, r)
}

// markSettled 标记预占已随记账事务结算：此后兜底退回不得再释放它们，同时停止续约心跳。
func (s *quotaState) markSettled() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.settled = true
	s.mu.Unlock()
	s.stopHeartbeat()
}

// refundUnsettled 是入口 / 处理函数 defer 的兜底：未结算的预占全额退回。
// transfer 之后所有权已交给后台任务，入口兜底不得再动这些预占。
func (s *quotaState) refundUnsettled() {
	s.refundUnsettledLocked(false)
}

// refundUnsettledForce 是后台任务的 defer 兜底：transfer 已把入口兜底关掉，
// 后台任务提前终止时必须无视 transferred 完成退回。
func (s *quotaState) refundUnsettledForce() {
	s.refundUnsettledLocked(true)
}

// refundUnsettledLocked 是两种兜底共用的退回逻辑：已结算或所有权已转移（且非强制）时直接返回。
// 退回在独立事务里执行（不复用请求 ctx）：客户端断开后预占仍必须退回；失败只告警，由租约到期回收。
func (s *quotaState) refundUnsettledLocked(force bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.settled || (s.transferred && !force) {
		s.mu.Unlock()
		return
	}
	reservations := s.reservations
	s.reservations = nil
	s.mu.Unlock()
	s.stopHeartbeat()
	if len(reservations) == 0 || s.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	if err := quota.ReleaseReservations(ctx, s.store, reservations, time.Now().UTC()); err != nil {
		slog.Warn("release quota reservations failed", "error", err, "reservations", len(reservations))
	}
}

// transfer 把预占结算/退回所有权交给后台任务（background 分支建行成功后调用）。
func (s *quotaState) transfer() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transferred = true
}

// startHeartbeat 启动预占续约心跳：间隔为预占 TTL 的 1/3（避免过密），使用独立超时 ctx，
// 续租失败只告警（租约到期后由回收逻辑兜底）。停止时关闭 stop 通道。
func (s *quotaState) startHeartbeat() {
	if s == nil || s.store == nil {
		return
	}
	interval := quota.ReservationTTL / 3
	if interval <= 0 {
		interval = time.Second
	}
	s.mu.Lock()
	if s.stop != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.stop = stop
	s.mu.Unlock()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
				err := quota.RenewReservations(ctx, s.store, s.allReservations(),
					time.Now().UTC().Add(quota.ReservationTTL))
				cancel()
				if err != nil {
					slog.Warn("renew quota reservations failed", "error", err)
				}
			}
		}
	}()
}

// stopHeartbeat 关闭心跳停止通道（幂等）；未启动过心跳时为空操作。
func (s *quotaState) stopHeartbeat() {
	if s == nil {
		return
	}
	s.mu.Lock()
	stop := s.stop
	s.mu.Unlock()
	if stop == nil {
		return
	}
	s.stopOnce.Do(func() { close(stop) })
}
