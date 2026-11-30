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

// 本文件：Responses 请求 → Anthropic Messages 请求（compat_options.responses_route = "messages"）。
//
// 与「Responses → chat → Anthropic」两跳转换相比，这条路线直接面向 Agent 客户端（Codex）：
//   - instructions 与开头的 system/developer 消息合并为 system，不再混进 user 消息；
//   - 思考块（thinking / redacted_thinking）连同签名封装进 reasoning.encrypted_content，
//     客户端下轮原样带回即可回放（工具循环开启思考时 Anthropic 要求回放）；
//   - custom 工具（apply_patch）以单字符串参数的函数下发，响应时还原为 custom_tool_call；
//   - 工具结果里的图片挪到紧随其后的独立 user 消息（部分上游会丢弃 tool_result 内的图片）；
//   - 修补 Messages 的结构约束：tool_use 必须在下一条 user 消息里被应答、首条必须是 user、
//     不能以 assistant 结尾（不支持 prefill）、tool_result 必须排在同条消息其他块之前。
//
// 行为口径参照 clawpro codex-gateway（Rust）在 HaiHub 上的实测结论。

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"aigate/internal/model"
)

const (
	// messagesThinkingPrefix 是网关自有思考块封装的前缀：只有带此前缀的 encrypted_content
	// 才会被解码回放给 Anthropic，其他上游的推理密文一律不发。
	messagesThinkingPrefix = "aigate-anthropic-thinking-v1:"
	// messagesImageFollowsMarker 提示模型：工具产出的图片在下一条消息里。
	messagesImageFollowsMarker = "[image attached in the next message]"
	// messagesContinuationText 用于补齐「首条必须是 user」。
	messagesContinuationText = "(continuing the conversation)"
	// messagesRetainedHistoryNote 放在压缩后保留的历史 user 消息之前，避免模型把旧指令当成当前任务。
	messagesRetainedHistoryNote = "[Context was compacted. The user messages below are kept from earlier in this " +
		"conversation, oldest first; earlier ones were already handled and must not be answered again. " +
		"Continue the current task from the most recent user request and the handoff summary that follows.]"
	// codexCompactionSummaryMarker 是 Codex 压缩交接摘要的开头（codex-rs SUMMARY_PREFIX）。
	codexCompactionSummaryMarker = "Another language model started to solve this problem and produced a summary of its thinking process."
	// codexCompactionPromptMarker 是 Codex 本地压缩提示词的标记。
	codexCompactionPromptMarker = "CONTEXT CHECKPOINT COMPACTION"
	// messagesFallbackMaxTokens 是既没有客户端上限也没有 compat 默认值时的 max_tokens（Anthropic 必填）。
	messagesFallbackMaxTokens = 8192
)

// errMessagesNoMessages 表示转换后没有任何可发送的消息。
var errMessagesNoMessages = errors.New("cannot convert request: no messages")

// messagesConvertOptions 控制单次转换。
type messagesConvertOptions struct {
	// upstreamModel 是发给上游的模型 ID。
	upstreamModel string
	// compat 是模型级兼容选项（思考形态、默认输出上限等）。
	compat model.CompatOptions
	// stripAllThinking 丢弃全部历史思考块（上游判定签名无效后的一次性重试）。
	stripAllThinking bool
}

// messagesConversion 是一次转换的结果。
type messagesConversion struct {
	body  map[string]any
	tools *messagesToolContext
	// thinkingKept / thinkingDropped / imagesMoved 仅用于日志。
	thinkingKept    int
	thinkingDropped int
	imagesMoved     int
}

// anthropicMessage 是构造中的一条消息；sealed 的消息（图片载体）不与相邻消息合并。
type anthropicMessage struct {
	role    string
	content []any
	sealed  bool
}

// pendingImage 是从工具结果中取出、待放入独立 user 消息的图片。
type pendingImage struct {
	callID string
	block  map[string]any
}

// messagesBuilder 按 Anthropic 规则累积消息。
type messagesBuilder struct {
	messages      []*anthropicMessage
	pendingImages []pendingImage
}

