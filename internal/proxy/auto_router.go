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

// 本文件实现路由策略共用的请求形态抽取与候选键构造：解析链按入口 kind 过滤候选后，
// 由策略从该候选集里挑一个「最便宜且能胜任」的上游模型。
//
// 分两层：
//   - 纯函数：候选池 + 请求体 → 选定的 provider_model_id 与判定原因。
//     不访问数据库、不发网络，全部输入由调用方注入，便于穷举测试。
//   - 装配层（proxy.go）：取价目、调用决策模型、守住策略不变量兜底。

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// candidatesForKind 按入口 kind 过滤候选：五种入口族互斥（chat / decision / embedding / image / rerank）。
// chat/Responses 排除决策、嵌入、生图与重排协议模型；决策/嵌入/生图/重排入口只保留各自协议族模型。
//
// down 候选（IsDownstream=true、Protocols 为空集合）不承载协议族，对所有入口放行；
// 递归解析后它自己的候选集再按 kind 过滤，因此入口协议口径一致。
func candidatesForKind(pool []model.Candidate, kind IngressKind) []model.Candidate {
	out := make([]model.Candidate, 0, len(pool))
	for _, c := range pool {
		if c.IsDownstream {
			out = append(out, c)
			continue
		}
		if protocolMatchesKind(c.Protocols, kind) {
			out = append(out, c)
		}
	}
	return out
}

// protocolMatchesKind 判定协议集合里是否有协议属于入口 kind 的候选口径。
func protocolMatchesKind(protocols []string, kind IngressKind) bool {
	switch kind {
	case KindDecision:
		return provider.HasProtocolFamily(protocols, provider.FamilyDecision)
	case KindEmbedding:
		return provider.HasProtocolFamily(protocols, provider.FamilyEmbedding)
	case KindImage:
		return provider.HasProtocolFamily(protocols, provider.FamilyImage)
	case KindRerank:
		return provider.HasProtocolFamily(protocols, provider.FamilyRerank)
	default:
		return provider.HasProtocolFamily(protocols, provider.FamilyChat)
	}
}

// candidatesKind 从候选集推断入口种类（预览契约里没有 kind 参数）：
// 全为决策 / 嵌入 / 生图 / 重排协议时按各自入口预览（混入其它族或 down 行时按 chat 入口），
// 与线上链的互斥过滤口径一致。
func candidatesKind(pool []model.Candidate) IngressKind {
	if len(pool) == 0 {
		return KindChat
	}
	var protocols []string
	for _, c := range pool {
		if c.IsDownstream {
			return KindChat
		}
		protocols = append(protocols, c.Protocols...)
	}
	return ingressKindForProtocols(protocols)
}

// ingressKindForProtocols 从一组叶子协议推断入口种类：全部属于同一族时取该族，
// 混合族或空集回退 chat。
func ingressKindForProtocols(protocols []string) IngressKind {
	all := func(family string) bool {
		for _, p := range protocols {
			if !provider.HasProtocolFamily([]string{p}, family) {
				return false
			}
		}
		return len(protocols) > 0
	}
	switch {
	case all(provider.FamilyDecision):
		return KindDecision
	case all(provider.FamilyEmbedding):
		return KindEmbedding
	case all(provider.FamilyImage):
		return KindImage
	case all(provider.FamilyRerank):
		return KindRerank
	default:
		return KindChat
	}
}

// extractUserText 抽出用于题面的对话文本。
//
// 返回 state 是喂给决策模型的文本（系统提示 + 最近对话），lastUser 是最后一条用户消息。
//
// 三条入口的任务背景位置不同，必须都覆盖：chat 在 messages 里（role=system/developer），
// Anthropic 在顶层 system（字符串或 content 块数组），Responses 在顶层 instructions。
// 只看 messages 会让非 chat 入口在「看不见角色设定」的情况下被迫路由——
// 角色设定恰恰决定任务难度（例如「你是资深代码审查员」加一句「谢谢」）。
func extractUserText(reqBody map[string]any) (state, lastUser string) {
	var parts []string

	// 顶层系统提示（Responses 的 instructions、Anthropic 的 system）。
	if s, ok := reqBody["instructions"].(string); ok && s != "" {
		parts = append(parts, s)
	}
	if sys, ok := reqBody["system"]; ok {
		if s := blockText(sys); s != "" {
			parts = append(parts, s)
		}
	}

	msgs, _ := reqBody["messages"].([]any)
	for _, raw := range msgs {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		text := blockText(msg["content"])
		switch role, _ := msg["role"].(string); role {
		case "system", "developer":
			if text != "" {
				parts = append(parts, text)
			}
		case "user":
			lastUser = text
			if text != "" {
				parts = append(parts, text)
			}
		}
	}

	return strings.Join(parts, "\n\n"), lastUser
}

