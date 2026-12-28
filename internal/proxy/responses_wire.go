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

// 本文件提供 Responses API 的共享协议归一化纯函数（不依赖 HTTP/存储）：
//   - responsesMeta：每请求的回显字段与身份字段；
//   - buildResponsesResponse：按 meta 构造满足官方 required 结构的 Response；
//   - normalizeResponsesResponse / ensureResponsesResponseShape：归一化实时响应与历史存储体；
//   - normalizeResponsesUsage / normalizeResponsesItem / normalizeResponsesEvent：补 usage、item、事件字段；
//   - responsesErrorBody / responsesErrorType：统一错误体里的 error 对象与类型兜底。
// 所有归一化函数均保持幂等，并保留未知扩展字段。

import (
	"encoding/json"
	"fmt"
	"time"
)

// responsesMeta 保存单次 Responses 请求的身份字段与需回显的标准字段。
type responsesMeta struct {
	ID                 string
	Model              string
	Store              bool
	CreatedAt          int64
	Instructions       any
	ToolChoice         any
	PreviousResponseID any
	Tools              []any
	Temperature        float64
	TopP               float64
	ParallelToolCalls  bool
	Metadata           map[string]any
}

// newResponsesMeta 从原始请求体提取回显字段并填入官方默认值。
func newResponsesMeta(reqBody map[string]any, id, model string, store bool) responsesMeta {
	meta := responsesMeta{
		ID:                id,
		Model:             model,
		Store:             store,
		CreatedAt:         time.Now().Unix(),
		ToolChoice:        "auto",
		Tools:             []any{},
		Temperature:       1,
		TopP:              1,
		ParallelToolCalls: true,
		Metadata:          map[string]any{},
	}
	if reqBody == nil {
		return meta
	}
	if v, ok := reqBody["instructions"]; ok {
		meta.Instructions = v
	}
	if tools, ok := reqBody["tools"].([]any); ok && tools != nil {
		meta.Tools = append([]any{}, tools...)
	}
	if v, ok := reqBody["tool_choice"]; ok && v != nil {
		meta.ToolChoice = v
	}
	if v, ok := reqBody["temperature"]; ok {
		if f, ok := responsesFloatValue(v); ok {
			meta.Temperature = f
		}
	}
	if v, ok := reqBody["top_p"]; ok {
		if f, ok := responsesFloatValue(v); ok {
			meta.TopP = f
		}
	}
	if v, ok := reqBody["parallel_tool_calls"].(bool); ok {
		meta.ParallelToolCalls = v
	}
	if v, ok := reqBody["metadata"].(map[string]any); ok && v != nil {
		meta.Metadata = make(map[string]any, len(v))
		for k, val := range v {
			meta.Metadata[k] = val
		}
	}
	if v, ok := reqBody["previous_response_id"]; ok {
		meta.PreviousResponseID = v
	}
	return meta
}

// buildResponsesResponse 由 meta 构造完整 Response 骨架；进行中事件 usage 固定为 null，
// 终态才把 usage 归一化为完整结构。
func buildResponsesResponse(meta responsesMeta, status string, output []any, usage map[string]any) map[string]any {
	if output == nil {
		output = []any{}
	}
	tools := meta.Tools
	if tools == nil {
		tools = []any{}
	}
	toolChoice := meta.ToolChoice
	if toolChoice == nil {
		toolChoice = "auto"
	}
	metadata := meta.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	resp := map[string]any{
		"id":                   meta.ID,
		"object":               respObjectResponse,
		"access_programs":      nil,
		"created_at":           meta.CreatedAt,
		"error":                nil,
		"incomplete_details":   nil,
		"instructions":         meta.Instructions,
		"model":                meta.Model,
		"tools":                tools,
		"tool_choice":          toolChoice,
		"temperature":          meta.Temperature,
		"top_p":                meta.TopP,
		"parallel_tool_calls":  meta.ParallelToolCalls,
		"metadata":             metadata,
		"previous_response_id": meta.PreviousResponseID,
		"status":               status,
		"store":                meta.Store,
		"output":               output,
		"usage":                nil,
	}
	if responsesStatusTerminal(status) && usage != nil {
		resp["usage"] = normalizeResponsesUsage(usage)
	}
	for _, raw := range output {
		if item, ok := raw.(map[string]any); ok {
			normalizeResponsesItem(item, meta.ID)
		}
	}
	return resp
}