func (b *messagesBuilder) push(role string, block map[string]any) {
	isToolResult := block["type"] == "tool_result"
	if !isToolResult {
		b.flushImages()
	}
	if n := len(b.messages); n > 0 {
		last := b.messages[n-1]
		if last.role == role && !last.sealed {
			if isToolResult {
				// tool_result 必须排在同条 user 消息的其他块之前。
				at := len(last.content)
				for i, existing := range last.content {
					if blockType(existing) != "tool_result" {
						at = i
						break
					}
				}
				last.content = append(last.content[:at], append([]any{block}, last.content[at:]...)...)
			} else {
				last.content = append(last.content, block)
			}
			return
		}
	}
	b.messages = append(b.messages, &anthropicMessage{role: role, content: []any{block}})
}

func (b *messagesBuilder) flushImages() {
	if len(b.pendingImages) == 0 {
		return
	}
	content := make([]any, 0, len(b.pendingImages)*2)
	multiple := len(b.pendingImages) > 1
	for _, img := range b.pendingImages {
		if multiple {
			content = append(content, textBlock("Image from tool call "+img.callID+":"))
		}
		content = append(content, img.block)
	}
	b.pendingImages = nil
	b.messages = append(b.messages, &anthropicMessage{role: "user", content: content, sealed: true})
}

// openUserHasToolResult 报告当前打开的 user 消息是否携带工具结果。
func (b *messagesBuilder) openUserHasToolResult() bool {
	n := len(b.messages)
	if n == 0 {
		return false
	}
	last := b.messages[n-1]
	if last.role != "user" || last.sealed {
		return false
	}
	for _, blk := range last.content {
		if blockType(blk) == "tool_result" {
			return true
		}
	}
	return false
}

func (b *messagesBuilder) pushSealedUser(content []any) {
	b.flushImages()
	if len(content) == 0 {
		return
	}
	b.messages = append(b.messages, &anthropicMessage{role: "user", content: content, sealed: true})
}

func (b *messagesBuilder) finish() []*anthropicMessage {
	b.flushImages()
	return b.messages
}

// convertResponsesToMessages 把（已做历史清理的）Responses 请求体转换为 Anthropic Messages 请求体。
func convertResponsesToMessages(reqBody map[string]any, opts messagesConvertOptions) (*messagesConversion, error) {
	compaction := isCodexCompactionRequest(reqBody)
	tools := newMessagesToolContext(reqBody, compaction)
	conv := &messagesConversion{tools: tools}

	var items []any
	switch input := reqBody["input"].(type) {
	case []any:
		items = input
	case string:
		items = []any{map[string]any{"type": "message", "role": "user", "content": input}}
	}

	// system：顶层 instructions + 开头连续的 system/developer 消息。
	var systemParts []string
	if text, _ := reqBody["instructions"].(string); strings.TrimSpace(text) != "" {
		systemParts = append(systemParts, strings.TrimSpace(text))
	}
	prefix := 0
	for prefix < len(items) && isInstructionItem(items[prefix]) {
		item, _ := items[prefix].(map[string]any)
		if itemType(item) != "additional_tools" {
			systemParts = append(systemParts, messageTexts(item)...)
		}
		prefix++
	}

	b := &messagesBuilder{}
	rest := items[prefix:]
	retainedAt := retainedHistoryStart(rest)
	for i, raw := range rest {
		if i == retainedAt {
			b.push("user", textBlock(messagesRetainedHistoryNote))
		}
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if err := conv.convertItem(item, b, opts); err != nil {
			return nil, err
		}
	}
	messages := normalizeAnthropicMessages(b.finish())

	sendsTools := !tools.empty() && reqBody["tool_choice"] != "none"
	if !sendsTools {
		// 未声明工具时 Anthropic 拒绝 tool_use/tool_result 块（Codex 压缩请求即是 tools:[] + 工具历史）。
		conv.thinkingDropped += flattenToolBlocks(messages)
		messages = normalizeAnthropicMessages(messages)
	}
	if len(messages) == 0 {
		return nil, errMessagesNoMessages
	}

	out := map[string]any{
		"model":      opts.upstreamModel,
		"stream":     true,
		"max_tokens": messagesMaxTokens(reqBody, opts.compat),
	}
	encoded := make([]any, 0, len(messages))
	for _, m := range messages {
		encoded = append(encoded, map[string]any{"role": m.role, "content": m.content})
	}
	out["messages"] = encoded
	if len(systemParts) > 0 {
		out["system"] = strings.Join(systemParts, "\n\n")
	}
	thinkingOn := applyMessagesThinking(out, reqBody, opts.compat)
	if sendsTools {
		out["tools"] = tools.anthropicTools
		out["tool_choice"] = messagesToolChoice(reqBody, thinkingOn, tools)
	}
	if format, ok := nestedMap(reqBody, "text", "format"); ok && format["type"] == "json_schema" {
		cfg, _ := out["output_config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
		}
		cfg["format"] = map[string]any{"type": "json_schema", "schema": format["schema"]}
		out["output_config"] = cfg
	}
	if v, ok := reqBody["temperature"]; ok && !thinkingOn {
		out["temperature"] = v
	}
	conv.body = out
	return conv, nil
}

