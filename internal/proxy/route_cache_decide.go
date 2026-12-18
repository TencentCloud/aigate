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

package proxy

// 本文件实现路由分类频率：在候选集与策略之间决定「复用缓存的上次决策」还是
// 「重新判定并写回缓存」。
//
// 频率语义（见 model.AIModel.ClassificationFrequency）：
//   - every_request（默认 / 空值）：每次请求都跑策略，不读写缓存；
//   - per_session：同一会话只判定一次，后续请求复用缓存的上次候选；
//   - per_message：同一轮（同一 X-Conversation-Request-ID，或无请求 ID 时最新活动消息
//     不是新的真人提问）复用缓存，出现新一轮时重判并覆盖。
//
// 不变量：缓存命中路径不跑策略、不拉运行态快照；命中候选必须仍在当前健康候选集内，
// 否则视为失效并从策略重判。缓存读写始终 fail-open（routecache 实现自身不返回错误）。

import (
	"context"
	"log/slog"
	"net/http"

	"aigate/internal/model"
)

// classifyFrequency 归一化分类频率：空串与未知值均按 every_request 处理。
func classifyFrequency(freq string) string {
	switch freq {
	case model.ClassificationFrequencyPerMessage, model.ClassificationFrequencyPerSession:
		return freq
	default:
		return model.ClassificationFrequencyEveryRequest
	}
}

// decideRoute 在候选集与策略之间做频率判定：命中缓存返回候选与 replay 标志；
// 否则调用策略（必要时由调用方注入 runtime）并返回 judged=true 以便写回。
//
// r 为 nil 表示该调用方没有入站请求（如 fallback 递归），按无会话头处理：
// 等价 every_request，每次跑策略、不写缓存。
// 命中缓存的返回结果带 Cause "cache_replay"；失败/失效时按策略判定并覆盖缓存。
func (h *Handler) decideRoute(
	ctx context.Context,
	r *http.Request,
	router *model.AIModel,
	candidates []model.Candidate,
	strategy Strategy,
	shape RequestShape,
	reqBody map[string]any,
) (chosen model.Candidate, result RouteResult, judged bool) {
	freq := classifyFrequency(router.ClassificationFrequency)
	if h.routeCache == nil || freq == model.ClassificationFrequencyEveryRequest {
		chosen, result = h.judgeRoute(ctx, strategy, router, candidates, shape)
		return chosen, result, true
	}
	// 无会话头：无法定位会话条目，按每次请求判定（不读写缓存）。
	session := routeSessionKey(r)
	if session == "" {
		chosen, result = h.judgeRoute(ctx, strategy, router, candidates, shape)
		return chosen, result, true
	}

	// per_message 的轮次判断：续跑才读决策缓存，新一轮直接重判并记录本轮。
	turnID := ""
	if freq == model.ClassificationFrequencyPerMessage {
		turnID = routeTurnRequestID(r)
		if turnID != "" {
			if prev, ok := h.routeCache.GetTurn(ctx, router.ID, session); !ok || prev != turnID {
				// 新一轮：不读决策缓存；判定后写回决策与本轮 ID。
				chosen, result = h.judgeRoute(ctx, strategy, router, candidates, shape)
				h.routeCache.Set(ctx, router.ID, session, candidateKey(chosen))
				h.routeCache.SetTurn(ctx, router.ID, session, turnID)
				return chosen, result, true
			}
			// 同轮次：续跑，刷新轮次 TTL 后读决策缓存。
			h.routeCache.SetTurn(ctx, router.ID, session, turnID)
		} else if newestTurnIsHumanAsk(reqBody) {
			// 无请求 ID 时按最新活动消息判断：新真人提问视为新一轮。
			chosen, result = h.judgeRoute(ctx, strategy, router, candidates, shape)
			h.routeCache.Set(ctx, router.ID, session, candidateKey(chosen))
			return chosen, result, true
		}
	}

	if cached, ok := h.routeCache.Get(ctx, router.ID, session); ok {
		if c, hit := replayCachedCandidate(candidates, cached); hit {
			// 命中刷新 TTL（空闲过期）：命中即视为一次有效使用，重写一次。
			h.routeCache.Set(ctx, router.ID, session, cached)
			return c, RouteResult{
				ProviderModelID: c.ProviderModelID,
				Cause:           "cache_replay",
				Detail:          map[string]any{"cached_candidate_key": cached},
			}, false
		}
	}

	chosen, result = h.judgeRoute(ctx, strategy, router, candidates, shape)
	h.routeCache.Set(ctx, router.ID, session, candidateKey(chosen))
	return chosen, result, true
}

// judgeRoute 跑一次策略：取运行态快照（仅 RuntimeAware 策略），并按 selectCandidate 的
// 兜底不变量返回候选与结果。调用方负责频率判定与写回。
func (h *Handler) judgeRoute(
	ctx context.Context,
	strategy Strategy,
	router *model.AIModel,
	candidates []model.Candidate,
	shape RequestShape,
) (model.Candidate, RouteResult) {
	return selectCandidate(ctx, strategy, jsonRaw(router.RoutingStrategyArgs), RouteInput{
		ServiceModel: router,
		Candidates:   candidates,
		Request:      shape,
		Runtime:      h.fetchRuntime(ctx, strategy, candidates),
		Now:          autoNow(),
	}, h.strategyDeps())
}

// replayCachedCandidate 在当前候选集中按缓存候选键找到候选并做健康校验：
// 命中候选必须仍在当前候选集内（按 candidateKey 匹配），否则视为失效。
// 命中路径不拉运行态快照：无法校验冷却，故不做冷却过滤（视为全部健康）。
func replayCachedCandidate(candidates []model.Candidate, cached string) (model.Candidate, bool) {
	if cached == "" {
		return model.Candidate{}, false
	}
	// 命中路径不额外拉快照：runtime 传 nil（不校验冷却，等价「无法校验即不做冷却过滤」）。
	for _, c := range healthyCandidates(candidates, nil) {
		if candidateKey(c) == cached {
			slog.Debug("routing decision cache hit", "cached_candidate_key", cached)
			return c, true
		}
	}
	return model.Candidate{}, false
}