// responsesStatusTerminal 判断状态是否为终态（终态才携带 usage）。
func responsesStatusTerminal(status string) bool {
	switch status {
	case respStatusCompleted, respStatusIncomplete, respStatusFailed, "cancelled":
		return true
	}
	return false
}

// ensureResponsesResponseShape 只给历史存储体补缺失的 Response required 字段，不动已有值。
func ensureResponsesResponseShape(resp map[string]any) {
	if resp == nil {
		return
	}
	for _, key := range []string{"access_programs", "error", "incomplete_details", "instructions"} {
		if _, ok := resp[key]; !ok {
			resp[key] = nil
		}
	}
	if responsesFieldMissing(resp, "id") {
		resp["id"] = ""
	}
	if responsesFieldMissing(resp, "object") {
		resp["object"] = respObjectResponse
	}
	if responsesFieldMissing(resp, "created_at") {
		resp["created_at"] = int64(0)
	}
	if responsesFieldMissing(resp, "model") {
		resp["model"] = ""
	}
	if responsesFieldMissing(resp, "tools") {
		resp["tools"] = []any{}
	}
	if responsesFieldMissing(resp, "metadata") {
		resp["metadata"] = map[string]any{}
	}
	if responsesFieldMissing(resp, "parallel_tool_calls") {
		resp["parallel_tool_calls"] = true
	}
	if responsesFieldMissing(resp, "tool_choice") {
		resp["tool_choice"] = "auto"
	}
	if _, ok := resp["temperature"]; !ok {
		resp["temperature"] = 1.0
	}
	if _, ok := resp["top_p"]; !ok {
		resp["top_p"] = 1.0
	}
}

// normalizeResponsesResponse 归一化响应对象：
// 身份字段（id/model/store/created_at）与请求回显字段以 meta 为准，status/usage/output 等业务结果保留，
// 仅补 required 结构与嵌套 item 字段；未知扩展字段不删除。
func normalizeResponsesResponse(resp map[string]any, meta responsesMeta) {
	if resp == nil {
		return
	}
	ensureResponsesResponseShape(resp)
	if meta.ID != "" {
		resp["id"] = meta.ID
	}
	if meta.Model != "" {
		resp["model"] = meta.Model
	}
	resp["store"] = meta.Store
	if meta.CreatedAt > 0 {
		resp["created_at"] = meta.CreatedAt
	}
	resp["instructions"] = meta.Instructions
	tools := meta.Tools
	if tools == nil {
		tools = []any{}
	}
	resp["tools"] = tools
	toolChoice := meta.ToolChoice
	if toolChoice == nil {
		toolChoice = "auto"
	}
	resp["tool_choice"] = toolChoice
	resp["temperature"] = meta.Temperature
	resp["top_p"] = meta.TopP
	resp["parallel_tool_calls"] = meta.ParallelToolCalls
	metadata := meta.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	resp["metadata"] = metadata
	resp["previous_response_id"] = meta.PreviousResponseID
	if status, _ := resp["status"].(string); status == "" {
		resp["status"] = respStatusCompleted
	}
	if output, ok := resp["output"].([]any); ok {
		for _, raw := range output {
			if item, ok := raw.(map[string]any); ok {
				normalizeResponsesItem(item, meta.ID)
			}
		}
	} else if responsesFieldMissing(resp, "output") {
		resp["output"] = []any{}
	}
	if usage, ok := resp["usage"].(map[string]any); ok {
		resp["usage"] = normalizeResponsesUsage(usage)
	} else if _, ok := resp["usage"]; !ok {
		resp["usage"] = nil
	}
	if raw, ok := resp["error"]; ok && raw != nil {
		resp["error"] = normalizeResponsesError(raw)
	}
}

