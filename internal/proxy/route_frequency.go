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

// 本文件是路由分类频率的纯函数工具：请求键解析与「最新一轮是否新的真人提问」判定。
// 不修改既有 extractUserText / blockText，也不影响任何现有行为。

import (
	"log/slog"
	"net/http"
	"strings"
)

// routeSessionKey 按优先级解析会话键：X-Conversation-ID → x-deepseek-harness-session-id。
// 空/超长/规范化后为空返回 ""。
// 超长的第一个头直接返回 ""，不再尝试备选头（按计划口径：超长必须忽略而非截断共享，
// 也不退到另一个头改变会话口径）。
func routeSessionKey(r *http.Request) string {
	if r == nil {
		return ""
	}
	for _, header := range []string{"X-Conversation-ID", "x-deepseek-harness-session-id"} {
		id := strings.TrimSpace(r.Header.Get(header))
		if id == "" {
			continue
		}
		if len(id) > maxSessionIDLen {
			slog.Warn("routing session id too long, ignored", "header", header, "length", len(id))
			return ""
		}
		return id
	}
	return ""
}

// routeTurnRequestID 返回 X-Conversation-Request-ID（空则 ""）。
func routeTurnRequestID(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get("X-Conversation-Request-ID"))
}

// newestTurnIsHumanAsk 判定最新活动消息是否新的真人提问。
// 使用 resolveRouter 的 reqBody（已转换的统一形态）。
func newestTurnIsHumanAsk(reqBody map[string]any) bool {
	msgs, _ := reqBody["messages"].([]any)

	// 从后往前找最新活动消息：非 system/developer，且不是「只有 reminder 块的 user 消息」。
	newestActivity := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		msg, ok := msgs[i].(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "system" || role == "developer" {
			continue
		}
		if role == "user" && isReminderOnly(msg["content"]) {
			continue
		}
		newestActivity = i
		break
	}
	if newestActivity < 0 {
		return false
	}

	// 从后往前找最新真人提问：role=user 且剥掉 reminder 后的文本非空。
	for i := len(msgs) - 1; i >= 0; i-- {
		msg, ok := msgs[i].(map[string]any)
		if !ok {
			continue
		}
		if role, _ := msg["role"].(string); role != "user" {
			continue
		}
		if humanText(msg["content"]) != "" {
			return i == newestActivity
		}
	}
	return false
}

// isReminderOnly 报告 content 是否只含 <system-reminder> 块：
// 抽取 humanText 后为空且内容确为 reminder 块数组（或字符串）形态。
// 「只含 reminder」的精确口径：仅 text 块，且每个块都含（完整或不闭合的）
// <system-reminder> 开标签、无其它文本块；一旦出现 tool_result 等非文本块，
// 即使用户消息里同时带 reminder 文本块也**不是** reminder-only（刻意如此，
// 测试断言：这种 user 消息视为活动消息，不当 reminder 跳过）。
func isReminderOnly(content any) bool {
	if humanText(content) != "" {
		return false
	}
	switch t := content.(type) {
	case string:
		return strings.Contains(strings.ToLower(t), "<system-reminder>")
	case []any:
		hasReminder := false
		for _, block := range t {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := bm["type"].(string)
			if typ != "text" {
				// tool_result 等非文本块不是 reminder，说明这也不是「只有 reminder」的消息。
				return false
			}
			s, _ := bm["text"].(string)
			if strings.Contains(strings.ToLower(s), "<system-reminder>") {
				hasReminder = true
			} else if s != "" {
				return false
			}
		}
		return hasReminder
	}
	return false
}

// humanText 抽取人类输入文本：只取 text / input_text 块，剥掉完整 reminder 块再 TrimSpace。
func humanText(content any) string {
	var text string
	switch t := content.(type) {
	case string:
		text = t
	case []any:
		var b strings.Builder
		for _, block := range t {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := bm["type"].(string)
			if typ != "text" && typ != "input_text" {
				continue
			}
			if s, ok := bm["text"].(string); ok {
				b.WriteString(s)
			}
		}
		text = b.String()
	default:
		return ""
	}
	return strings.TrimSpace(stripSystemReminders(text))
}

const (
	reminderOpenTag  = "<system-reminder>"
	reminderCloseTag = "</system-reminder>"
)

// stripSystemReminders 删除成对的 <system-reminder>...</system-reminder> 块。
// 标签 ASCII 大小写不敏感；不闭合的开标签保留原文，块外文本保留。
func stripSystemReminders(s string) string {
	lower := strings.ToLower(s)
	var b strings.Builder
	i := 0
	for i < len(s) {
		open := strings.Index(lower[i:], reminderOpenTag)
		if open < 0 {
			b.WriteString(s[i:])
			break
		}
		open += i
		// 写块外文本（原样保留大小写）。
		b.WriteString(s[i:open])
		bodyStart := open + len(reminderOpenTag)
		closeIdx := strings.Index(lower[bodyStart:], reminderCloseTag)
		if closeIdx < 0 {
			// 不闭合的开标签：保留原文剩余部分。
			b.WriteString(s[open:])
			break
		}
		i = bodyStart + closeIdx + len(reminderCloseTag)
	}
	return b.String()
}
