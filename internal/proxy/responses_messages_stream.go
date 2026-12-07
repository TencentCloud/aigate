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

// 本文件：Anthropic Messages SSE → OpenAI Responses SSE（messages 路线的流式翻译）。
//
// 同步状态机：逐个喂入 Anthropic 事件，返回要写给客户端的 Responses SSE 帧。
//   - 文本与思考摘要按到达顺序增量下发；
//   - 工具调用缓冲到 content_block_stop，校验参数 JSON 后一次性以完整 item 下发——
//     客户端永远不会看到半截工具调用；参数损坏时不下发，由终态决定是截断（incomplete）还是失败；
//   - 思考块结束时把「思考文本 + 签名」封装进 reasoning.encrypted_content，供下轮回放；
//   - 文本消息的 output_item.done 延后到下一个文本/工具块或终态，以便标注 phase
//     （commentary = 工具调用前的过程说明，final_answer = 最终回答）。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"

	"aigate/internal/provider"
)

// messagesBlockKind 是 Anthropic 内容块的类别。
type messagesBlockKind int

const (
	messagesBlockIgnored messagesBlockKind = iota
	messagesBlockText
	messagesBlockThinking
	messagesBlockTool
)

// messagesStreamBlock 是一个进行中的内容块。
type messagesStreamBlock struct {
	kind        messagesBlockKind
	outputIndex int
	itemID      string
	callID      string
	name        string
	text        string
	signature   string
	redacted    string
	startInput  map[string]any
	sawDelta    bool
}

// messagesOutputEntry 是已完成的输出 item 及其 output_index。
type messagesOutputEntry struct {
	index int
	item  map[string]any
}

// messagesStreamOutcome 是终态类别（供日志与重试判定）。
type messagesStreamOutcome string

const (
	messagesOutcomeCompleted  messagesStreamOutcome = "completed"
	messagesOutcomeIncomplete messagesStreamOutcome = "incomplete"
	messagesOutcomeFailed     messagesStreamOutcome = "failed"
)

// messagesStreamConverter 把一个 Anthropic 流翻译为一个 Responses 流。
type messagesStreamConverter struct {
	tools      *messagesToolContext
	model      string
	responseID string
	store      bool
	createdAt  int64

	started         bool
	outcome         messagesStreamOutcome
	nextOutputIndex int
	sequence        int
	blocks          map[int]*messagesStreamBlock
	output          []messagesOutputEntry
	// pendingMessage 是等待 output_item.done 的文本消息在 output 中的位置（-1 表示没有）。
	pendingMessage int
	// brokenTool 记录参数损坏的工具块（从不下发给客户端）。
	brokenTool string
	usage      map[string]any
	stopReason string
	// producedContent 为 true 表示已开始产出文本/思考/工具块（首字节前重试的判定依据）。
	producedContent bool
	// terminal 是终态事件里的 response 对象（落库与非流式回包使用）。
	terminal map[string]any
}

func newMessagesStreamConverter(tools *messagesToolContext, requestedModel, respID string, store bool) *messagesStreamConverter {
	return &messagesStreamConverter{
		tools:          tools,
		model:          requestedModel,
		responseID:     respID,
		store:          store,
		createdAt:      time.Now().Unix(),
		blocks:         map[int]*messagesStreamBlock{},
		pendingMessage: -1,
		usage:          map[string]any{},
	}
}

// finished 报告是否已写出终态事件。
func (c *messagesStreamConverter) finished() bool { return c.outcome != "" }

// push 喂入一个 Anthropic 事件，返回要写给客户端的 SSE 帧。
func (c *messagesStreamConverter) push(event map[string]any) [][]byte {
	if c.finished() {
		return nil
	}
	var out [][]byte
	index := intOf(event["index"])
	switch event["type"] {
	case "message_start":
		if msg, ok := event["message"].(map[string]any); ok {
			mergeUsage(c.usage, msg["usage"])
		}
		c.start(&out)
	case "content_block_start":
		c.start(&out)
		block, _ := event["content_block"].(map[string]any)
		c.blockStart(index, block, &out)
	case "content_block_delta":
		delta, _ := event["delta"].(map[string]any)
		c.blockDelta(index, delta, &out)
	case "content_block_stop":
		c.blockStop(index, &out)
	case "message_delta":
		if delta, ok := event["delta"].(map[string]any); ok {
			if reason, _ := delta["stop_reason"].(string); reason != "" {
				c.stopReason = reason
			}
		}
		mergeUsage(c.usage, event["usage"])
	case "message_stop":
		c.start(&out)
		out = append(out, c.complete()...)
	case "error":
		message, code := "upstream stream error", "server_error"
		if e, ok := event["error"].(map[string]any); ok {
			if m, _ := e["message"].(string); m != "" {
				message = m
			}
			if t, _ := e["type"].(string); t != "" {
				code = t
			}
		}
		c.start(&out)
		out = append(out, c.fail(message, code)...)
	}
	return out
}

