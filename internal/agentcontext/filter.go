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

import "strings"

// RewriteRequest 先执行一期提示词改写，再按协议裁剪禁用工具、MCP 服务器与 skill 内容。
// 任一阶段发生改写即返回 true；所有修改只作用于调用方传入的 body。
func RewriteRequest(route Route, body map[string]any, cfg Config) bool {
	if body == nil {
		return false
	}
	promptChanged := RewritePrompt(route, body, cfg)
	filterChanged := filterRequest(route, body, cfg)
	return promptChanged || filterChanged
}

// filterRequest 按协议裁剪禁用工具、MCP 服务器与 skill 内容；发生改写返回 true。
func filterRequest(route Route, body map[string]any, cfg Config) bool {
	if body == nil {
		return false
	}
	filter := newDisabledFilter(cfg)
	switch route {
	case RouteChat:
		return filterChatRequest(body, filter)
	case RouteAnthropic:
		return filterAnthropicRequest(body, filter)
	case RouteResponses:
		return filterResponsesRequest(body, filter)
	default:
		return false
	}
}

// EmptyRequest 报告裁剪后请求是否已没有任何消息；仅三条对话路由有定义。
func EmptyRequest(route Route, body map[string]any) bool {
	if body == nil {
		return true
	}
	switch route {
	case RouteChat, RouteAnthropic:
		messages, ok := body["messages"].([]any)
		return !ok || len(messages) == 0
	case RouteResponses:
		input, exists := body["input"]
		if !exists || input == nil {
			return true
		}
		switch v := input.(type) {
		case string:
			return v == ""
		case []any:
			return len(v) == 0
		default:
			return true
		}
	default:
		return false
	}
}

// disabledFilter 是单次请求使用的禁用名单集合。
type disabledFilter struct {
	tools   map[string]struct{}
	servers map[string]struct{}
	skills  map[string]struct{}
}

func newDisabledFilter(cfg Config) disabledFilter {
	f := disabledFilter{
		tools:   make(map[string]struct{}),
		servers: make(map[string]struct{}),
		skills:  make(map[string]struct{}),
	}
	if cfg.Tools != nil {
		for _, name := range cfg.Tools.Disabled {
			f.tools[name] = struct{}{}
		}
	}
	if cfg.MCP != nil {
		for _, name := range cfg.MCP.DisabledServers {
			f.servers[name] = struct{}{}
		}
	}
	if cfg.Skills != nil {
		for _, name := range cfg.Skills.Disabled {
			f.skills[name] = struct{}{}
		}
	}
	return f
}

// matchTool 按工具规范名与 MCP 服务器名判断工具是否应被移除。
func (f disabledFilter) matchTool(name string) bool {
	if name == "" {
		return false
	}
	if _, ok := f.tools[name]; ok {
		return true
	}
	server, ok := toolMCPServer(name)
	if !ok {
		return false
	}
	_, drop := f.servers[server]
	return drop
}

func (f disabledFilter) matchServer(server string) bool {
	if server == "" {
		return false
	}
	_, ok := f.servers[server]
	return ok
}

// toolMCPServer 从扁平 MCP 工具名 mcp__<server>__<tool> 提取服务器名。
func toolMCPServer(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok || rest == "" {
		return "", false
	}
	if idx := strings.Index(rest, "__"); idx >= 0 {
		rest = rest[:idx]
	}
	if rest == "" {
		return "", false
	}
	return rest, true
}

func canonicalToolName(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + "__" + name
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// stripSkillContent 清理字符串或内容块数组中的 skill 标记；返回新值、是否变化
// 以及是否删除了禁用的 <skill_content> 内容块。
func stripSkillContent(content any, skills map[string]struct{}) (any, bool, bool) {
	if len(skills) == 0 {
		return content, false, false
	}
	switch v := content.(type) {
	case string:
		scan := scanSkillMarkup(v, skills)
		warnMalformedSkillMarkup(scan.malformed)
		if !scan.changed {
			return content, false, false
		}
		return scan.text, true, scan.removedSkillContent
	case []any:
		next, changed, removedSkillContent, malformed := scanSkillBlocks(v, skills)
		warnMalformedSkillMarkup(malformed)
		if !changed {
			return content, false, false
		}
		return next, true, removedSkillContent
	default:
		return content, false, false
	}
}

// stripSkillBlocks 清理内容块数组中带 text 字段的文本块，并移除清理后为空的块。
func stripSkillBlocks(blocks []any, skills map[string]struct{}) ([]any, bool) {
	kept, changed, _, malformed := scanSkillBlocks(blocks, skills)
	warnMalformedSkillMarkup(malformed)
	return kept, changed
}

func scanSkillBlocks(blocks []any, skills map[string]struct{}) (kept []any, changed, removedSkillContent bool, malformed int) {
	if len(skills) == 0 {
		return blocks, false, false, 0
	}
	kept = make([]any, 0, len(blocks))
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		text, ok := block["text"].(string)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		scan := scanSkillMarkup(text, skills)
		malformed += scan.malformed
		if !scan.changed {
			kept = append(kept, raw)
			continue
		}
		changed = true
		if scan.removedSkillContent {
			removedSkillContent = true
		}
		if strings.TrimSpace(scan.text) == "" {
			continue
		}
		block["text"] = scan.text
		kept = append(kept, raw)
	}
	if !changed {
		return blocks, false, false, malformed
	}
	return kept, true, removedSkillContent, malformed
}