// normalizeResponsesError 把 response.error（map 或裸字符串）收敛为协议 Error 对象：
// message/type 恒为字符串，param/code 恒为 string 或 null，缺失字段按兜底值补齐，
// 未知扩展字段保留；其它非 JSON 类型原样返回，保留既有编码失败路径。
func normalizeResponsesError(raw any) any {
	if raw == nil {
		return nil
	}
	out := map[string]any{}
	switch v := raw.(type) {
	case map[string]any:
		for k, val := range v {
			out[k] = val
		}
	case string:
		out["message"] = v
	default:
		return raw
	}
	message, _ := out["message"].(string)
	if message == "" {
		if rawMessage, ok := out["message"]; ok && rawMessage != nil {
			message = fmt.Sprint(rawMessage)
		}
	}
	if message == "" {
		message = "upstream returned an error"
	}
	out["message"] = message
	typ, _ := out["type"].(string)
	if typ == "" {
		if rawType, ok := out["type"]; ok && rawType != nil {
			typ = fmt.Sprint(rawType)
		}
		if typ == "" {
			typ = "upstream_error"
		}
		out["type"] = typ
	}
	out["param"] = responsesNullableString(out["param"])
	out["code"] = responsesNullableString(out["code"])
	return out
}

// normalizeResponsesUsage 补齐 usage 缺失的 details 与 token 计数，已有字段与扩展字段保留。
func normalizeResponsesUsage(usage map[string]any) map[string]any {
	if usage == nil {
		return nil
	}
	out := make(map[string]any, len(usage)+2)
	for k, v := range usage {
		out[k] = v
	}
	out["input_tokens"] = responsesTokenCount(usage["input_tokens"])
	out["output_tokens"] = responsesTokenCount(usage["output_tokens"])
	out["total_tokens"] = responsesTokenCount(usage["total_tokens"])
	out["input_tokens_details"] = responsesUsageDetails(usage["input_tokens_details"], "cached_tokens", "cache_write_tokens")
	out["output_tokens_details"] = responsesUsageDetails(usage["output_tokens_details"], "reasoning_tokens")
	return out
}

// responsesUsageDetails 复制 details 对象并补齐指定计数键。
func responsesUsageDetails(raw any, keys ...string) map[string]any {
	details := map[string]any{}
	if src, ok := raw.(map[string]any); ok {
		for k, v := range src {
			details[k] = v
		}
	}
	for _, key := range keys {
		details[key] = responsesTokenCount(details[key])
	}
	return details
}

// responsesTokenCount 取 token 计数，缺失或非法值按 0 处理。
func responsesTokenCount(v any) int {
	if n, ok := anthJSONInt(v); ok {
		return n
	}
	return 0
}

// normalizeResponsesItem 按 item 类型补齐 required 字段与稳定 id；已有值不覆盖。
func normalizeResponsesItem(item map[string]any, responseID string) {
	if item == nil {
		return
	}
	itemType, _ := item["type"].(string)
	switch itemType {
	case "message":
		if responsesStringEmpty(item, "id") {
			item["id"] = responsesItemID(responseID, "msg")
		}
		if responsesStringEmpty(item, "role") {
			item["role"] = "assistant"
		}
		if responsesStringEmpty(item, "status") {
			item["status"] = respStatusCompleted
		}
		if content, ok := item["content"].([]any); ok {
			for _, raw := range content {
				if part, ok := raw.(map[string]any); ok {
					normalizeResponsesPart(part)
				}
			}
		} else if _, ok := item["content"]; !ok || item["content"] == nil {
			item["content"] = []any{}
		}
	case "function_call":
		if responsesStringEmpty(item, "id") {
			item["id"] = responsesItemID(responseID, "fc")
		}
		if responsesStringEmpty(item, "status") {
			item["status"] = respStatusCompleted
		}
		if responsesStringEmpty(item, "call_id") {
			item["call_id"], _ = item["id"].(string)
		}
		responsesFillString(item, "name")
		responsesFillString(item, "arguments")
	case "custom_tool_call":
		if responsesStringEmpty(item, "id") {
			item["id"] = responsesItemID(responseID, "ctc")
		}
		if responsesStringEmpty(item, "status") {
			item["status"] = respStatusCompleted
		}
		if responsesStringEmpty(item, "call_id") {
			item["call_id"], _ = item["id"].(string)
		}
		responsesFillString(item, "name")
		responsesFillString(item, "input")
	case "reasoning":
		if responsesStringEmpty(item, "id") {
			item["id"] = responsesItemID(responseID, "rs")
		}
		if _, ok := item["summary"]; !ok || item["summary"] == nil {
			item["summary"] = []any{}
		}
	}
}