// interrupt 在上游流未以 message_stop 结束时收尾（断流、空闲超时、客户端取消）。
func (c *messagesStreamConverter) interrupt(message string) [][]byte {
	if c.finished() {
		return nil
	}
	var out [][]byte
	c.start(&out)
	return append(out, c.fail(message, "server_error")...)
}

// failWithCode 以指定错误码收尾（首字节前的上游错误改走流内终态时使用）。
func (c *messagesStreamConverter) failWithCode(message, code string) [][]byte {
	if c.finished() {
		return nil
	}
	var out [][]byte
	c.start(&out)
	return append(out, c.fail(message, code)...)
}

func (c *messagesStreamConverter) start(out *[][]byte) {
	if c.started {
		return
	}
	c.started = true
	resp := c.baseResponse(respStatusInProgress, []any{}, nil)
	*out = append(*out,
		c.event("response.created", map[string]any{"type": "response.created", "response": resp}),
		c.event("response.in_progress", map[string]any{"type": "response.in_progress", "response": resp}),
	)
}

func (c *messagesStreamConverter) blockStart(index int, block map[string]any, out *[][]byte) {
	kind := messagesBlockIgnored
	switch block["type"] {
	case "text":
		kind = messagesBlockText
	case "thinking", "redacted_thinking":
		kind = messagesBlockThinking
	case "tool_use":
		kind = messagesBlockTool
	}
	if kind == messagesBlockIgnored {
		c.blocks[index] = &messagesStreamBlock{kind: kind}
		return
	}
	if kind == messagesBlockText || kind == messagesBlockTool {
		// 后续出现文本或工具块，说明上一条文本是过程说明：此刻收尾，保证 item 顺序与生成顺序一致。
		c.finishPendingMessage("commentary", out)
	}
	c.producedContent = true
	st := &messagesStreamBlock{kind: kind, outputIndex: c.nextOutputIndex}
	c.nextOutputIndex++
	switch kind {
	case messagesBlockText:
		st.itemID = "msg_" + randomHex()
		st.text, _ = block["text"].(string)
		*out = append(*out,
			c.event("response.output_item.added", map[string]any{
				"type": "response.output_item.added", "output_index": st.outputIndex,
				"item": map[string]any{"id": st.itemID, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}},
			}),
			c.event("response.content_part.added", map[string]any{
				"type": "response.content_part.added", "item_id": st.itemID, "output_index": st.outputIndex,
				"content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
			}),
		)
		if st.text != "" {
			*out = append(*out, c.textDelta(st, st.text))
		}
	case messagesBlockThinking:
		st.itemID = "rs_" + randomHex()
		st.text, _ = block["thinking"].(string)
		st.signature, _ = block["signature"].(string)
		if block["type"] == "redacted_thinking" {
			st.redacted, _ = block["data"].(string)
		}
		*out = append(*out, c.event("response.output_item.added", map[string]any{
			"type": "response.output_item.added", "output_index": st.outputIndex,
			"item": map[string]any{"id": st.itemID, "type": "reasoning", "status": "in_progress", "summary": []any{}},
		}))
	case messagesBlockTool:
		// item 前缀（fc_ / ctc_）取决于工具类别，在 blockStop 决定；此前不下发任何事件。
		st.callID, _ = block["id"].(string)
		if st.callID == "" {
			st.callID = "call_" + randomHex()
		}
		st.name, _ = block["name"].(string)
		if input, ok := block["input"].(map[string]any); ok && len(input) > 0 {
			st.startInput = input
		}
	}
	c.blocks[index] = st
}