func contentValueEmpty(content any) bool {
	switch v := content.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	default:
		return false
	}
}

// ===================== Chat Completions =====================

func filterChatRequest(body map[string]any, f disabledFilter) bool {
	changed := false

	if rawTools, ok := body["tools"].([]any); ok && len(rawTools) > 0 {
		kept := make([]any, 0, len(rawTools))
		removed := false
		for _, raw := range rawTools {
			tool, _ := raw.(map[string]any)
			if name := chatToolName(tool); name != "" && f.matchTool(name) {
				removed = true
				changed = true
				continue
			}
			kept = append(kept, raw)
		}
		if removed {
			if len(kept) == 0 {
				delete(body, "tools")
				delete(body, "tool_choice")
			} else {
				body["tools"] = kept
			}
		}
	}

	if rawFunctions, ok := body["functions"].([]any); ok && len(rawFunctions) > 0 {
		kept := make([]any, 0, len(rawFunctions))
		removed := false
		for _, raw := range rawFunctions {
			fn, _ := raw.(map[string]any)
			if name := stringField(fn, "name"); name != "" && f.matchTool(name) {
				removed = true
				changed = true
				continue
			}
			kept = append(kept, raw)
		}
		if removed {
			if len(kept) == 0 {
				delete(body, "functions")
				delete(body, "function_call")
			} else {
				body["functions"] = kept
			}
		}
	}

	if choice, ok := body["tool_choice"].(map[string]any); ok {
		if name := chatToolChoiceName(choice); name != "" && f.matchTool(name) {
			delete(body, "tool_choice")
			changed = true
		}
	}
	if call, ok := body["function_call"].(map[string]any); ok {
		if name := stringField(call, "name"); name != "" && f.matchTool(name) {
			delete(body, "function_call")
			changed = true
		}
	}

	messages, ok := body["messages"].([]any)
	if !ok {
		return changed
	}
	next, messagesChanged := filterChatMessages(messages, f)
	if messagesChanged {
		body["messages"] = next
		changed = true
	}
	return changed
}

func chatToolName(tool map[string]any) string {
	if fn, ok := tool["function"].(map[string]any); ok {
		return stringField(fn, "name")
	}
	if stringField(tool, "type") == "function" {
		return stringField(tool, "name")
	}
	return ""
}

func chatToolChoiceName(choice map[string]any) string {
	if fn, ok := choice["function"].(map[string]any); ok {
		if name := stringField(fn, "name"); name != "" {
			return name
		}
	}
	return stringField(choice, "name")
}

func chatToolCallName(call map[string]any) string {
	if fn, ok := call["function"].(map[string]any); ok {
		return stringField(fn, "name")
	}
	return stringField(call, "name")
}

