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

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/model"
	"aigate/internal/provider"
)

// mustJSONMap 把 JSON 文本解析为 map（测试辅助）。
func mustJSONMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

// messagesOf 返回转换结果中的 messages（role + content）。
func messagesOf(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, _ := body["messages"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, m := range raw {
		out = append(out, m.(map[string]any))
	}
	return out
}

func adaptiveCompat() model.CompatOptions {
	return model.CompatOptions{
		ResponsesRoute:         model.ResponsesRouteMessages,
		DefaultMaxOutputTokens: 64000,
		AnthropicThinking:      json.RawMessage(`{"type":"adaptive"}`),
	}
}

// TestConvertResponsesToMessages_SystemToolsAndThinking 覆盖 system 抽取、custom 工具投影、
// namespace 扁平化、托管工具丢弃、adaptive 思考与 effort 映射、max_tokens 默认值。
func TestConvertResponsesToMessages_SystemToolsAndThinking(t *testing.T) {
	req := mustJSONMap(t, `{
		"model":"claude","instructions":"be brief","reasoning":{"effort":"xhigh"},
		"tools":[
			{"type":"function","name":"shell","parameters":{"type":"object","properties":{"cmd":{"type":"string"}}}},
			{"type":"custom","name":"apply_patch","description":"patch files","format":{"type":"grammar","definition":"start: x"}},
			{"type":"namespace","name":"mcp__t3","tools":[{"type":"function","name":"list"}]},
			{"type":"web_search"}
		],
		"input":[
			{"type":"message","role":"developer","content":[{"type":"input_text","text":"dev rules"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}
		]}`)
	conv, err := convertResponsesToMessages(req, messagesConvertOptions{upstreamModel: "claude-up", compat: adaptiveCompat()})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	body := conv.body
	if body["model"] != "claude-up" || body["max_tokens"] != 64000 {
		t.Fatalf("model/max_tokens = %v/%v", body["model"], body["max_tokens"])
	}
	if body["system"] != "be brief\n\ndev rules" {
		t.Fatalf("system = %q", body["system"])
	}
	if th, _ := body["thinking"].(map[string]any); th["type"] != "adaptive" {
		t.Fatalf("thinking = %v", body["thinking"])
	}
	if cfg, _ := body["output_config"].(map[string]any); cfg["effort"] != "xhigh" {
		t.Fatalf("output_config = %v", body["output_config"])
	}
	tools, _ := body["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools = %d (%v), want 3 (hosted dropped)", len(tools), tools)
	}
	patch := tools[1].(map[string]any)
	schema := patch["input_schema"].(map[string]any)
	if _, ok := schema["properties"].(map[string]any)["input"]; !ok || !strings.Contains(patch["description"].(string), "start: x") {
		t.Fatalf("custom tool not projected: %v", patch)
	}
	if name := tools[2].(map[string]any)["name"]; name != "mcp__t3__list" {
		t.Fatalf("namespace tool name = %v", name)
	}
	if !conv.tools.isCustom("apply_patch") {
		t.Fatal("apply_patch should map back to a custom tool")
	}
	msgs := messagesOf(t, body)
	if len(msgs) != 1 || msgs[0]["role"] != "user" {
		t.Fatalf("messages = %v", msgs)
	}
}

