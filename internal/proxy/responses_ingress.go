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

// 本文件实现 OpenAI Responses 协议的入站管线（POST /v1/responses）：
//   - 鉴权：Authorization: Bearer；错误恒为 OpenAI 风格 {"error":{...}}；
//   - 执行顺序（design §5.4.1，顺序不可颠倒）：
//       1. 读 Responses 原始 body；
//       2. 解析 model / stream / store / previous_response_id / conversation / background；
//       3. prepareResponsesState：站点开关取舍、两者互斥、取父行/会话并校验归属（失败 404）、
//          把父行 items 前置于本轮 input（background 仍 400，属 Task 9）；
//       4. prepareResponsesTokens：**在转 chat 之前**对 Responses 形态 body 压 max_output_tokens
//          （enforceMaxTokens 靠请求体形态判定协议，转成 chat 后再压就压不到了）；
//       5. resolveAndCheckQuota：模型解析（**每条路径恰好一次**），随后按命中模型的
//          compat_options 补默认值 / 模型级封顶并复压密钥上限，直通路径再修补历史；
//       6. 按 resolved.ModelType 三选一：
//            openai-responses → forwardResponsesPassthrough（格 7，用原始 Responses body，
//                               仅替换 model、强制 store:false、改写终态 id）；
//                               上限完全由第 4 步施加。
//            anthropic-messages 且 compat_options.responses_route=messages
//                             → forwardViaMessages（Responses ⇄ Messages 直译，见 responses_messages_forward.go）；
//            其余             → forwardViaChatConversion（格 8/9，先 responsesRequestToChat
//                               转 chat，再由 GetProvider 处理上游差异）；转出的 chat 形态
//                               再做一次**兜底压制**（正常流下幂等无操作，用于兜住转换器
//                               未映射 max_output_tokens 的情形，详见该函数内的注释）。
//   - 「解析」每条路径恰好一次（第 5 步），配额准入统一在 body 定型后调用 admitQuota；
//     两条路径都不调用 prepareForward。
//   - 收尾：logUsage + store 为 true 时落一行 response_states（流式在流结束后）。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"aigate/internal/agentcontext"
	"aigate/internal/callback"
	"aigate/internal/event"
	"aigate/internal/guardrail"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/requestlog"
	"aigate/internal/routemetrics"
)

const (
	// responsesSSEMaxFrameBytes 是直通 SSE 单帧缓冲上限：终态事件可能携带完整 output 与 usage。
	responsesSSEMaxFrameBytes = 8 * 1024 * 1024

	// responsesIDPrefix 是网关生成的响应 ID 前缀；随机部分为 32 位十六进制。
	responsesIDPrefix = "resp_"

	// responsesRoute 是 Responses 入口的护栏路由标识（设计 §5.3）。
	responsesRoute = "responses"
)

// Responses 入口专用错误文案（恒英文）。
const (
	msgResponsesInvalidInput    = "invalid input"
	msgResponsesInvalidTools    = "invalid tools"
	msgResponsesInvalidUpstream = "invalid upstream response"
	// msgResponsesInvalidBackground：background 必须是布尔值。
	msgResponsesInvalidBackground = "invalid background"
	// msgResponsesBackgroundRequiresStore：background:true 必须落库，显式 store:false 与它互斥。
	msgResponsesBackgroundRequiresStore = "background requires store to be true"
	// msgResponsesBackgroundDisabled：站点关闭存储时 background 不可用（结果无处存放）。
	msgResponsesBackgroundDisabled = "response storage is disabled on this gateway, background is unavailable"

	// msgResponsesNotFound 同时用于「行不存在」与「行不属于本用户」：
	// 两种情形的状态码与响应体必须逐字一致，否则可被用来枚举他人的响应 ID（§5.6 安全）。
	msgResponsesNotFound = "previous response not found"
	// msgResponsesStorageDisabled：站点关闭了响应存储（-allow-response-storage=false），
	// 而客户端显式要求 store:true——明确拒绝，而不是静默改写。
	msgResponsesStorageDisabled = "response storage is disabled on this gateway"
	// msgResponsesStatefulDisabled：站点关闭存储时，previous_response_id / conversation 一律不可用。
	msgResponsesStatefulDisabled = "response storage is disabled on this gateway, previous_response_id and conversation are unavailable"
	// msgResponsesContinuationConflict：两者互斥（OpenAI 语义）。
	msgResponsesContinuationConflict = "previous_response_id and conversation are mutually exclusive"
	// msgResponsesInvalidStore：store 必须是布尔值。
	msgResponsesInvalidStore = "invalid store"
)

