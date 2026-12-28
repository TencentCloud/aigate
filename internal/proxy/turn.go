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

// 本文件是轮次判定的纯函数与每请求上下文持有者：请求头优先分组，其次会话标识 + 最新真人
// 提问（含提问序号）推断（dsh 请求按 DSH 的轮次语义识别会话与开轮消息），否则生成随机的
// 单条请求轮次键。只被用量记账消费，不影响路由行为。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// turnSourceHeader 表示轮次键来自请求头 X-Conversation-Request-ID 的精确分组。
	turnSourceHeader = "header"
	// turnSourceInferred 表示轮次键来自会话标识 + 最新真人提问及其序号的推断。
	turnSourceInferred = "inferred"
)

// turnInfo 是一次请求的轮次判定结果：Key 为 64 位小写十六进制分组键（单条请求也非空）；
// Source 为 header / inferred / 空（单条）；TurnID 仅 header 来源有值。
type turnInfo struct {
	Key    string
	Source string
	TurnID string
}

// turnRecorder 是每请求的轮次结果持有者，挂在 context 上供后续记账读取。
// 互斥锁保护写入与并发读取（后台/流式协程可能在请求处理中途读取）。
type turnRecorder struct {
	mu   sync.Mutex
	info turnInfo
}

// turnHeaderKey 是 turnRecorder 的 context 键（空结构体避免跨包冲突）。
type turnHeaderKey struct{}

// turnInfoContextKey 是 withTurnInfo 注入固定轮次结果的 context 键。
type turnInfoContextKey struct{}

// computeTurnInfo 按优先级判定一次请求的轮次：
//  1. X-Conversation-Request-ID 去空白后非空且不超长 → header 精确分组；
//  2. 仅 chat 形态入口、非 Responses 有状态续接、会话标识非空：DSH 请求按会话与开轮消息
//     推断（忽略 DSH 注入消息，辅助请求按单条），其余请求按最新真人提问推断
//     → inferred 推断分组（ident = sha256(开轮消息/最新真人提问文本) + ":" + 序号）；
//  3. 其余 → 单条：Source/TurnID 为空、Key 为随机每请求键。
func computeTurnInfo(r *http.Request, apiKeyID uint, kind IngressKind, reqBody map[string]any) turnInfo {
	if id := turnHeaderID(r); id != "" {
		return turnInfo{
			Key:    turnGroupKey(apiKeyID, routeSessionKey(r), turnSourceHeader, id),
			Source: turnSourceHeader,
			TurnID: id,
		}
	}
	if kind == KindChat && !isStatefulResponsesRequest(r, reqBody) {
		if isDSHRequest(r) {
			session := routeSessionKey(r)
			if session == "" {
				session = dshSessionKey(r, reqBody)
			}
			if session != "" {
				if ident, ok := dshTurnIdentity(reqBody, kind); ok {
					return turnInfo{
						Key:    turnGroupKey(apiKeyID, session, turnSourceInferred, ident),
						Source: turnSourceInferred,
					}
				}
			}
			return turnInfo{Key: newSingleTurnKey()}
		}
		if session := routeSessionKey(r); session != "" {
			if text, ordinal := latestHumanAskWithOrdinal(reqBody, kind); text != "" {
				sum := sha256.Sum256([]byte(text))
				ident := hex.EncodeToString(sum[:]) + ":" + strconv.Itoa(ordinal)
				return turnInfo{
					Key:    turnGroupKey(apiKeyID, session, turnSourceInferred, ident),
					Source: turnSourceInferred,
				}
			}
		}
	}
	return turnInfo{Key: newSingleTurnKey()}
}

// isDSHRequest 报告请求是否来自 DSH（User-Agent 产品 token 为 deepseek-harness 或 dsh，
// 与 agentua 默认规则的判定一致）。
func isDSHRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	ua := strings.ToLower(strings.TrimSpace(r.UserAgent()))
	return hasProductToken(ua, "deepseek-harness") || hasProductToken(ua, "dsh")
}

// hasProductToken 判断小写 User-Agent 是否以指定产品 token 开头且后接分隔符或结尾。
func hasProductToken(ua, product string) bool {
	if !strings.HasPrefix(ua, product) {
		return false
	}
	if len(ua) == len(product) {
		return true
	}
	switch ua[len(product)] {
	case '-', '_', '/', ';', '(', ' ':
		return true
	}
	return false
}