// TestConvertResponsesToMessages_ThinkingRoundTripAndImages 覆盖：网关思考封装回放、
// 其他上游推理密文丢弃、custom 工具历史、工具结果图片挪到独立 user 消息。
func TestConvertResponsesToMessages_ThinkingRoundTripAndImages(t *testing.T) {
	enc, ok := encodeThinkingBlock(map[string]any{"type": "thinking", "thinking": "plan", "signature": "sig"})
	if !ok {
		t.Fatal("encode thinking failed")
	}
	png := "data:image/png;base64,iVBORw0KGgo="
	req := map[string]any{
		"tools": []any{map[string]any{"type": "custom", "name": "apply_patch"}},
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "do it"},
			map[string]any{"type": "reasoning", "encrypted_content": "gAAAAforeign"},
			map[string]any{"type": "reasoning", "encrypted_content": enc},
			map[string]any{"type": "custom_tool_call", "call_id": "call_1", "name": "apply_patch", "input": "*** Begin Patch"},
			map[string]any{"type": "custom_tool_call_output", "call_id": "call_1", "output": []any{
				map[string]any{"type": "input_text", "text": "done"},
				map[string]any{"type": "input_image", "image_url": png},
			}},
		},
	}
	conv, err := convertResponsesToMessages(req, messagesConvertOptions{upstreamModel: "c", compat: adaptiveCompat()})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if conv.thinkingKept != 1 || conv.thinkingDropped != 1 || conv.imagesMoved != 1 {
		t.Fatalf("kept/dropped/moved = %d/%d/%d", conv.thinkingKept, conv.thinkingDropped, conv.imagesMoved)
	}
	msgs := messagesOf(t, conv.body)
	if len(msgs) != 4 {
		t.Fatalf("messages = %d: %v", len(msgs), msgs)
	}
	assistant := msgs[1]["content"].([]any)
	if blockType(assistant[0]) != "thinking" || assistant[0].(map[string]any)["signature"] != "sig" {
		t.Fatalf("thinking not replayed first: %v", assistant)
	}
	use := assistant[1].(map[string]any)
	if use["type"] != "tool_use" || use["input"].(map[string]any)["input"] != "*** Begin Patch" {
		t.Fatalf("custom tool call not converted: %v", use)
	}
	result := msgs[2]["content"].([]any)[0].(map[string]any)
	if result["type"] != "tool_result" || !strings.Contains(toolResultText(result["content"]), messagesImageFollowsMarker) {
		t.Fatalf("tool_result = %v", result)
	}
	img := msgs[3]["content"].([]any)
	if msgs[3]["role"] != "user" || blockType(img[len(img)-1]) != "image" {
		t.Fatalf("image not moved to its own user message: %v", msgs[3])
	}

	// 签名失效重试：丢弃全部历史思考。
	conv, err = convertResponsesToMessages(req, messagesConvertOptions{upstreamModel: "c", compat: adaptiveCompat(), stripAllThinking: true})
	if err != nil || conv.thinkingKept != 0 {
		t.Fatalf("stripAllThinking kept=%d err=%v", conv.thinkingKept, err)
	}
}

// TestConvertResponsesToMessages_BudgetThinkingGuard 覆盖非 adaptive 形态：当前工具循环里
// assistant 不以思考块开头（中途切入）时不开启思考，否则按 effort 生成 budget 并抬高 max_tokens。
func TestConvertResponsesToMessages_BudgetThinkingGuard(t *testing.T) {
	compat := model.CompatOptions{ResponsesRoute: model.ResponsesRouteMessages}
	plain := map[string]any{
		"reasoning": map[string]any{"effort": "high"}, "max_output_tokens": float64(1000),
		"input": "hi",
	}
	conv, err := convertResponsesToMessages(plain, messagesConvertOptions{upstreamModel: "c", compat: compat})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	th, _ := conv.body["thinking"].(map[string]any)
	if th["budget_tokens"] != 16384 || conv.body["max_tokens"].(int) <= 16384 {
		t.Fatalf("thinking=%v max_tokens=%v", th, conv.body["max_tokens"])
	}

	switched := map[string]any{
		"reasoning": map[string]any{"effort": "high"},
		"tools":     []any{map[string]any{"type": "function", "name": "shell"}},
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "go"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "shell", "arguments": `{"cmd":"ls"}`},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "ok"},
		},
	}
	conv, err = convertResponsesToMessages(switched, messagesConvertOptions{upstreamModel: "c", compat: compat})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if _, on := conv.body["thinking"]; on {
		t.Fatalf("thinking must stay off when the tool loop has no thinking: %v", conv.body["thinking"])
	}
}

