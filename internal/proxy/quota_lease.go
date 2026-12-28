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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"aigate/internal/billing"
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
	// modelDaily 是当前目标的模型日预占句柄（降级换目标时被替换）；general 预占不受影响。
	modelDaily  *quota.Reservation
	settled     bool
	refunded    bool
	transferred bool
	stop        chan struct{}
	stopOnce    sync.Once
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

// addModelDaily 登记准入阶段创建的模型日预占（nil 忽略），并记下当前目标句柄。
func (s *quotaState) addModelDaily(r *quota.Reservation) {
	if s == nil || r == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modelDaily = r
	s.reservations = append(s.reservations, r)
}

// removeReservationLocked 从预占列表移除指定句柄；调用方必须持有 s.mu。
func (s *quotaState) removeReservationLocked(r *quota.Reservation) {
	for i, cur := range s.reservations {
		if cur == r {
			s.reservations = append(s.reservations[:i], s.reservations[i+1:]...)
			return
		}
	}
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
	s.refunded = true
	reservations := s.reservations
	s.reservations = nil
	s.modelDaily = nil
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
	if s.stop != nil || s.settled || s.refunded {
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

// reserveTokenEstimateFor 按入口 kind 与（已收敛的）请求体估算本次请求的 token 预占估值：
// 嵌入/生图/重排只估算输入 token；其余入口为输入估算加输出预留。
// 该结构同时供配额准入预占与限流 TPM 预留使用，避免两处口径分叉。
func reserveTokenEstimateFor(kind IngressKind, reqBody map[string]any) billing.Tokens {
	switch kind {
	case KindEmbedding:
		return billing.Tokens{Input: int64(estimateEmbeddingInputTokens(reqBody))}
	case KindImage:
		return billing.Tokens{Input: int64(estimateImageInputTokens(reqBody))}
	case KindRerank:
		return billing.Tokens{Input: int64(estimateRerankInputTokens(reqBody))}
	default:
		return billing.Tokens{
			Input:  int64(estimateInputTokens(reqBody)),
			Output: int64(outputReserve(reqBody)),
		}
	}
}

// admitQuota 完成请求准入的硬配额预占：
//   - ReserveRequest 在同一事务为通用预算与主目标模型日配额创建预占；
//   - 基础设施失败：fail-closed 按入口协议写 503 + msgQuotaUnavailable 并返回 false；
//     fail-open 只告警并返回空预占 state（不预占、不启动心跳），后续照常；
//   - 配额超限：无论 fail-open 都复用入口配额超限响应（不发出软告警）并返回 false；
//   - 成功：发出软预算告警，把 general/modelDaily 加入 state，有预占时启动续约心跳。
//
// 调用方成功后必须把 state 挂到请求 ctx 并用 defer refundUnsettled 兜底退回。
func (h *Handler) admitQuota(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	resolved *model.Resolved,
	reqBody map[string]any,
	kind IngressKind,
) (*quotaState, bool) {
	estimate := reserveTokenEstimateFor(kind, reqBody)
	now := time.Now()
	general, modelDaily, status, alerts, err := quota.ReserveRequest(
		r.Context(), h.store, h.quotaCostEstimator, key, resolved, estimate, now,
	)
	if err != nil {
		if h.quotaFailOpen {
			slog.Warn("quota reservation failed; allowing request",
				"error", err, "key_id", keyLogID(key), "provider_model_id", resolvedProviderModelID(resolved))
			return &quotaState{store: h.store}, true
		}
		slog.Error("quota reservation failed",
			"error", err, "key_id", keyLogID(key), "provider_model_id", resolvedProviderModelID(resolved))
		h.writeIngressError(w, r, http.StatusServiceUnavailable, msgQuotaUnavailable)
		return nil, false
	}
	if status.Exceeded {
		h.writeIngressQuotaExceeded(w, r, key, resolved, status)
		return nil, false
	}
	emitQuotaSoftAlerts(alerts, key)
	st := &quotaState{store: h.store}
	st.addReservation(general)
	st.addModelDaily(modelDaily)
	if len(st.allReservations()) > 0 {
		st.startHeartbeat()
	}
	return st, true
}

// resolvedProviderModelID 返回日志用上游模型 ID；resolved 为 nil 时记 0。
func resolvedProviderModelID(resolved *model.Resolved) uint {
	if resolved == nil {
		return 0
	}
	return resolved.ProviderModelID
}

// reserveTargetModel 把当前目标的模型日预占替换为 target 的预占：
//   - 先退回旧目标的模型日预占（通用预占保持不动，旧预占不再参与后续结算）；
//   - 再为 target 创建新的模型日预占；模型日配额不足返回 Status.Exceeded（由降级链跳过）；
//   - 数据库/锁等基础设施失败返回 error（由调用方按 quotaFailOpen 决定中止或放行）；
//   - 首次追加预占时确保续约心跳已启动。
//
// ctx/store/now 均由调用方传入；状态字段的读写都在 mu 内完成。
func (s *quotaState) reserveTargetModel(
	ctx context.Context,
	store *model.Store,
	target *model.Resolved,
	estimate billing.Tokens,
	now time.Time,
) (quota.Status, error) {
	if s == nil {
		return quota.Status{}, nil
	}
	if target == nil {
		return quota.Status{}, errors.New("reserve target model: target is nil")
	}
	if store == nil {
		store = s.store
	}
	if store == nil {
		return quota.Status{}, errors.New("reserve target model: store is nil")
	}

	s.mu.Lock()
	old := s.modelDaily
	s.modelDaily = nil
	if old != nil {
		s.removeReservationLocked(old)
	}
	s.mu.Unlock()
	if old != nil {
		if err := quota.ReleaseReservations(ctx, store, []*quota.Reservation{old}, now); err != nil {
			return quota.Status{}, fmt.Errorf("release previous model quota reservation: %w", err)
		}
	}

	res, status, err := quota.ReserveModelDaily(ctx, store, target.ProviderModelID, target.QuotaDay, estimate, now)
	if err != nil {
		return quota.Status{}, err
	}
	if status.Exceeded || res == nil {
		return status, nil
	}

	s.mu.Lock()
	if s.settled || s.refunded {
		s.mu.Unlock()
		// 状态已结算/退回（并发兜底）：新预占不再计入本次请求，立即释放。
		rctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
		if rerr := quota.ReleaseReservations(rctx, store, []*quota.Reservation{res}, now); rerr != nil {
			slog.Warn("release stale model quota reservation failed", "error", rerr)
		}
		cancel()
		return quota.Status{}, nil
	}
	s.modelDaily = res
	s.reservations = append(s.reservations, res)
	s.mu.Unlock()
	s.startHeartbeat()
	return status, nil
}