// blockText 把 content / system 的两种形态（字符串、content 块数组）都抽成纯文本。
func blockText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, block := range t {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			if s, isStr := bm["text"].(string); isStr {
				b.WriteString(s)
			}
		}
		return b.String()
	}
	return ""
}

// buildChoices 把候选列表转成决策模型的 choice 选项（值 = 唯一候选键，描述 = 价格档与来源）。
//
// 只写相对档位、不写绝对数字：决策模型对绝对单价没有校准能力，
// 但它能把「最便宜/中等/最贵」和「这次任务够不够用」直接比较。
// 选项顺序与 priced 一致（已按价格升序）。
func buildChoices(priced []pricedCandidate) []provider.DecisionOption {
	keys := disambiguateKeys(priced)
	var known []int64
	for _, p := range priced {
		if p.ok {
			known = append(known, p.nanos)
		}
	}
	cheapest, priciest := int64(-1), int64(-1)
	for _, v := range known {
		if cheapest < 0 || v < cheapest {
			cheapest = v
		}
		if v > priciest {
			priciest = v
		}
	}
	out := make([]provider.DecisionOption, 0, len(priced))
	for _, p := range priced {
		out = append(out, provider.DecisionOption{
			Value:       keys[p.candidate.ProviderModelID],
			Description: describeCandidate(p, cheapest, priciest),
		})
	}
	return out
}

// candidateKey 是决策模型回传时用于识别候选的键，必须在候选集内**唯一**。
//
// 优先用 model_id（决策模型对语义名更稳）；同名绑定（同一 model_id 来自不同 provider）
// 追加 provider 消歧。绝不用 ModelName：它只是展示名，允许重复，用作 map 键会让同名
// 候选互相覆盖，决策模型也就永远选不到被覆盖的那个。
func candidateKey(c model.Candidate) string {
	// down 候选（ModelID 恒为空）用 "down:<id>" 作为唯一键：模型 ID 为空时若退到 ModelName
	// 会与真实模型名撞键，且递归解析前必须先识别它是 down 行。
	if c.IsDownstream {
		return "down:" + strconv.Itoa(int(c.DownstreamID))
	}
	base := c.ModelID
	if base == "" {
		base = c.ModelName
	}
	if base == "" {
		return fmt.Sprintf("model-%d", c.ProviderModelID)
	}
	return base
}

// disambiguateKeys 在发现键冲突时为冲突项追加 provider 后缀，保证每个候选都能被单独选中。
func disambiguateKeys(priced []pricedCandidate) map[uint]string {
	count := make(map[string]int, len(priced))
	for _, p := range priced {
		count[candidateKey(p.candidate)]++
	}
	out := make(map[uint]string, len(priced))
	for _, p := range priced {
		k := candidateKey(p.candidate)
		if count[k] > 1 {
			k = k + "@" + p.candidate.Provider
		}
		out[p.candidate.ProviderModelID] = k
	}
	return out
}

// describeCandidate 生成单个候选的描述：价格档 + 上下文/能力提示。
func describeCandidate(p pricedCandidate, cheapest, priciest int64) string {
	var b strings.Builder
	switch {
	case !p.ok:
		// 价格未知优先判定：否则「只有一个候选有价」时会被误描述成「唯一已定价候选」，
		// 决策模型就看不到「其余候选价格不明」这一信息。
		b.WriteString("price unknown")
	case cheapest >= 0 && cheapest == priciest:
		b.WriteString("only priced candidate")
	case p.nanos == cheapest:
		b.WriteString("cheapest available")
	case p.nanos == priciest:
		b.WriteString("most expensive")
	default:
		b.WriteString("medium price")
	}
	if p.candidate.Provider != "" {
		b.WriteString("; provider " + p.candidate.Provider)
	}
	return b.String()
}

// pickCheapest 返回已定价候选中比价标量（CostNanos）最小者；无已定价候选时退回第一个（按候选集顺序）。
//
// 这是层内比价的落点：在指定层级模型池内选最便宜的候选。
func pickCheapest(priced []pricedCandidate) model.Candidate {
	var best *pricedCandidate
	for i := range priced {
		p := &priced[i]
		if !p.ok {
			continue
		}
		if best == nil || p.nanos < best.nanos {
			best = p
		}
	}
	if best != nil {
		return best.candidate
	}
	return priced[0].candidate
}