// TestConvertResponsesToMessages_CompactionFlattensTools 覆盖 Codex 压缩请求：不声明工具，
// 工具历史压平为文本，否则 Anthropic 会拒绝 tool_use 块。
func TestConvertResponsesToMessages_CompactionFlattensTools(t *testing.T) {
	req := map[string]any{
		"tools": []any{},
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "go"},
			map[string]any{"type": "function_call", "call_id": "c1", "name": "shell", "arguments": `{}`},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "listing"},
			map[string]any{"type": "message", "role": "user", "content": codexCompactionPromptMarker + " summarize"},
		},
	}
	conv, err := convertResponsesToMessages(req, messagesConvertOptions{upstreamModel: "c"})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if _, ok := conv.body["tools"]; ok {
		t.Fatal("compaction request must not declare tools")
	}
	raw, _ := json.Marshal(conv.body["messages"])
	if strings.Contains(string(raw), `"tool_use"`) || strings.Contains(string(raw), `"tool_result"`) {
		t.Fatalf("tool blocks not flattened: %s", raw)
	}
	if !strings.Contains(string(raw), "listing") {
		t.Fatalf("tool output text lost: %s", raw)
	}
}

// TestCleanMessagesHistory 覆盖参数修复、坏调用连带结果丢弃、重复 call_id 重命名、孤立项丢弃。
func TestCleanMessagesHistory(t *testing.T) {
	req := map[string]any{"input": []any{
		map[string]any{"type": "function_call", "call_id": "a", "name": "f", "arguments": `{"x":1}{}`},
		map[string]any{"type": "function_call_output", "call_id": "a", "output": "1"},
		map[string]any{"type": "function_call", "call_id": "b", "name": "f", "arguments": `not json`},
		map[string]any{"type": "function_call_output", "call_id": "b", "output": "2"},
		map[string]any{"type": "function_call", "call_id": "a", "name": "f", "arguments": `{}`},
		map[string]any{"type": "function_call_output", "call_id": "a", "output": "3"},
		map[string]any{"type": "function_call", "call_id": "orphan", "name": "f", "arguments": `{}`},
		map[string]any{"type": "function_call_output", "call_id": "ghost", "output": "4"},
	}}
	cleanMessagesHistory(req)
	items := req["input"].([]any)
	if len(items) != 4 {
		t.Fatalf("items = %d: %v", len(items), items)
	}
	first := items[0].(map[string]any)
	if first["arguments"] != `{"x":1}` {
		t.Fatalf("arguments not repaired: %v", first["arguments"])
	}
	second, secondOut := items[2].(map[string]any), items[3].(map[string]any)
	if second["call_id"] == "a" || second["call_id"] != secondOut["call_id"] {
		t.Fatalf("duplicate call id not renamed consistently: %v / %v", second["call_id"], secondOut["call_id"])
	}
}

// TestCleanPassthroughHistory 覆盖 openai_only（丢弃明文推理 / 外来密文 / 网关思考封装）与剥离图片。
func TestCleanPassthroughHistory(t *testing.T) {
	enc, _ := encodeThinkingBlock(map[string]any{"type": "thinking", "thinking": "x", "signature": "s"})
	req := map[string]any{"input": []any{
		map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "gAAAAok"},
		map[string]any{"type": "reasoning", "id": "rs_2", "content": []any{map[string]any{"type": "reasoning_text", "text": "ds"}}},
		map[string]any{"type": "reasoning", "id": "rs_3", "encrypted_content": enc},
		map[string]any{"type": "reasoning", "id": "rs_4", "summary": []any{}},
		map[string]any{"type": "message", "role": "user", "content": []any{
			map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAAA"},
		}},
	}}
	cleanPassthroughHistory(req, model.CompatOptions{ReasoningHistory: model.ReasoningHistoryOpenAIOnly, StripImages: true})
	items := req["input"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %d: %v", len(items), items)
	}
	if items[0].(map[string]any)["id"] != "rs_1" {
		t.Fatalf("OpenAI reasoning should be kept as is: %v", items[0])
	}
	if _, hasID := items[1].(map[string]any)["id"]; hasID {
		t.Fatalf("reasoning without ciphertext must lose its id: %v", items[1])
	}
	part := items[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if part["type"] != "input_text" || part["text"] != imageOmittedNote {
		t.Fatalf("image not stripped: %v", part)
	}

	// keep（默认）仍会丢弃网关思考封装：它对直通上游没有意义。
	req = map[string]any{"input": []any{map[string]any{"type": "reasoning", "encrypted_content": enc}}}
	cleanPassthroughHistory(req, model.CompatOptions{StripImages: true})
	if n := len(req["input"].([]any)); n != 0 {
		t.Fatalf("gateway thinking envelope kept on passthrough: %d", n)
	}
}