// convertItem 转换单个 input item。
func (c *messagesConversion) convertItem(item map[string]any, b *messagesBuilder, opts messagesConvertOptions) error {
	switch itemType(item) {
	case "function_call":
		callID, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		namespace, _ := item["namespace"].(string)
		args, _ := item["arguments"].(string)
		input := map[string]any{}
		if strings.TrimSpace(args) != "" {
			if err := json.Unmarshal([]byte(args), &input); err != nil || input == nil {
				return fmt.Errorf("function_call %q has non-object arguments", name)
			}
		}
		b.push("assistant", map[string]any{
			"type": "tool_use", "id": sanitizeMessagesToolID(callID),
			"name": c.tools.upstreamName(name, namespace), "input": input,
		})
	case "custom_tool_call":
		callID, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		namespace, _ := item["namespace"].(string)
		input, _ := item["input"].(string)
		b.push("assistant", map[string]any{
			"type": "tool_use", "id": sanitizeMessagesToolID(callID),
			"name":  c.tools.upstreamName(name, namespace),
			"input": map[string]any{customToolInputField: input},
		})
	case "function_call_output", "custom_tool_call_output":
		callID, _ := item["call_id"].(string)
		content, images := c.toolResultContent(item["output"])
		b.push("user", map[string]any{
			"type": "tool_result", "tool_use_id": sanitizeMessagesToolID(callID), "content": content,
		})
		for _, img := range images {
			b.pendingImages = append(b.pendingImages, pendingImage{callID: callID, block: img})
		}
	case "reasoning":
		enc, _ := item["encrypted_content"].(string)
		block, ok := decodeThinkingBlock(enc)
		if ok && !opts.stripAllThinking {
			c.thinkingKept++
			b.push("assistant", block)
		} else {
			c.thinkingDropped++
		}
	case "input_image":
		if block, ok := anthropicImageBlock(item); ok {
			b.push("user", block)
		}
	case "additional_tools", "compaction_trigger", "item_reference", "web_search_call", "compaction", "compaction_summary":
		// 无 Anthropic 对应物：其他上游的不透明压缩结果无法被 Anthropic 读取。
	default:
		role, _ := item["role"].(string)
		switch role {
		case "assistant":
			c.pushMessageContent(b, "assistant", item)
		case "system", "developer":
			// 中途出现的指令保持原位，作为 user 上下文。
			for _, text := range messageTexts(item) {
				b.push("user", textBlock(text))
			}
		default:
			c.pushMessageContent(b, "user", item)
		}
	}
	return nil
}

func (c *messagesConversion) pushMessageContent(b *messagesBuilder, role string, item map[string]any) {
	switch content := item["content"].(type) {
	case string:
		if strings.TrimSpace(content) != "" {
			b.push(role, textBlock(content))
		}
	case []any:
		hasImage := false
		for _, raw := range content {
			if part, _ := raw.(map[string]any); itemType(part) == "input_image" {
				hasImage = true
				break
			}
		}
		// 紧跟工具结果的带图 user 消息（工具循环中的插话）单独成条，否则上游会忽略其中的图片。
		separate := role == "user" && hasImage && b.openUserHasToolResult()
		var blocks []any
		for _, raw := range content {
			part, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch itemType(part) {
			case "text", "input_text", "output_text":
				if text, _ := part["text"].(string); strings.TrimSpace(text) != "" {
					blocks = append(blocks, textBlock(text))
				}
			case "refusal":
				if text, _ := part["refusal"].(string); strings.TrimSpace(text) != "" {
					blocks = append(blocks, textBlock(text))
				}
			case "input_image":
				if role != "user" {
					continue
				}
				if block, ok := anthropicImageBlock(part); ok {
					blocks = append(blocks, block)
				}
			case "input_file":
				if role != "user" {
					continue
				}
				if block, ok := anthropicDocumentBlock(part); ok {
					blocks = append(blocks, block)
				}
			}
		}
		if separate {
			b.pushSealedUser(blocks)
			return
		}
		for _, blk := range blocks {
			b.push(role, blk.(map[string]any))
		}
	}
}