// handleResponses 处理 POST /v1/responses。
func (h *Handler) handleResponses(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(withEndpoint(r.Context(), "/v1/responses"))
	start := time.Now()
	// 尾帧门：SSE 成功终态只由记账结果释放；非 SSE（含后台 queued 回包）直通无影响。
	w, r = withTerminalGate(w, r)

	// 1. 密钥鉴权（Bearer）。
	key := h.authKey(w, r)
	if key == nil {
		return
	}

	// 2. 读取并解析 Responses 原始 body（未知字段保留在 map 中）。
	respBody, err := h.readRequestBody(r)
	if err != nil {
		if errors.Is(err, httpx.ErrBodyTooLarge) {
			writeResponsesError(w, http.StatusRequestEntityTooLarge, msgBodyTooLarge)
			return
		}
		writeResponsesError(w, http.StatusBadRequest, msgReadRequestBody)
		return
	}
	var reqBody map[string]any
	if err := json.Unmarshal(respBody, &reqBody); err != nil || reqBody == nil {
		writeResponsesError(w, http.StatusBadRequest, msgInvalidJSON)
		return
	}
	requestedModel := extractRequestedModel(reqBody)
	isStream, _ := reqBody["stream"].(bool)

	// 轮次判定：在 Agent 提示词改写与 prepareResponsesState 合并服务端历史之前，基于刚解析的
	// 原始 Responses body；仅凭 previous_response_id / conversation 续接的请求由 computeTurnInfo
	// 归为单条。后续阶段不会覆盖结果。
	recordTurnInfo(r.Context(), r, key.ID, KindChat, reqBody)

	// Agent 上下文提示词改写：必须在历史合并（prepareResponsesState）之前，
	// 后缀只作用于本轮请求的 input 用户消息，不会命中和重复注入历史用户消息；
	// instructions 位于顶层，不受历史合并影响。改写仍早于 token 压制与转发。
	agent := agentFromContext(r.Context())
	h.agentContext.ApplyPrompt(agent, agentcontext.RouteResponses, reqBody)

	// 3. 有状态前置：站点开关取舍 → 两者互斥 → 取父行/会话并校验归属 → 历史前置于 input。
	//    必须早于第 4 步（见 responses_state.go 顶部注释）：拼接只动 input，不动
	//    max_output_tokens / messages，因此不会让第 4 步的协议形态判定失效。
	state, ok := h.prepareResponsesState(w, r, key, reqBody)
	if !ok {
		return
	}

	// Agent 上下文禁用裁剪：历史合并之后再裁剪，保证上一轮落库的历史里的禁用调用
	// 也会从本次请求副本中移除；空请求保护只看裁剪结果，早于 token 压制、护栏与转发。
	if h.agentContext.ApplyFilter(agent, agentcontext.RouteResponses, reqBody) &&
		agentcontext.EmptyRequest(agentcontext.RouteResponses, reqBody) {
		httpx.WriteError(w, http.StatusBadRequest, msgAgentContextEmptyRequest)
		return
	}

	// 4. 先对 Responses 形态的 body 施加密钥上限，压的是 max_output_tokens（§5.4.1 第 4 步）。
	prepareResponsesTokens(key, reqBody)

	// 5. 解析模型 + 配额（每条路径恰好一次），再按上游协议二选一。
	//    这里**不能**用 prepareForward：它会原地改写传入的 body。转换路径传入的是 Responses
	//    形态 body，一旦经过它，max_output_tokens 会被再压一次（并混入 chat 的 max_tokens），
	//    第 4 步是否真的执行就再也观测不到了——顺序契约重新变成盲区（review I-2）。
	//    因此解析走 resolveAndCheckQuota，两条路径各自施加自己的一处上限压制：
	//      · 直通：第 4 步已压 max_output_tokens，路径内只改 model 与 store；
	//      · 转换：第 4 步 → 转换器映射成 max_tokens → 转换路径内再幂等复压。
	resolved, ok := h.resolveAndCheckQuota(w, r, key, reqBody, KindChat, model.ModelTypeResponses)
	if !ok {
		return
	}
	// 回显口径：响应体、response_states.request_model 与 lifecycle 的 GET 回显一律用下游名
	// （ai_model.name），而不是客户端的原始拼写——归一化后大小写/分隔符可能不同，
	// 回显它会让「请求什么就回什么」在客户端看来是另一个模型。此处覆盖一次，后续所有
	// 落库与回显路径（含 background）都取这个值。
	if resolved.ServiceModelName != "" {
		requestedModel = resolved.ServiceModelName
	}
	// 协议守卫：Responses 入口不接受决策/嵌入/生图/重排模型（否则会被当成 chat 转换路径发给上游）。
	if provider.ProtocolFamily(resolved.ModelType) != provider.FamilyChat {
		h.writeIngressError(w, r, http.StatusBadRequest, fmt.Sprintf(msgDecisionOnChatRoute, resolved.ModelType))
		return
	}
	// 模型级兼容选项（compat_options）：补默认值 / 模型级封顶后再按密钥上限复压（取更严）。
	// 必须在模型解析之后：兼容选项随命中的模型而定。
	if !resolved.Compat.IsZero() {
		applyResponsesCompatDefaults(reqBody, resolved.Compat)
		prepareResponsesTokens(key, reqBody)
	}
	// 直通历史清洗不依赖兼容选项：null 字段、网关自有思考封装对任何直通上游都要处理，
	// 与 fallback 换模型时 prepareBodyForTarget 的行为保持一致。
	if resolved.ModelType == model.ModelTypeResponses {
		cleanPassthroughHistory(reqBody, resolved.Compat)
	}
	// 模型声明的输出/上下文上限是转发约束，不只是展示字段：客户端按「能力表」自报的
	// max_output_tokens 常常大于上游真实上限（管理端把最大输出配成 1024000 时尤其如此），
	// 原样下发会被上游 400。这里按模型声明再收敛一次，只收紧、不放大。
	capResponsesOutputBudgetByModel(reqBody, resolved)

	// 配额准入（预占）：排在输出预算收敛之后、密钥限流准入与护栏 pre_call 之前。
	qst, ok := h.admitQuota(w, r, key, resolved, reqBody, KindChat)
	if !ok {
		return
	}
	r = r.WithContext(withQuotaState(r.Context(), qst))
	defer qst.refundUnsettled()

	// 密钥限流准入（设计 §5.4a）：排在输出预算收敛之后、护栏 pre_call 与 background 分支
	// 之前，background 请求同样必经；超限已写出 429，直接返回。
	st, ok := h.admitKeyRateLimit(w, r, key, resolved, reqBody, KindChat)
	if !ok {
		return
	}
	r = r.WithContext(withRateLimitState(r.Context(), st))
	defer st.refundUnsettled()

	// 护栏 pre_call（设计 §5.3）：必须在 background 分支**之前**，且排在
	//    prepareResponsesState 之后（扫描的 input 已含拼好的历史）。mask 只原地改写 reqBody，
	//    三条转发路径各自从 reqBody 派生 body，入口胶水不再调任何转换器（否则双重转换）。
	pre, preProducedTokens, ok := h.runResponsesPreCall(w, r, key, resolved, reqBody, isStream)
	if !ok {
		return
	}

	// 7. background:true：落 queued 行 → 立即返回 → goroutine 后台执行（design §5.6）。
	//    必须排在 §5.4.1 第 4/5 步**之后**：模型解析与配额拒绝属于「请求未被受理」，
	//    先建行会让被拒请求在表里留下永远 queued 的孤儿行。
	//    实际分派见下方 forwardResponsesWithFallback 的 background 分支。
	// 6. 按上游协议分派；首字节写出之前遇到上游不可用时，按 L3 fallback 换下一个候选模型。
	if state.background {
		// background 没有客户端字节要保护：结果落在库里由客户端轮询，
		// 换模型的窗口比同步路径宽得多，但为控制改动面这里仍走单次尝试（只享受 L1 重试）。
		// 上游满时直接 429：不建行、不启后台任务（设计 §5.4d）。
		if !h.reserveBackgroundUpstream(w, r, resolved) {
			return
		}
		h.startResponsesBackground(w, r, key, resolved, state, reqBody, requestedModel)
		return
	}
	// 6. 按上游协议分派；sink 挂在整个降级/重试循环之外，循环返回后由 Commit
	//    统一跑响应侧 post_call（设计 §5.3、§响应侧接入点）。引擎为 nil 时 writer
	//    原样透传，行为与接入前逐字一致。
	if h.guardrails == nil {
		h.forwardResponsesWithFallback(w, r, key, resolved, reqBody, requestedModel, isStream, start, state, KindChat, model.ModelTypeResponses)
		return
	}
	sink := newGuardrailSink(w, h.guardrails, pre)
	sink.ctx = r.Context()
	sink.writeError = writeResponsesGuardrailError
	sink.SetDetokenizer(h.guardrails.DetokenizerFor(r.Context(), pre, preProducedTokens))
	h.forwardResponsesWithFallback(sink, r, key, resolved, reqBody, requestedModel, isStream, start, state, KindChat, model.ModelTypeResponses)
	if err := sink.Commit(newResponsesResponseSurface); err != nil && errors.Is(err, errQuotaUnavailable) {
		if isStream {
			slog.Warn("deferred usage accounting failed on stream", "error", err)
		} else {
			h.writeUsageRecordError(w, r, err)
		}
	}
}

// runResponsesPreCall 在 Responses 原生 body 上执行 pre_call 护栏。
//
// 返回 false 表示已写出响应、调用方必须 return。引擎为 nil 时全部跳过（连
// metadata.guardrails 都不读不剥离），未启用护栏的部署行为完全不变。
//
// 与 chat 入口的差别只有两处：Surface 用 NewResponsesRequestSurface；mask 命中后
// 只调 ApplyDecision 原地改写 reqBody，不重新生成转发字节——直通/转换/messages 三条
// 路径都在各自函数内部从 reqBody 派生 body，再调一次转换器就是双重转换。
//
// 返回响应侧要复用的 Meta（供入口层构造 sink）；引擎为 nil 时返回零值 Meta。
func (h *Handler) runResponsesPreCall(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	resolved *model.Resolved,
	reqBody map[string]any,
	isStream bool,
) (guardrail.Meta, int, bool) {
	if h.guardrails == nil {
		return guardrail.Meta{}, 0, true
	}
	// 1. 读取 metadata 点名的护栏（只点名启用，无关闭键）与会话标识，读后剥离控制键。
	named := namedGuardrailsFromBody(reqBody)
	sessionID := sessionIDFrom(r, reqBody)
	guardrail.StripGuardrailMetadata(reqBody)
	guardrail.StripSessionIDMetadata(reqBody)

	meta := guardrail.Meta{
		RequestID:        guardrailRequestID(w),
		Route:            responsesRoute,
		Event:            guardrail.EventPreCall,
		InputType:        "request",
		Stream:           isStream,
		APIKeyID:         key.ID,
		UserID:           key.UserID,
		GroupID:          key.GroupID,
		Model:            resolved.ModelID,
		ServiceModelName: resolved.ServiceModelName,
		ServiceModelID:   resolved.ServiceModelID,
		Guardrails:       named,
		SessionID:        sessionID,
	}
	surface := guardrail.NewResponsesRequestSurface(reqBody)
	// logging_only 的请求副本在 pre_call 之后投递（§5.5）：defer 覆盖 block/error
	// 等全部提前返回；副本只含字符串，不持有 Surface 或 body 的 map 引用。
	defer submitGuardrailRequestLogCopy(h.guardrails, meta, reqBody)
	// 流式结论要到流结束才产生，首字节前只写 X-AIGate-Guardrails（§5.6）。
	writeOutcome := !isStream
	dec, err := h.guardrails.Before(r.Context(), surface, meta)
	if err != nil {
		status, typ, message := guardrailErrorResponse(err)
		slog.Warn("guardrail pre_call failed",
			"error", err, "request_id", meta.RequestID, "route", meta.Route, "status", status)
		emitGuardrailEngineError(meta, err)
		if writeOutcome {
			setGuardrailOutcomeHeader(w.Header(), guardrail.ActionError)
		}
		writeResponsesGuardrailError(w, status, guardrailErrorDetail{
			Type: typ, Message: message, Stage: string(guardrail.EventPreCall),
		})
		// 被 pre_call 拦截的请求不记主请求用量（§5.7）：未产生上游调用。
		return guardrail.Meta{}, 0, false
	}

	setGuardrailNamesHeader(w.Header(), dec)
	emitGuardrailDecisionEvents(meta, dec)
	if writeOutcome && dec != nil {
		setGuardrailOutcomeHeader(w.Header(), dec.Action)
	}

	if dec != nil && dec.Action == guardrail.ActionBlock {
		writeResponsesGuardrailError(w, http.StatusBadRequest, guardrailErrorDetail{
			Type:          guardrailViolationType,
			Message:       guardrailBlockedMessage(dec),
			GuardrailName: firstGuardrailName(dec),
			GuardrailKind: firstGuardrailKind(dec),
			Stage:         string(guardrail.EventPreCall),
			Categories:    decisionCategories(dec),
		})
		return guardrail.Meta{}, 0, false
	}

	// fail_closed 的护栏运行期失败被引擎聚合成 ActionError（不是 error 返回）。
	// 必须按 §5.6 回 503 guardrail_unavailable，绝不能落到末尾按 allow 放行。
	if dec != nil && dec.Action == guardrail.ActionError {
		slog.Warn("guardrail pre_call unavailable, failing closed",
			"request_id", meta.RequestID, "route", meta.Route,
			"guardrail", firstGuardrailName(dec))
		emitGuardrailEvent(event.TypeGuardrailError, guardrailEventFields{
			requestID:     meta.RequestID,
			guardrailName: firstGuardrailName(dec),
			kind:          firstGuardrailKind(dec),
			stage:         string(guardrail.EventPreCall),
			model:         meta.Model,
			errorType:     errorTypeEvaluateFailed,
		})
		writeResponsesGuardrailError(w, http.StatusServiceUnavailable, guardrailErrorDetail{
			Type:          guardrailUnavailableType,
			Message:       msgGuardrailUnavailable,
			GuardrailName: firstGuardrailName(dec),
			GuardrailKind: firstGuardrailKind(dec),
			Stage:         string(guardrail.EventPreCall),
		})
		return guardrail.Meta{}, 0, false
	}

	if dec != nil && dec.Action == guardrail.ActionMask {
		if err := guardrail.ApplyDecision(surface, dec); err != nil {
			slog.Error("guardrail pre_call rewrite rejected",
				"error", err, "request_id", meta.RequestID)
			emitGuardrailEvent(event.TypeGuardrailError, guardrailEventFields{
				requestID: meta.RequestID, stage: string(guardrail.EventPreCall),
				model: meta.Model, errorType: errorTypeRewriteFailed,
			})
			if writeOutcome {
				setGuardrailOutcomeHeader(w.Header(), guardrail.ActionError)
			}
			writeResponsesGuardrailError(w, http.StatusInternalServerError, guardrailErrorDetail{
				Type: "error", Message: msgGuardrailRewriteError, Stage: string(guardrail.EventPreCall),
			})
			return guardrail.Meta{}, 0, false
		}
		// 没有 body 重建：mask 已经原地改写 reqBody，转发路径各自从它派生字节。
	}
	return meta, decisionProducedTokens(dec), true
}

