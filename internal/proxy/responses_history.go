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

// 本文件：Responses 入口的模型级兼容处理（compat_options 的消费点）。
//
// Agent 客户端每轮都会带上完整历史，而历史可能来自另一个模型（会话中途切换）或另一条路线，
// 直接转发给新上游常会 400。这里按目标模型的兼容选项，在转发前对请求体做最小必要的修补：
//   - 默认值 / 封顶：max_output_tokens、reasoning.effort；
//   - openai-responses 直通：丢弃网关自有思考封装、按 reasoning_history 过滤推理项、按需剥离图片、
//     按 drop_tool_fields 删除严格上游不认识的工具字段；
//   - messages 路线：修复工具调用历史（非法参数、重复 call_id、孤立调用/结果）。

import (
	"encoding/json"
	"strconv"
	"strings"

	"aigate/internal/model"
)

const (
	// imageOmittedNote 替换被剥离的图片，告诉模型此处原本有图。
	imageOmittedNote = "[image omitted: the current model cannot read images; switch to a model with image input to inspect it]"
	// openAIEncryptedPrefix 是 OpenAI 推理密文（Fernet token）的固定前缀。
	openAIEncryptedPrefix = "gAAAA"
)

// applyResponsesCompatDefaults 补默认值并施加模型级封顶（早于密钥级上限压制，二者取更严）。
func applyResponsesCompatDefaults(reqBody map[string]any, compat model.CompatOptions) {
	if compat.DefaultMaxOutputTokens > 0 {
		if _, exists := reqBody["max_output_tokens"]; !exists {
			reqBody["max_output_tokens"] = float64(compat.DefaultMaxOutputTokens)
		}
	}
	if limit := compat.MaxOutputTokensLimit; limit > 0 {
		if v, ok := reqBody["max_output_tokens"].(float64); ok && v > float64(limit) {
			reqBody["max_output_tokens"] = float64(limit)
		}
	}
	if compat.DefaultReasoningEffort != "" {
		reasoning, _ := reqBody["reasoning"].(map[string]any)
		if reasoning == nil {
			reasoning = map[string]any{}
		}
		if effort, _ := reasoning["effort"].(string); effort == "" {
			reasoning["effort"] = compat.DefaultReasoningEffort
			reqBody["reasoning"] = reasoning
		}
	}
}

// cleanPassthroughHistory 在 openai-responses 直通前修补历史 input。
func cleanPassthroughHistory(reqBody map[string]any, compat model.CompatOptions) {
	dropToolFields(reqBody, compat.DropToolFields)
	items, ok := reqBody["input"].([]any)
	if !ok {
		return
	}
	out := items[:0]
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		dropNullItemFields(item)
		if itemType(item) == "reasoning" && !keepPassthroughReasoning(item, compat.ReasoningHistory) {
			continue
		}
		if compat.StripImages {
			stripItemImages(item)
		}
		out = append(out, raw)
	}
	reqBody["input"] = out
	if compat.RepairHistory {
		repairHistory(reqBody, false)
	}
}

// dropNullItemFields 删除历史项顶层取值为 null 的字段。
//
// Responses 规范里可选字段写 null 与省略等价，Codex 回放推理项时就会带上
// `content: null`、`encrypted_content: null`。严格校验的上游（如 HaiHub DeepSeek 的
// 反序列化器）不接受 null，会整单 400「data did not match any variant of ResponseInput」，
// 会话一旦切到这类模型就再也发不出去。删掉 null 字段对宽松上游没有任何语义变化。
func dropNullItemFields(item map[string]any) {
	for k, v := range item {
		if v == nil {
			delete(item, k)
		}
	}
}

// dropToolFields 按 drop_tool_fields 删除工具定义上的字段（只动 tools，不动历史 input）。
// namespace 工具内嵌的子工具同样处理。
func dropToolFields(reqBody map[string]any, spec map[string][]string) {
	if len(spec) == 0 {
		return
	}
	tools, _ := reqBody["tools"].([]any)
	for _, raw := range tools {
		dropToolFieldsOne(raw, spec)
	}
}

func dropToolFieldsOne(raw any, spec map[string][]string) {
	tool, _ := raw.(map[string]any)
	if tool == nil {
		return
	}
	t, _ := tool["type"].(string)
	for _, f := range spec[t] {
		delete(tool, f)
	}
	if nested, ok := tool["tools"].([]any); ok {
		for _, sub := range nested {
			dropToolFieldsOne(sub, spec)
		}
	}
}

