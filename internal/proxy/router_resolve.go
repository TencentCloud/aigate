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

// 本文件实现策略可用的外部能力（决策模型调用、按 service model 隔离的熔断器、记账）。
// 解析链本体（下游名 → 候选 → 策略 → 装配）在 proxy.go。
//
// 不变量：除「没有候选」这类配置型错误外，策略失败一律兜底到首个候选；
// 路由不能把一条正常请求变成错误。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"aigate/internal/model"
	"aigate/internal/provider"
	"aigate/internal/routemetrics"
)

// decisionQuestionName 是路由决策题的名字（决策协议的固定题面标识）。
const decisionQuestionName = "auto"

// autoRoutedHeader 在路由生效时携带实际使用的上游模型名。
const autoRoutedHeader = "X-AIGate-Routed-Model"

// routeGuard 是判定调用递归解析时的守卫：path 记录评估链上已进入的服务模型，
// depth 是当前下钻深度。
type routeGuard struct {
	path  map[uint]bool
	depth int
}

type routeGuardKey struct{}

// withRouteGuard 把守卫写入 context；复制 path 避免共享 map 被修改。
func withRouteGuard(ctx context.Context, path map[uint]bool, depth int) context.Context {
	copied := make(map[uint]bool, len(path))
	for id := range path {
		copied[id] = true
	}
	return context.WithValue(ctx, routeGuardKey{}, routeGuard{path: copied, depth: depth})
}

// routeGuardFrom 读取 context 中的守卫；缺失时返回空守卫。
func routeGuardFrom(ctx context.Context) routeGuard {
	guard, _ := ctx.Value(routeGuardKey{}).(routeGuard)
	return guard
}

// addNode 返回把 id 加入路径后的守卫副本（深度不变，由调用方按需递增）。
func (g routeGuard) addNode(id uint) routeGuard {
	next := make(map[uint]bool, len(g.path)+1)
	for existing := range g.path {
		next[existing] = true
	}
	if id != 0 {
		next[id] = true
	}
	return routeGuard{path: next, depth: g.depth}
}

// judgeProtocolError 按协议族返回既有的协议不匹配文案。
func judgeProtocolError(family string) error {
	if family == provider.FamilyChat {
		return errRoutingChatProtocol
	}
	return errDecisionModelProtocol
}

// judgeDisabledError 按协议族返回既有的停用文案。
func judgeDisabledError(family string) error {
	if family == provider.FamilyChat {
		return errRoutingChatDisabled
	}
	return errDecisionModelDisabled
}

// autoCause 是一次路由的判定原因，用于日志与排障。
//
// 多跳递归（down 候选 → 子路由 → … → up）时，路由器层报告的 cause 始终是最外层 hop 的
// 判定原因（本层策略的结论）；被递归的子 hop 的 cause（内层原因）不覆盖它，另行记在
// 解析结果的 Detail["down_cause"]（预览接口原样回传）与日志的 down_cause 字段。
type autoCause string

const (
	causeSingleCandidate autoCause = "single_candidate"
	causeLLMClassifier   autoCause = "llm_classifier"
	// causeTierFallback 是判定模型给出未知/空层级，或所选层级模型池为空时，
	// 回退到配置的 fallback_tier 并在其模型池内比价选中的判定原因。
	causeTierFallback autoCause = "tier_fallback"
	// causeDefaultModel 是判定失败或回退层级也不可用时，取配置的默认模型的判定原因。
	causeDefaultModel autoCause = "default_model"
	// causeFirstCandidate 是「策略未给出可用结论，按不变量取候选集首个」的判定原因。
	// 旧值 fallback_primary 是 primary/fallback 时代的对外契约值：那个语义（回退到 primary）
	// 已随旧结构删除，继续沿用它会让预览与日志指向一个不存在的概念。
	causeFirstCandidate autoCause = "first_candidate"
)

// SetAutoPriceSource 装配路由取价来源（与记账共用同一个 billing.StoreSource）。
func (h *Handler) SetAutoPriceSource(src PriceSource) {
	h.autoPrices = src
}

// strategyDeps 组装策略可用的外部能力。
func (h *Handler) strategyDeps() StrategyDeps {
	return StrategyDeps{
		Prices:  h.autoPrices,
		Decide:  h,
		Chat:    h,
		Breaker: h,
	}
}