func (c *messagesStreamConverter) blockDelta(index int, delta map[string]any, out *[][]byte) {
	st, ok := c.blocks[index]
	if !ok {
		return
	}
	switch {
	case st.kind == messagesBlockText && delta["type"] == "text_delta":
		text, _ := delta["text"].(string)
		if text == "" {
			return
		}
		st.text += text
		*out = append(*out, c.textDelta(st, text))
	case st.kind == messagesBlockThinking && delta["type"] == "thinking_delta":
		text, _ := delta["thinking"].(string)
		if text == "" {
			return
		}
		first := st.text == "" && !st.sawDelta
		st.sawDelta = true
		st.text += text
		if first {
			*out = append(*out, c.event("response.reasoning_summary_part.added", map[string]any{
				"type": "response.reasoning_summary_part.added", "item_id": st.itemID, "output_index": st.outputIndex,
				"summary_index": 0, "part": map[string]any{"type": "summary_text", "text": ""},
			}))
		}
		*out = append(*out, c.event("response.reasoning_summary_text.delta", map[string]any{
			"type": "response.reasoning_summary_text.delta", "item_id": st.itemID, "output_index": st.outputIndex,
			"summary_index": 0, "delta": text,
		}))
	case st.kind == messagesBlockThinking && delta["type"] == "signature_delta":
		sig, _ := delta["signature"].(string)
		st.signature += sig
	case st.kind == messagesBlockTool && delta["type"] == "input_json_delta":
		part, _ := delta["partial_json"].(string)
		st.sawDelta = true
		st.text += part
	}
}

// finishPendingMessage 写出延后的文本消息 output_item.done（phase 为空表示不标注）。
func (c *messagesStreamConverter) finishPendingMessage(phase string, out *[][]byte) {
	if c.pendingMessage < 0 {
		return
	}
	entry := c.output[c.pendingMessage]
	c.pendingMessage = -1
	if phase != "" {
		entry.item["phase"] = phase
	}
	*out = append(*out, c.event("response.output_item.done", map[string]any{
		"type": "response.output_item.done", "output_index": entry.index, "item": entry.item,
	}))
}

func (c *messagesStreamConverter) blockStop(index int, out *[][]byte) {
	st, ok := c.blocks[index]
	if !ok {
		return
	}
	delete(c.blocks, index)
	switch st.kind {
	case messagesBlockText:
		part := map[string]any{"type": "output_text", "text": st.text, "annotations": []any{}}
		item := map[string]any{
			"id": st.itemID, "type": "message", "status": "completed", "role": "assistant", "content": []any{part},
		}
		*out = append(*out,
			c.event("response.output_text.done", map[string]any{
				"type": "response.output_text.done", "item_id": st.itemID, "output_index": st.outputIndex,
				"content_index": 0, "text": st.text,
			}),
			c.event("response.content_part.done", map[string]any{
				"type": "response.content_part.done", "item_id": st.itemID, "output_index": st.outputIndex,
				"content_index": 0, "part": part,
			}),
		)
		c.finishPendingMessage("commentary", out)
		c.output = append(c.output, messagesOutputEntry{index: st.outputIndex, item: item})
		c.pendingMessage = len(c.output) - 1
	case messagesBlockThinking:
		source := map[string]any{"type": "thinking", "thinking": st.text, "signature": st.signature}
		if st.redacted != "" {
			source = map[string]any{"type": "redacted_thinking", "data": st.redacted}
		}
		summary := []any{}
		if st.text != "" {
			summary = []any{map[string]any{"type": "summary_text", "text": st.text}}
		}
		item := map[string]any{"id": st.itemID, "type": "reasoning", "summary": summary}
		if enc, ok := encodeThinkingBlock(source); ok {
			item["encrypted_content"] = enc
		}
		if st.text != "" {
			*out = append(*out,
				c.event("response.reasoning_summary_text.done", map[string]any{
					"type": "response.reasoning_summary_text.done", "item_id": st.itemID,
					"output_index": st.outputIndex, "summary_index": 0, "text": st.text,
				}),
				c.event("response.reasoning_summary_part.done", map[string]any{
					"type": "response.reasoning_summary_part.done", "item_id": st.itemID,
					"output_index": st.outputIndex, "summary_index": 0,
					"part": map[string]any{"type": "summary_text", "text": st.text},
				}),
			)
		}
		*out = append(*out, c.event("response.output_item.done", map[string]any{
			"type": "response.output_item.done", "output_index": st.outputIndex, "item": item,
		}))
		c.output = append(c.output, messagesOutputEntry{index: st.outputIndex, item: item})
	case messagesBlockTool:
		if c.brokenTool != "" {
			// 损坏的调用之后不再下发任何调用：本轮不会正常完成。
			return
		}
		arguments, ok := messagesToolArguments(st)
		if !ok {
			c.brokenTool = st.name
			return
		}
		prefix := "fc_"
		if c.tools.isCustom(st.name) {
			prefix = "ctc_"
		}
		itemID := prefix + randomHex()
		item := c.tools.responseToolCallItem(itemID, st.callID, st.name, arguments)
		added := make(map[string]any, len(item))
		for k, v := range item {
			added[k] = v
		}
		added["status"] = respStatusInProgress
		if item["type"] == "function_call" {
			added["arguments"] = ""
		} else {
			added["input"] = ""
		}
		*out = append(*out, c.event("response.output_item.added", map[string]any{
			"type": "response.output_item.added", "output_index": st.outputIndex, "item": added,
		}))
		if item["type"] == "function_call" {
			*out = append(*out,
				c.event("response.function_call_arguments.delta", map[string]any{
					"type": "response.function_call_arguments.delta", "item_id": itemID,
					"output_index": st.outputIndex, "delta": arguments,
				}),
				c.event("response.function_call_arguments.done", map[string]any{
					"type": "response.function_call_arguments.done", "item_id": itemID,
					"output_index": st.outputIndex, "arguments": arguments,
				}),
			)
		} else {
			*out = append(*out, c.event("response.custom_tool_call_input.done", map[string]any{
				"type": "response.custom_tool_call_input.done", "item_id": itemID,
				"output_index": st.outputIndex, "input": item["input"],
			}))
		}
		*out = append(*out, c.event("response.output_item.done", map[string]any{
			"type": "response.output_item.done", "output_index": st.outputIndex, "item": item,
		}))
		c.output = append(c.output, messagesOutputEntry{index: st.outputIndex, item: item})
	}
}