// dshSessionKey 从 DSH 实际发送会话标识的位置解析会话键：优先既有会话头（X-Conversation-ID、
// x-deepseek-harness-session-id），其次 pi-ai 会话亲和头（session-id / session_id /
// x-client-request-id / x-session-id），最后请求体 prompt_cache_key。
func dshSessionKey(r *http.Request, reqBody map[string]any) string {
	if r == nil {
		return ""
	}
	for _, header := range []string{"session-id", "session_id", "x-client-request-id", "x-session-id"} {
		id := strings.TrimSpace(r.Header.Get(header))
		if id == "" {
			continue
		}
		if len(id) > maxSessionIDLen {
			return ""
		}
		return id
	}
	if key, ok := reqBody["prompt_cache_key"].(string); ok {
		id := strings.TrimSpace(key)
		if id != "" && len(id) <= maxSessionIDLen {
			return id
		}
	}
	return ""
}

// dshTurnIdentity 按 DSH 的轮次语义从请求体提取轮次标识：忽略 DSH 注入的上下文与辅助请求，
// 以「开轮消息」（真人消息，或出现在模型最终回复之后、未被工具调用接续的 DSH 通知/代理消息）
// 为轮次起点；标识为最新开轮消息文本哈希 + 开轮序号。返回 false 表示该请求无法归入轮次
// （如会话标题、修复摘要、压缩摘要等辅助请求）。
func dshTurnIdentity(reqBody map[string]any, kind IngressKind) (string, bool) {
	openerText := ""
	openerCount := 0
	sawCompaction := false
	seenAssistant := false
	pendingTool := false
	consider := func(content any) {
		text := humanText(content)
		if text == "" {
			return
		}
		if strings.HasPrefix(text, dshCompactionInstructionPrefix) {
			sawCompaction = true
			return
		}
		switch dshUserTextKind(text) {
		case dshUserContext, dshUserAuxiliary:
			return
		case dshUserNotice:
			if seenAssistant && pendingTool {
				return
			}
		}
		openerText = text
		openerCount++
	}
	if msgs, ok := reqBody["messages"].([]any); ok {
		for _, raw := range msgs {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			role, _ := msg["role"].(string)
			switch role {
			case "assistant":
				seenAssistant = true
				pendingTool = messageHasToolCall(msg)
			case "user":
				consider(msg["content"])
			}
		}
	} else if kind == KindChat {
		if input, ok := reqBody["input"]; ok {
			switch t := input.(type) {
			case string:
				consider(t)
			case []any:
				for _, raw := range t {
					item, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					typ, _ := item["type"].(string)
					switch typ {
					case "function_call":
						seenAssistant = true
						pendingTool = true
						continue
					case "function_call_output":
						continue
					}
					role, _ := item["role"].(string)
					switch role {
					case "assistant":
						seenAssistant = true
						pendingTool = false
					case "user":
						consider(item["content"])
					}
				}
			}
		}
	}
	if sawCompaction || openerCount == 0 {
		return "", false
	}
	sum := sha256.Sum256([]byte(openerText))
	return hex.EncodeToString(sum[:]) + ":" + strconv.Itoa(openerCount), true
}

// messageHasToolCall 报告 messages 形态的 assistant 消息是否包含工具调用（OpenAI tool_calls
// 或 Anthropic tool_use 块）。
func messageHasToolCall(msg map[string]any) bool {
	if calls, ok := msg["tool_calls"].([]any); ok && len(calls) > 0 {
		return true
	}
	blocks, ok := msg["content"].([]any)
	if !ok {
		return false
	}
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if typ, _ := block["type"].(string); typ == "tool_use" {
			return true
		}
	}
	return false
}

// DSH 注入消息的分类：上下文、通知/代理消息、辅助请求与真人消息。
const (
	dshUserHuman = iota
	dshUserContext
	dshUserNotice
	dshUserAuxiliary
)