// jsonRaw 把落库的配置字符串转成 json.RawMessage（空串按空对象处理）。
func jsonRaw(s string) []byte {
	if s == "" {
		return []byte("{}")
	}
	return []byte(s)
}

// ---------------------------------------------------------------------------
// DecisionCaller 实现：调用决策模型
// ---------------------------------------------------------------------------

// errDecisionModelProtocol 表示配置的 decision_model_id 指向的行不是决策协议模型。
// 文案按设计评审口径（MUST 逐字一致）：`decision model is not a decision-protocol model`。
var errDecisionModelProtocol = errors.New("decision model is not a decision-protocol model")

// errDecisionModelDisabled 表示配置的 decision_model_id 指向已停用的模型行（up 或 down）。
var errDecisionModelDisabled = errors.New("decision model is disabled")

// Decide 实现 DecisionCaller：按下游模型隔离熔断，调用决策模型并把选项作为 choice 题下发。
//
// 决策调用是一次真实的上游消耗：成本照记，但不计入用户配额（见 logRoutingCall）。
// decision_model_id 指向 ai_model 行：up 行直连（协议族必须匹配），down 行按自身策略
// 递归解析到匹配协议族的叶子 up 行。
// 指向非决策协议行时必须返回明确的协议错误，而不是让 GetDecisionProvider 的泛化错误漏出去。
func (h *Handler) Decide(
	ctx context.Context,
	serviceModelID, decisionModelID uint,
	state string,
	options []DecisionOption,
	timeout time.Duration,
) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	probeBody := map[string]any{
		"messages": []any{
			map[string]any{"role": "user", "content": state},
		},
	}
	res, err := h.resolveJudgeModel(cctx, serviceModelID, decisionModelID,
		provider.FamilyDecision, "", probeBody)
	if err != nil {
		return "", err
	}
	decider, err := provider.GetDecisionProvider(res.ModelType)
	if err != nil {
		return "", err
	}

	choices := make([]provider.DecisionOption, 0, len(options))
	for _, o := range options {
		choices = append(choices, provider.DecisionOption{Value: o.Value, Description: o.Description})
	}
	req := &provider.DecisionRequest{
		Model: res.ModelID,
		State: marshalAutoState(state),
		Questions: []provider.DecisionQuestion{{
			Name:         decisionQuestionName,
			Type:         provider.DecisionPick,
			Instructions: autoInstructions,
			Choices:      choices,
		}},
	}

	start := time.Now()

	// 自定义头传 nil：extractCustomHeaders 的契约是「把入站请求确实带着的头回传给上游」，
	// 用于多租户隔离；路由的决策调用没有对应的入站请求，硬塞配置值会绕过该契约。
	am := h.beginAttemptMetrics(cctx, res, false)
	outcome := routemetrics.OutcomeFailure
	defer func() { am.finish(outcome) }()
	result, derr := decider.Decide(cctx, res.APIKey, res.URL, res.ModelID, req, nil)
	status := 0
	if result != nil {
		status = result.StatusCode
	}
	outcome = attemptHealthOutcome(status, derr, derr == nil, cctx)
	if derr != nil || result == nil || result.StatusCode != 200 {
		if lerr := h.logRoutingCall(cctx, res, nil, status, start, serviceModelID); lerr != nil {
			return "", lerr
		}
		if derr != nil {
			return "", derr
		}
		return "", errDecisionFailed
	}

	if lerr := h.logRoutingCall(cctx, res, usageOf(result.Resp), result.StatusCode, start, serviceModelID); lerr != nil {
		return "", lerr
	}
	choice := firstChoice(result.Resp)
	if choice == "" {
		return "", errDecisionFailed
	}
	return choice, nil
}

// ---------------------------------------------------------------------------
// ChatCaller 实现：调用路由判定用的 chat 模型
// ---------------------------------------------------------------------------

// errRoutingChatProtocol 表示传入的模型 ID 指向的行无法解析到 chat 协议模型。
// 文案按设计口径（MUST 逐字一致）：`routing model is not a chat-protocol model`。
var errRoutingChatProtocol = errors.New("routing model is not a chat-protocol model")

// errRoutingChatDisabled 表示传入的模型 ID 指向已停用的模型行（up 或 down）。
var errRoutingChatDisabled = errors.New("routing chat model is disabled")

// errRoutingChatFailed 表示路由 chat 调用未返回可用的回复内容（无 choices / 空内容）。
var errRoutingChatFailed = errors.New("routing chat model gave no usable content")