// forwardResponsesWithFallback 在 Responses 入口按 L1 重试 → L3 fallback 的顺序尝试候选模型。
//
// 三条路线（直通 / messages / chat 转换）的差别只在「怎么把请求送到上游」，
// 「能不能换模型」的判据完全一致：尚未向客户端写出任何字节，且失败属于可用性问题。
// 已写出字节后一律不换——流式换模型会产生第二个 response.created，客户端状态机随即坏掉。
func (h *Handler) forwardResponsesWithFallback(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	primary *model.Resolved,
	reqBody map[string]any,
	requestedModel string,
	isStream bool,
	start time.Time,
	state *responsesStatefulInput,
	kind IngressKind,
	desiredProtocol string,
) {
	ctx := r.Context()
	chain, ferr := h.fallbackChainFor(ctx, key, primary, reqBody, kind, desiredProtocol)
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
	quotaTarget := attemptQuotaTarget{primary: primary, estimate: reserveTokenEstimateFor(kind, reqBody)}

	for attempt := 0; ; attempt++ {
		// 候选选择处同时占用上游桶；被限流跳过的候选也已标记进 tried（预检与失败语义一致）。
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
			// 一次尝试都没发出、且至少跳过过一个满的上游桶：回 429 而非既有 502。
			if !sel.attempted && sel.rateLimited {
				h.writeRateLimitExceeded(w, r, msgUpstreamRateLimit, sel.effectiveRetryAfter())
				return
			}
			writeResponsesError(w, http.StatusBadGateway, msgUpstreamConnect)
			return
		}
		sel.attempted = true
		// 每次上游尝试开始时计数：失败尝试通常不经过记账点，只能在这里计入。
		callback.ObserveAttempt(ctx)
		// 记录本次尝试的目标模型，供请求日志落库（后写覆盖先写）。
		requestlog.RecordProviderModel(ctx, target.ProviderModelID)
		// 响应头必须在首字节之前写：流式路线开始写 SSE 之后就没有机会再改了。
		setFallbackHeader(w, primary, target)
		// 以「链上确实还有下一个可尝试的候选」为准（而非本模型的 fallback 开关）：
		// 单候选或后续候选都不可用时，失败必须当场回写，不能交给循环静默返回。
		canFallback := h.nextFallbackWritable(chain, tried)

		if isFallbackTarget(primary, target) {
			// 换模型必须按新目标重新施加它自己的兼容选项与输出预算：
			// 沿用上一个模型的收敛结果，会让新上游直接 400（正是要避免的「切过去立刻失败」）。
			// 主模型被熔断跳过时第一次尝试就是兜底模型，所以判据是「是不是主模型」而不是循环次数。
			h.prepareBodyForTarget(key, target, reqBody)
		}

		attemptCtx := provider.WithRetryBudget(ctx, target.Compat.MaxRetries)
		if fallbackEnabled(target) || breakerEnabled(target) {
			attemptCtx = provider.WithDeferredUpstreamError(attemptCtx)
		}

		var outcome attemptOutcome
		switch {
		case target.ModelType == model.ModelTypeResponses:
			outcome = h.forwardResponsesPassthrough(w, r, key, target, reqBody, requestedModel,
				isStream, start, state, attemptCtx, canFallback)
		case usesMessagesRoute(target):
			outcome = h.forwardViaMessages(w, r, key, target, reqBody, requestedModel,
				isStream, start, state, attemptCtx, canFallback)
		default:
			outcome = h.forwardViaChatConversion(w, r, key, target, reqBody, requestedModel,
				isStream, start, state, attemptCtx, canFallback)
		}

		h.observeAttempt(target, outcome)
		if outcome.shouldFallback() && canFallback {
			slog.Warn("responses upstream unavailable, falling back",
				"model", target.ModelID, "status", outcome.failure.status,
				"error", outcome.failure.err, "attempt", attempt)
			if st != nil {
				st.refundUpstream()
			}
			continue
		}
		if outcome.err != nil && !outcome.committed {
			// 链已用尽且尚未写出任何字节：回写 502。细节只进日志，不回显内网地址/拓扑。
			abortGuardrailSink(w, outcome.err)
			if statusErr := deferredClientStatusError(outcome.err); statusErr != nil {
				// 非重试 4xx：保留上游状态码与错误体，并像未启用 fallback 的路径一样记账。
				h.logUsageDeferred(ctx, w, key, target, nil, statusErr.StatusCode, start)
				writeUpstreamStatusError(w, statusErr)
			} else {
				writeResponsesError(w, http.StatusBadGateway, msgUpstreamConnect)
			}
		} else if outcome.failure != nil && !outcome.committed {
			// 防御路径：各尝试函数只在 retryable 且 canFallback 时返回未 committed 的
			// failure（此时已在上面的 shouldFallback 分支 continue），其余失败都带 err
			// 或已自行回写，所以本分支在现有实现下不可达。保留它兜底：将来若新增的
			// 尝试函数漏写回错误，也要拒绝空 200，而不是把失败伪装成成功。
			abortGuardrailSink(w, outcome.failure.err)
			status := outcome.failure.status
			if status == 0 {
				status = http.StatusBadGateway
			}
			writeResponsesError(w, status, upstreamStatusMessageForFallback(outcome.failure.status))
		}
		// 上游流中途失败（已写出字节）：缓冲由 sink 丢弃，内层照常按 committed 收尾。
		if outcome.err != nil && outcome.committed {
			abortGuardrailSink(w, outcome.err)
		}
		return
	}
}