// keepPassthroughReasoning 决定一条历史推理项是否转发给 openai-responses 上游。
// 网关自有的 Anthropic 思考封装只有 messages 路线能解码，对任何直通上游都无意义，恒丢弃。
func keepPassthroughReasoning(item map[string]any, policy string) bool {
	enc, _ := item["encrypted_content"].(string)
	if strings.HasPrefix(enc, messagesThinkingPrefix) {
		return false
	}
	switch policy {
	case model.ReasoningHistoryDrop:
		return false
	case model.ReasoningHistoryOpenAIOnly:
		if hasNonEmptyContent(item["content"]) {
			// 明文推理（如 DeepSeek 的 reasoning_text）：OpenAI 不接受。
			return false
		}
		if enc != "" && !strings.HasPrefix(enc, openAIEncryptedPrefix) {
			return false
		}
		if enc == "" {
			// 没有密文的推理项带着 id 时，store:false 下上游会按 id 查存储并报
			// "Item with id 'rs_…' not found"；去掉 id，保留摘要。
			delete(item, "id")
		}
		return true
	}
	return true
}

func hasNonEmptyContent(v any) bool {
	switch c := v.(type) {
	case nil:
		return false
	case []any:
		return len(c) > 0
	case string:
		return c != ""
	}
	return true
}

// stripItemImages 把 item 中的 input_image 替换为文字说明（user 消息与工具输出）。
func stripItemImages(item map[string]any) {
	key := "content"
	switch itemType(item) {
	case "function_call_output", "custom_tool_call_output":
		key = "output"
	case "input_image":
		for k := range item {
			delete(item, k)
		}
		item["type"] = "message"
		item["role"] = "user"
		item["content"] = []any{map[string]any{"type": "input_text", "text": imageOmittedNote}}
		return
	}
	parts, ok := item[key].([]any)
	if !ok {
		return
	}
	for i, raw := range parts {
		if part, _ := raw.(map[string]any); itemType(part) == "input_image" {
			parts[i] = map[string]any{"type": "input_text", "text": imageOmittedNote}
		}
	}
}

// cleanMessagesHistory 在 messages 路线转换前修复历史（repairHistory 全部规则 + 严格配对）。
// Anthropic 要求 tool_use 与 tool_result 严格配对，因此没有结果的调用、没有调用的结果一律丢弃。
func cleanMessagesHistory(reqBody map[string]any) {
	repairHistory(reqBody, true)
}

// repairHistory 修复历史 input（规则与 codex-gateway 的 H1–H6 对齐）：
//   - 名为 __unknown_tool__ 的占位调用（上游转换遗留）连同其结果丢弃；
//   - function_call 的 arguments 不是 JSON 对象时，取开头第一个完整对象（"{...}{}" 等），修不好则连同其结果丢弃；
//   - 重复的 call_id 重命名（保持调用与结果的配对）；
//   - 助手文本被序列化成 "[{type=text, text=...}]" 时展开；
//   - dropOrphans 为 true 时丢弃没有结果的调用与没有调用的结果；
//   - 去掉其他上游格式、或前缀与 item 类型不符的 id（store:false 下 id 可省略，带错的 id 会被严格上游拒绝）。
func repairHistory(reqBody map[string]any, dropOrphans bool) {
	items, ok := reqBody["input"].([]any)
	if !ok {
		return
	}
	drop := map[int]bool{}
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		if itemType(item) != "function_call" {
			continue
		}
		if item["name"] == unknownToolName {
			drop[i] = true
			continue
		}
		args, _ := item["arguments"].(string)
		fixed, ok := repairToolArguments(args)
		if !ok {
			drop[i] = true
			continue
		}
		item["arguments"] = fixed
	}
	pairs := pairCallsAndOutputs(items)
	if len(drop) > 0 {
		for call, output := range pairs {
			if drop[call] {
				drop[output] = true
			}
		}
		kept := make([]any, 0, len(items))
		for i, raw := range items {
			if !drop[i] {
				kept = append(kept, raw)
			}
		}
		items = kept
		pairs = pairCallsAndOutputs(items)
	}
	renameDuplicateCallIDs(items, pairs)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		unwrapSerializedAssistantText(item)
	}
	if dropOrphans {
		items = dropOrphanToolItems(items)
	}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		dropInvalidItemID(item)
	}
	reqBody["input"] = items
}

const (
	// unknownToolName 是上游转换遗留的占位工具名（调用无法执行，只会让新上游报错）。
	unknownToolName = "__unknown_tool__"
	// serializedTextPrefix / serializedTextSuffix / serializedTextSeparator 是被错误序列化的内容数组形态。
	serializedTextPrefix    = "[{type=text, text="
	serializedTextSuffix    = "}]"
	serializedTextSeparator = "}, {type=text, text="
)

// itemIDPrefixByType 是 OpenAI Responses 对各类 input item id 要求的前缀。
var itemIDPrefixByType = map[string]string{
	"message":               "msg_",
	"function_call":         "fc_",
	"custom_tool_call":      "ctc_",
	"reasoning":             "rs_",
	"web_search_call":       "ws_",
	"image_generation_call": "ig_",
}

