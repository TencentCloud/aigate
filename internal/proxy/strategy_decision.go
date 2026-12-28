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

// 本文件实现第一个路由策略：decision —— 用决策模型判定请求所属层级，
// 再在该层级的模型池内比价选出最便宜且能胜任的模型。
//
// 行为与先前站点级 auto 伪模型一致（题面、兜底语义逐条保留），
// 差别只在于配置来源：从 ai_model（down 行）的 routing_strategy_args 读取，
// 候选集来自关联边而不是密钥绑定池。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"aigate/internal/billing"
	"aigate/internal/model"
)

// strategyDecision 是决策选型策略的名字。
const strategyDecision = "decision"

func init() { registerStrategy(decisionStrategy{}) }

// RouterTier 是 decision 策略的一个层级定义：判定模型选层级，系统在其模型池内比价选模型。
type RouterTier struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// 层级配置的边界：层级数量、id/name 与描述长度上限。
const (
	decisionMaxTiers         = 32
	decisionMaxTierIDRunes   = 64
	decisionMaxTierNameRunes = 64
	decisionMaxTierDescRunes = 500
)

// decisionConfig 是 decision 策略的配置（落库为 JSON）。
type decisionConfig struct {
	DecisionModelID uint         `json:"decision_model_id"`
	Tiers           []RouterTier `json:"tiers"`
	FallbackTier    string       `json:"fallback_tier"`
	DefaultModelID  uint         `json:"default_model_id"`
	MaxChars        int          `json:"max_chars"`
	TimeoutMs       int          `json:"timeout_ms"`
	CooldownSeconds int          `json:"cooldown_seconds"`
}

// decisionDefaults 与配置字段的默认值保持一致。
var decisionDefaults = decisionConfig{
	MaxChars:        model.DefaultAutoRouterMaxChars,
	TimeoutMs:       model.DefaultAutoRouterTimeoutMs,
	CooldownSeconds: model.DefaultAutoRouterCooldownSeconds,
}

// parseDecisionConfig 解析配置并对缺省字段补默认值（落库前已校验过，这里只做容错读取）。
func parseDecisionConfig(raw json.RawMessage) decisionConfig {
	cfg := decisionDefaults
	if len(raw) == 0 {
		return cfg
	}
	_ = json.Unmarshal(raw, &cfg)
	if cfg.MaxChars <= 0 {
		cfg.MaxChars = decisionDefaults.MaxChars
	}
	if cfg.TimeoutMs <= 0 {
		cfg.TimeoutMs = decisionDefaults.TimeoutMs
	}
	if cfg.CooldownSeconds <= 0 {
		cfg.CooldownSeconds = decisionDefaults.CooldownSeconds
	}
	return cfg
}

// decisionStrategy 是 Strategy 的 decision 实现。
type decisionStrategy struct{}

// Name 实现 Strategy。
func (decisionStrategy) Name() string { return strategyDecision }