// TestCleanPassthroughHistoryDropsNullFields 覆盖历史项顶层 null 字段的删除（与兼容选项无关）。
func TestCleanPassthroughHistoryDropsNullFields(t *testing.T) {
	req := map[string]any{"input": []any{
		map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}, "content": nil, "encrypted_content": nil},
		map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "hi"}}},
	}}
	cleanPassthroughHistory(req, model.CompatOptions{})
	items := req["input"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d: %v", len(items), items)
	}
	r := items[0].(map[string]any)
	if _, ok := r["content"]; ok {
		t.Fatalf("null content kept: %v", r)
	}
	if _, ok := r["encrypted_content"]; ok {
		t.Fatalf("null encrypted_content kept: %v", r)
	}
	if r["id"] != "rs_1" || r["type"] != "reasoning" {
		t.Fatalf("non-null fields must be kept: %v", r)
	}
}

// TestApplyResponsesCompatDefaults 覆盖默认值补齐与模型级封顶。
func TestApplyResponsesCompatDefaults(t *testing.T) {
	compat := model.CompatOptions{DefaultMaxOutputTokens: 100, MaxOutputTokensLimit: 200, DefaultReasoningEffort: "high"}
	req := map[string]any{}
	applyResponsesCompatDefaults(req, compat)
	if req["max_output_tokens"] != float64(100) || req["reasoning"].(map[string]any)["effort"] != "high" {
		t.Fatalf("defaults not applied: %v", req)
	}
	req = map[string]any{"max_output_tokens": float64(999), "reasoning": map[string]any{"effort": "low"}}
	applyResponsesCompatDefaults(req, compat)
	if req["max_output_tokens"] != float64(200) || req["reasoning"].(map[string]any)["effort"] != "low" {
		t.Fatalf("limit/explicit effort mishandled: %v", req)
	}
}

// streamEvents 把翻译器输出的帧解析成 (事件名, data) 列表。
func streamEvents(t *testing.T, frames [][]byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, f := range frames {
		_, data, ok := strings.Cut(string(f), "\ndata: ")
		if !ok {
			t.Fatalf("bad frame %q", f)
		}
		out = append(out, mustJSONMap(t, strings.TrimSpace(data)))
	}
	return out
}

func pushAll(t *testing.T, c *messagesStreamConverter, events ...string) []map[string]any {
	t.Helper()
	var frames [][]byte
	for _, e := range events {
		frames = append(frames, c.push(mustJSONMap(t, e))...)
	}
	return streamEvents(t, frames)
}

func eventTypes(events []map[string]any) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e["type"].(string))
	}
	return out
}