// normalizeResponsesPart 给 output_text part 补齐 annotations/logprobs/text。
func normalizeResponsesPart(part map[string]any) {
	if part == nil {
		return
	}
	if partType, _ := part["type"].(string); partType != "output_text" {
		return
	}
	responsesFillString(part, "text")
	if _, ok := part["annotations"]; !ok || part["annotations"] == nil {
		part["annotations"] = []any{}
	}
	if _, ok := part["logprobs"]; !ok || part["logprobs"] == nil {
		part["logprobs"] = []any{}
	}
}

// normalizeResponsesEvent 归一化已识别的 response.* 与 error 事件：
//   - 总是覆盖 sequence_number = seq（网关本地连续编号）；
//   - 嵌套 response 走 normalizeResponsesResponse；
//   - 嵌套 item/part 走对应归一化；
//   - output_text.delta/done 缺 logprobs 时补 []，已有值不覆盖；
//   - error 事件补齐顶层 code/message/param（string 或 null）；
//   - 未知事件只写 sequence_number，其余字段原样保留。
func normalizeResponsesEvent(ev map[string]any, seq int, meta responsesMeta) {
	if ev == nil {
		return
	}
	ev["sequence_number"] = seq
	eventType, _ := ev["type"].(string)
	switch eventType {
	case "error":
		normalizeResponsesErrorEvent(ev)
	case "response.created", "response.in_progress", "response.completed", "response.incomplete", "response.failed":
		if resp, ok := ev["response"].(map[string]any); ok {
			if status, _ := resp["status"].(string); status == "" {
				resp["status"] = responsesEventStatus(eventType)
			}
			normalizeResponsesResponse(resp, meta)
			return
		}
		ev["response"] = buildResponsesResponse(meta, responsesEventStatus(eventType), []any{}, nil)
	case "response.output_item.added", "response.output_item.done":
		responsesFillIndex(ev, "output_index")
		if item, ok := ev["item"].(map[string]any); ok {
			normalizeResponsesItem(item, meta.ID)
		}
	case "response.content_part.added", "response.content_part.done":
		responsesFillString(ev, "item_id")
		responsesFillIndex(ev, "output_index")
		responsesFillIndex(ev, "content_index")
		if part, ok := ev["part"].(map[string]any); ok {
			normalizeResponsesPart(part)
		}
	case "response.output_text.delta":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "delta")
		responsesFillIndex(ev, "output_index")
		responsesFillIndex(ev, "content_index")
		responsesFillLogprobs(ev)
	case "response.output_text.done":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "text")
		responsesFillIndex(ev, "output_index")
		responsesFillIndex(ev, "content_index")
		responsesFillLogprobs(ev)
	case "response.function_call_arguments.delta":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "delta")
		responsesFillIndex(ev, "output_index")
	case "response.function_call_arguments.done":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "arguments")
		responsesFillIndex(ev, "output_index")
	case "response.custom_tool_call_input.done":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "input")
		responsesFillIndex(ev, "output_index")
	case "response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		responsesFillString(ev, "item_id")
		responsesFillIndex(ev, "output_index")
		responsesFillIndex(ev, "summary_index")
		if part, ok := ev["part"].(map[string]any); ok {
			normalizeResponsesPart(part)
		}
	case "response.reasoning_summary_text.delta":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "delta")
		responsesFillIndex(ev, "output_index")
		responsesFillIndex(ev, "summary_index")
	case "response.reasoning_summary_text.done":
		responsesFillString(ev, "item_id")
		responsesFillString(ev, "text")
		responsesFillIndex(ev, "output_index")
		responsesFillIndex(ev, "summary_index")
	}
}