// DSH 注入的上下文消息前缀（system-reminder 块外的其余形态）。
var dshUserContextPrefixes = []string{
	"<skill_content",
	"<hindsight_",
	"<wenyuan_",
	"Current runtime context. This snapshot supersedes earlier runtime-context snapshots.",
	"Time sampled while preparing turn ",
}

// DSH 注入的通知/代理消息前缀：非真人来源，但在模型最终回复之后出现时可以开启新轮。
var dshUserNoticePrefixes = []string{
	"Background subagent ",
	"background job ",
	"The working directory changed from ",
	"This is an automatically generated checkpoint condensing an earlier span of the conversation",
	"[model changed: ",
	"The user changed the approval policy from ",
	"The approval policy changed from ",
	"You are repeating the exact same tool call with identical arguments.",
	"The Harness was restarted while you were working in this session. The user wants you to continue ",
	"<goal_round>",
	"Team message from ",
}

// DSH 辅助模型请求的指令前缀：不属用户提问；会话标题、修复摘要等无对话历史的请求不归轮。
var dshUserAuxiliaryPrefixes = []string{
	"Write a Timeline report for ",
	"Repair the draft to meet the format and writing rules.",
	"Generate the session title from this JSON array of human messages:",
}

// dshCompactionInstructionPrefix 是 DSH 压缩摘要请求的最后一条用户指令；压缩请求按单条处理。
const dshCompactionInstructionPrefix = "You are performing a CONTEXT CHECKPOINT COMPACTION."

// dshUserTextKind 按 DSH 注入消息形态对一条用户消息文本分类（HTTP 请求体不含 message source，
// 只能按 DSH 渲染出的消息前缀识别）；未匹配任何注入形态的视为真人消息。
func dshUserTextKind(text string) int {
	for _, prefix := range dshUserContextPrefixes {
		if strings.HasPrefix(text, prefix) {
			return dshUserContext
		}
	}
	for _, prefix := range dshUserAuxiliaryPrefixes {
		if strings.HasPrefix(text, prefix) {
			return dshUserAuxiliary
		}
	}
	for _, prefix := range dshUserNoticePrefixes {
		if strings.HasPrefix(text, prefix) {
			return dshUserNotice
		}
	}
	if strings.HasPrefix(text, "The working directory ") && strings.Contains(text, " is unavailable. The working directory is now ") {
		return dshUserNotice
	}
	for _, prefix := range []string{"Agent ", "Session "} {
		if !strings.HasPrefix(text, prefix) {
			continue
		}
		rest := text[len(prefix):]
		if i := strings.Index(rest, " sent a message: "); i >= 0 && i <= 128 {
			return dshUserNotice
		}
	}
	return dshUserHuman
}

// isStatefulResponsesRequest 报告请求是否为 Responses 仅凭 previous_response_id /
// conversation 续接的形态。规格 §3 把这类请求列为非目标：无轮次头时按单条，
// 既不从原始请求体推断，也不使用服务端合并后的历史。
func isStatefulResponsesRequest(r *http.Request, reqBody map[string]any) bool {
	if r == nil || ingressFormat(r) != ingressResponses {
		return false
	}
	previousID, conversationID := responsesContinuationFields(reqBody)
	return previousID != "" || conversationID != ""
}

// latestHumanAskWithOrdinal 抽取最新人类输入文本及其提问序号（到该消息为止含自身的
// 非空真人提问条数）。抽取口径与 latestHumanAsk 完全一致：
//  1. 有 messages（对所有 kind 生效）时，取文本非空的 role=user 消息中最后一条的文本，
//     序号为到它为止（含）的非空真人提问条数；humanText 只取 text / input_text 块、
//     跳过 tool_result、剥离完整 reminder 块；找不到返回 ("", 0)（不回退到 input）。
//  2. 没有 messages、且 kind == KindChat、且有 input（Responses 原生形状）时：字符串 input
//     按 humanText 取文本、序号 1；item 数组取 type 为空或 "message" 且 role=user 的 item 中
//     文本非空的最后一条，content 同样按 humanText 取文本，其余 item 跳过。
//  3. 其余（含嵌入/生图/重排入口的 input）返回 ("", 0)。
func latestHumanAskWithOrdinal(reqBody map[string]any, kind IngressKind) (text string, ordinal int) {
	if msgs, ok := reqBody["messages"].([]any); ok {
		for _, raw := range msgs {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if role, _ := msg["role"].(string); role != "user" {
				continue
			}
			t := humanText(msg["content"])
			if t == "" {
				continue
			}
			ordinal++
			text = t
		}
		return text, ordinal
	}
	if kind != KindChat {
		return "", 0
	}
	input, ok := reqBody["input"]
	if !ok {
		return "", 0
	}
	switch t := input.(type) {
	case string:
		if s := humanText(t); s != "" {
			return s, 1
		}
	case []any:
		for _, raw := range t {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if typ, _ := item["type"].(string); typ != "" && typ != "message" {
				continue
			}
			if role, _ := item["role"].(string); role != "user" {
				continue
			}
			s := humanText(item["content"])
			if s == "" {
				continue
			}
			ordinal++
			text = s
		}
	}
	return text, ordinal
}