// TestMessagesStreamConverter_ThinkingTextAndCustomTool 覆盖思考（带签名封装）、过程文本标注
// commentary、custom 工具还原为 custom_tool_call、tool_use 结束与用量换算。
func TestMessagesStreamConverter_ThinkingTextAndCustomTool(t *testing.T) {
	tools := newMessagesToolContext(map[string]any{"tools": []any{
		map[string]any{"type": "custom", "name": "apply_patch"},
	}}, false)
	meta := newResponsesMeta(map[string]any{
		"instructions":        "be brief",
		"temperature":         0.25,
		"top_p":               0.75,
		"parallel_tool_calls": false,
		"metadata":            map[string]any{"trace": "messages"},
	}, "resp_1", "claude", true)
	c := newMessagesStreamConverter(tools, meta)
	events := pushAll(t, c,
		`{"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":5,"cache_creation_input_tokens":3}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"think"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"patching"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"apply_patch","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"input\":\"*** Begin"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":" Patch\"}"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
		`{"type":"message_stop"}`,
	)
	types := eventTypes(events)
	if types[0] != "response.created" || types[len(types)-1] != "response.completed" {
		t.Fatalf("event order = %v", types)
	}
	for i, ev := range events {
		if got, _ := ev["sequence_number"].(float64); got != float64(i) {
			t.Fatalf("event %d sequence_number = %v, want %d", i, ev["sequence_number"], i)
		}
		assertResponsesContract(t, "event", ev)
	}
	created, _ := events[0]["response"].(map[string]any)
	for key, want := range map[string]any{
		"id":                  "resp_1",
		"model":               "claude",
		"store":               true,
		"instructions":        "be brief",
		"temperature":         0.25,
		"top_p":               0.75,
		"parallel_tool_calls": false,
		"metadata":            map[string]any{"trace": "messages"},
	} {
		if !reflect.DeepEqual(created[key], want) {
			t.Fatalf("response.created[%q] = %#v, want %#v", key, created[key], want)
		}
	}
	resp := c.terminal
	assertResponsesContract(t, "response", resp)
	if resp["id"] != "resp_1" || resp["model"] != "claude" || resp["instructions"] != "be brief" {
		t.Fatalf("terminal echo fields = %v", resp)
	}
	output := resp["output"].([]any)
	if len(output) != 3 {
		t.Fatalf("output = %v", output)
	}
	reasoning := output[0].(map[string]any)
	block, ok := decodeThinkingBlock(reasoning["encrypted_content"].(string))
	if !ok || block["signature"] != "SIG" || block["thinking"] != "think" {
		t.Fatalf("thinking envelope = %v (%v)", block, ok)
	}
	if msg := output[1].(map[string]any); msg["phase"] != "commentary" {
		t.Fatalf("text before tool call should be commentary: %v", msg)
	}
	call := output[2].(map[string]any)
	if call["type"] != "custom_tool_call" || call["input"] != "*** Begin Patch" || call["call_id"] != "toolu_1" {
		t.Fatalf("custom tool call = %v", call)
	}
	usage := resp["usage"].(map[string]any)
	details := usage["input_tokens_details"].(map[string]any)
	if usage["input_tokens"] != 18 || usage["output_tokens"] != 7 || usage["total_tokens"] != 25 {
		t.Fatalf("usage = %v", usage)
	}
	if details["cached_tokens"] != 5 || details["cache_write_tokens"] != 3 {
		t.Fatalf("input_tokens_details = %v", details)
	}
	if u := c.providerUsage(); u == nil || u.CompletionTokens != 7 {
		t.Fatalf("provider usage = %+v", u)
	}
}

// TestMessagesStreamConverter_Terminals 覆盖 max_tokens → incomplete、坏工具参数 → failed、
// 空响应 → failed、上游 error 事件 → failed、中断 → failed。
func TestMessagesStreamConverter_Terminals(t *testing.T) {
	tools := newMessagesToolContext(map[string]any{"tools": []any{map[string]any{"type": "function", "name": "shell"}}}, false)
	cases := []struct {
		name       string
		events     []string
		wantType   string
		wantStatus string
		wantCode   string
		wantReason string
	}{
		{"max tokens", []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"partial"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`,
			`{"type":"message_stop"}`,
		}, "response.incomplete", "incomplete", "", "max_output_tokens"},
		{"refusal", []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":3,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"sorry"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`,
			`{"type":"message_stop"}`,
		}, "response.incomplete", "incomplete", "", "content_filter"},
		{"broken tool", []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"shell"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`,
		}, "response.failed", "failed", "invalid_upstream_response", ""},
		{"empty", []string{`{"type":"message_start","message":{}}`, `{"type":"message_stop"}`}, "response.failed", "failed", "empty_response", ""},
		{"error event", []string{`{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`}, "response.failed", "failed", "overloaded_error", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newMessagesStreamConverter(tools, newResponsesMeta(nil, "resp", "m", false))
			events := pushAll(t, c, tc.events...)
			for i, ev := range events {
				if got, _ := ev["sequence_number"].(float64); got != float64(i) {
					t.Fatalf("event %d sequence_number = %v, want %d", i, ev["sequence_number"], i)
				}
				assertResponsesContract(t, "event", ev)
			}
			last := events[len(events)-1]
			if last["type"] != tc.wantType {
				t.Fatalf("terminal = %v, want %s", eventTypes(events), tc.wantType)
			}
			resp := c.terminal
			assertResponsesContract(t, "response", resp)
			if resp["status"] != tc.wantStatus {
				t.Fatalf("terminal status = %v, want %s", resp["status"], tc.wantStatus)
			}
			if tc.wantCode != "" {
				errObj := last["response"].(map[string]any)["error"].(map[string]any)
				if errObj["code"] != tc.wantCode {
					t.Fatalf("error = %v, want code %s", errObj, tc.wantCode)
				}
			}
			if tc.wantReason != "" {
				details, _ := resp["incomplete_details"].(map[string]any)
				if details["reason"] != tc.wantReason {
					t.Fatalf("incomplete_details = %v, want reason %s", resp["incomplete_details"], tc.wantReason)
				}
			}
		})
	}

	c := newMessagesStreamConverter(tools, newResponsesMeta(nil, "resp", "m", false))
	pushAll(t, c, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"a"}}`)
	events := streamEvents(t, c.interrupt("upstream stream idle timeout"))
	if last := events[len(events)-1]; last["type"] != "response.failed" {
		t.Fatalf("interrupt terminal = %v", eventTypes(events))
	}
	for _, ev := range events {
		assertResponsesContract(t, "event", ev)
	}
	if c.interrupt("again") != nil {
		t.Fatal("interrupt after a terminal must be a no-op")
	}
}