// Describe 实现 Strategy：字段表驱动管理面与 WebUI 表单。
func (decisionStrategy) Describe() StrategyDescriptor {
	min1 := 1
	return StrategyDescriptor{
		Name:        strategyDecision,
		Category:    StrategyCategoryAuto,
		Title:       "Decision model routing",
		Description: "Asks a decision model which tier can handle the request, then uses the cheapest candidate in that tier's pool.",
		Fields: []StrategyConfigField{
			{Key: "decision_model_id", Type: "model", Title: "Decision model",
				Description: "An enabled ai_model row whose protocol family includes a decision protocol (an up row), or an enabled service model (a down row) resolved at runtime through its own routing strategy to a decision-protocol up row.",
				Required:    true,
				ModelMode:   "decisions"},
			{Key: "tiers", Type: "json", Title: "Tiers",
				Description: "Ordered routing tiers from simplest to hardest; the decision model picks a tier by name and description, and the cheapest candidate in that tier's pool is used.",
				Required:    true},
			{Key: "fallback_tier", Type: "string", Title: "Fallback tier",
				Description: "Tier whose candidate pool is used when the decision model picks an unknown tier or a tier with no available candidates.", Required: true},
			{Key: "default_model_id", Type: "model", Title: "Default model",
				Description: "Last-resort upstream model used when the decision call fails (including an empty answer) or the fallback tier pool is empty; otherwise selection falls back to the first candidate.", ModelMode: "chat"},
			{Key: "max_chars", Type: "int", Title: "Prompt budget (chars)",
				Description: "Longest conversation text sent to the decision model.", Default: decisionDefaults.MaxChars, Min: &min1},
			{Key: "timeout_ms", Type: "int", Title: "Decision timeout (ms)",
				Description: "Hard deadline for one decision call, including resolving a down service model judge through its routing strategy; on expiry routing uses the default model when configured, otherwise the first candidate by (priority, provider_model_id).",
				Default:     decisionDefaults.TimeoutMs, Min: &min1},
			{Key: "cooldown_seconds", Type: "int", Title: "Circuit cooldown (s)",
				Description: "After a failed decision call, routing falls back to the default model (or first candidate) without calling the decision model for this long.",
				Default:     decisionDefaults.CooldownSeconds, Min: &min1},
		},
	}
}