// normalizeResponsesErrorEvent 把错误事件整理成官方顶层 code/message/param 结构。
func normalizeResponsesErrorEvent(ev map[string]any) {
	nested, _ := ev["error"].(map[string]any)
	message, _ := ev["message"].(string)
	if message == "" {
		if nested != nil {
			if s, ok := nested["message"].(string); ok {
				message = s
			}
		} else if s, ok := ev["error"].(string); ok {
			message = s
		}
	}
	ev["message"] = message
	code, hasCode := ev["code"]
	param, hasParam := ev["param"]
	if nested != nil {
		if !hasCode || code == nil {
			if v, ok := nested["code"]; ok && v != nil {
				code = v
			}
		}
		if !hasParam || param == nil {
			if v, ok := nested["param"]; ok && v != nil {
				param = v
			}
		}
	}
	ev["code"] = responsesNullableString(code)
	ev["param"] = responsesNullableString(param)
	delete(ev, "error")
}

// responsesEventStatus 把 response.* 生命周期事件映射为内嵌 Response 的默认 status。
func responsesEventStatus(eventType string) string {
	switch eventType {
	case "response.created", "response.in_progress":
		return respStatusInProgress
	case "response.incomplete":
		return respStatusIncomplete
	case "response.failed":
		return respStatusFailed
	default:
		return respStatusCompleted
	}
}

// responsesFillString 仅在缺失或为 nil 时补空字符串。
func responsesFillString(obj map[string]any, key string) {
	if v, ok := obj[key]; !ok || v == nil {
		obj[key] = ""
	}
}

// responsesFillIndex 仅在缺失或为 nil 时补 0。
func responsesFillIndex(obj map[string]any, key string) {
	if v, ok := obj[key]; !ok || v == nil {
		obj[key] = 0
	}
}

// responsesFillLogprobs 仅在缺失或为 nil 时补空数组，已有值不覆盖。
func responsesFillLogprobs(obj map[string]any) {
	if v, ok := obj["logprobs"]; !ok || v == nil {
		obj["logprobs"] = []any{}
	}
}

// responsesFieldMissing 判断 required 字段是否缺失或为 nil。
func responsesFieldMissing(obj map[string]any, key string) bool {
	v, ok := obj[key]
	return !ok || v == nil
}

// responsesStringEmpty 判断字符串字段是否缺失、非字符串或空串。
func responsesStringEmpty(obj map[string]any, key string) bool {
	s, ok := obj[key].(string)
	return !ok || s == ""
}

// responsesItemID 生成稳定 item id：<responseID>_<suffix>。
func responsesItemID(responseID, suffix string) string {
	if responseID == "" {
		return suffix
	}
	return responseID + "_" + suffix
}

// responsesFloatValue 兼容 float64/int 等数值类型读取浮点字段。
func responsesFloatValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// responsesNullableString 把任意值收敛成 string 或 null。
func responsesNullableString(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return x
	case []byte:
		return string(x)
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

// responsesErrorBody 构造 Responses 统一错误体，error 内必填 message/type/param/code；
// extras 中的扩展键（如 guardrail_name、unit、currency）原样保留。
func responsesErrorBody(typ, message string, param, code any, extras map[string]any) map[string]any {
	errObj := make(map[string]any, len(extras)+4)
	for k, v := range extras {
		errObj[k] = v
	}
	if typ == "" {
		if t, ok := errObj["type"].(string); ok && t != "" {
			typ = t
		}
	}
	if typ == "" {
		typ = "invalid_request_error"
	}
	errObj["type"] = typ
	errObj["message"] = message
	errObj["param"] = responsesNullableString(param)
	errObj["code"] = responsesNullableString(code)
	return map[string]any{"error": errObj}
}

// responsesErrorType 按 HTTP 状态码给出 Responses 错误类型兜底。
func responsesErrorType(status int) string {
	switch {
	case status == 401:
		return "authentication_error"
	case status == 403:
		return "permission_error"
	case status >= 500 && status <= 599:
		return "server_error"
	case status == 429:
		return "rate_limit_error"
	default:
		return "invalid_request_error"
	}
}