// routeChatErrorBodyLimit 是路由 chat 错误上下文里保留的上游响应体上限（字节）。
// 仅取前缀片段用于排障，避免把上游大响应体原样带进错误文案。
const routeChatErrorBodyLimit = 512

// newRouteChatStatusError 把非 200 响应包成仓库既有的 *provider.UpstreamStatusError：
// 带状态码与截断后的上游响应体片段（errors.As 可识别，attemptHealthOutcome 同样识别该类型）。
func newRouteChatStatusError(status int, body []byte) error {
	if len(body) > routeChatErrorBodyLimit {
		body = body[:routeChatErrorBodyLimit]
	}
	// 唯一消费者 selectCandidate 只记 err.Error()（不含 Body），这里补一条结构化告警带出截断片段，
	// 让运维能定位判定模型的上游故障原因；错误类型与文案保持原样。
	slog.Warn("routing chat model returned an error response", "status", status, "upstream_body", string(body))
	return &provider.UpstreamStatusError{StatusCode: status, Body: append([]byte(nil), body...)}
}

// routeChatRequest 是路由内部 chat 调用的固定请求体：system + user 两条消息、JSON 对象输出、
// temperature=0。不写 model（由 provider 层注入）。
type routeChatRequest struct {
	Messages []routeChatMessage `json:"messages"`
	// ResponseFormat 对齐 OpenAI 兼容的 response_format 字段。
	ResponseFormat struct {
		Type string `json:"type"`
	} `json:"response_format"`
	Temperature int `json:"temperature"`
}

// routeChatMessage 是 routeChatRequest 里的一条消息。
type routeChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// RouteChat 实现 ChatCaller：调用路由判定用的 chat 模型，返回首条回复文本。
//
// 与 Decide 平行：chat 调用是一次真实的上游消耗：成本照记，但不计入用户配额（见 logRoutingCall）。
// 判定模型指向 ai_model 行：up 行直连（协议族必须匹配），down 行按自身策略递归解析到
// 匹配协议族的叶子 up 行。
func (h *Handler) RouteChat(
	ctx context.Context,
	serviceModelID, modelID uint,
	systemPrompt, userPrompt string,
	timeout time.Duration,
) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	probeBody := map[string]any{
		"messages": []any{
			map[string]any{"role": "system", "content": systemPrompt},
			map[string]any{"role": "user", "content": userPrompt},
		},
	}
	// 上游密钥只经 credential_id 实时解密（ResolveAPIKeyForModel），不回退模型自带 key。
	// 路由 chat 调用的请求体是 chat 形状，按 chat 期望协议选择多协议上游。
	res, err := h.resolveJudgeModel(cctx, serviceModelID, modelID,
		provider.FamilyChat, model.ModelTypeOpenAI, probeBody)
	if err != nil {
		return "", err
	}
	providerImpl := provider.GetProvider(res.ModelType)

	reqBody := buildRouteChatRequest(systemPrompt, userPrompt)

	start := time.Now()

	// 自定义头传 nil：extractCustomHeaders 的契约是「把入站请求确实带着的头回传给上游」，
	// 用于多租户隔离；路由的 chat 调用没有对应的入站请求，硬塞配置值会绕过该契约。
	am := h.beginAttemptMetrics(cctx, res, false)
	outcome := routemetrics.OutcomeFailure
	defer func() { am.finish(outcome) }()
	result, status, cerr := providerImpl.ChatCompletion(cctx, res.APIKey, res.URL, res.ModelID, reqBody, nil)
	if cerr != nil || result == nil || status != 200 {
		// 非 200 / 传输错误 / 无结果：记 usage=nil 的一行，再按健康口径归类结果。
		outcome = attemptHealthOutcome(status, cerr, cerr == nil, cctx)
		if lerr := h.logRoutingCall(cctx, res, nil, status, start, serviceModelID); lerr != nil {
			return "", lerr
		}
		if cerr != nil {
			return "", cerr
		}
		body := []byte(nil)
		if result != nil {
			body = result.Body
		}
		return "", newRouteChatStatusError(status, body)
	}

	// 先记账再解析：200 且带 usage 的响应即使没有可用 choices 也要计费。
	if lerr := h.logRoutingCall(cctx, res, result.Usage, status, start, serviceModelID); lerr != nil {
		return "", lerr
	}
	content, contentErr := routeChatContent(result.Body)
	// 200 但无可用内容（无 choices / 空 content / 非 JSON）不算一次健康成功：
	// 以 contentErr == nil 作为「响应完整且可用」的完成判据，避免把坏响应记成 Success。
	outcome = attemptHealthOutcome(status, contentErr, contentErr == nil, cctx)
	if contentErr != nil {
		return "", contentErr
	}
	return content, nil
}