// prepareBodyForTarget 按目标模型重新施加兼容选项与输出预算（fallback 换模型时调用）。
//
// 顺序与 handleResponses 的第 4/5 步保持一致：兼容选项默认值 → 密钥上限 → 模型级收敛。
// 三步都「只收紧、不放大」，因此对同一个 body 重复执行是幂等的。
func (h *Handler) prepareBodyForTarget(key *model.APIKey, target *model.Resolved, reqBody map[string]any) {
	// 本函数只服务 /v1/responses 的 fallback，协议固定为 Responses：不能按字段猜协议，
	// 否则缺少预算字段的合法请求会在换模型后被注入 chat 专用的 max_tokens。
	normalizeResponsesOutputFields(reqBody)
	if !target.Compat.IsZero() {
		applyResponsesCompatDefaults(reqBody, target.Compat)
	}
	prepareResponsesTokens(key, reqBody)
	if target.ModelType == model.ModelTypeResponses {
		cleanPassthroughHistory(reqBody, target.Compat)
	}
	capResponsesOutputBudgetByModel(reqBody, target)
}

// usesMessagesRoute 报告该模型是否走 Responses ⇄ Messages 直译路线（而不是 chat 转换）。
func usesMessagesRoute(resolved *model.Resolved) bool {
	return resolved.ModelType == model.ModelTypeAnthropic && resolved.Compat.MessagesRoute()
}