func filterChatMessages(messages []any, f disabledFilter) ([]any, bool) {
	changed := false
	contentEmptied := make([]bool, len(messages))
	dropContent := make([]bool, len(messages))
	callDropped := make([]bool, len(messages))
	emptiedIDs := make(map[string]struct{})
	emptiedFunctions := make(map[string]struct{})

	for i, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		content, exists := msg["content"]
		if !exists {
			continue
		}
		next, contentChanged, removedSkillBlock := stripSkillContent(content, f.skills)
		if !contentChanged {
			continue
		}
		msg["content"] = next
		changed = true
		empty := contentValueEmpty(next)
		if empty {
			contentEmptied[i] = true
		}
		role := stringField(msg, "role")
		if role != "tool" && role != "function" {
			continue
		}
		if !removedSkillBlock && !empty {
			continue
		}
		dropContent[i] = true
		switch role {
		case "tool":
			if id := stringField(msg, "tool_call_id"); id != "" {
				emptiedIDs[id] = struct{}{}
			}
		case "function":
			if name := stringField(msg, "name"); name != "" {
				emptiedFunctions[name] = struct{}{}
			}
		}
	}

	for i, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok || stringField(msg, "role") != "assistant" {
			continue
		}
		if calls, ok := msg["tool_calls"].([]any); ok {
			kept := make([]any, 0, len(calls))
			removed := false
			for _, craw := range calls {
				call, ok := craw.(map[string]any)
				if !ok {
					kept = append(kept, craw)
					continue
				}
				name := chatToolCallName(call)
				id := stringField(call, "id")
				drop := name != "" && f.matchTool(name)
				if !drop && id != "" {
					_, drop = emptiedIDs[id]
				}
				if drop {
					removed = true
					changed = true
					if id != "" {
						emptiedIDs[id] = struct{}{}
					}
					continue
				}
				kept = append(kept, craw)
			}
			if removed {
				callDropped[i] = true
				if len(kept) == 0 {
					delete(msg, "tool_calls")
				} else {
					msg["tool_calls"] = kept
				}
			}
		}
		if call, ok := msg["function_call"].(map[string]any); ok {
			name := stringField(call, "name")
			drop := name != "" && f.matchTool(name)
			if !drop && name != "" {
				_, drop = emptiedFunctions[name]
			}
			if drop {
				delete(msg, "function_call")
				callDropped[i] = true
				changed = true
				if name != "" {
					emptiedFunctions[name] = struct{}{}
				}
			}
		}
	}

	out := make([]any, 0, len(messages))
	for i, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			out = append(out, raw)
			continue
		}
		role := stringField(msg, "role")
		if (role == "tool" || role == "function") && dropContent[i] {
			changed = true
			continue
		}
		if role == "tool" {
			if id := stringField(msg, "tool_call_id"); id != "" {
				if _, drop := emptiedIDs[id]; drop {
					changed = true
					continue
				}
			}
		}
		if role == "function" {
			if name := stringField(msg, "name"); name != "" {
				if _, drop := emptiedFunctions[name]; drop {
					changed = true
					continue
				}
			}
		}
		if contentEmptied[i] && (role != "assistant" || !hasChatCalls(msg)) {
			changed = true
			continue
		}
		if role == "assistant" && callDropped[i] && !hasChatCalls(msg) && !hasChatContent(msg) {
			changed = true
			continue
		}
		out = append(out, raw)
	}
	return out, changed
}

func hasChatCalls(msg map[string]any) bool {
	if calls, ok := msg["tool_calls"].([]any); ok && len(calls) > 0 {
		return true
	}
	if _, ok := msg["function_call"].(map[string]any); ok {
		return true
	}
	return false
}

func hasChatContent(msg map[string]any) bool {
	content, exists := msg["content"]
	if !exists {
		return false
	}
	return !contentValueEmpty(content)
}

// ===================== Anthropic Messages =====================

func filterAnthropicRequest(body map[string]any, f disabledFilter) bool {
	changed := false

	if rawTools, ok := body["tools"].([]any); ok && len(rawTools) > 0 {
		kept := make([]any, 0, len(rawTools))
		removed := false
		for _, raw := range rawTools {
			tool, _ := raw.(map[string]any)
			if name := stringField(tool, "name"); name != "" && f.matchTool(name) {
				removed = true
				changed = true
				continue
			}
			kept = append(kept, raw)
		}
		if removed {
			if len(kept) == 0 {
				delete(body, "tools")
				delete(body, "tool_choice")
			} else {
				body["tools"] = kept
			}
		}
	}

	if choice, ok := body["tool_choice"].(map[string]any); ok {
		if name := stringField(choice, "name"); name != "" && f.matchTool(name) {
			delete(body, "tool_choice")
			changed = true
		}
	}

	if rawSystem, exists := body["system"]; exists {
		switch v := rawSystem.(type) {
		case string:
			if next, ch := stripSkillMarkup(v, f.skills); ch {
				changed = true
				if strings.TrimSpace(next) == "" {
					delete(body, "system")
				} else {
					body["system"] = next
				}
			}
		case []any:
			if next, ch := stripSkillBlocks(v, f.skills); ch {
				changed = true
				if len(next) == 0 {
					delete(body, "system")
				} else {
					body["system"] = next
				}
			}
		}
	}

	messages, ok := body["messages"].([]any)
	if !ok {
		return changed
	}

	disabledUseIDs := make(map[string]struct{})
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		blocks, _ := msg["content"].([]any)
		for _, rb := range blocks {
			block, _ := rb.(map[string]any)
			if stringField(block, "type") != "tool_use" {
				continue
			}
			if name := stringField(block, "name"); name != "" && f.matchTool(name) {
				if id := stringField(block, "id"); id != "" {
					disabledUseIDs[id] = struct{}{}
				}
			}
		}
	}

	emptiedUseIDs := make(map[string]struct{})
	out, messagesChanged := filterAnthropicMessages(messages, f, disabledUseIDs, emptiedUseIDs)
	changed = changed || messagesChanged

	if len(emptiedUseIDs) > 0 {
		next := make([]any, 0, len(out))
		for _, raw := range out {
			msg, ok := raw.(map[string]any)
			if !ok {
				next = append(next, raw)
				continue
			}
			blocks, ok := msg["content"].([]any)
			if !ok {
				next = append(next, raw)
				continue
			}
			kept := make([]any, 0, len(blocks))
			msgChanged := false
			for _, rb := range blocks {
				block, _ := rb.(map[string]any)
				if stringField(block, "type") == "tool_use" {
					if id := stringField(block, "id"); id != "" {
						if _, drop := emptiedUseIDs[id]; drop {
							msgChanged = true
							changed = true
							continue
						}
					}
				}
				kept = append(kept, rb)
			}
			if !msgChanged {
				next = append(next, raw)
				continue
			}
			if len(kept) == 0 {
				continue
			}
			msg["content"] = kept
			next = append(next, raw)
		}
		out = next
	}

	body["messages"] = out
	return changed
}

