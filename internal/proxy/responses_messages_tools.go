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

// 本文件：Responses 工具定义 ⇄ Anthropic 扁平工具名（messages 路线专用）。
//
// Codex 发来的工具有四类：function、custom（freeform，如 apply_patch）、namespace
// （MCP server、multi_agent 等，内含子工具）与托管工具（web_search 等）。Anthropic 只认
// 扁平的函数式工具，因此：
//   - namespace 子工具展开为 "namespace__name"（超长截断、冲突加后缀）；
//   - custom 工具投影为只有一个字符串参数 input 的函数，原始定义附在描述里；
//   - 托管工具在 Anthropic 上没有对应物，丢弃（记录在 droppedHosted 里供日志使用）。
//
// 映射表在请求转换时建立，响应翻译时据此把 tool_use 还原成 function_call / custom_tool_call。

import (
	"encoding/json"
	"regexp"
	"strconv"
)

const (
	// customToolInputField 是 custom 工具投影成函数后唯一的参数名。
	customToolInputField = "input"
	// customToolInputDescription 是该参数的说明（提示模型原样输出 freeform 文本）。
	customToolInputDescription = "Raw string input for the original custom tool. " +
		"Preserve formatting exactly and follow the original tool definition embedded in the description."
	// anthropicToolNameMaxLen 是 Anthropic 工具名长度上限。
	anthropicToolNameMaxLen = 64
)

// messagesToolKind 区分工具在 Responses 侧的形态。
type messagesToolKind int

const (
	messagesToolFunction messagesToolKind = iota
	messagesToolCustom
)

// messagesToolSpec 是一个扁平工具名对应的 Responses 侧原始身份。
type messagesToolSpec struct {
	kind      messagesToolKind
	name      string
	namespace string
	// strict 是 function 工具原始的 strict 取值（chat 路线透传用；Anthropic 路线不使用）。
	strict    any
	hasStrict bool
}

// messagesToolKey 是 (namespace, name) 组合键。
type messagesToolKey struct {
	namespace string
	name      string
}

// messagesToolContext 保存一次请求的工具映射。
type messagesToolContext struct {
	// anthropicTools 是按请求顺序生成的 Anthropic 工具定义。
	anthropicTools []any
	byFlat         map[string]messagesToolSpec
	bySource       map[messagesToolKey]string
	// droppedHosted 是被丢弃的托管工具类型（仅用于日志）。
	droppedHosted []string
}

// newMessagesToolContext 从请求的 tools 与 input 中的 additional_tools 建立映射。
// compaction 为 true 时不声明任何工具（压缩请求只应产出摘要）。
func newMessagesToolContext(reqBody map[string]any, compaction bool) *messagesToolContext {
	c := &messagesToolContext{
		byFlat:   map[string]messagesToolSpec{},
		bySource: map[messagesToolKey]string{},
	}
	if compaction {
		return c
	}
	if tools, ok := reqBody["tools"].([]any); ok {
		for _, t := range tools {
			c.addTool(t, "")
		}
	}
	// Codex 会在会话中途以 additional_tools item 追加工具。
	if items, ok := reqBody["input"].([]any); ok {
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			if itemType(item) != "additional_tools" {
				continue
			}
			if tools, ok := item["tools"].([]any); ok {
				for _, t := range tools {
					c.addTool(t, "")
				}
			}
		}
	}
	return c
}

// empty 报告是否没有任何可声明的工具。
func (c *messagesToolContext) empty() bool { return len(c.anthropicTools) == 0 }

func (c *messagesToolContext) addTool(raw any, namespace string) {
	tool, ok := raw.(map[string]any)
	if !ok {
		return
	}
	name, _ := tool["name"].(string)
	switch toolType, _ := tool["type"].(string); toolType {
	case "function":
		if name == "" {
			return
		}
		flat := c.flatName(namespace, name)
		desc, _ := tool["description"].(string)
		spec := messagesToolSpec{kind: messagesToolFunction, name: name, namespace: namespace}
		spec.strict, spec.hasStrict = tool["strict"]
		c.push(flat, spec, map[string]any{
			"name":         flat,
			"description":  desc,
			"input_schema": normalizeToolSchema(tool["parameters"]),
		})
	case "custom":
		if name == "" {
			return
		}
		flat := c.flatName(namespace, name)
		c.push(flat, messagesToolSpec{kind: messagesToolCustom, name: name, namespace: namespace}, map[string]any{
			"name":         flat,
			"description":  customToolDescription(tool),
			"input_schema": customToolSchema(),
		})
	case "namespace":
		if name == "" {
			return
		}
		if children, ok := tool["tools"].([]any); ok {
			for _, child := range children {
				c.addTool(child, name)
			}
		}
	case "":
	default:
		c.droppedHosted = append(c.droppedHosted, toolType)
	}
}