// startResponsesBackground 处理 background:true：建 queued 行、立即回包、启动后台 goroutine。
//
// 回包与 GET 读的是**同一行**的 response_body（buildQueuedResponseBody），因此客户端不需要
// 把 POST 的回包与后续 GET 拼在一起看——两者在后台写回之前逐字相同。
func (h *Handler) startResponsesBackground(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	resolved *model.Resolved,
	state *responsesStatefulInput,
	reqBody map[string]any,
	requestedModel string,
) {
	respID := newResponsesID()
	if respID == "" {
		writeResponsesError(w, http.StatusInternalServerError, msgInternalError)
		return
	}
	if requestedModel == "" {
		requestedModel = resolved.ModelID
	}
	// 每请求的归一化上下文（background 强制 store=true），queued 回包与后台终态共用。
	meta := newResponsesMeta(reqBody, respID, requestedModel, true)
	ti := turnInfoFromContext(r.Context())
	bg := &responsesBackgroundRequest{
		key:            key,
		resolved:       resolved,
		state:          state,
		respID:         respID,
		requestedModel: requestedModel,
		meta:           meta,
		reqBody:        reqBody,
		passthrough:    resolved.ModelType == model.ModelTypeResponses,
		customHeaders:  upstreamHeaders(r, resolved),
		rateLimit:      rateLimitStateFromContext(r.Context()),
		quotaState:     quotaStateFromContext(r.Context()),
		endpoint:       endpointFromContext(r.Context()),
		agent:          agentFromContext(r.Context()),
		rawUserAgent:   rawUserAgentFromContext(r.Context()),
		turnKey:        ti.Key,
		turnSource:     ti.Source,
		turnID:         ti.TurnID,
		requestID:      requestlog.RequestIDFromContext(r.Context()),
	}
	if err := h.startResponseBackground(bg); err != nil {
		slog.Error("create background response state failed", "error", err, "model", resolved.ModelID)
		writeResponsesError(w, http.StatusInternalServerError, msgInternalError)
		return
	}
	// 后台任务使用脱离请求链的 ctx，请求日志行在 handler 返回时提交，
	// 因此在同步阶段记录选定目标（未启用请求日志时为空操作）。
	requestlog.RecordProviderModel(r.Context(), resolved.ProviderModelID)
	// 建行 + 启动 goroutine 成功后结算所有权交给后台任务：入口的兜底 defer 不再退回租约。
	if bg.rateLimit != nil {
		bg.rateLimit.transfer()
	}
	if bg.quotaState != nil {
		bg.quotaState.transfer()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(marshalJSONOrEmpty(buildQueuedResponseBody(meta)))
}

// prepareResponsesTokens 对 Responses 形态的 body 施加密钥 max_output_tokens 上限。
//
// 顺序契约（design §5.4.1）：必须在 responsesRequestToChat 之前调用——转换后 body 带
// messages，isResponsesShaped 为假，enforceMaxTokens 不再压制 max_output_tokens。
//
// 口径说明（有意为之，非疏漏）：Responses 形态下，max_output_tokens 为 null / 字符串 / 布尔
// 等**非数值**时会被改写为密钥上限；而 chat 形态下这类值反而会被**原样透传**（chat 的上限
// 一律经 max_tokens 施加）。两者不一致是 §5.4.1 裁决的结果：Responses 上游的
// max_output_tokens 是唯一的输出预算字段，留一个非数值给上游等于放弃上限保护；
// chat 的 max_output_tokens 则是非标准字段，改写它会破坏对严格上游的兼容性。
func prepareResponsesTokens(key *model.APIKey, reqBody map[string]any) {
	// 只服务 /v1/responses 入口；保留 chat 形态早返回，避免已转换的 chat body 被
	// Responses 专用归一化误改。协议入口本身足以排除误判，而 max_output_tokens 的
	// 归一化即使密钥没有上限也必须执行，才能清理严格上游拒绝的 chat 字段。
	if _, isChat := reqBody["messages"]; isChat {
		return
	}
	normalizeResponsesOutputFields(reqBody)
	if key == nil || key.MaxTokens <= 0 {
		return
	}
	enforceResponsesMaxTokens(reqBody, key.MaxTokens)
}

// normalizeResponsesOutputFields 在 Responses 协议边界清理 chat 专有字段并迁移别名。
//
// 严格实现（如 HaiHub）会拒绝 Responses 顶层的 max_tokens / max_completion_tokens。
// 有些 SDK 或代理仍会发送这些别名，因此按明确优先级迁移到 max_output_tokens：
// 已有合法数值的 max_output_tokens 优先，其次 max_completion_tokens，最后 max_tokens。
//
// 迁移不到时删除 max_output_tokens：null / 字符串 / 非正数既不能构成上限，也会被严格
// 上游当成格式错误拒绝。删除后由上游使用自己的默认值；密钥策略层若配置了上限，会在
// 下一步补上合法值。
func normalizeResponsesOutputFields(reqBody map[string]any) {
	if reqBody == nil {
		return
	}
	if v, ok := reqBody["max_output_tokens"].(float64); !ok || v <= 0 {
		if v, ok := reqBody["max_completion_tokens"].(float64); ok && v > 0 {
			reqBody["max_output_tokens"] = v
		} else if v, ok := reqBody["max_tokens"].(float64); ok && v > 0 {
			reqBody["max_output_tokens"] = v
		} else {
			delete(reqBody, "max_output_tokens")
		}
	}
	delete(reqBody, "max_tokens")
	delete(reqBody, "max_completion_tokens")
}

// forwardViaChatConversion 把 Responses 请求转成 chat 请求交给 provider 管线，
// 再把 chat 响应（或 chat SSE）翻译回 Responses 形状。
func (h *Handler) forwardViaChatConversion(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	resolved *model.Resolved,
	reqBody map[string]any,
	requestedModel string,
	isStream bool,
	start time.Time,
	state *responsesStatefulInput,
	ctx context.Context,
	canFallback bool,
) attemptOutcome {
	respID := newResponsesID()
	if respID == "" {
		writeResponsesError(w, http.StatusInternalServerError, msgInternalError)
		return attemptOutcome{committed: true}
	}
	// 每请求的归一化上下文：身份字段取自网关，回显字段取自客户端原始请求体。
	meta := newResponsesMeta(reqBody, respID, requestedModel, state.store)
	chatBody, tools, err := marshalResponsesChatBody(reqBody)
	if err != nil {
		writeResponsesError(w, http.StatusBadRequest, responsesConversionMessage(err))
		return attemptOutcome{committed: true}
	}
	// 兜底压制（**不要当成冗余删掉**）：
	//   · 正常流下幂等无操作——第 4 步已把 max_output_tokens 收敛为上限，转换器再把它
	//     映射成 max_tokens，这里压的值与已有值相同；
	//   · 真实价值在于兜住「转换器漏映射 max_output_tokens」的情形。实测成对变异：
	//     仅让转换器漏映射（本压制仍在）→ 上游 max_tokens 仍为上限（被这里补上）；
	//     转换器漏映射 **且** 删掉本压制 → 上游 chat body 里 max_tokens 直接缺失，
	//     请求等于没有输出预算上限（TestResponsesIngress_ChatUpstreamCapOnlyOnce 变红）；
	//   · 同时覆盖 max_completion_tokens 等 chat 侧字段。
	enforceMaxTokens(chatBody, key.MaxTokens)
	chatBody["model"] = resolved.ModelID
	body, err := json.Marshal(chatBody)
	if err != nil {
		writeResponsesError(w, http.StatusInternalServerError, msgInvalidJSON)
		return attemptOutcome{committed: true}
	}

	p := provider.GetProvider(resolved.ModelType)
	customHeaders := upstreamHeaders(r, resolved)

	if isStream {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeResponsesError(w, http.StatusInternalServerError, msgStreamNotSupported)
			return attemptOutcome{committed: true}
		}
		tw := &responsesTranslationWriter{
			responsesStreamTranslator: newResponsesStreamTranslatorWithTools(w, flusher, meta, tools),
			w:                         w,
		}
		am := h.beginAttemptMetrics(ctx, resolved, true)
		outcome := routemetrics.OutcomeFailure
		defer func() { am.finish(outcome) }()
		result, statusCode, err := p.ChatCompletionStream(
			ctx,
			resolved.APIKey,
			resolved.URL,
			resolved.ModelID,
			body,
			observeFirstWrite(tw, am),
			flusher,
			customHeaders,
		)
		outcome = attemptHealthOutcome(statusCode, err, err == nil, ctx)
		if err != nil && tw.UpstreamCompleted() {
			// 上游已给出终态（[DONE] 驱动的 response.completed 已写给客户端）之后才读出错：
			// 典型是客户端收到终态后立即断开导致 context canceled。这一轮是完整成功的，
			// 按 200 记账并落库，不能记成 502、更不能丢掉 usage。
			// 路由健康同理：终态已完整送达，后续读错误属于收尾阶段，不改写成本轮失败
			// （否则正常模型会被打进失败冷却）；首次写出已发生，Success 会记录 TTFT。
			outcome = routemetrics.OutcomeSuccess
			slog.Debug("upstream stream ended after terminal event", "error", err, "model", resolved.ModelID)
			// 状态行落库延后到记账成功、放行终态之前：记账失败不得留下 completed 行。
			registerAccountingSuccess(ctx, func() {
				h.persistResponsesStream(r, key, state, respID, requestedModel, reqBody,
					tw.responsesStreamTranslator)
			})
			h.logUsageDeferred(ctx, w, key, resolved, streamResultUsage(result), http.StatusOK, start)
			return attemptOutcome{committed: true}
		}
		if err != nil {
			// 错误细节只进日志，不回显给调用方（避免泄漏内网地址/拓扑）。
			slog.Error("upstream stream error", "error", err, "model", resolved.ModelID)
			// 契约：先判 Wrote() 再 Finish()（顺序颠倒会让已落盘的 body 吃到 502）。
			if !tw.Wrote() && !tw.BaseWrote() {
				// 尚未向客户端写出任何字节：这是唯一还能换模型的情形。
				// 此时没有计费依据（上游没产出任何内容），不记账。
				failure := classifyUpstreamError(ctx, statusCode, err)
				return attemptOutcome{failure: &failure, err: err}
			}
			// 两条错误分支都要记账：上游已经收下请求、通常也已产出 token，
			// 「出错」不等于「没成本」（与取消/后台失败同一口径），漏记会让同步与后台
			// 两条路径的配额/计费口径不一致。记账放在写出错误响应之前，与下面
			// 「上游状态码异常」分支的形态一致。
			h.logUsageDeferred(ctx, w, key, resolved, streamResultUsage(result), http.StatusBadGateway, start)
			// 读取出错（连接重置、单行超限、超时等）且已写出部分事件：内容可能不完整，
			// 必须以 response.failed 收尾，否则客户端只拿到半截事件、永远等不到终态。
			// 注意这条路径**不**调用 Finish()：干净 EOF 才走 Finish（正常完成）。
			// 上游中途失败：先丢弃 sink 已缓冲的半截 SSE，再让翻译器补收尾事件
			// （两者都是内层既有语义，不改动 committed 判据）。
			abortGuardrailSink(w, err)
			// 中断原因用固定英文文案：原始 err 可能含上游地址等内部细节，只保留上面的服务端日志。
			tw.Abort(msgUpstreamStreamReadError)
			return attemptOutcome{committed: true}
		}
		// 回退 502 的依据是「上游状态码异常」，不是 Wrote() 为假：
		// 2xx 但零增量时 Finish() 仍会写出 created/in_progress/completed。
		if statusCode >= http.StatusBadRequest && !tw.Wrote() {
			failure := upstreamFailure{retryable: provider.IsRetryableStatus(statusCode), status: statusCode}
			if !tw.BaseWrote() && failure.retryable && canFallback {
				// 尚未写出任何字节且属于可用性问题：交给调用方决定是否换模型。
				return attemptOutcome{failure: &failure}
			}
			h.logUsageDeferred(ctx, w, key, resolved, streamResultUsage(result), statusCode, start)
			// 上游已经写出了状态码与错误体（provider 会把 4xx 的 body 原样透传到 w），只是翻译器
			// 尚未产出任何 Responses 事件。此时若再用本地拼的 "upstream returned status N" 覆盖，
			// 调用方就永远看不到真实原因（配额耗尽 / max_tokens 超限 / 参数非法）。
			// 已经落盘过 body 直接返回；上游没给 body 时才兜底合成一个 JSON 错误体。
			if !tw.BaseWrote() {
				writeResponsesError(w, statusCode, upstreamStatusMessage(statusCode))
			}
			return attemptOutcome{committed: true, failure: &failure}
		}
		tw.Finish()
		registerAccountingSuccess(ctx, func() {
			h.persistResponsesStream(r, key, state, respID, requestedModel, reqBody,
				tw.responsesStreamTranslator)
		})
		h.logUsageDeferred(ctx, w, key, resolved, streamResultUsage(result), statusCode, start)
		return attemptOutcome{committed: true}
	}

	am := h.beginAttemptMetrics(ctx, resolved, false)
	outcome := routemetrics.OutcomeFailure
	defer func() { am.finish(outcome) }()
	result, statusCode, err := p.ChatCompletion(
		ctx,
		resolved.APIKey,
		resolved.URL,
		resolved.ModelID,
		body,
		customHeaders,
	)
	outcome = attemptHealthOutcome(statusCode, err, err == nil, ctx)
	if err != nil {
		slog.Error("upstream request error", "error", err, "model", resolved.ModelID)
		failure := classifyUpstreamError(ctx, statusCode, err)
		return attemptOutcome{failure: &failure, err: err}
	}
	if statusCode != http.StatusOK {
		failure := upstreamFailure{retryable: provider.IsRetryableStatus(statusCode), status: statusCode}
		if failure.retryable && canFallback {
			// 非流式没有「首字节」约束：任何可用性错误都还能换模型。
			return attemptOutcome{failure: &failure}
		}
		// 与流式路径、直通路径一致：原样回写上游状态码与响应体。
		// 丢弃上游 body（换成本地拼的 "upstream returned status N"）会让调用方看不到
		// 真正原因（如 context_length_exceeded），也造成流式/非流式行为不一致。
		//
		// 上游没给 body 时才兜底：仍然回 OpenAI 风格错误体（本响应恒定标 application/json，
		// 回纯文本会让客户端按 JSON 解析失败、错误信息随之丢失）。
		upstreamBody := []byte(upstreamStatusMessage(statusCode))
		if result != nil && len(result.Body) > 0 {
			upstreamBody = result.Body
		} else if encoded, encodeErr := json.Marshal(responsesUpstreamErrorBody(statusCode)); encodeErr == nil {
			upstreamBody = encoded
		}
		if !h.respondAfterUsage(ctx, w, r, key, resolved, completionResultUsage(result), statusCode, start, func() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statusCode)
			_, _ = w.Write(upstreamBody)
		}) {
			return attemptOutcome{committed: true, failure: &failure}
		}
		return attemptOutcome{committed: true, failure: &failure}
	}
	out, err := chatResponseToResponsesWithTools(result.Body, meta, tools)
	if err != nil {
		if !h.respondAfterUsage(ctx, w, r, key, resolved, completionResultUsage(result), http.StatusBadGateway, start, func() {
			slog.Error("chat to responses conversion failed", "error", err, "model", resolved.ModelID)
			writeResponsesError(w, http.StatusBadGateway, msgResponsesInvalidUpstream)
		}) {
			return attemptOutcome{committed: true}
		}
		return attemptOutcome{committed: true}
	}
	// 非流式：先同步记账成功再写响应状态与响应体（护栏 sink 保持先写缓冲再延迟记账）。
	// 状态行落库放在记账成功回调中：记账失败不落库，成功时先落库再放行响应。
	if state.store {
		var resp map[string]any
		if json.Unmarshal(out, &resp) == nil {
			items := buildResponsesItemsSnapshot(reqBody, responsesOutputItems(resp))
			body := out
			registerAccountingSuccess(ctx, func() {
				h.persistResponsesState(r.Context(), key, respID, state, requestedModel, items, body)
			})
		}
	}
	if !h.respondAfterUsage(ctx, w, r, key, resolved, completionResultUsage(result), http.StatusOK, start, func() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
	}) {
		return attemptOutcome{committed: true}
	}
	return attemptOutcome{committed: true}
}