// TestMessagesErrorClassification 覆盖上下文超限（含多层包裹）与思考签名错误的识别。
func TestMessagesErrorClassification(t *testing.T) {
	wrapped := `{"error":{"message":"{\"error\":{\"message\":\"prompt is too long: 1242056 tokens > 1000000 maximum\"}}"}}`
	if !isContextLengthError([]byte(wrapped)) {
		t.Fatal("wrapped prompt-too-long not classified as context length")
	}
	if got := innermostErrorMessage([]byte(wrapped)); !strings.HasPrefix(got, "prompt is too long") {
		t.Fatalf("innermost message = %q", got)
	}
	if !isThinkingSignatureError([]byte(`{"error":{"message":"Invalid signature in thinking block"}}`)) {
		t.Fatal("signature error not recognized")
	}
	if isThinkingSignatureError([]byte(`{"error":{"message":"bad request"}}`)) {
		t.Fatal("plain 400 misclassified as signature error")
	}
	if !retryableStatus(529) || !retryableStatus(429) || retryableStatus(400) {
		t.Fatal("retryable status classification wrong")
	}
}

// TestRepairHistory_Passthrough 覆盖 repair_history：外来 id 去掉、前缀与类型不符的 id 去掉、
// 合法 id 保留、占位调用连同结果丢弃、序列化文本展开；直通不做孤立项丢弃。
func TestRepairHistory_Passthrough(t *testing.T) {
	req := map[string]any{"input": []any{
		map[string]any{"type": "message", "id": "2e47f409-5ba8", "role": "assistant", "content": []any{
			map[string]any{"type": "output_text", "text": "[{type=text, text=A}, {type=text, text=B}]"},
		}},
		map[string]any{"type": "custom_tool_call", "id": "fc_wrong", "call_id": "c1", "name": "apply_patch", "input": "x"},
		map[string]any{"type": "custom_tool_call_output", "call_id": "c1", "output": "ok"},
		map[string]any{"type": "function_call", "id": "fc_ok", "call_id": "c2", "name": "shell", "arguments": "{}"},
		map[string]any{"type": "function_call", "call_id": "c3", "name": unknownToolName, "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "c3", "output": "unsupported"},
	}}
	cleanPassthroughHistory(req, model.CompatOptions{RepairHistory: true})
	items := req["input"].([]any)
	if len(items) != 4 {
		t.Fatalf("items = %d: %v", len(items), items)
	}
	msg := items[0].(map[string]any)
	if _, has := msg["id"]; has {
		t.Fatalf("foreign message id kept: %v", msg)
	}
	if text := msg["content"].([]any)[0].(map[string]any)["text"]; text != "AB" {
		t.Fatalf("serialized text not unwrapped: %q", text)
	}
	if _, has := items[1].(map[string]any)["id"]; has {
		t.Fatalf("custom_tool_call with fc_ id kept: %v", items[1])
	}
	if items[3].(map[string]any)["id"] != "fc_ok" {
		t.Fatalf("valid id removed or orphan dropped on passthrough: %v", items[3])
	}

	// 未开启时直通不改动 id。
	req = map[string]any{"input": []any{map[string]any{"type": "message", "id": "uuid-1", "role": "user", "content": "hi"}}}
	cleanPassthroughHistory(req, model.CompatOptions{})
	if req["input"].([]any)[0].(map[string]any)["id"] != "uuid-1" {
		t.Fatal("ids must stay untouched without repair_history")
	}
}

// TestAnthropicImageBlock_WebPBecomesPNG：WebP 在发往 Anthropic 前转成 PNG（上游对部分 WebP 会
// 400 "Could not process image"，并因图片留在历史里导致后续每轮都失败）。
func TestAnthropicImageBlock_WebPBecomesPNG(t *testing.T) {
	raw, err := os.ReadFile("../imagex/testdata/yellow_rose.lossy-with-alpha.webp")
	if err != nil {
		t.Fatal(err)
	}
	block, ok := anthropicImageBlock(map[string]any{
		"type": "input_image", "image_url": "data:image/webp;base64," + base64.StdEncoding.EncodeToString(raw),
	})
	if !ok {
		t.Fatal("webp image dropped")
	}
	src := block["source"].(map[string]any)
	data, _ := base64.StdEncoding.DecodeString(src["data"].(string))
	if src["media_type"] != "image/png" || !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Fatalf("media_type = %v, want PNG bytes", src["media_type"])
	}
}

