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
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// codexToolsRequest 模拟 Codex 的真实工具形态：function、namespace（MCP server）、
// custom（apply_patch）、托管工具，以及会话中途通过 additional_tools 追加的工具。
const codexToolsRequest = `{
	"model":"kimi",
	"tool_choice":"auto",
	"tools":[
		{"type":"function","name":"exec_command","description":"run","parameters":{"type":"object","properties":{"cmd":{"type":"string"}}},"strict":false},
		{"type":"namespace","name":"mcp__workchat","description":"workchat","tools":[
			{"type":"function","name":"thread_statuses_get","description":"statuses","parameters":{"type":"object","properties":{"threadIds":{"type":"array"}}}},
			{"type":"function","name":"history_get","parameters":{"type":"object"}}
		]},
		{"type":"custom","name":"apply_patch","description":"patch files","format":{"type":"grammar","syntax":"lark","definition":"start: x"}},
		{"type":"web_search"}
	],
	"input":[
		{"type":"additional_tools","tools":[{"type":"function","name":"late_tool","parameters":{"type":"object"}}]},
		{"type":"message","role":"user","content":"go"},
		{"type":"function_call","call_id":"c1","namespace":"mcp__workchat","name":"thread_statuses_get","arguments":"{\"threadIds\":[\"a\"]}"},
		{"type":"function_call_output","call_id":"c1","output":"idle"},
		{"type":"custom_tool_call","call_id":"c2","name":"apply_patch","input":"*** Begin Patch\n*** End Patch\n"},
		{"type":"custom_tool_call_output","call_id":"c2","output":"Success"}
	]
}`

func TestResponsesToChat_FlattensNamespaceAndCustomTools(t *testing.T) {
	out, tools, err := responsesRequestToChatWithTools([]byte(codexToolsRequest))
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	chatTools, _ := out["tools"].([]any)
	byName := map[string]map[string]any{}
	for _, raw := range chatTools {
		tool := raw.(map[string]any)
		if tool["type"] != "function" {
			t.Fatalf("chat tool type = %v, want function", tool["type"])
		}
		fn := tool["function"].(map[string]any)
		byName[fn["name"].(string)] = fn
	}
	for _, want := range []string{"exec_command", "mcp__workchat__thread_statuses_get", "mcp__workchat__history_get", "apply_patch", "late_tool"} {
		if byName[want] == nil {
			t.Fatalf("chat tools missing %q; got %v", want, keysOf(byName))
		}
	}
	if len(chatTools) != 5 {
		t.Fatalf("chat tools = %d, want 5 (web_search has no chat equivalent)", len(chatTools))
	}
	if byName["exec_command"]["strict"] != false {
		t.Fatalf("strict should be passed through, got %#v", byName["exec_command"])
	}
	patch := byName["apply_patch"]
	schema, _ := json.Marshal(patch["parameters"])
	if !strings.Contains(string(schema), `"required":["input"]`) {
		t.Fatalf("custom tool schema = %s, want a single required input string", schema)
	}
	if desc, _ := patch["description"].(string); !strings.Contains(desc, "start: x") {
		t.Fatalf("custom tool description should embed the original grammar, got %q", desc)
	}
	if !tools.isCustom("apply_patch") {
		t.Fatal("apply_patch should map back to a custom tool")
	}

	messages := out["messages"].([]any)
	var calls []map[string]any
	var toolMsgs int
	for _, raw := range messages {
		msg := raw.(map[string]any)
		if tc, ok := msg["tool_calls"].([]any); ok {
			for _, c := range tc {
				calls = append(calls, c.(map[string]any))
			}
		}
		if msg["role"] == "tool" {
			toolMsgs++
		}
	}
	if len(calls) != 2 || toolMsgs != 2 {
		t.Fatalf("history tool_calls = %d, tool messages = %d, want 2 and 2: %#v", len(calls), toolMsgs, messages)
	}
	fn0 := calls[0]["function"].(map[string]any)
	if fn0["name"] != "mcp__workchat__thread_statuses_get" {
		t.Fatalf("namespaced history call name = %v", fn0["name"])
	}
	fn1 := calls[1]["function"].(map[string]any)
	if fn1["name"] != "apply_patch" || fn1["arguments"] != `{"input":"*** Begin Patch\n*** End Patch\n"}` {
		t.Fatalf("custom history call = %#v", fn1)
	}
}

func TestResponsesToChat_ToolChoiceUsesFlatName(t *testing.T) {
	body := `{"model":"m","input":"hi","tools":[{"type":"namespace","name":"mcp__x","tools":[{"type":"function","name":"y","parameters":{"type":"object"}}]}],` +
		`"tool_choice":{"type":"function","namespace":"mcp__x","name":"y"}}`
	out, err := responsesRequestToChat([]byte(body))
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	got, _ := json.Marshal(out["tool_choice"])
	if string(got) != `{"function":{"name":"mcp__x__y"},"type":"function"}` {
		t.Fatalf("tool_choice = %s", got)
	}
}

