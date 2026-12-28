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

// 本文件实现嵌入入口 POST /v1/embeddings：鉴权 → 读取并解析请求体 → 模型解析 → 配额准入 →
// 协议守卫（只接受 openai-embeddings）→ 限流准入 → 上游转发（限流桶 + 熔断 + fallback）→ 记账。
// 精简管线：不做 chat 专属的 max_tokens 强制与护栏 pre/post；非流式；2xx 响应才回显下游名。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"aigate/internal/callback"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/routemetrics"
)

// handleEmbeddings 处理 POST /v1/embeddings。
func (h *Handler) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(withEndpoint(r.Context(), "/v1/embeddings"))
	start := time.Now()

	// 1. 密钥鉴权。
	key := h.authKey(w, r)
	if key == nil {
		return
	}

	// 2. 读取并解析请求体。
	body, err := h.readRequestBody(r)
	if err != nil {
		if errors.Is(err, httpx.ErrBodyTooLarge) {
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, msgBodyTooLarge)
			return
		}
		httpx.WriteError(w, http.StatusBadRequest, msgReadRequestBody)
		return
	}
	var reqBody map[string]any
	if err := json.Unmarshal(body, &reqBody); err != nil || reqBody == nil {
		httpx.WriteError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}

	// 3. 模型解析。
	resolved, ok := h.resolveAndCheckQuota(w, r, key, reqBody, KindEmbedding, model.ModelTypeEmbeddings)
	if !ok {
		return
	}

	// 4. 协议守卫：嵌入入口只接受嵌入协议的上游模型。
	// 正常路径下非嵌入模型已在候选过滤（candidatesForKind）阶段被挡成
	// no available upstream model；这里再守一次，防止未来某条直接构造 resolved 的路径绕过过滤。
	if !provider.IsEmbeddingModelType(resolved.ModelType) {
		httpx.WriteError(w, http.StatusBadRequest, fmt.Sprintf(msgNotEmbeddingModel, resolved.ModelType))
		return
	}

	// 5. 上游 model 名替换为绑定的原始 ID。
	reqBody["model"] = resolved.ModelID
	modifiedBody, err := json.Marshal(reqBody)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, msgInvalidJSON)
		return
	}

	// 配额准入（预占）：body 定型之后、限流准入之前。
	qst, ok := h.admitQuota(w, r, key, resolved, reqBody, KindEmbedding)
	if !ok {
		return
	}
	r = r.WithContext(withQuotaState(r.Context(), qst))
	defer qst.refundUnsettled()

	// 6. 限流准入。
	st, ok := h.admitKeyRateLimit(w, r, key, resolved, reqBody, KindEmbedding)
	if !ok {
		return
	}
	r = r.WithContext(withRateLimitState(r.Context(), st))
	defer st.refundUnsettled()

	// 7. 上游转发（fallback + 熔断 + 上游桶）。
	h.forwardEmbeddings(w, r, key, resolved, reqBody, modifiedBody, start, model.ModelTypeEmbeddings)
}