// TestResponsesBackgroundMessagesReusesRequestMeta：后台 messages 路径必须复用请求开始时
// 固定的 meta（created_at / 回显字段），而不是在终态落库时重新构造。
func TestResponsesBackgroundMessagesReusesRequestMeta(t *testing.T) {
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })

	stream := "" +
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
		"data: {\"type\":\"message_stop\"}\n\n"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(stream))
	}))
	defer upstream.Close()

	store := newFallbackKindStore(t)
	ctx := context.Background()
	const respID = "resp_bgmeta000000000000000000000000"
	if err := store.CreateResponseState(ctx, &model.ResponseState{
		ID: respID, OwnerUserID: 1, OwnerAPIKeyID: 1, Status: model.ResponseStateStatusQueued,
	}); err != nil {
		t.Fatalf("create response state: %v", err)
	}

	reqBody := map[string]any{"model": "claude-bg", "input": "hello", "stream": true, "instructions": "keep me"}
	meta := newResponsesMeta(reqBody, respID, "claude-bg", true)
	meta.CreatedAt = 1234567890
	bg := &responsesBackgroundRequest{
		key:            &model.APIKey{ID: 1, UserID: 1},
		resolved:       &model.Resolved{ModelID: "claude-bg", URL: upstream.URL},
		state:          &responsesStatefulInput{store: true},
		respID:         respID,
		requestedModel: "claude-bg",
		meta:           meta,
		reqBody:        reqBody,
		customHeaders:  map[string]string{},
	}
	usage := accounting.NewRecorder(store, nil)
	h := &Handler{store: store, usage: usage}
	h.runResponseBackgroundMessages(ctx, ctx, bg, time.Now())

	row, err := store.GetResponseState(ctx, respID)
	if err != nil {
		t.Fatalf("load response state: %v", err)
	}
	if row.Status != model.ResponseStateStatusCompleted {
		t.Fatalf("status = %q, want completed", row.Status)
	}
	var resp map[string]any
	if err := json.Unmarshal(row.ResponseBody, &resp); err != nil {
		t.Fatalf("decode stored response %q: %v", row.ResponseBody, err)
	}
	if got, _ := resp["created_at"].(float64); int64(got) != meta.CreatedAt {
		t.Fatalf("stored created_at = %v, want request meta created_at %d", resp["created_at"], meta.CreatedAt)
	}
	if resp["instructions"] != "keep me" {
		t.Fatalf("stored instructions = %v, want request meta instructions", resp["instructions"])
	}
}