// persistResponsesStream 是转换路径流式收尾时的落库：累积 items 取自翻译器已合成的
// 终态 output（message + 各 function_call），响应体取自翻译器写出的终态事件。
//
// 【为什么上游中断时**故意不落库**——这不是遗漏，请不要「修」回去】
//
// 上游流中途断开时，Finish() 会补发一个 response.completed 给客户端；但那一刻上游并没有
// 给出结果，这个终态是网关凭空合成的。本函数据此**不落库**，于是出现一个有意的不对称：
//
//	客户端收到了终止信号（合成的 completed），该轮却不会成为下一轮的父行。
//
// 三条理由：
//  1. 「落库内容 = 客户端所见」这条不变式的方向是**单向**的：它禁止落「客户端没见到的内容」，
//     并不要求「客户端见了什么就必须落什么」。合成的 completed 恰恰是客户端见到、但上游
//     从未产出的内容——把它落库，等于让网关自己伪造一轮对话的作者。
//  2. 半截对话一旦落库就会成为 previous_response_id / conversation 的父行：下一轮会拿它
//     的 items 拼历史，于是**续接重放一份客户端从未真正收到的结果**（被中断的那半轮）。
//     这正是 fix 轮 I-2 要堵的洞，而不是要绕开的边界情况。
//  3. 强改回「落库合成终态」会同时打破 I-1 的不变式（落库内容必须等于客户端所见的上游结果）
//     并让中断轮在会话里看起来与正常轮完全一样，运维再也分不出哪些轮次其实失败了。
//
// 对照实验：TestResponseState_StreamingInterruptedDoesNotPersist（上游只发部分 chunk 即断开
// → 落库 0 行，同时断言客户端**仍**收到 response.completed，证明这不是「没有终态事件」）。
func (h *Handler) persistResponsesStream(
	r *http.Request,
	key *model.APIKey,
	state *responsesStatefulInput,
	respID, requestedModel string,
	reqBody map[string]any,
	t *responsesStreamTranslator,
) {
	if !state.store {
		return
	}
	// take：终态快照消费即清。为空即「上游未自行收尾」（流被中断，收尾是 Finish 合成的）
	// → **不落库**，理由见上方函数注释「为什么上游中断时故意不落库」。
	//
	// 这条早返回是**兜底，不是主闸门**：真正挡住合成收尾的是翻译器的 finishSynthesized
	// （见 responses_convert.go 的 Finish）。删掉本早返回，黑盒仍全绿——所以**不要**据此
	// 认为 finishSynthesized 是冗余的而把它删掉，那才是唯一的防线。
	terminal := t.TakeTerminal()
	if len(terminal) == 0 {
		return
	}
	items := buildResponsesItemsSnapshot(reqBody, t.finalOutput())
	h.persistResponsesStreamState(r.Context(), key, respID, state, requestedModel, items, terminal)
}

// responsesUpstreamErrorBody 在无法采用上游原始错误体时兜底合成 Responses 错误信封：
// type=upstream_error，param/code 为 null（不输出数字 code）。
func responsesUpstreamErrorBody(statusCode int) map[string]any {
	return responsesErrorBody("upstream_error", upstreamStatusMessage(statusCode), nil, nil, nil)
}

// marshalResponsesChatBody 把（已压制的）Responses 请求体转成 chat 请求体。
// 转换器返回的英文错误原样作为 400 文案（invalid input / invalid tools / missing model）。
// 同时返回工具映射，供响应方向还原 namespace / custom 工具调用。
func marshalResponsesChatBody(reqBody map[string]any) (map[string]any, *messagesToolContext, error) {
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, nil, errResponsesInvalidBody
	}
	return responsesRequestToChatWithTools(raw)
}

// responsesConversionMessage 把转换器错误映射为对外 400 文案。
// 用 errors.Is 判定包级哨兵，而不是比对错误字符串——后者一旦转换器改文案就会静默退化成
// 通用文案（客户端拿到的错误提示随之失真）。
func responsesConversionMessage(err error) string {
	switch {
	case errors.Is(err, errResponsesInvalidInput):
		return msgResponsesInvalidInput
	case errors.Is(err, errResponsesInvalidTools):
		return msgResponsesInvalidTools
	case errors.Is(err, errResponsesMissingModel):
		return msgModelRequired
	default:
		return msgInvalidJSON
	}
}

// responsesTranslationWriter 让流式翻译器可作为 http.ResponseWriter 传给 provider
// （Header/WriteHeader 透传底层，Write 交给翻译器）。
//
// 特例：上游返回 4xx/5xx 时，provider 会先 WriteHeader(status) 再把上游错误体写进来。
// 那一段不是 SSE，交给翻译器只会被当作残行缓冲、最终丢弃，调用方就只能看到网关自拼的
// "upstream returned status N"。所以状态码 >= 400 之后一律原样透传到底层 ResponseWriter。
type responsesTranslationWriter struct {
	*responsesStreamTranslator
	w http.ResponseWriter
	// status 记录透传下来的上游状态码（0 表示尚未 WriteHeader）。
	status int
	// baseWrote 表示已经原样写出过上游错误体。
	baseWrote bool
}

func (tw *responsesTranslationWriter) Header() http.Header { return tw.w.Header() }
func (tw *responsesTranslationWriter) WriteHeader(code int) {
	tw.status = code
	tw.w.WriteHeader(code)
}

func (tw *responsesTranslationWriter) Write(p []byte) (int, error) {
	if tw.status >= http.StatusBadRequest {
		tw.baseWrote = true
		return tw.w.Write(p)
	}
	return tw.responsesStreamTranslator.Write(p)
}

// BaseWrote 报告上游错误体是否已经原样写出（用于判断还需不需要网关兜底错误体）。
func (tw *responsesTranslationWriter) BaseWrote() bool { return tw.baseWrote }

// --- 直通路径：openai-responses 上游（格 7） ---