// toolResultContent 构造 tool_result 的内容；图片单独返回，由调用方挪到下一条消息。
func (c *messagesConversion) toolResultContent(output any) (any, []map[string]any) {
	switch out := output.(type) {
	case string:
		return out, nil
	case []any:
		var texts []any
		var images []map[string]any
		for _, raw := range out {
			part, _ := raw.(map[string]any)
			switch itemType(part) {
			case "input_text", "output_text", "text":
				if text, ok := part["text"].(string); ok {
					texts = append(texts, textBlock(text))
				}
			case "input_image":
				if block, ok := anthropicImageBlock(part); ok {
					images = append(images, block)
					c.imagesMoved++
				} else {
					texts = append(texts, textBlock("[image omitted: unsupported image payload]"))
				}
			default:
				encoded, _ := json.Marshal(raw)
				texts = append(texts, textBlock(string(encoded)))
			}
		}
		if len(images) > 0 {
			texts = append(texts, textBlock(messagesImageFollowsMarker))
		}
		if len(texts) == 0 {
			texts = append(texts, textBlock("(empty tool output)"))
		}
		return texts, images
	case nil:
		return "", nil
	default:
		encoded, _ := json.Marshal(out)
		return string(encoded), nil
	}
}

// messagesMaxTokens 决定 max_tokens：客户端值（已被 compat 与密钥上限收敛）> compat 默认值 > 兜底值。
func messagesMaxTokens(reqBody map[string]any, compat model.CompatOptions) int {
	if v, ok := reqBody["max_output_tokens"].(float64); ok && v >= 1 {
		return int(v)
	}
	if compat.DefaultMaxOutputTokens > 0 {
		return compat.DefaultMaxOutputTokens
	}
	return messagesFallbackMaxTokens
}

// applyMessagesThinking 按 compat 与 reasoning.effort 设置 thinking；返回是否开启了思考。
//   - anthropic_thinking 已配置：原样下发；adaptive 形态下 effort 映射到 output_config.effort；
//   - 未配置：effort 存在时生成 {"type":"enabled","budget_tokens":N}，并保证 max_tokens > budget。
func applyMessagesThinking(out, reqBody map[string]any, compat model.CompatOptions) bool {
	effort := ""
	if reasoning, ok := reqBody["reasoning"].(map[string]any); ok {
		effort, _ = reasoning["effort"].(string)
	}
	if len(compat.AnthropicThinking) > 0 {
		var thinking map[string]any
		if json.Unmarshal(compat.AnthropicThinking, &thinking) != nil {
			return false
		}
		if thinking["type"] == "disabled" {
			return false
		}
		out["thinking"] = thinking
		if compat.AdaptiveThinking() {
			if mapped := adaptiveEffort(effort); mapped != "" {
				out["output_config"] = map[string]any{"effort": mapped}
			}
		}
		return true
	}
	budget := thinkingBudget(effort)
	if budget == 0 || !currentToolLoopHasThinking(out) {
		return false
	}
	out["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
	if maxTokens, _ := out["max_tokens"].(int); maxTokens <= budget {
		out["max_tokens"] = budget + messagesFallbackMaxTokens
	}
	return true
}

// currentToolLoopHasThinking 报告当前工具循环（最后一条非工具结果 user 消息之后）里，
// 每条带 tool_use 的 assistant 消息是否都以思考块开头。
//
// 开启 budget 思考时 Anthropic 要求工具循环中的 assistant 消息以思考块开头；会话中途从
// 其他模型切入、或思考块因签名失效被丢弃时历史里没有思考块，此时本轮不开启思考，
// 否则请求必然 400（下一轮新的用户输入开始后会重新开启）。
func currentToolLoopHasThinking(out map[string]any) bool {
	messages, _ := out["messages"].([]any)
	start := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m, _ := messages[i].(map[string]any)
		if m["role"] != "user" {
			continue
		}
		content, _ := m["content"].([]any)
		toolOnly := len(content) > 0
		for _, blk := range content {
			if blockType(blk) != "tool_result" {
				toolOnly = false
				break
			}
		}
		if !toolOnly {
			start = i
			break
		}
	}
	for _, raw := range messages[start:] {
		m, _ := raw.(map[string]any)
		if m["role"] != "assistant" {
			continue
		}
		content, _ := m["content"].([]any)
		if len(blockIDs(content, "tool_use", "id")) == 0 {
			continue
		}
		if t := blockType(content[0]); t != "thinking" && t != "redacted_thinking" {
			return false
		}
	}
	return true
}