// resolveJudgeModel 解析判定模型 ID 指向的目标：up 行保持直连（启用与协议族校验），
// down 行按该服务模型自己的 routing_strategy 递归解析到匹配协议族的叶子 up 行。
// 判定调用没有用户密钥，解析链从 ctx 读取守卫路径与深度。
func (h *Handler) resolveJudgeModel(
	ctx context.Context,
	requestingModelID, modelID uint,
	family, desiredProtocol string,
	probeBody map[string]any,
) (*model.Resolved, error) {
	guard := routeGuardFrom(ctx)
	if requestingModelID != 0 {
		guard = guard.addNode(requestingModelID)
	}
	m, err := h.store.GetAIModelByID(ctx, modelID)
	if err != nil {
		return nil, err
	}
	if m.IsUp() {
		// up 行沿用既有错误优先级：先协议族，再启用状态。
		if !provider.HasProtocolFamily(m.Protocols, family) {
			return nil, judgeProtocolError(family)
		}
		if !m.Enabled {
			return nil, judgeDisabledError(family)
		}
		// 上游密钥只经 credential_id 实时解密（ResolveAPIKeyForModel），不回退模型自带 key。
		res, rerr := h.store.ResolveUpstreamByID(ctx, modelID, desiredProtocol)
		if rerr != nil {
			return nil, rerr
		}
		// 多协议 up 行在期望协议为空（决策判定）时可能选中非要求族的协议，这里再确认一次。
		if provider.ProtocolFamily(res.ModelType) != family {
			return nil, judgeProtocolError(family)
		}
		return res, nil
	}
	if !m.IsDown() {
		return nil, judgeProtocolError(family)
	}
	if !m.Enabled {
		return nil, judgeDisabledError(family)
	}
	if guard.path[modelID] {
		return nil, model.ErrRoutingLoop
	}
	if guard.depth+1 > maxRoutingDepth {
		return nil, model.ErrRoutingDepth
	}
	next := guard.addNode(modelID)
	next.depth = guard.depth + 1
	kind := KindChat
	if family == provider.FamilyDecision {
		kind = KindDecision
	}
	res, _, rerr := h.resolveRouter(
		withRouteGuard(ctx, next.path, next.depth),
		nil, nil, probeBody, kind, desiredProtocol, m, next.depth, next.path,
	)
	if rerr != nil {
		return nil, rerr
	}
	return res, nil
}

// buildRouteChatRequest 组装路由 chat 调用的固定请求体。
func buildRouteChatRequest(systemPrompt, userPrompt string) []byte {
	req := routeChatRequest{
		Messages: []routeChatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: 0,
	}
	req.ResponseFormat.Type = "json_object"
	body, err := json.Marshal(req)
	if err != nil {
		// 结构体只含基本类型，编码不可能失败；兜底返回空字节串让 provider 报解码错误。
		return nil
	}
	return body
}

// routeChatContent 取出 OpenAI 兼容 chat 响应体里首条回复的文本。
// provider 的各实现（含 Anthropic / Gemini / Responses）在 200 时都会转成该形状。
func routeChatContent(body []byte) (string, error) {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode routing chat response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("%w: response has no choices", errRoutingChatFailed)
	}
	content := parsed.Choices[0].Message.Content
	if content == "" {
		return "", fmt.Errorf("%w: response content is empty", errRoutingChatFailed)
	}
	return content, nil
}