func (c *messagesStreamConverter) complete() [][]byte {
	var out [][]byte
	// 上游未关闭的块（防御性）按到达顺序收尾。
	open := make([]int, 0, len(c.blocks))
	for idx := range c.blocks {
		open = append(open, idx)
	}
	sort.Ints(open)
	for _, idx := range open {
		c.blockStop(idx, &out)
	}
	status, reason := mapMessagesStopReason(c.stopReason)
	if reason == "content_filter" {
		return append(out, c.fail("the upstream model refused to answer this request", "content_filter")...)
	}
	if c.brokenTool != "" && status != respStatusIncomplete {
		return append(out, c.fail("upstream produced invalid tool arguments for "+c.brokenTool, "invalid_upstream_response")...)
	}
	if c.stopReason == "" && !c.producedContent {
		// 上游偶发 200 + 空内容 + 空 stop_reason。
		return append(out, c.fail("upstream returned an empty response", "empty_response")...)
	}
	phase := ""
	switch {
	case c.stopReason == "tool_use":
		phase = "commentary"
	case status == respStatusCompleted:
		phase = "final_answer"
	}
	c.finishPendingMessage(phase, &out)
	resp := c.baseResponse(status, c.sortedOutput(), c.responsesUsage())
	if reason != "" {
		resp["incomplete_details"] = map[string]any{"reason": reason}
	}
	name := "response.completed"
	c.outcome = messagesOutcomeCompleted
	if status == respStatusIncomplete {
		name = "response.incomplete"
		c.outcome = messagesOutcomeIncomplete
	}
	c.terminal = resp
	return append(out, c.event(name, map[string]any{"type": name, "response": resp}))
}

func (c *messagesStreamConverter) fail(message, code string) [][]byte {
	if c.finished() {
		return nil
	}
	var out [][]byte
	c.finishPendingMessage("", &out)
	resp := c.baseResponse(respStatusFailed, c.sortedOutput(), c.responsesUsage())
	resp["error"] = map[string]any{"code": code, "message": message}
	c.outcome = messagesOutcomeFailed
	c.terminal = resp
	return append(out, c.event("response.failed", map[string]any{"type": "response.failed", "response": resp}))
}