// adaptiveEffort 把 Responses 的 effort 等级映射为 Anthropic output_config.effort。
func adaptiveEffort(effort string) string {
	switch effort {
	case "minimal", "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh":
		return "xhigh"
	case "max", "ultra":
		return "max"
	}
	return ""
}

// thinkingBudget 是非 adaptive 形态下各 effort 等级的思考预算（none / 未知 → 0 = 不开启）。
func thinkingBudget(effort string) int {
	switch effort {
	case "minimal", "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh", "max", "ultra":
		return 32000
	}
	return 0
}

// messagesToolChoice 映射 tool_choice。开启思考时 Anthropic 只接受 auto（强制调用会 400），
// 因此仅在未开启思考时才映射 required / 指定工具。
func messagesToolChoice(reqBody map[string]any, thinkingOn bool, tools *messagesToolContext) map[string]any {
	choice := map[string]any{"type": "auto"}
	if !thinkingOn {
		switch v := reqBody["tool_choice"].(type) {
		case string:
			if v == "required" {
				choice = map[string]any{"type": "any"}
			}
		case map[string]any:
			if name, _ := v["name"].(string); name != "" {
				namespace, _ := v["namespace"].(string)
				choice = map[string]any{"type": "tool", "name": tools.upstreamName(name, namespace)}
			}
		}
	}
	if parallel, ok := reqBody["parallel_tool_calls"].(bool); ok && !parallel {
		choice["disable_parallel_tool_use"] = true
	}
	return choice
}

// normalizeAnthropicMessages 施加 Messages 的结构约束。
func normalizeAnthropicMessages(messages []*anthropicMessage) []*anthropicMessage {
	dropUnpairedToolTurns(messages)
	messages = dropEmptyMessages(messages)
	// 思考块不能是 assistant 消息的唯一内容。
	for _, m := range messages {
		if m.role != "assistant" {
			continue
		}
		onlyThinking := true
		for _, blk := range m.content {
			if t := blockType(blk); t != "thinking" && t != "redacted_thinking" {
				onlyThinking = false
				break
			}
		}
		if onlyThinking {
			m.content = nil
		}
	}
	messages = dropEmptyMessages(messages)
	messages = mergeAdjacentMessages(messages)
	if len(messages) > 0 && messages[0].role != "user" {
		messages = append([]*anthropicMessage{{role: "user", content: []any{textBlock(messagesContinuationText)}}}, messages...)
	}
	// 上游不支持 assistant prefill：末尾的 assistant 消息（文本或未应答的工具调用）不能发送。
	for len(messages) > 0 && messages[len(messages)-1].role == "assistant" {
		messages = messages[:len(messages)-1]
	}
	return messages
}

// dropUnpairedToolTurns 保证每个 tool_use 都在下一条 user 消息里被应答、每个 tool_result 都应答上一条 assistant。
// 调用集合被裁剪的 assistant 消息，其思考块签名对应的是原始调用集合，不能再回放。
func dropUnpairedToolTurns(messages []*anthropicMessage) {
	for i := 0; i < len(messages); i++ {
		m := messages[i]
		if m.role == "assistant" {
			uses := blockIDs(m.content, "tool_use", "id")
			if len(uses) == 0 {
				continue
			}
			results := map[string]bool{}
			var next *anthropicMessage
			if i+1 < len(messages) && messages[i+1].role == "user" {
				next = messages[i+1]
				results = blockIDs(next.content, "tool_result", "tool_use_id")
			}
			answered := map[string]bool{}
			for id := range uses {
				if results[id] {
					answered[id] = true
				}
			}
			if len(answered) != len(uses) {
				m.content = filterBlocks(m.content, func(blk map[string]any) bool {
					switch blk["type"] {
					case "tool_use":
						id, _ := blk["id"].(string)
						return answered[id]
					case "thinking", "redacted_thinking":
						return false
					}
					return true
				})
			}
			if next != nil {
				next.content = filterBlocks(next.content, func(blk map[string]any) bool {
					if blk["type"] != "tool_result" {
						return true
					}
					id, _ := blk["tool_use_id"].(string)
					return answered[id]
				})
				i++
			}
			continue
		}
		if m.role == "user" {
			m.content = filterBlocks(m.content, func(blk map[string]any) bool { return blk["type"] != "tool_result" })
		}
	}
}