// ValidateConfig 实现 Strategy：校验字段并写出规范化后的 JSON（补齐默认值）。
func (decisionStrategy) ValidateConfig(ctx context.Context, raw string) (json.RawMessage, error) {
	var in map[string]any
	if raw == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	cfg := decisionDefaults
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if cfg.DecisionModelID == 0 {
		return nil, errors.New("invalid config: decision_model_id is required")
	}
	// 未知字段一律拒绝：拼错的键静默失效比报错更难查。
	known := map[string]bool{
		"decision_model_id": true, "tiers": true, "fallback_tier": true, "default_model_id": true,
		"max_chars": true, "timeout_ms": true, "cooldown_seconds": true,
	}
	for k := range in {
		if !known[k] {
			return nil, fmt.Errorf("invalid config: unknown field %q", k)
		}
	}
	// 层级配置：数量 1–32；id/name 去空白后非空、限长且忽略大小写各自唯一；
	// description 去空白后限长。规范化时裁剪首尾空白并保留原始层级顺序。
	if len(cfg.Tiers) == 0 {
		return nil, errors.New("invalid config: tiers is required")
	}
	if len(cfg.Tiers) > decisionMaxTiers {
		return nil, fmt.Errorf("invalid config: tiers must not exceed %d", decisionMaxTiers)
	}
	tierIDs := make(map[string]bool, len(cfg.Tiers))
	tierIDsFold := make(map[string]bool, len(cfg.Tiers))
	tierNames := make(map[string]bool, len(cfg.Tiers))
	for i, tier := range cfg.Tiers {
		id := strings.TrimSpace(tier.ID)
		name := strings.TrimSpace(tier.Name)
		desc := strings.TrimSpace(tier.Description)
		switch {
		case id == "":
			return nil, fmt.Errorf("invalid config: tier %d id is required", i+1)
		case utf8.RuneCountInString(id) > decisionMaxTierIDRunes:
			return nil, fmt.Errorf("invalid config: tier %d id must not exceed %d characters", i+1, decisionMaxTierIDRunes)
		case tierIDsFold[strings.ToLower(id)]:
			return nil, errors.New("invalid config: tier id duplicated")
		case name == "":
			return nil, fmt.Errorf("invalid config: tier %d name is required", i+1)
		case utf8.RuneCountInString(name) > decisionMaxTierNameRunes:
			return nil, fmt.Errorf("invalid config: tier %d name must not exceed %d characters", i+1, decisionMaxTierNameRunes)
		case tierNames[strings.ToLower(name)]:
			return nil, errors.New("invalid config: tier name duplicated")
		case utf8.RuneCountInString(desc) > decisionMaxTierDescRunes:
			return nil, fmt.Errorf("invalid config: tier %d description must not exceed %d characters", i+1, decisionMaxTierDescRunes)
		}
		tierIDs[id] = true
		tierIDsFold[strings.ToLower(id)] = true
		tierNames[strings.ToLower(name)] = true
		cfg.Tiers[i] = RouterTier{ID: id, Name: name, Description: desc}
	}
	cfg.FallbackTier = strings.TrimSpace(cfg.FallbackTier)
	if cfg.FallbackTier == "" {
		return nil, errors.New("invalid config: fallback_tier is required")
	}
	if !tierIDs[cfg.FallbackTier] {
		return nil, errors.New("invalid config: fallback_tier must name a defined tier")
	}
	for _, p := range []struct {
		name string
		v    int
	}{
		{"max_chars", cfg.MaxChars},
		{"timeout_ms", cfg.TimeoutMs}, {"cooldown_seconds", cfg.CooldownSeconds},
	} {
		if p.v < 0 {
			return nil, fmt.Errorf("invalid config: %s must not be negative", p.name)
		}
	}
	// 补齐默认值，使落库配置自解释（读取侧仍做容错）。
	if cfg.MaxChars == 0 {
		cfg.MaxChars = decisionDefaults.MaxChars
	}
	if cfg.TimeoutMs == 0 {
		cfg.TimeoutMs = decisionDefaults.TimeoutMs
	}
	if cfg.CooldownSeconds == 0 {
		cfg.CooldownSeconds = decisionDefaults.CooldownSeconds
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return b, nil
}

// pricedCandidate 是带比价标量的候选，仅用于排序。
type pricedCandidate struct {
	candidate model.Candidate
	// nanos 是比价标量（CostNanos，以模型币种计）；ok=false 表示无生效价目，排在已定价候选之后。
	nanos int64
	ok    bool
}

// Select 实现 Strategy：单候选 → 非 chat 入口 → 判定模型选层级 → 回退层级 → 默认模型 → 首候选兜底。
//
// 返回 error 表示本策略无法给出结论（未配置决策模型、决策失败、空回答、层级不可用等），
// 调用方按策略不变量兜底到候选集首个（见 strategy.go 的 selectCandidate）。
func (decisionStrategy) Select(ctx context.Context, cfg json.RawMessage, in RouteInput, deps StrategyDeps) (RouteResult, error) {
	c := parseDecisionConfig(cfg)

	// 候选只有一个：直接用它，不为一次没有选择的决定付决策费。
	if len(in.Candidates) == 1 {
		return RouteResult{ProviderModelID: in.Candidates[0].ProviderModelID, Cause: string(causeSingleCandidate)}, nil
	}

	// 非 chat 请求（嵌入等没有 messages 的入口）没有可供决策模型判断的对话文本：
	// 不调用决策模型，直接按候选顺序返回首个候选，避免白调一次决策模型。
	//
	// 例外（窄路径）：Responses 原生请求没有 messages，但 LatestAsk 非空时按 chat 处理，
	// 用 LatestAsk 作题面里的用户文本；chat / Anthropic 入口已有 messages，走原逻辑不变。
	userText := in.Request.LastUser
	if userText == "" && in.Request.MessageCount == 0 {
		userText = in.Request.LatestAsk
	}
	nonChat := in.Request.MessageCount == 0 && userText == ""
	if nonChat {
		priced, err := priceCandidates(ctx, in.Candidates, in.Now, deps)
		if err != nil {
			return RouteResult{}, err
		}
		chosen := priced[0]
		return RouteResult{ProviderModelID: chosen.candidate.ProviderModelID, Cause: "non-chat request"}, nil
	}

	// 旧配置可能只有 decision_model_id；层级配置不完整时直接报错，不向判定模型发送空选项。
	if err := validateDecisionConfig(c); err != nil {
		return RouteResult{}, err
	}

	choice, err := askDecisionModel(ctx, c, in, deps, userText)
	if err != nil {
		return defaultModelOrError(c, in.Candidates, err)
	}
	if strings.TrimSpace(choice) == "" {
		return defaultModelOrError(c, in.Candidates, errors.New("decision model returned an empty tier"))
	}
	if tier, ok := resolveTierChoice(c.Tiers, choice); ok {
		if result, picked, err := pickFromTier(ctx, in.Candidates, tier.ID, in.Now, deps, causeLLMClassifier); err != nil {
			return RouteResult{}, err
		} else if picked {
			return result, nil
		}
	}
	if c.FallbackTier != "" {
		if result, picked, err := pickFromTier(ctx, in.Candidates, c.FallbackTier, in.Now, deps, causeTierFallback); err != nil {
			return RouteResult{}, err
		} else if picked {
			return result, nil
		}
	}
	return defaultModelOrError(c, in.Candidates,
		fmt.Errorf("decision model tier %q has no candidate and fallback tier %q is empty", choice, c.FallbackTier))
}

// validateDecisionConfig 校验运行时配置的层级完整性：至少定义一个层级，且回退层级必须是已定义层级的 id。
func validateDecisionConfig(c decisionConfig) error {
	if len(c.Tiers) == 0 {
		return errors.New("decision config defines no tiers")
	}
	for _, tier := range c.Tiers {
		if tier.ID == c.FallbackTier {
			return nil
		}
	}
	return fmt.Errorf("fallback tier %q is not a defined tier", c.FallbackTier)
}

// tierOptions 把层级配置转成判定模型的选项：值=层级 id，描述为名称或「名称 — 描述」。
func tierOptions(tiers []RouterTier) []DecisionOption {
	options := make([]DecisionOption, 0, len(tiers))
	for _, tier := range tiers {
		desc := tier.Name
		if tier.Description != "" {
			desc = tier.Name + " — " + tier.Description
		}
		options = append(options, DecisionOption{Value: tier.ID, Description: desc})
	}
	return options
}

// resolveTierChoice 把判定回答解析回层级：去首尾空白后先按 id、再按 Name 忽略大小写匹配。
func resolveTierChoice(tiers []RouterTier, choice string) (RouterTier, bool) {
	choice = strings.TrimSpace(choice)
	if choice == "" {
		return RouterTier{}, false
	}
	for _, tier := range tiers {
		if strings.EqualFold(tier.ID, choice) {
			return tier, true
		}
	}
	for _, tier := range tiers {
		if strings.EqualFold(tier.Name, choice) {
			return tier, true
		}
	}
	return RouterTier{}, false
}

// tierPool 返回属于指定层级的候选，保持入参顺序；未分配层级或层级未配置的候选不进入任何池。
func tierPool(candidates []model.Candidate, tierID string) []model.Candidate {
	var pool []model.Candidate
	for _, candidate := range candidates {
		if candidate.Tier == tierID {
			pool = append(pool, candidate)
		}
	}
	return pool
}

// pickFromTier 在指定层级的模型池内复用现有比价规则选最便宜候选；层级无候选时返回 picked=false。
func pickFromTier(ctx context.Context, candidates []model.Candidate, tierID string, now time.Time, deps StrategyDeps, cause autoCause) (RouteResult, bool, error) {
	pool := tierPool(candidates, tierID)
	if len(pool) == 0 {
		return RouteResult{}, false, nil
	}
	priced, err := priceCandidates(ctx, pool, now, deps)
	if err != nil {
		return RouteResult{}, false, err
	}
	chosen := pickCheapest(priced)
	return RouteResult{ProviderModelID: chosen.ProviderModelID, Cause: string(cause),
		Detail: map[string]any{"tier": tierID}}, true, nil
}

// defaultModelResult 在回退层级也不可用时返回配置的默认模型；仅当该模型仍在候选集内才生效。
func defaultModelResult(cfg decisionConfig, candidates []model.Candidate) (RouteResult, bool) {
	if cfg.DefaultModelID == 0 {
		return RouteResult{}, false
	}
	for _, candidate := range candidates {
		if candidate.ProviderModelID == cfg.DefaultModelID {
			return RouteResult{ProviderModelID: candidate.ProviderModelID, Cause: string(causeDefaultModel)}, true
		}
	}
	return RouteResult{}, false
}

// defaultModelOrError 优先选配置的默认模型，否则返回原错误交由 selectCandidate 取首个候选。
// 记账基础设施失败不属于路由失败：必须原样向上传导，不能兜底到默认模型继续处理请求。
func defaultModelOrError(cfg decisionConfig, candidates []model.Candidate, err error) (RouteResult, error) {
	if errors.Is(err, errQuotaUnavailable) {
		return RouteResult{}, err
	}
	if result, ok := defaultModelResult(cfg, candidates); ok {
		return result, nil
	}
	return RouteResult{}, err
}

// askDecisionModel 询问决策模型：熔断检查 → 题面构造 → 调用 → 熔断记账。
//
// 决策模型本身是候选池外的站点级配置：它不参与路由候选，但它的调用是一次真实上游消耗，
// 由 deps.Decide（Handler）负责记账。
func askDecisionModel(
	ctx context.Context,
	cfg decisionConfig,
	in RouteInput,
	deps StrategyDeps,
	userText string,
) (string, error) {
	serviceModelID := uint(0)
	if in.ServiceModel != nil {
		serviceModelID = in.ServiceModel.ID
	}
	if deps.Breaker != nil && !deps.Breaker.Allow(serviceModelID) {
		return "", errors.New("service model circuit is open")
	}
	if deps.Decide == nil {
		return "", errors.New("decision caller is not wired")
	}

	options := tierOptions(cfg.Tiers)

	state := in.Request.SystemPrompt
	if userText != "" {
		if state != "" {
			state += "\n\n"
		}
		state += userText
	}
	if maxChars := cfg.MaxChars; maxChars > 0 && len([]rune(state)) > maxChars {
		state = string([]rune(state)[:maxChars])
	}

	cooldown := time.Duration(cfg.CooldownSeconds) * time.Second
	choice, err := deps.Decide.Decide(ctx, serviceModelID, cfg.DecisionModelID, state,
		options, time.Duration(cfg.TimeoutMs)*time.Millisecond)
	if err != nil {
		// 记账基础设施失败不归咎判定模型健康度：不打开熔断，错误原样向上传导。
		if deps.Breaker != nil && !errors.Is(err, errQuotaUnavailable) {
			deps.Breaker.Fail(serviceModelID, cooldown)
		}
		return "", err
	}
	if deps.Breaker != nil {
		deps.Breaker.Succeed(serviceModelID)
	}
	return choice, nil
}

// priceCandidates 给每个候选算比价标量（ComparablePrice 返回的 CostNanos，模型币种纳元），并按「已定价在前、价格升序」排序。
//
// 取价失败不阻断路由：该候选标为未知价格，排在已定价候选之后。
func priceCandidates(ctx context.Context, candidates []model.Candidate, now time.Time, deps StrategyDeps) ([]pricedCandidate, error) {
	out := make([]pricedCandidate, 0, len(candidates))
	for _, c := range candidates {
		pc := pricedCandidate{candidate: c}
		if deps.Prices != nil {
			prices, err := deps.Prices.Prices(ctx, c.ProviderModelID)
			if err != nil {
				slog.Warn("load router candidate price failed", "error", err, "provider_model_id", c.ProviderModelID)
			} else if nanos, ok := billing.ComparablePrice(prices, now); ok {
				pc.nanos, pc.ok = nanos, true
			}
		}
		out = append(out, pc)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ok != out[j].ok {
			return out[i].ok
		}
		if !out[i].ok {
			return false
		}
		return out[i].nanos < out[j].nanos
	})
	return out, nil
}