// forwardResponsesPassthrough 把 Responses 请求原样转发到 Responses 上游，并原样回传响应。
//
// 请求体只做三件事：替换 model 为解析命中的上游 ID、max_output_tokens 已按密钥上限压制、
// store 强制改写为 false（数据面最小化：不把同一份正文同时留在上游）。
func (h *Handler) forwardResponsesPassthrough(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	resolved *model.Resolved,
	reqBody map[string]any,
	requestedModel string,
	isStream bool,
	start time.Time,
	state *responsesStatefulInput,
	ctx context.Context,
	canFallback bool,
) attemptOutcome {
	outBody, err := json.Marshal(buildResponsesPassthroughBody(reqBody, resolved.ModelID))
	if err != nil {
		slog.Error("responses passthrough body rewrite failed", "error", err, "model", resolved.ModelID)
		writeResponsesError(w, http.StatusInternalServerError, msgInternalError)
		return attemptOutcome{committed: true}
	}
	respID := newResponsesID()
	if respID == "" {
		writeResponsesError(w, http.StatusInternalServerError, msgInternalError)
		return attemptOutcome{committed: true}
	}
	// 每请求的归一化上下文：身份字段（id/model/store/created_at）取网关口径，
	// 请求回显字段取网关收到的原始请求；同步与流式响应共用同一份 meta。
	meta := newResponsesMeta(reqBody, respID, requestedModel, state.store)

	timeout := responsesIngressTimeout
	if isStream {
		timeout = responsesIngressStreamTimeout
	}
	am := h.beginAttemptMetrics(ctx, resolved, isStream)
	outcome := routemetrics.OutcomeFailure
	defer func() { am.finish(outcome) }()
	resp, err := h.openResponsesPassthrough(ctx, resolved, outBody, upstreamHeaders(r, resolved), timeout)
	if err != nil {
		outcome = attemptHealthOutcome(statusOrZero(resp), err, false, ctx)
		slog.Error("responses upstream request error", "error", err, "model", resolved.ModelID)
		failure := classifyUpstreamError(ctx, 0, err)
		return attemptOutcome{failure: &failure, err: err}
	}
	defer resp.Body.Close()

	// 首字节之前的可用性错误（429/5xx）：交给调用方决定是否换模型。
	var failure *upstreamFailure
	if resp.StatusCode >= http.StatusBadRequest && provider.IsRetryableStatus(resp.StatusCode) {
		f := upstreamFailure{retryable: true, status: resp.StatusCode}
		if canFallback {
			outcome = attemptHealthOutcome(resp.StatusCode, nil, false, ctx)
			return attemptOutcome{failure: &f}
		}
		failure = &f
	}

	// 非流式（或流式请求遇到上游错误）：JSON 原样回传（仅改写 id）。
	if !isStream || resp.StatusCode >= http.StatusBadRequest {
		respBody, readErr := provider.ReadUpstreamBody(resp.Body)
		outcome = attemptHealthOutcome(resp.StatusCode, readErr, readErr == nil, ctx)
		if readErr != nil {
			slog.Error("read responses upstream response failed", "error", readErr, "model", resolved.ModelID)
			writeResponsesError(w, http.StatusBadGateway, msgResponsesInvalidUpstream)
			return attemptOutcome{committed: true, failure: failure}
		}
		var parsed map[string]any
		if resp.StatusCode < http.StatusBadRequest {
			// 归一化之后，响应体的身份、回显与 required 字段都是网关口径；落库与回包使用同一份字节。
			var rewritten []byte
			rewritten, parsed = buildResponsesPassthroughResponse(respBody, meta)
			respBody = rewritten
		}
		// 非流式：先同步记账成功再写响应状态与响应体（护栏 sink 保持先写缓冲再延迟记账）。
		if state.store && parsed != nil {
			items := buildResponsesItemsSnapshot(reqBody, responsesOutputItems(parsed))
			body := respBody
			registerAccountingSuccess(ctx, func() {
				h.persistResponsesState(r.Context(), key, respID, state, requestedModel, items, body)
			})
		}
		if !h.respondAfterUsage(ctx, w, r, key, resolved, providerUsageFromResponsesBody(respBody), resp.StatusCode, start, func() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(respBody)
		}) {
			return attemptOutcome{committed: true, failure: failure}
		}
		return attemptOutcome{committed: true, failure: failure}
	}

	// 流式：SSE 头就绪后逐事件归一化并透传，未识别帧按原字节输出（见 responsesPassthroughStream）。
	flusher, ok := w.(http.Flusher)
	if !ok {
		outcome = routemetrics.OutcomeNeutral
		writeResponsesError(w, http.StatusInternalServerError, msgStreamNotSupported)
		return attemptOutcome{committed: true}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(resp.StatusCode)

	sink := &responsesPassthroughStream{
		w:       observeFirstWrite(w, am),
		flusher: flusher,
		meta:    meta,
	}
	// 手动读取而不是 io.Copy：终态事件写出后 sink.finished() 立即结束读取，
	// 不再等上游关闭连接（否则客户端终态与记账会被上游 EOF 拖住）。
	buf := make([]byte, 32<<10)
	var copyErr error
	for !sink.finished() {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := sink.Write(buf[:n]); writeErr != nil {
				copyErr = writeErr
			}
		}
		if copyErr != nil {
			break
		}
		if sink.finished() {
			break
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				copyErr = readErr
			}
			break
		}
	}
	outcome = attemptHealthOutcome(resp.StatusCode, copyErr, copyErr == nil, ctx)
	sink.close()
	// takeTerminal 是「消费即清」：取走终态快照后 stream 不再持有引用。
	if terminal := sink.takeTerminal(); terminal != nil {
		items := buildResponsesItemsSnapshot(reqBody, responsesOutputItems(terminal))
		body := marshalJSONOrEmpty(terminal)
		// 状态行落库延后到记账成功、放行终态之前：记账失败不得留下 completed 行。
		registerAccountingSuccess(ctx, func() {
			h.persistResponsesState(r.Context(), key, respID, state, requestedModel, items, body)
		})
	}
	h.logUsageDeferred(ctx, w, key, resolved, sink.usage, resp.StatusCode, start)
	return attemptOutcome{committed: true}
}

// openResponsesPassthrough 发起直通请求；向客户端写出任何字节之前，按 compat.max_retries
// 对连接失败、429、5xx 重试（退避同 messages 路线）。返回的响应由调用方关闭。
func (h *Handler) openResponsesPassthrough(
	ctx context.Context,
	resolved *model.Resolved,
	body []byte,
	headers map[string]string,
	timeout time.Duration,
) (*http.Response, error) {
	url := provider.ChatEndpoint(resolved.URL, resolved.ModelType)
	if url == "" {
		return nil, fmt.Errorf("responses upstream endpoint unresolved for protocol %q", resolved.ModelType)
	}
	// 指标口径：本循环的 L1 重试与 provider 内部重试一致，合并计入调用方的一次 ingress 层
	// 尝试（Begin/Finish 包在 forwardResponsesPassthrough）；provider 层不新增逐次重试埋点。
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+resolved.APIKey)
		for k, v := range headers {
			if req.Header.Get(k) == "" {
				req.Header.Set(k, v)
			}
		}
		resp, err := provider.DoSSRFProtectedRequest(req, timeout)
		retry := err != nil || retryableStatus(resp.StatusCode)
		if !retry || attempt >= resolved.Compat.MaxRetries || ctx.Err() != nil {
			return resp, err
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, messagesErrorBodyLimit))
			_ = resp.Body.Close()
		}
		if !sleepCtx(ctx, retryBackoff(attempt)) {
			return nil, ctx.Err()
		}
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		slog.Warn("responses upstream failed before first byte, retrying", "error", err, "status", status,
			"attempt", attempt+1, "model", resolved.ModelID)
	}
}

// marshalJSONOrEmpty 序列化落库用的响应体；失败返回空字节（persistResponsesState 会按 {} 处理）。
func marshalJSONOrEmpty(v map[string]any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		slog.Error("marshal stored responses body failed", "error", err)
		return nil
	}
	return raw
}

// buildResponsesPassthroughBody 复刻 Responses 请求体，仅替换 model 并强制 store:false。
// max_output_tokens 的密钥上限压制已在 prepareResponsesTokens 完成（§5.4.1 顺序契约）。
func buildResponsesPassthroughBody(reqBody map[string]any, upstreamModelID string) map[string]any {
	out := make(map[string]any, len(reqBody)+2)
	for k, v := range reqBody {
		out[k] = v
	}
	// 协议隔离的最后一道防线：无论调用方来自同步、fallback 还是后台路径，
	// 都不允许 chat 的输出预算字段污染 Responses 顶层请求体。
	delete(out, "max_tokens")
	delete(out, "max_completion_tokens")
	out["model"] = upstreamModelID
	// 安全红线：恒关闭上游存储，忽略入站 store。
	out["store"] = false
	return out
}

// responsesIngressTimeout / responsesIngressStreamTimeout 是直通路径的上游超时
// （与 provider 侧 responses 适配器一致：非流式 5 分钟、流式 30 分钟）。
const (
	responsesIngressTimeout       = 5 * time.Minute
	responsesIngressStreamTimeout = 30 * time.Minute
)

// buildResponsesPassthroughResponse 归一化直通上游的同步响应：身份与存储字段
// （id/model/store/created_at）取网关 meta，请求回显字段取网关收到的原始请求，
// status/usage/output 等上游业务结果保留，并补齐 required 结构；未知扩展字段不删除。
func buildResponsesPassthroughResponse(respBody []byte, meta responsesMeta) ([]byte, map[string]any) {
	var resp map[string]any
	if err := json.Unmarshal(respBody, &resp); err != nil || resp == nil {
		return respBody, nil
	}
	normalizeResponsesResponse(resp, meta)
	out, err := json.Marshal(resp)
	if err != nil {
		return respBody, nil
	}
	return out, resp
}

// sseFrame 是一个完整 SSE 事件帧（以空行结束）的解析结果。
// recognized 仅当 data 是 JSON 对象且 type 属于官方 Responses 事件集合（response.* 或 error）时为真；
// 未识别的帧必须原样写出 raw 字节，且不参与网关序号。
type sseFrame struct {
	event      string
	data       string
	raw        string
	recognized bool
}