// turnGroupKey 计算分组轮次键：JSON 数组 [apiKeyID, sessionKey, source, ident] 的 SHA-256
// 小写十六进制（64 字符）。JSON 数组编码避免字段拼接歧义。
func turnGroupKey(apiKeyID uint, sessionKey, source, ident string) string {
	// 元素均为 JSON 基础类型，Marshal 不会失败。
	payload, _ := json.Marshal([]any{apiKeyID, sessionKey, source, ident})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// singleTurnCounter 是 crypto/rand 失败时兜底键的原子计数器。
var singleTurnCounter atomic.Uint64

// newSingleTurnKey 生成单条请求的随机轮次键（32 字节小写十六进制）。
// crypto/rand 失败时退化为时间戳 + 原子计数器的 SHA-256。
func newSingleTurnKey() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d", time.Now().UnixNano(), singleTurnCounter.Add(1))))
	return hex.EncodeToString(sum[:])
}

// turnHeaderID 返回可用的外部轮次 ID：X-Conversation-Request-ID 去空白后非空且不超长，
// 否则返回 ""（超长忽略，不退到其他字段）。
func turnHeaderID(r *http.Request) string {
	id := routeTurnRequestID(r)
	if id == "" || len(id) > maxSessionIDLen {
		return ""
	}
	return id
}

// withTurnRecorder 把每请求的轮次持有者挂到 context 上。
func withTurnRecorder(ctx context.Context, rec *turnRecorder) context.Context {
	return context.WithValue(ctx, turnHeaderKey{}, rec)
}

// withTurnInfo 把固定的轮次结果挂到 context 上（后台任务脱离请求链后恢复用）。
func withTurnInfo(ctx context.Context, info turnInfo) context.Context {
	return context.WithValue(ctx, turnInfoContextKey{}, info)
}

// recordTurnInfo 判定并写入当前请求的轮次结果。未挂载持有者或已有结果时为空操作：
// chat 系入口在刚解析完原始请求体时先记录；resolve 阶段只用于非 chat 入口补记录，
// 不得用改写/转换/历史合并后的 body 覆盖已有结果。
func recordTurnInfo(ctx context.Context, r *http.Request, apiKeyID uint, kind IngressKind, reqBody map[string]any) {
	if ctx == nil {
		return
	}
	rec, ok := ctx.Value(turnHeaderKey{}).(*turnRecorder)
	if !ok || rec == nil {
		return
	}
	rec.mu.Lock()
	if rec.info.Key != "" {
		rec.mu.Unlock()
		return
	}
	rec.mu.Unlock()
	info := computeTurnInfo(r, apiKeyID, kind, reqBody)
	rec.mu.Lock()
	if rec.info.Key == "" {
		rec.info = info
	}
	rec.mu.Unlock()
}

// turnInfoFromContext 读取当前请求的轮次结果：持有者优先（活跃请求由 recordTurnInfo 更新），
// 没有持有者时读取 withTurnInfo 注入的固定值；都未挂载返回零值。
func turnInfoFromContext(ctx context.Context) turnInfo {
	if ctx == nil {
		return turnInfo{}
	}
	if rec, ok := ctx.Value(turnHeaderKey{}).(*turnRecorder); ok && rec != nil {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return rec.info
	}
	if info, ok := ctx.Value(turnInfoContextKey{}).(turnInfo); ok {
		return info
	}
	return turnInfo{}
}