// flattenToolBlocks 把 tool_use / tool_result 改写为纯文本，并丢弃随之失效的思考块；返回丢弃的思考块数。
func flattenToolBlocks(messages []*anthropicMessage) int {
	dropped := 0
	for _, m := range messages {
		content := make([]any, 0, len(m.content))
		for _, raw := range m.content {
			blk, _ := raw.(map[string]any)
			switch blk["type"] {
			case "tool_use":
				input, _ := json.Marshal(blk["input"])
				name, _ := blk["name"].(string)
				content = append(content, textBlock(fmt.Sprintf("[called tool %s with input %s]", name, input)))
			case "tool_result":
				content = append(content, textBlock("[tool result]\n"+toolResultText(blk["content"])))
			case "thinking", "redacted_thinking":
				dropped++
			default:
				content = append(content, raw)
			}
		}
		m.content = content
	}
	return dropped
}

func toolResultText(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, raw := range c {
			if blk, ok := raw.(map[string]any); ok {
				if text, ok := blk["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func mergeAdjacentMessages(messages []*anthropicMessage) []*anthropicMessage {
	merged := make([]*anthropicMessage, 0, len(messages))
	for _, m := range messages {
		if n := len(merged); n > 0 {
			last := merged[n-1]
			if last.role == m.role && !last.sealed && !m.sealed {
				last.content = append(last.content, m.content...)
				continue
			}
		}
		merged = append(merged, m)
	}
	return merged
}

func dropEmptyMessages(messages []*anthropicMessage) []*anthropicMessage {
	out := messages[:0]
	for _, m := range messages {
		if len(m.content) > 0 {
			out = append(out, m)
		}
	}
	return out
}

func filterBlocks(content []any, keep func(map[string]any) bool) []any {
	out := content[:0]
	for _, raw := range content {
		blk, _ := raw.(map[string]any)
		if blk == nil || keep(blk) {
			out = append(out, raw)
		}
	}
	return out
}

func blockIDs(content []any, kind, field string) map[string]bool {
	ids := map[string]bool{}
	for _, raw := range content {
		blk, _ := raw.(map[string]any)
		if blk["type"] != kind {
			continue
		}
		if id, ok := blk[field].(string); ok {
			ids[id] = true
		}
	}
	return ids
}

func blockType(raw any) string {
	blk, _ := raw.(map[string]any)
	t, _ := blk["type"].(string)
	return t
}

func textBlock(text string) map[string]any {
	return map[string]any{"type": "text", "text": text}
}

// sanitizeMessagesToolID 把调用 ID 清洗为 Anthropic 接受的字符集；空 ID 补占位值。
func sanitizeMessagesToolID(id string) string {
	clean := reInvalidToolName.ReplaceAllString(id, "_")
	if clean == "" {
		return "call_missing_id"
	}
	return clean
}

// isInstructionItem 报告 item 是否属于开头的指令段（system/developer 消息或 additional_tools）。
func isInstructionItem(raw any) bool {
	item, _ := raw.(map[string]any)
	if item == nil {
		return false
	}
	t := itemType(item)
	if t == "additional_tools" {
		return true
	}
	role, _ := item["role"].(string)
	return (role == "system" || role == "developer") && (t == "" || t == "message")
}

// messageTexts 取 message item 的非空文本段。
func messageTexts(item map[string]any) []string {
	switch content := item["content"].(type) {
	case string:
		if strings.TrimSpace(content) != "" {
			return []string{strings.TrimSpace(content)}
		}
	case []any:
		var out []string
		for _, raw := range content {
			part, _ := raw.(map[string]any)
			if text, ok := part["text"].(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
		return out
	}
	return nil
}

func isUserMessageItem(raw any) bool {
	item, _ := raw.(map[string]any)
	if item == nil {
		return false
	}
	role, _ := item["role"].(string)
	t := itemType(item)
	return role == "user" && (t == "" || t == "message")
}

// retainedHistoryStart 返回压缩后保留历史的起点（0）；不是压缩后的窗口时返回 -1。
// 判定：以 user 消息开头，且后续某条 user 消息是 Codex 的交接摘要。
func retainedHistoryStart(items []any) int {
	if len(items) == 0 || !isUserMessageItem(items[0]) {
		return -1
	}
	for _, raw := range items[1:] {
		if !isUserMessageItem(raw) {
			continue
		}
		item, _ := raw.(map[string]any)
		if texts := messageTexts(item); len(texts) > 0 && strings.HasPrefix(texts[0], codexCompactionSummaryMarker) {
			return 0
		}
	}
	return -1
}

// isCodexCompactionRequest 判定 Codex 的上下文压缩请求：没有顶层工具，且最后一条 user 消息是压缩提示词。
func isCodexCompactionRequest(reqBody map[string]any) bool {
	if tools, ok := reqBody["tools"].([]any); ok && len(tools) > 0 {
		return false
	}
	items, ok := reqBody["input"].([]any)
	if !ok {
		return false
	}
	for i := len(items) - 1; i >= 0; i-- {
		if !isUserMessageItem(items[i]) {
			continue
		}
		item, _ := items[i].(map[string]any)
		for _, text := range messageTexts(item) {
			if strings.Contains(text, codexCompactionPromptMarker) {
				return true
			}
		}
		return false
	}
	return false
}

func nestedMap(obj map[string]any, keys ...string) (map[string]any, bool) {
	cur := obj
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

// --- 思考块封装 ---

// encodeThinkingBlock 封装可回放的思考块；未签名的 thinking 不可回放，返回 false。
func encodeThinkingBlock(block map[string]any) (string, bool) {
	if !replayableThinking(block) {
		return "", false
	}
	raw, err := json.Marshal(block)
	if err != nil {
		return "", false
	}
	return messagesThinkingPrefix + base64.RawURLEncoding.EncodeToString(raw), true
}

// decodeThinkingBlock 解码网关自有封装；其他上游的密文或损坏内容返回 false。
func decodeThinkingBlock(encrypted string) (map[string]any, bool) {
	encoded, ok := strings.CutPrefix(encrypted, messagesThinkingPrefix)
	if !ok {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false
	}
	var block map[string]any
	if json.Unmarshal(raw, &block) != nil || !replayableThinking(block) {
		return nil, false
	}
	return block, true
}

func replayableThinking(block map[string]any) bool {
	switch block["type"] {
	case "thinking":
		sig, _ := block["signature"].(string)
		return strings.TrimSpace(sig) != ""
	case "redacted_thinking":
		data, _ := block["data"].(string)
		return data != ""
	}
	return false
}

// --- 图片与文档 ---

// anthropicImageBlock 把 input_image 转成 Anthropic image 块：data URL → base64（媒体类型按字节嗅探，
// 标注与实际不符会被上游 400）；http(s) URL → url 源；其余返回 false。
func anthropicImageBlock(part map[string]any) (map[string]any, bool) {
	url := ""
	switch v := part["image_url"].(type) {
	case string:
		url = v
	case map[string]any:
		url, _ = v["url"].(string)
	}
	if rest, ok := strings.CutPrefix(url, "data:"); ok {
		meta, data, found := strings.Cut(rest, ",")
		if !found || !strings.Contains(meta, ";base64") {
			return nil, false
		}
		data = strings.TrimSpace(data)
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, false
		}
		mediaType := sniffImageType(raw)
		if mediaType == "" {
			return nil, false
		}
		return map[string]any{
			"type":   "image",
			"source": map[string]any{"type": "base64", "media_type": mediaType, "data": data},
		}, true
	}
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		return map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": url}}, true
	}
	return nil, false
}

// anthropicDocumentBlock 把 PDF 的 input_file（data URL）转成 document 块；其他类型返回 false。
func anthropicDocumentBlock(part map[string]any) (map[string]any, bool) {
	data, _ := part["file_data"].(string)
	rest, ok := strings.CutPrefix(data, "data:")
	if !ok {
		return nil, false
	}
	meta, payload, found := strings.Cut(rest, ",")
	if !found {
		return nil, false
	}
	mediaType, _, _ := strings.Cut(meta, ";")
	if mediaType != "application/pdf" {
		return nil, false
	}
	block := map[string]any{
		"type":   "document",
		"source": map[string]any{"type": "base64", "media_type": mediaType, "data": payload},
	}
	if name, ok := part["filename"].(string); ok && name != "" {
		block["title"] = name
	}
	return block, true
}

// sniffImageType 按文件头识别图片类型；不支持的格式返回空串。
func sniffImageType(b []byte) string {
	switch {
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}