// parseSSEFrame 解析单个 SSE 帧：event 取 event: 行，多行 data 以换行拼接。
func parseSSEFrame(raw string) sseFrame {
	frame := sseFrame{raw: raw}
	var dataLines []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			frame.event = value
		case "data":
			dataLines = append(dataLines, value)
		}
	}
	frame.data = strings.Join(dataLines, "\n")
	frame.recognized = isResponsesEventData(frame.data)
	return frame
}

// isResponsesEventData 判断 data 是否为官方 Responses 事件载荷（response.* 或 error）。
func isResponsesEventData(data string) bool {
	if data == "" || data == "[DONE]" {
		return false
	}
	var ev struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(data), &ev) != nil {
		return false
	}
	return ev.Type == "error" || strings.HasPrefix(ev.Type, "response.")
}

// cutSSEFrame 从 buf 头部切出一个以空行结束的完整 SSE 帧；尚无空行时返回 ok=false。
func cutSSEFrame(buf []byte) (frame, rest []byte, ok bool) {
	lineStart := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] != '\n' {
			continue
		}
		lineEnd := i
		if lineEnd > lineStart && buf[lineEnd-1] == '\r' {
			lineEnd--
		}
		if lineEnd == lineStart {
			return buf[:i+1], buf[i+1:], true
		}
		lineStart = i + 1
	}
	return nil, buf, false
}

// responsesPassthroughStream 是直通路径的 SSE 写出器：按完整事件帧解析上游，
// 官方 response.* / error 事件走共享归一化并重编码（网关本地连续 sequence_number），
// 非 JSON 帧、注释帧、扩展事件帧按原字节透传且不占序号。
type responsesPassthroughStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
	// meta 保存本请求的身份字段与回显字段（与同步响应共用同一份）。
	meta responsesMeta
	// pending 缓存尚未遇到空行的当前帧字节。
	pending []byte
	// seq 是网关本地事件序号：每识别一个官方事件帧递增，从 0 开始。
	seq   int
	usage *provider.Usage
	// terminal 是**首个**终态事件里归一化后的 response 对象快照，供有状态路径落库；
	// 落库后由 takeTerminal 消费即清。不落库的请求不占内存。
	terminal map[string]any
	// done 标记已写出终态事件：调用方据此停止读取上游，不再等其关闭连接。
	done bool
}

// finished 报告是否已写出终态事件。
func (s *responsesPassthroughStream) finished() bool { return s.done }

// takeTerminal 取走并清空终态快照（消费即清：返回后 stream 不再持有该引用）。
func (s *responsesPassthroughStream) takeTerminal() map[string]any {
	terminal := s.terminal
	s.terminal = nil
	return terminal
}

// Write 实现 io.Writer：按空行切出完整 SSE 帧后处理。
func (s *responsesPassthroughStream) Write(p []byte) (int, error) {
	s.pending = append(s.pending, p...)
	for {
		frame, rest, ok := cutSSEFrame(s.pending)
		if !ok {
			break
		}
		if err := s.writeFrame(string(frame)); err != nil {
			return 0, err
		}
		s.pending = append(s.pending[:0], rest...)
	}
	if s.done {
		// 终态已写出：同一批已读入的后续完整帧照常透传（上游可能紧接着发 [DONE]
		// 或第二个终态），但不再读取上游后续数据；残余未成帧字节丢弃。
		s.pending = nil
		s.flusher.Flush()
		return len(p), nil
	}
	if len(s.pending) > responsesSSEMaxFrameBytes {
		// 异常巨大的未闭合帧：原样写出并丢弃缓冲，避免无界内存占用。
		if _, err := s.rawWrite(string(s.pending)); err != nil {
			return 0, err
		}
		s.pending = nil
	}
	s.flusher.Flush()
	return len(p), nil
}

// close 写出残留的最后帧片段（上游末帧未以空行结束时）。
func (s *responsesPassthroughStream) close() {
	if len(s.pending) == 0 {
		return
	}
	frame := s.pending
	s.pending = nil
	_ = s.writeFrame(string(frame))
	s.flusher.Flush()
}

// rawWrite 把一段 SSE 原始字节原样写出。
func (s *responsesPassthroughStream) rawWrite(text string) (int, error) {
	n, err := s.w.Write([]byte(text))
	s.flusher.Flush()
	return n, err
}

// writeFrame 归一化并写出一帧：未识别帧原样透传；识别帧归一化后重编码为
// event: <type> 与 data: <json> 两行加空行。
func (s *responsesPassthroughStream) writeFrame(raw string) error {
	frame := parseSSEFrame(raw)
	if !frame.recognized {
		_, err := s.rawWrite(raw)
		return err
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(frame.data), &ev); err != nil || ev == nil {
		_, err := s.rawWrite(raw)
		return err
	}
	eventType, _ := ev["type"].(string)
	normalizeResponsesEvent(ev, s.seq, s.meta)
	if u := providerUsageFromResponsesData(frame.data); u != nil {
		s.usage = u
	}
	// 不变式：**落库内容必须等于客户端所见**。
	//   · 只保留**首个**终态事件：客户端收到的是它，后续终态事件（异常上游多发的
	//     response.completed）不得改写落库内容；
	//   · usage 仍取各事件里最后一个非空值。
	switch eventType {
	case "response.completed", "response.incomplete", "response.failed":
		if s.meta.Store && s.terminal == nil {
			if resp, ok := ev["response"].(map[string]any); ok {
				s.terminal = resp
			}
		}
	}
	s.seq++
	out, err := json.Marshal(ev)
	if err != nil {
		_, werr := s.rawWrite(raw)
		return werr
	}
	if _, err = s.rawWrite("event: " + eventType + "\ndata: " + string(out) + "\n\n"); err != nil {
		return err
	}
	switch eventType {
	case "response.completed", "response.incomplete", "response.failed":
		s.done = true
	}
	return nil
}

// providerUsageFromResponsesBody 从 Responses 响应体解析用量；无 usage 时返回 nil。
func providerUsageFromResponsesBody(body []byte) *provider.Usage {
	return providerUsageFromResponsesData(string(body))
}

// providerUsageFromResponsesData 从 Responses 响应体或 SSE data 中解析用量。
// 口径与 provider 侧适配器一致：output_tokens 已含 reasoning_tokens，不重复累加。
func providerUsageFromResponsesData(data string) *provider.Usage {
	var env struct {
		Usage    *responsesIngressUsage `json:"usage"`
		Response *struct {
			Usage *responsesIngressUsage `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(data), &env) != nil {
		return nil
	}
	u := env.Usage
	if u == nil && env.Response != nil {
		u = env.Response.Usage
	}
	if u == nil {
		return nil
	}
	usage := &provider.Usage{
		PromptTokens:           u.InputTokens,
		CompletionTokens:       u.OutputTokens,
		TotalTokens:            u.TotalTokens,
		PromptCacheReadTokens:  u.InputTokensDetails.CachedTokens,
		PromptCacheWriteTokens: u.InputTokensDetails.CacheWriteTokens,
	}
	// 上游报 0 视为未报，与「完全没报」同口径。
	if u.Cost != nil && *u.Cost > 0 {
		usage.ReportedCost = u.Cost
	}
	return usage
}

// responsesIngressUsage 是 Responses 用量对象的入站解析形状。
type responsesIngressUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	// Cost 上游自报的本次请求成本；缺省或 <=0 视为未报。
	Cost *float64 `json:"cost"`
}

// randRead 是 crypto/rand.Read 的间接引用，**仅作为测试缝**存在：
// 熵源失败（newResponsesID 返回空串 → 调用方回 500）在生产环境无法稳定复现，
// 只能靠替换本变量来覆盖那条分支（TestNewResponsesID_ErrorReturnsEmpty）。
//
// 生产路径行为不变：仍是同一份 crypto/rand.Read，无额外开销、无状态。
// 之所以保留包级 var 而不是改成依赖注入：这里只有一个调用点，注入会把
// newResponsesID 的签名污染到所有调用方；该变量在运行期只读，已由 -race 全量用例验证无竞态。
var randRead = rand.Read

// newResponsesID 生成网关响应 ID：resp_ + 32 位随机十六进制（crypto/rand）。
func newResponsesID() string {
	var b [16]byte
	if _, err := randRead(b[:]); err != nil {
		// 熵源不可用时无法生成不可预测 ID：返回空串，由调用方按 500 拒绝。
		// 绝不能回落到 "resp_" 之类的固定值——那会成为一个看似合法、实则可能与他人重复的 ID。
		slog.Error("generate responses id failed", "error", err)
		return ""
	}
	return responsesIDPrefix + hex.EncodeToString(b[:])
}