// forwardEmbeddings 在嵌入入口按 L1 重试 → L3 fallback 的顺序尝试候选（非流式、无护栏）。
func (h *Handler) forwardEmbeddings(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	primary *model.Resolved,
	reqBody map[string]any,
	modifiedBody []byte,
	start time.Time,
	desiredProtocol string,
) {
	ctx := r.Context()
	chain, ferr := h.fallbackChainFor(ctx, key, primary, reqBody, KindEmbedding, desiredProtocol)
	if ferr != nil {
		// fallback 链解析中的路由判定记账失败：转发前按入口协议返回 503。
		h.writeUsageRecordError(w, r, ferr)
		return
	}
	tried := map[uint]bool{}
	sel := &fallbackSelection{}
	st := rateLimitStateFromContext(ctx)
	reserved := int64(0)
	if st != nil {
		reserved = st.reserve()
	}
	quotaTarget := attemptQuotaTarget{primary: primary, estimate: reserveTokenEstimateFor(KindEmbedding, reqBody)}

	for attempt := 0; ; attempt++ {
		target, quotaErr := h.nextAttemptTarget(ctx, chain, tried, sel, reserved, quotaTarget)
		if quotaErr != nil {
			// 降级目标的模型日预占基础设施失败：按入口协议 503 立即终止。
			h.writeUsageRecordError(w, r, quotaErr)
			return
		}
		if target == nil {
			// 一次尝试都没发出、且曾因模型日配额跳过候选：配额响应优先于限流 429。
			if !sel.attempted && sel.quotaSkipped {
				h.writeIngressQuotaExceeded(w, r, key, primary, sel.quotaStatus)
				return
			}
			if !sel.attempted && sel.rateLimited {
				h.writeRateLimitExceeded(w, r, msgUpstreamRateLimit, sel.effectiveRetryAfter())
				return
			}
			httpx.WriteError(w, http.StatusBadGateway, msgUpstreamConnect)
			return
		}
		sel.attempted = true
		callback.ObserveAttempt(ctx)
		setFallbackHeader(w, primary, target)

		body := modifiedBody
		if isFallbackTarget(primary, target) {
			body = embeddingBodyForTarget(reqBody, target)
		}
		p := provider.GetProvider(target.ModelType)
		customHeaders := upstreamHeaders(r, target)
		attemptCtx := provider.WithRetryBudget(ctx, target.Compat.MaxRetries)
		if fallbackEnabled(target) || breakerEnabled(target) {
			attemptCtx = provider.WithDeferredUpstreamError(attemptCtx)
		}

		outcome, result, statusCode := h.embeddingAttempt(attemptCtx, target, p, body, customHeaders)
		if outcome.shouldFallback() && h.nextFallbackTarget(chain, tried) != nil {
			h.observeAttempt(target, outcome)
			slog.Warn("embedding upstream unavailable, falling back",
				"model", target.ModelID, "status", outcome.failure.status,
				"error", outcome.failure.err, "attempt", attempt)
			if st != nil {
				st.refundUpstream()
			}
			continue
		}
		h.observeAttempt(target, outcome)
		if outcome.err != nil {
			if errors.Is(outcome.err, provider.ErrInvalidEmbeddingBody) {
				httpx.WriteError(w, http.StatusBadRequest, msgInvalidJSON)
				return
			}
			slog.Error("upstream request error", "error", outcome.err, "model", target.ModelID)
			if isUpstreamBodyReadError(outcome.err) {
				if lerr := h.logUsage(ctx, key, target, nil, http.StatusInternalServerError, start); lerr != nil {
					h.writeUsageRecordError(w, r, lerr)
					return
				}
			}
			httpx.WriteError(w, http.StatusBadGateway, msgUpstreamConnect)
			return
		}
		out := result.Body
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			out = rewriteJSONModelField(result.Body, primary.ServiceModelName)
		}
		usage := result.Usage
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices && usage != nil {
			// 嵌入没有输出 token：completion 恒 0、total 等于 prompt（UpsertDailyUsage 要求 total>0）。
			usage.CompletionTokens = 0
			usage.TotalTokens = usage.PromptTokens
		}
		// 非流式：先同步记账成功再写响应状态与响应体。
		if lerr := h.logUsage(ctx, key, target, usage, statusCode, start); lerr != nil {
			h.writeUsageRecordError(w, r, lerr)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_, _ = w.Write(out)
		return
	}
}

// embeddingAttempt 发起一次嵌入上游尝试。
func (h *Handler) embeddingAttempt(
	ctx context.Context,
	target *model.Resolved,
	p provider.Provider,
	body []byte,
	customHeaders map[string]string,
) (attemptOutcome, *provider.CompletionResult, int) {
	am := h.beginAttemptMetrics(ctx, target, false)
	outcome := routemetrics.OutcomeFailure
	defer func() { am.finish(outcome) }()

	result, statusCode, err := p.Embedding(
		ctx, target.APIKey, target.URL, target.ModelID, body, customHeaders,
	)
	outcome = attemptHealthOutcome(statusCode, err, err == nil, ctx)
	if err != nil {
		failure := classifyUpstreamError(ctx, statusCode, err)
		return attemptOutcome{failure: &failure, err: err}, nil, statusCode
	}
	if provider.IsRetryableStatus(statusCode) {
		failure := upstreamFailure{retryable: true, status: statusCode}
		return attemptOutcome{failure: &failure}, result, statusCode
	}
	return attemptOutcome{}, result, statusCode
}

// embeddingBodyForTarget 换目标模型时改写请求体里的 model 字段（嵌入请求没有输出预算可收敛）。
func embeddingBodyForTarget(reqBody map[string]any, target *model.Resolved) []byte {
	reqBody["model"] = target.ModelID
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil
	}
	return body
}