func filterAnthropicMessages(messages []any, f disabledFilter, disabledUseIDs, emptiedUseIDs map[string]struct{}) ([]any, bool) {
	changed := false
	out := make([]any, 0, len(messages))
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			out = append(out, raw)
			continue
		}
		content, exists := msg["content"]
		if !exists {
			out = append(out, raw)
			continue
		}
		blocks, isBlocks := content.([]any)
		if !isBlocks {
			if text, ok := content.(string); ok {
				if next, ch := stripSkillMarkup(text, f.skills); ch {
					changed = true
					if strings.TrimSpace(next) == "" {
						continue
					}
					msg["content"] = next
				}
			}
			out = append(out, raw)
			continue
		}
		kept := make([]any, 0, len(blocks))
		msgChanged := false
		for _, rb := range blocks {
			block, ok := rb.(map[string]any)
			if !ok {
				kept = append(kept, rb)
				continue
			}
			switch stringField(block, "type") {
			case "tool_use":
				if name := stringField(block, "name"); name != "" && f.matchTool(name) {
					msgChanged = true
					continue
				}
			case "tool_result":
				if id := stringField(block, "tool_use_id"); id != "" {
					if _, drop := disabledUseIDs[id]; drop {
						msgChanged = true
						continue
					}
				}
				if rawContent, exists := block["content"]; exists {
					if next, ch, removedSkillBlock := stripSkillContent(rawContent, f.skills); ch {
						msgChanged = true
						if removedSkillBlock || contentValueEmpty(next) {
							if id := stringField(block, "tool_use_id"); id != "" {
								emptiedUseIDs[id] = struct{}{}
							}
							continue
						}
						block["content"] = next
					}
				}
			default:
				if text, ok := block["text"].(string); ok {
					if next, ch := stripSkillMarkup(text, f.skills); ch {
						msgChanged = true
						if strings.TrimSpace(next) == "" {
							continue
						}
						block["text"] = next
					}
				}
			}
			kept = append(kept, rb)
		}
		if !msgChanged {
			out = append(out, raw)
			continue
		}
		changed = true
		if len(kept) == 0 {
			continue
		}
		msg["content"] = kept
		out = append(out, raw)
	}
	return out, changed
}

// ===================== Responses =====================

func filterResponsesRequest(body map[string]any, f disabledFilter) bool {
	changed := false

	if rawTools, ok := body["tools"].([]any); ok && len(rawTools) > 0 {
		kept, toolChanged := filterResponsesTools(rawTools, f, "")
		if toolChanged {
			changed = true
			if len(kept) == 0 {
				delete(body, "tools")
				delete(body, "tool_choice")
			} else {
				body["tools"] = kept
			}
		}
	}

	if choice, ok := body["tool_choice"].(map[string]any); ok {
		if responsesChoiceDisabled(choice, f) {
			delete(body, "tool_choice")
			changed = true
		}
	}

	if instructions, ok := body["instructions"].(string); ok {
		if next, ch := stripSkillMarkup(instructions, f.skills); ch {
			body["instructions"] = next
			changed = true
		}
	}

	switch input := body["input"].(type) {
	case string:
		if next, ch := stripSkillMarkup(input, f.skills); ch {
			body["input"] = next
			changed = true
		}
	case []any:
		next, inputChanged := filterResponsesInput(input, f)
		if inputChanged {
			body["input"] = next
			changed = true
		}
	}
	return changed
}