func TestChatResponseToResponses_RestoresNamespaceAndCustomCalls(t *testing.T) {
	_, tools, err := responsesRequestToChatWithTools([]byte(codexToolsRequest))
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	chat := `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[` +
		`{"id":"call_a","type":"function","function":{"name":"mcp__workchat__thread_statuses_get","arguments":"{\"threadIds\":[]}"}},` +
		`{"id":"call_b","type":"function","function":{"name":"apply_patch","arguments":"{\"input\":\"*** Begin Patch\\n\"}"}}]}}]}`
	meta := newResponsesMeta(nil, "resp_1", "kimi", false)
	raw, err := chatResponseToResponsesWithTools([]byte(chat), meta, tools)
	if err != nil {
		t.Fatalf("chatResponseToResponses: %v", err)
	}
	var resp struct {
		Output []map[string]any `json:"output"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Output) != 2 {
		t.Fatalf("output = %#v", resp.Output)
	}
	fc, ctc := resp.Output[0], resp.Output[1]
	if fc["type"] != "function_call" || fc["name"] != "thread_statuses_get" || fc["namespace"] != "mcp__workchat" || fc["call_id"] != "call_a" {
		t.Fatalf("function_call item = %#v", fc)
	}
	if ctc["type"] != "custom_tool_call" || ctc["name"] != "apply_patch" || ctc["input"] != "*** Begin Patch\n" || ctc["call_id"] != "call_b" {
		t.Fatalf("custom_tool_call item = %#v", ctc)
	}
}

func TestResponsesStream_RestoresNamespaceAndCustomCalls(t *testing.T) {
	_, tools, err := responsesRequestToChatWithTools([]byte(codexToolsRequest))
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	rec := httptest.NewRecorder()
	meta := newResponsesMeta(nil, "resp_s", "kimi", false)
	tr := newResponsesStreamTranslatorWithTools(rec, rec, meta, tools)
	payload := respStreamSSE(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"mcp__workchat__thread_statuses_get","arguments":"{\"threadIds\""}}]}}]}`) +
		respStreamSSE(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":[]}"}}]}}]}`) +
		respStreamSSE(`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"apply_patch","arguments":"{\"input\":"}}]}}]}`) +
		respStreamSSE(`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"*** Begin Patch\\n\"}"}}]}}]}`) +
		respStreamSSE(`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`) +
		respStreamSSE(`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`) +
		respStreamSSE(`[DONE]`)
	respStreamFeed(t, tr, payload, 7)
	if !tr.UpstreamCompleted() {
		t.Fatal("[DONE] should complete the stream from the upstream side")
	}

	events := respStreamEvents(t, rec.Body.String())
	var names []string
	var completed map[string]any
	for _, ev := range events {
		names = append(names, ev[0])
		var data map[string]any
		_ = json.Unmarshal([]byte(ev[1]), &data)
		switch ev[0] {
		case "response.output_item.added":
			item := data["item"].(map[string]any)
			if item["call_id"] == "call_a" && (item["type"] != "function_call" || item["namespace"] != "mcp__workchat" || item["name"] != "thread_statuses_get") {
				t.Fatalf("added function_call = %#v", item)
			}
			if item["call_id"] == "call_b" && item["type"] != "custom_tool_call" {
				t.Fatalf("added custom call = %#v", item)
			}
		case "response.function_call_arguments.delta":
			if data["item_id"] == "call_b" {
				t.Fatal("custom tool arguments must not be streamed as function_call deltas")
			}
		case "response.custom_tool_call_input.done":
			if data["input"] != "*** Begin Patch\n" {
				t.Fatalf("custom input.done = %#v", data)
			}
		case "response.completed":
			completed = data["response"].(map[string]any)
		}
	}
	if !strings.Contains(strings.Join(names, ","), "response.custom_tool_call_input.done") {
		t.Fatalf("events = %v, want a custom_tool_call_input.done", names)
	}
	if completed == nil {
		t.Fatalf("events = %v, want response.completed", names)
	}
	output := completed["output"].([]any)
	if len(output) != 2 {
		t.Fatalf("completed output = %#v", output)
	}
	first, second := output[0].(map[string]any), output[1].(map[string]any)
	if first["type"] != "function_call" || first["namespace"] != "mcp__workchat" || first["arguments"] != `{"threadIds":[]}` {
		t.Fatalf("completed function_call = %#v", first)
	}
	if second["type"] != "custom_tool_call" || second["input"] != "*** Begin Patch\n" {
		t.Fatalf("completed custom_tool_call = %#v", second)
	}
}

func keysOf(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