// validItemIDPrefixes 是未列入上表的类型可接受的 id 前缀。
var validItemIDPrefixes = []string{"msg_", "fc_", "fco_", "rs_", "ctc_", "ws_", "ig_", "cmp_", "at_"}

// dropInvalidItemID 去掉严格上游会拒绝的 item id。
func dropInvalidItemID(item map[string]any) {
	id, ok := item["id"].(string)
	if !ok {
		return
	}
	invalid := strings.HasPrefix(id, "resp_chat_")
	kind := itemType(item)
	if !invalid && kind == "reasoning" {
		// 没有密文的推理项带 id 时，store:false 下上游会按 id 查存储并报 not found；保留摘要即可。
		enc, _ := item["encrypted_content"].(string)
		invalid = enc == ""
	}
	if !invalid {
		if prefix, known := itemIDPrefixByType[kind]; known {
			invalid = !strings.HasPrefix(id, prefix)
		} else {
			invalid = true
			for _, prefix := range validItemIDPrefixes {
				if strings.HasPrefix(id, prefix) {
					invalid = false
					break
				}
			}
		}
	}
	if invalid {
		delete(item, "id")
	}
}

// unwrapSerializedAssistantText 把 "[{type=text, text=A}, {type=text, text=B}]" 还原为 "AB"
// （某些上游的 Responses 转换会把内容数组序列化进文本，模型随后会模仿这种格式）。
func unwrapSerializedAssistantText(item map[string]any) {
	if itemType(item) != "message" || item["role"] != "assistant" {
		return
	}
	parts, _ := item["content"].([]any)
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		text, ok := part["text"].(string)
		if !ok {
			continue
		}
		if clean, ok := unwrapSerializedText(text); ok {
			part["text"] = clean
		}
	}
}

func unwrapSerializedText(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, serializedTextPrefix)
	if !ok {
		return "", false
	}
	var inner, trailer string
	if pos := strings.LastIndex(rest, serializedTextSuffix); pos >= 0 {
		inner, trailer = rest[:pos], rest[pos+len(serializedTextSuffix):]
	} else {
		return "", false
	}
	joined := strings.Join(strings.Split(inner, serializedTextSeparator), "")
	if trailer = strings.TrimSpace(trailer); trailer != "" && trailer != "..." {
		joined += "\n\n" + trailer
	}
	return joined, true
}

// repairToolArguments 返回可用的 arguments：空串与 JSON 对象原样；"{...}{}" 取第一个对象；否则 false。
func repairToolArguments(args string) (string, bool) {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return args, true
	}
	var obj map[string]any
	if json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
		return args, true
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if err := dec.Decode(&obj); err == nil && obj != nil {
		fixed, err := json.Marshal(obj)
		if err == nil {
			return string(fixed), true
		}
	}
	return "", false
}

func isCallItem(item map[string]any) bool {
	t := itemType(item)
	return t == "function_call" || t == "custom_tool_call"
}

func isCallOutputItem(item map[string]any) bool {
	t := itemType(item)
	return t == "function_call_output" || t == "custom_tool_call_output"
}

// pairCallsAndOutputs 按对话顺序配对调用与结果（同一 call_id 先进先出），返回 调用位置 → 结果位置。
// 按位置而非 call_id 判定：上游可能为无关调用复用同一个 id（如 call_0）。
func pairCallsAndOutputs(items []any) map[int]int {
	pending := map[string][]int{}
	pairs := map[int]int{}
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		id, _ := item["call_id"].(string)
		if id == "" {
			continue
		}
		switch {
		case isCallItem(item):
			pending[id] = append(pending[id], i)
		case isCallOutputItem(item):
			if queue := pending[id]; len(queue) > 0 {
				pairs[queue[0]] = i
				pending[id] = queue[1:]
			}
		}
	}
	return pairs
}

func renameDuplicateCallIDs(items []any, pairs map[int]int) {
	seen := map[string]int{}
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		if !isCallItem(item) {
			continue
		}
		id, _ := item["call_id"].(string)
		if id == "" {
			continue
		}
		seen[id]++
		if seen[id] == 1 {
			continue
		}
		renamed := id + "_dup" + strconv.Itoa(seen[id]-1)
		item["call_id"] = renamed
		if output, ok := pairs[i]; ok {
			if out, _ := items[output].(map[string]any); out != nil {
				out["call_id"] = renamed
			}
		}
	}
}

func dropOrphanToolItems(items []any) []any {
	calls := map[string]bool{}
	outputs := map[string]bool{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		id, _ := item["call_id"].(string)
		switch {
		case isCallItem(item):
			calls[id] = true
		case isCallOutputItem(item):
			outputs[id] = true
		}
	}
	out := make([]any, 0, len(items))
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		id, _ := item["call_id"].(string)
		switch {
		case isCallItem(item) && !outputs[id]:
			continue
		case isCallOutputItem(item) && !calls[id]:
			continue
		}
		out = append(out, raw)
	}
	return out
}