// logRoutingCall 记一笔路由内部调用（决策模型 / 大模型判定）：同步记账但不占用户配额，
// 返回记账错误（已包上 errQuotaUnavailable 哨兵），由路由策略调用链向上传导，
// 让所属请求以 503 失败而不是继续发送成功响应。
func (h *Handler) logRoutingCall(
	ctx context.Context,
	deciderModel *model.Resolved,
	usage *provider.Usage,
	statusCode int,
	start time.Time,
	serviceModelID uint,
) error {
	if h.usage == nil {
		return nil
	}
	entry := model.LLMUsageLog{
		// 上游维度记判定模型自己（价目与成本按它算）；
		// 归属维度记本次请求命中的下游名，供按下游名聚合路由开销。
		ProviderModelID: deciderModel.ProviderModelID,
		ServiceModelID:  serviceModelID,
		Model:           deciderModel.ModelID,
		Provider:        deciderModel.Provider,
		StatusCode:      statusCode,
		Latency:         int(time.Since(start).Milliseconds()),
		// 时间戳取判定调用发起（准入）时刻的 UTC，而不是记账时刻。
		CreatedAt: start.UTC(),
	}
	// 继承当前请求的轮次归属；内部调用没有对应请求日志，不写 RequestID。
	ti := turnInfoFromContext(ctx)
	entry.TurnKey, entry.TurnSource, entry.TurnID = ti.Key, ti.Source, ti.TurnID
	if usage != nil {
		entry.PromptTokens = usage.PromptTokens
		entry.CompletionTokens = usage.CompletionTokens
		entry.TotalTokens = usage.TotalTokens
		entry.PromptCacheReadTokens = usage.PromptCacheReadTokens
		entry.PromptCacheWriteTokens = usage.PromptCacheWriteTokens
		entry.ReportedCost = usage.ReportedCost
	}
	// 与 /v1/decisions 入口同口径：input_only 模型的输出通常免费。
	if deciderModel.BillingMode == model.BillingModeInputOnly {
		entry.CompletionTokens = 0
		entry.TotalTokens = entry.PromptTokens
	}
	// 网关内部开销：记账但不占用户配额。
	entry.SetCountTowardQuota(false)
	// 记账上下文不复用判定调用的 cctx：判定超时/取消时这次上游消耗仍然必须入账，
	// 不能用已过期的 ctx 导致落账失败（失败才按 503 传播）。
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	if err := h.usage.Record(actx, &entry, nil); err != nil {
		return wrapQuotaUnavailable(err)
	}
	return nil
}

// usageOf 取出决策响应里的用量（可能为 nil）。
func usageOf(resp *provider.DecisionResponse) *provider.Usage {
	if resp == nil {
		return nil
	}
	return resp.Usage
}

// firstChoice 取出第一个 choice 答案的值（决策协议可能返回多题，路由只有一个）。
func firstChoice(resp *provider.DecisionResponse) string {
	if resp == nil {
		return ""
	}
	for _, a := range resp.Answers {
		if a.Choice != "" {
			return a.Choice
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// BreakerSource 实现：按 service model 隔离的进程内熔断器
// ---------------------------------------------------------------------------

// routerBreaker 是单个下游模型的熔断状态。
type routerBreaker struct {
	openTill time.Time
}

// breakerStates 是按 service model ID 索引的熔断表（由 Handler 持有）。
type breakerStates struct {
	mu     sync.Mutex
	states map[uint]*routerBreaker
}

// Allow 实现 BreakerSource。
func (b *breakerStates) Allow(serviceModelID uint) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.states[serviceModelID]
	return !ok || time.Now().After(st.openTill)
}

// Fail 实现 BreakerSource。
func (b *breakerStates) Fail(serviceModelID uint, cooldown time.Duration) {
	if cooldown <= 0 {
		cooldown = time.Duration(model.DefaultAutoRouterCooldownSeconds) * time.Second
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.states == nil {
		b.states = make(map[uint]*routerBreaker)
	}
	b.states[serviceModelID] = &routerBreaker{openTill: time.Now().Add(cooldown)}
}

// Succeed 实现 BreakerSource。
func (b *breakerStates) Succeed(serviceModelID uint) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.states != nil {
		delete(b.states, serviceModelID)
	}
}

// Allow 实现 BreakerSource（Handler 委托给按下游模型的熔断表）。
func (h *Handler) Allow(serviceModelID uint) bool { return h.routerBreakers.Allow(serviceModelID) }

// Fail 实现 BreakerSource。
func (h *Handler) Fail(serviceModelID uint, cooldown time.Duration) {
	h.routerBreakers.Fail(serviceModelID, cooldown)
}

// Succeed 实现 BreakerSource。
func (h *Handler) Succeed(serviceModelID uint) { h.routerBreakers.Succeed(serviceModelID) }

// errDecisionFailed 表示决策调用未给出可用结论。
var errDecisionFailed = errDecisionFailedErr{}

type errDecisionFailedErr struct{}

func (errDecisionFailedErr) Error() string { return "decision model gave no usable answer" }