// resolveAutoChoice 把决策模型返回的候选键解析回候选；未命中返回 ok=false。
//
// 以随题面下发的 options 为准（键已消歧），再退化到裸 model_id：少数模型会回
// 更短的语义名，只要在候选集内唯一仍可接受。
func resolveAutoChoice(priced []pricedCandidate, options []provider.DecisionOption, choice string) (model.Candidate, bool) {
	choice = strings.TrimSpace(choice)
	if choice == "" {
		return model.Candidate{}, false
	}
	// 第一轮：按题面下发的键精确匹配（消歧后的键优先）。
	keys := disambiguateKeys(priced)
	for i, o := range options {
		if strings.EqualFold(o.Value, choice) && i < len(priced) {
			return priced[i].candidate, true
		}
	}
	for _, p := range priced {
		if strings.EqualFold(keys[p.candidate.ProviderModelID], choice) {
			return p.candidate, true
		}
	}
	// 第二轮：裸 model_id，仅在候选集内唯一时采信。
	var target model.Candidate
	hits := 0
	for _, p := range priced {
		if strings.EqualFold(p.candidate.ModelID, choice) {
			target = p.candidate
			hits++
		}
	}
	if hits == 1 {
		return target, true
	}
	return model.Candidate{}, false
}

// marshalAutoState 把对话文本编成决策协议的 state（JSON 字符串）。
func marshalAutoState(text string) json.RawMessage {
	b, _ := json.Marshal(text)
	return json.RawMessage(b)
}

// autoNow 是时钟注入点：取价与熔断都按它判定当前时刻，测试可替换。
var autoNow = time.Now

// requestShape 把某个入口的请求体归一成策略可见的形态。
//
// 三条入口的字段布局不同（chat 用 messages，Anthropic 用顶层 system，
// Responses 用 instructions），这里一次性抹平，策略只面对 RequestShape。
func requestShape(reqBody map[string]any) RequestShape {
	_, lastUser := extractUserText(reqBody)
	msgCount := 0
	if msgs, ok := reqBody["messages"].([]any); ok {
		msgCount = len(msgs)
	}
	streaming, _ := reqBody["stream"].(bool)
	return RequestShape{
		SystemPrompt:     systemPromptText(reqBody),
		LastUser:         lastUser,
		MessageCount:     msgCount,
		Streaming:        streaming,
		TPMReserveTokens: int(reserveTokens(reqBody)),
	}
}

// requestShapeForKind 在 requestShape 的既有字段之上补抽 LatestAsk（最新人类输入）。
//
// kind 只有 chat 入口才把 Responses 原生的 input 当人类输入：嵌入/生图/重排入口的
// input 是各自的业务载荷，不能当成人输入。
func requestShapeForKind(reqBody map[string]any, kind IngressKind) RequestShape {
	shape := requestShape(reqBody)
	shape.LatestAsk = latestHumanAsk(reqBody, kind)
	return shape
}

// latestHumanAsk 抽取最新人类输入文本（用于 keyword / llm 策略与 Responses 决策题面）。
//
// 口径（设计 §3.3）：
//  1. 有 messages（chat / Anthropic 转 OpenAI 后、以及预览的 chat 形状）时，取最后一条
//     humanText 非空的 role=user 消息文本（只取 text / input_text 块、跳过 tool_result、
//     剥离完整 reminder 块）；找不到返回 ""（不回退到 input）。
//  2. 没有 messages、且 kind == KindChat、且有 input（Responses 原生形状）时：字符串 input
//     同样按 humanText 取文本；item 数组取最后一条 type 为空或 "message" 且 role=user、
//     humanText 非空的 item 的 content，其余 item（function_call / function_call_output / 推理等）跳过。
//  3. 其余（含嵌入/生图/重排入口的 input）返回 ""。
//
// 实现委托 latestHumanAskWithOrdinal（正向遍历时记录最新一条并统计提问序号），结果与旧实现一致。
func latestHumanAsk(reqBody map[string]any, kind IngressKind) string {
	text, _ := latestHumanAskWithOrdinal(reqBody, kind)
	return text
}

// systemPromptText 抽取系统提示。
//
// 两个来源都要看：Responses 的 instructions 与 Anthropic 的顶层 system 是入口原生位置；
// 而 Anthropic 入口会在路由之前把 system 转成 messages 里的 role=system 条目
// （anthropicRequestToOpenAI），所以 messages 里的 system/developer 也算系统提示。
func systemPromptText(reqBody map[string]any) string {
	if s, ok := reqBody["instructions"].(string); ok && s != "" {
		return s
	}
	if sys, ok := reqBody["system"]; ok {
		if s := blockText(sys); s != "" {
			return s
		}
	}
	var parts []string
	if msgs, ok := reqBody["messages"].([]any); ok {
		for _, raw := range msgs {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			role, _ := msg["role"].(string)
			if role != "system" && role != "developer" {
				continue
			}
			if s := blockText(msg["content"]); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}