func responsesChoiceDisabled(choice map[string]any, f disabledFilter) bool {
	name := stringField(choice, "name")
	if name != "" {
		if f.matchTool(canonicalToolName(stringField(choice, "namespace"), name)) {
			return true
		}
		if label := stringField(choice, "server_label"); label != "" {
			if f.matchServer(label) || f.matchTool(canonicalToolName("mcp__"+label, name)) {
				return true
			}
		}
	}
	if label := stringField(choice, "server_label"); label != "" && f.matchServer(label) {
		return true
	}
	return false
}

func filterResponsesTools(tools []any, f disabledFilter, parentNamespace string) ([]any, bool) {
	kept := make([]any, 0, len(tools))
	changed := false
	for _, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		switch stringField(tool, "type") {
		case "function", "custom":
			namespace := stringField(tool, "namespace")
			if namespace == "" {
				namespace = parentNamespace
			}
			if name := canonicalToolName(namespace, stringField(tool, "name")); name != "" && f.matchTool(name) {
				changed = true
				continue
			}
		case "namespace":
			nsName := stringField(tool, "name")
			if server, ok := strings.CutPrefix(nsName, "mcp__"); ok && f.matchServer(server) {
				changed = true
				continue
			}
			if children, ok := tool["tools"].([]any); ok {
				keptChildren, childChanged := filterResponsesTools(children, f, nsName)
				if childChanged {
					changed = true
					if len(keptChildren) == 0 {
						continue
					}
					tool["tools"] = keptChildren
				}
			}
		case "mcp":
			if f.matchServer(stringField(tool, "server_label")) {
				changed = true
				continue
			}
		}
		kept = append(kept, raw)
	}
	return kept, changed
}

func responsesItemType(item map[string]any) string {
	if typ := stringField(item, "type"); typ != "" {
		return typ
	}
	if _, ok := item["role"]; ok {
		return "message"
	}
	return ""
}

func filterResponsesInput(items []any, f disabledFilter) ([]any, bool) {
	changed := false
	drop := make([]bool, len(items))
	droppedCalls := make(map[string]struct{})

	for i, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ := responsesItemType(item)
		if strings.HasPrefix(typ, "mcp_") && f.matchServer(stringField(item, "server_label")) {
			drop[i] = true
			changed = true
			continue
		}
		switch typ {
		case "message":
			content, exists := item["content"]
			if !exists {
				continue
			}
			next, contentChanged, _ := stripSkillContent(content, f.skills)
			if !contentChanged {
				continue
			}
			changed = true
			if contentValueEmpty(next) {
				drop[i] = true
				continue
			}
			item["content"] = next
		case "function_call", "custom_tool_call":
			name := stringField(item, "name")
			if name != "" && f.matchTool(canonicalToolName(stringField(item, "namespace"), name)) {
				drop[i] = true
				changed = true
				if id := stringField(item, "call_id"); id != "" {
					droppedCalls[id] = struct{}{}
				}
			}
		case "function_call_output", "custom_tool_call_output":
			output, exists := item["output"]
			if !exists {
				continue
			}
			next, outputChanged, removedSkillBlock := stripSkillContent(output, f.skills)
			if !outputChanged {
				continue
			}
			changed = true
			if removedSkillBlock || contentValueEmpty(next) {
				drop[i] = true
				if id := stringField(item, "call_id"); id != "" {
					droppedCalls[id] = struct{}{}
				}
				continue
			}
			item["output"] = next
		case "additional_tools":
			rawTools, ok := item["tools"].([]any)
			if !ok {
				continue
			}
			kept, toolsChanged := filterResponsesTools(rawTools, f, "")
			if !toolsChanged {
				continue
			}
			changed = true
			if len(kept) == 0 {
				drop[i] = true
				continue
			}
			item["tools"] = kept
		}
	}

	for i, raw := range items {
		if drop[i] {
			continue
		}
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch responsesItemType(item) {
		case "function_call", "custom_tool_call", "function_call_output", "custom_tool_call_output":
			if id := stringField(item, "call_id"); id != "" {
				if _, remove := droppedCalls[id]; remove {
					drop[i] = true
					changed = true
				}
			}
		}
	}

	out := make([]any, 0, len(items))
	for i, raw := range items {
		if drop[i] {
			continue
		}
		out = append(out, raw)
	}
	return out, changed
}
