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

package agentcontext

// RewritePrompt 按协议规则原地改写请求 body；发生任何改写时返回 true。
// 无法定位目标或目标类型不受支持时保持原样。
func RewritePrompt(route Route, body map[string]any, cfg Config) bool {
	if body == nil {
		return false
	}
	switch route {
	case RouteChat:
		return rewriteChat(body, cfg)
	case RouteAnthropic:
		return rewriteAnthropic(body, cfg)
	case RouteResponses:
		return rewriteResponses(body, cfg)
	default:
		return false
	}
}

// rewriteChat 处理 OpenAI Chat Completions：system 操作只作用于 messages 开头
// 连续 system/developer 消息，user suffix 只作用于最后一条 user 消息。
func rewriteChat(body map[string]any, cfg Config) bool {
	messages, ok := body["messages"].([]any)
	if !ok {
		return false
	}
	changed := false
	text := cfg.Prompt.System.Text
	switch normalizeMode(cfg.Prompt.System.Mode) {
	case ModeAppend:
		if text != "" {
			changed = appendLeadingSystem(body, messages, text)
		}
	case ModeReplace:
		if text != "" {
			leading := leadingSystemCount(messages)
			next := make([]any, 0, len(messages)-leading+1)
			next = append(next, map[string]any{"role": "system", "content": text})
			next = append(next, messages[leading:]...)
			body["messages"] = next
			changed = true
		}
	case ModeClear:
		if leading := leadingSystemCount(messages); leading > 0 {
			body["messages"] = messages[leading:]
			changed = true
		}
	}
	messages, _ = body["messages"].([]any)
	if suffix := cfg.Prompt.UserMessageSuffix; suffix != "" {
		if rewriteLastUserSuffix(messages, "text", suffix) {
			changed = true
		}
	}
	return changed
}

// appendLeadingSystem 把 text 追加到最后一个开头系统消息；没有开头系统消息时
// 在最前面新建一条 system 消息。
func appendLeadingSystem(body map[string]any, messages []any, text string) bool {
	leading := leadingSystemCount(messages)
	if leading == 0 {
		system := map[string]any{"role": "system", "content": text}
		body["messages"] = append([]any{system}, messages...)
		return true
	}
	last, ok := messages[leading-1].(map[string]any)
	if !ok {
		return false
	}
	content, ok := appendTextContent(last["content"], "text", text)
	if !ok {
		return false
	}
	last["content"] = content
	return true
}

// leadingSystemCount 返回 messages 开头连续 role 为 system/developer 的消息数。
func leadingSystemCount(messages []any) int {
	n := 0
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			break
		}
		role, _ := msg["role"].(string)
		if role != "system" && role != "developer" {
			break
		}
		n++
	}
	return n
}

// rewriteAnthropic 处理 Anthropic Messages：system 位于顶层字段，
// user suffix 只作用于最后一条 user 消息。
func rewriteAnthropic(body map[string]any, cfg Config) bool {
	changed := false
	text := cfg.Prompt.System.Text
	switch normalizeMode(cfg.Prompt.System.Mode) {
	case ModeAppend:
		if text != "" {
			if raw, exists := body["system"]; exists {
				if content, ok := appendTextContent(raw, "text", text); ok {
					body["system"] = content
					changed = true
				}
			} else {
				body["system"] = text
				changed = true
			}
		}
	case ModeReplace:
		if text != "" {
			body["system"] = text
			changed = true
		}
	case ModeClear:
		if _, exists := body["system"]; exists {
			delete(body, "system")
			changed = true
		}
	}
	if suffix := cfg.Prompt.UserMessageSuffix; suffix != "" {
		if messages, ok := body["messages"].([]any); ok && rewriteLastUserSuffix(messages, "text", suffix) {
			changed = true
		}
	}
	return changed
}

// rewriteResponses 处理 OpenAI Responses：system 位于顶层 instructions，
// user suffix 支持纯字符串 input 或 item 数组。
func rewriteResponses(body map[string]any, cfg Config) bool {
	changed := false
	text := cfg.Prompt.System.Text
	switch normalizeMode(cfg.Prompt.System.Mode) {
	case ModeAppend:
		if text != "" {
			if raw, exists := body["instructions"]; exists {
				if instructions, ok := raw.(string); ok {
					body["instructions"] = instructions + "\n\n" + text
					changed = true
				}
			} else {
				body["instructions"] = text
				changed = true
			}
		}
	case ModeReplace:
		if text != "" {
			body["instructions"] = text
			changed = true
		}
	case ModeClear:
		if _, exists := body["instructions"]; exists {
			delete(body, "instructions")
			changed = true
		}
	}
	if suffix := cfg.Prompt.UserMessageSuffix; suffix != "" {
		switch input := body["input"].(type) {
		case string:
			body["input"] = input + "\n\n" + suffix
			changed = true
		case []any:
			if rewriteLastUserSuffix(input, "input_text", suffix) {
				changed = true
			}
		}
	}
	return changed
}

// rewriteLastUserSuffix 找到最后一条 role=user 的消息并追加文本内容块。
func rewriteLastUserSuffix(messages []any, blockType, suffix string) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		msg, ok := messages[i].(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "user" {
			continue
		}
		content, ok := appendTextContent(msg["content"], blockType, suffix)
		if !ok {
			return false
		}
		msg["content"] = content
		return true
	}
	return false
}

// appendTextContent 对字符串内容按空行拼接，对内容块数组在末尾追加文本块。
func appendTextContent(content any, blockType, text string) (any, bool) {
	switch v := content.(type) {
	case string:
		return v + "\n\n" + text, true
	case []any:
		return append(v, map[string]any{"type": blockType, "text": text}), true
	default:
		return content, false
	}
}

// normalizeMode 把缺省 mode 视为 keep。
func normalizeMode(mode string) string {
	if mode == "" {
		return ModeKeep
	}
	return mode
}