func (c *messagesStreamConverter) sortedOutput() []any {
	entries := append([]messagesOutputEntry(nil), c.output...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].index < entries[j].index })
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.item)
	}
	return out
}

// responsesUsage 把 Anthropic usage 转成 Responses usage：Anthropic 的 input_tokens 不含缓存读写，
// Responses 的 input_tokens 含，因此要加回。
func (c *messagesStreamConverter) responsesUsage() map[string]any {
	fresh, cacheRead, cacheWrite, output := c.usageCounts()
	input := fresh + cacheRead + cacheWrite
	return map[string]any{
		"input_tokens":          input,
		"input_tokens_details":  map[string]any{"cached_tokens": cacheRead},
		"output_tokens":         output,
		"output_tokens_details": map[string]any{"reasoning_tokens": 0},
		"total_tokens":          input + output,
	}
}

func (c *messagesStreamConverter) usageCounts() (fresh, cacheRead, cacheWrite, output int) {
	return intOf(c.usage["input_tokens"]), intOf(c.usage["cache_read_input_tokens"]),
		intOf(c.usage["cache_creation_input_tokens"]), intOf(c.usage["output_tokens"])
}

// providerUsage 是记账用的用量（与 anthropic-messages chat 路径同一口径）。
func (c *messagesStreamConverter) providerUsage() *provider.Usage {
	if len(c.usage) == 0 {
		return nil
	}
	fresh, cacheRead, cacheWrite, output := c.usageCounts()
	return provider.NewAnthropicUsage(fresh, output, cacheRead, cacheWrite)
}

func (c *messagesStreamConverter) baseResponse(status string, output []any, usage map[string]any) map[string]any {
	resp := map[string]any{
		"id":         c.responseID,
		"object":     respObjectResponse,
		"created_at": c.createdAt,
		"status":     status,
		"model":      c.model,
		"output":     output,
		"store":      c.store,
	}
	if usage != nil {
		resp["usage"] = usage
	}
	return resp
}

func (c *messagesStreamConverter) textDelta(st *messagesStreamBlock, text string) []byte {
	return c.event("response.output_text.delta", map[string]any{
		"type": "response.output_text.delta", "item_id": st.itemID, "output_index": st.outputIndex,
		"content_index": 0, "delta": text,
	})
}

func (c *messagesStreamConverter) event(name string, data map[string]any) []byte {
	data["sequence_number"] = c.sequence
	c.sequence++
	encoded, err := json.Marshal(data)
	if err != nil {
		encoded = []byte("{}")
	}
	frame := make([]byte, 0, len(encoded)+len(name)+16)
	frame = append(frame, "event: "...)
	frame = append(frame, name...)
	frame = append(frame, "\ndata: "...)
	frame = append(frame, encoded...)
	return append(frame, "\n\n"...)
}

// messagesToolArguments 返回工具参数 JSON 字符串；不是 JSON 对象时返回 false。
func messagesToolArguments(st *messagesStreamBlock) (string, bool) {
	if st.text == "" {
		if st.startInput != nil {
			encoded, _ := json.Marshal(st.startInput)
			return string(encoded), true
		}
		return "{}", true
	}
	var obj map[string]any
	if json.Unmarshal([]byte(st.text), &obj) != nil || obj == nil {
		return "", false
	}
	encoded, _ := json.Marshal(obj)
	return string(encoded), true
}

// mapMessagesStopReason 把 Anthropic stop_reason 映射为 Responses 终态与 incomplete 原因。
func mapMessagesStopReason(stop string) (status, reason string) {
	switch stop {
	case "max_tokens", "model_context_window_exceeded":
		return respStatusIncomplete, "max_output_tokens"
	case "refusal":
		return respStatusIncomplete, "content_filter"
	case "pause_turn":
		return respStatusIncomplete, ""
	}
	return respStatusCompleted, ""
}

func mergeUsage(target map[string]any, src any) {
	m, ok := src.(map[string]any)
	if !ok {
		return
	}
	for k, v := range m {
		if v != nil {
			target[k] = v
		}
	}
}

func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

// randomHex 生成 24 位随机十六进制，用于 item / call ID（非安全敏感，熵源失败时退化为时间戳）。
func randomHex() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return hex.EncodeToString(b[:])
}