func (c *messagesToolContext) push(flat string, spec messagesToolSpec, def map[string]any) {
	key := messagesToolKey{namespace: spec.namespace, name: spec.name}
	if _, exists := c.bySource[key]; exists {
		return
	}
	c.bySource[key] = flat
	c.byFlat[flat] = spec
	c.anthropicTools = append(c.anthropicTools, def)
}

// flatName 为 (namespace, name) 生成唯一的 Anthropic 工具名。
func (c *messagesToolContext) flatName(namespace, name string) string {
	if existing, ok := c.bySource[messagesToolKey{namespace: namespace, name: name}]; ok {
		return existing
	}
	base := flatToolBase(namespace, name)
	candidate := truncateRunes(base, anthropicToolNameMaxLen)
	for suffix := 2; ; suffix++ {
		if _, taken := c.byFlat[candidate]; !taken {
			return candidate
		}
		tail := "_" + strconv.Itoa(suffix)
		candidate = truncateRunes(base, anthropicToolNameMaxLen-len(tail)) + tail
	}
}

// upstreamName 是历史调用 item 在上游使用的扁平名（工具已不在本轮声明里时按规则推导）。
func (c *messagesToolContext) upstreamName(name, namespace string) string {
	if flat, ok := c.bySource[messagesToolKey{namespace: namespace, name: name}]; ok {
		return flat
	}
	return truncateRunes(flatToolBase(namespace, name), anthropicToolNameMaxLen)
}

// lookup 按扁平名查原始身份。
func (c *messagesToolContext) lookup(flat string) (messagesToolSpec, bool) {
	spec, ok := c.byFlat[flat]
	return spec, ok
}

// isCustom 报告扁平名是否对应 custom 工具。
func (c *messagesToolContext) isCustom(flat string) bool {
	spec, ok := c.lookup(flat)
	return ok && spec.kind == messagesToolCustom
}

// responseToolCallItem 把上游 tool_use 还原成 Responses 输出 item。
func (c *messagesToolContext) responseToolCallItem(itemID, callID, flat, arguments string) map[string]any {
	spec, ok := c.lookup(flat)
	if !ok {
		return map[string]any{
			"id": itemID, "type": "function_call", "status": "completed",
			"call_id": callID, "name": flat, "arguments": arguments,
		}
	}
	var item map[string]any
	if spec.kind == messagesToolCustom {
		item = map[string]any{
			"id": itemID, "type": "custom_tool_call", "status": "completed",
			"call_id": callID, "name": spec.name, "input": customInputFromArguments(arguments),
		}
	} else {
		item = map[string]any{
			"id": itemID, "type": "function_call", "status": "completed",
			"call_id": callID, "name": spec.name, "arguments": arguments,
		}
	}
	if spec.namespace != "" {
		item["namespace"] = spec.namespace
	}
	return item
}

// customInputFromArguments 从投影参数 {"input": "..."} 中取回 freeform 文本；
// 形态不符时原样返回参数字符串（宁可让工具报错，也不静默丢内容）。
func customInputFromArguments(arguments string) string {
	var obj map[string]any
	if json.Unmarshal([]byte(arguments), &obj) == nil {
		if s, ok := obj[customToolInputField].(string); ok {
			return s
		}
	}
	return arguments
}

// customToolDescription 把 custom 工具的原始定义（含 grammar）附在描述后，供模型遵循。
func customToolDescription(tool map[string]any) string {
	def := make(map[string]any, len(tool))
	for k, v := range tool {
		if k != "type" {
			def[k] = v
		}
	}
	encoded, _ := json.Marshal(def)
	base, _ := tool["description"].(string)
	return base + "\n\nOriginal tool definition:\n```json\n" + string(encoded) + "\n```"
}

// customToolSchema 是 custom 工具投影后的参数 schema。
func customToolSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			customToolInputField: map[string]any{"type": "string", "description": customToolInputDescription},
		},
		"required": []any{customToolInputField},
	}
}

// normalizeToolSchema 保证 input_schema 是 type=object 的对象（Anthropic 必填）。
func normalizeToolSchema(v any) map[string]any {
	schema, ok := v.(map[string]any)
	if !ok || schema == nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	out := make(map[string]any, len(schema)+1)
	for k, val := range schema {
		out[k] = val
	}
	if _, has := out["type"]; !has {
		out["type"] = "object"
	}
	return out
}

// reInvalidToolName 匹配 Anthropic 工具名不允许的字符。
var reInvalidToolName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func flatToolBase(namespace, name string) string {
	clean := reInvalidToolName.ReplaceAllString(name, "_")
	if namespace == "" {
		return clean
	}
	return reInvalidToolName.ReplaceAllString(namespace, "_") + "__" + clean
}

// truncateRunes 按字节截断（工具名已被清洗为 ASCII）。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// itemType 取 Responses item 的 type（缺省为空串）。
func itemType(item map[string]any) string {
	if item == nil {
		return ""
	}
	t, _ := item["type"].(string)
	return t
}
