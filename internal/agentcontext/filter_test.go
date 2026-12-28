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

package agentcontext_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"aigate/internal/agentcontext"
)

func assertJSONEqual(t *testing.T, body map[string]any, want string) {
	t.Helper()
	gotJSON, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal(body): %v", err)
	}
	var got any
	if err := json.Unmarshal(gotJSON, &got); err != nil {
		t.Fatalf("json.Unmarshal(got): %v", err)
	}
	var wantVal any
	if err := json.Unmarshal([]byte(want), &wantVal); err != nil {
		t.Fatalf("json.Unmarshal(want): %v", err)
	}
	if !reflect.DeepEqual(got, wantVal) {
		t.Fatalf("body = %s, want %s", gotJSON, want)
	}
}

func assertJSONString(t *testing.T, body map[string]any, want string) {
	t.Helper()
	assertJSONEqual(t, body, want)
}

func TestFilterChatDisabledToolsAndHistory(t *testing.T) {
	body := map[string]any{
		"tools": []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "exec"}},
			map[string]any{"type": "function", "function": map[string]any{"name": "keep"}},
			map[string]any{"type": "function", "function": map[string]any{"name": "mcp__workchat__thread_list"}},
		},
		"functions": []any{
			map[string]any{"name": "legacy_drop"},
			map[string]any{"name": "legacy_keep"},
		},
		"tool_choice":   map[string]any{"type": "function", "function": map[string]any{"name": "exec"}},
		"function_call": map[string]any{"name": "legacy_drop"},
		"messages": []any{
			map[string]any{"role": "system", "content": "sys <skill_content name=\"alpha\">secret</skill_content> keep"},
			map[string]any{"role": "user", "content": "hello\n<available_skills>\n- `alpha`: desc\n- `beta`: desc\n</available_skills>"},
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "exec"}},
				map[string]any{"id": "c2", "type": "function", "function": map[string]any{"name": "keep"}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "c1", "content": "drop result"},
			map[string]any{"role": "tool", "tool_call_id": "c2", "content": "result keep"},
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": "c3", "type": "function", "function": map[string]any{"name": "keep"}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "c3", "content": "<skill_content name=\"alpha\">only secret</skill_content>"},
			map[string]any{"role": "function", "name": "legacy_drop", "content": "legacy result"},
			map[string]any{"role": "assistant", "function_call": map[string]any{"name": "legacy_drop", "arguments": "{}"}},
		},
	}
	cfg := agentcontext.Config{
		Tools:  &agentcontext.ToolsConfig{Disabled: []string{"exec", "legacy_drop"}},
		MCP:    &agentcontext.MCPConfig{DisabledServers: []string{"workchat"}},
		Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}},
	}
	if !agentcontext.RewriteRequest(agentcontext.RouteChat, body, cfg) {
		t.Fatal("RewriteRequest = false, want true")
	}
	assertJSONEqual(t, body, `{
		"tools": [{"type": "function", "function": {"name": "keep"}}],
		"functions": [{"name": "legacy_keep"}],
		"messages": [
			{"role": "system", "content": "sys  keep"},
			{"role": "user", "content": "hello\n<available_skills>\n- `+"`beta`"+`: desc\n</available_skills>"},
			{"role": "assistant", "content": "", "tool_calls": [{"id": "c2", "type": "function", "function": {"name": "keep"}}]},
			{"role": "tool", "tool_call_id": "c2", "content": "result keep"}
		]
	}`)
}

func TestFilterChatNoMatchLeavesBody(t *testing.T) {
	body := map[string]any{
		"tools": []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "keep"}},
		},
		"tool_choice": "auto",
		"messages": []any{
			map[string]any{"role": "user", "content": "hello"},
			map[string]any{"role": "tool", "tool_call_id": "c1", "content": "plain result"},
		},
	}
	before := marshalBody(t, body)
	for _, cfg := range []agentcontext.Config{
		{},
		{Tools: &agentcontext.ToolsConfig{Disabled: []string{"missing"}}, Skills: &agentcontext.SkillsConfig{Disabled: []string{"missing"}}, MCP: &agentcontext.MCPConfig{DisabledServers: []string{"missing"}}},
	} {
		if agentcontext.RewriteRequest(agentcontext.RouteChat, body, cfg) {
			t.Fatal("RewriteRequest = true, want false for no match")
		}
		if got := marshalBody(t, body); got != before {
			t.Fatalf("body = %s, want unchanged %s", got, before)
		}
	}
}

func TestFilterAnthropicDisabledToolsAndHistory(t *testing.T) {
	body := map[string]any{
		"system": []any{
			map[string]any{"type": "text", "text": "first block"},
			map[string]any{"type": "text", "text": "<available_skills>\n- `alpha`: desc\n- `beta`: desc\n</available_skills>"},
			map[string]any{"type": "text", "text": "<skill_content name=\"alpha\">secret</skill_content>"},
			map[string]any{"type": "text", "text": "last block"},
		},
		"tools": []any{
			map[string]any{"name": "exec"},
			map[string]any{"name": "keep"},
			map[string]any{"name": "mcp__workchat__thread_list"},
		},
		"tool_choice": map[string]any{"type": "tool", "name": "exec"},
		"messages": []any{
			map[string]any{"role": "user", "content": "ask <skill_content name=\"alpha\">x</skill_content> keep"},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "normal"},
				map[string]any{"type": "text", "text": "<skill_content name=\"alpha\">secret</skill_content>"},
			}},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "text", "text": "think"},
				map[string]any{"type": "tool_use", "id": "u1", "name": "exec", "input": map[string]any{}},
				map[string]any{"type": "tool_use", "id": "u2", "name": "keep", "input": map[string]any{}},
				map[string]any{"type": "tool_use", "id": "u3", "name": "mcp__workchat__thread_list", "input": map[string]any{}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "u1", "content": "res1"},
				map[string]any{"type": "tool_result", "tool_use_id": "u2", "content": "<skill_content name=\"alpha\">secret</skill_content>"},
				map[string]any{"type": "tool_result", "tool_use_id": "u3", "content": "res3"},
			}},
		},
	}
	cfg := agentcontext.Config{
		Tools:  &agentcontext.ToolsConfig{Disabled: []string{"exec"}},
		MCP:    &agentcontext.MCPConfig{DisabledServers: []string{"workchat"}},
		Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}},
	}
	if !agentcontext.RewriteRequest(agentcontext.RouteAnthropic, body, cfg) {
		t.Fatal("RewriteRequest = false, want true")
	}
	assertJSONEqual(t, body, `{
		"system": [
			{"type": "text", "text": "first block"},
			{"type": "text", "text": "<available_skills>\n- `+"`beta`"+`: desc\n</available_skills>"},
			{"type": "text", "text": "last block"}
		],
		"tools": [{"name": "keep"}],
		"messages": [
			{"role": "user", "content": "ask  keep"},
			{"role": "user", "content": [{"type": "text", "text": "normal"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "think"}]}
		]
	}`)
}

func TestFilterRemovesAllToolDefinitionsAndChoice(t *testing.T) {
	cfg := agentcontext.Config{Tools: &agentcontext.ToolsConfig{Disabled: []string{"exec", "legacy"}}}
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{
			name: "chat",
			body: map[string]any{
				"tools":         []any{map[string]any{"type": "function", "function": map[string]any{"name": "exec"}}},
				"functions":     []any{map[string]any{"name": "legacy"}},
				"tool_choice":   "auto",
				"function_call": "auto",
				"messages":      []any{map[string]any{"role": "user", "content": "hi"}},
			},
			want: `{"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "anthropic",
			body: map[string]any{
				"tools":       []any{map[string]any{"name": "exec"}},
				"tool_choice": map[string]any{"type": "any"},
				"messages":    []any{map[string]any{"role": "user", "content": "hi"}},
			},
			want: `{"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "responses",
			body: map[string]any{
				"tools":       []any{map[string]any{"type": "function", "name": "exec"}},
				"tool_choice": "auto",
				"input":       "hi",
			},
			want: `{"input":"hi"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := map[string]agentcontext.Route{
				"chat":      agentcontext.RouteChat,
				"anthropic": agentcontext.RouteAnthropic,
				"responses": agentcontext.RouteResponses,
			}[tc.name]
			if !agentcontext.RewriteRequest(route, tc.body, cfg) {
				t.Fatal("RewriteRequest = false, want true")
			}
			assertJSONEqual(t, tc.body, tc.want)
		})
	}
}

func TestFilterResponsesToolsAndHistory(t *testing.T) {
	body := map[string]any{
		"instructions": "be <skill_content name=\"alpha\">secret</skill_content> helpful",
		"tools": []any{
			map[string]any{"type": "function", "name": "plain"},
			map[string]any{"type": "namespace", "name": "mcp__workchat", "tools": []any{
				map[string]any{"type": "function", "name": "thread_list"},
				map[string]any{"type": "function", "name": "thread_get"},
			}},
			map[string]any{"type": "namespace", "name": "mcp__partial", "tools": []any{
				map[string]any{"type": "function", "name": "drop"},
				map[string]any{"type": "function", "name": "stay"},
			}},
			map[string]any{"type": "namespace", "name": "mcp__solo", "tools": []any{
				map[string]any{"type": "function", "name": "only"},
			}},
			map[string]any{"type": "namespace", "name": "mcp__keep", "tools": []any{
				map[string]any{"type": "function", "name": "x"},
			}},
			map[string]any{"type": "mcp", "server_label": "workchat", "name": "something"},
			map[string]any{"type": "custom", "name": "apply_patch"},
			map[string]any{"type": "web_search"},
		},
		"tool_choice": map[string]any{"type": "function", "namespace": "mcp__partial", "name": "drop"},
		"input": []any{
			map[string]any{"type": "additional_tools", "tools": []any{
				map[string]any{"type": "function", "name": "exec"},
				map[string]any{"type": "custom", "name": "keep_custom"},
			}},
			map[string]any{"type": "additional_tools", "tools": []any{
				map[string]any{"type": "function", "name": "exec"},
			}},
			map[string]any{"type": "message", "role": "user", "content": "go <skill_content name=\"alpha\">secret</skill_content>"},
			map[string]any{"type": "message", "role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "keep text"},
				map[string]any{"type": "input_text", "text": "<skill_content name=\"alpha\">secret</skill_content>"},
				map[string]any{"type": "input_image", "image_url": "x"},
			}},
			map[string]any{"type": "function_call", "call_id": "c1", "namespace": "mcp__workchat", "name": "thread_list", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "out1"},
			map[string]any{"type": "function_call", "call_id": "c2", "name": "plain", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c2", "output": "only keep"},
			map[string]any{"type": "function_call", "call_id": "c4", "name": "plain", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c4", "output": "<skill_content name=\"alpha\">secret</skill_content>"},
			map[string]any{"type": "function_call", "call_id": "c5", "name": "exec", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c5", "output": "out5"},
			map[string]any{"type": "custom_tool_call", "call_id": "c6", "name": "plain", "input": "patch"},
			map[string]any{"type": "custom_tool_call_output", "call_id": "c6", "output": "ok"},
			map[string]any{"type": "custom_tool_call", "call_id": "c7", "name": "exec", "input": "patch"},
			map[string]any{"type": "custom_tool_call_output", "call_id": "c7", "output": "ok"},
			map[string]any{"type": "function_call", "call_id": "c8", "namespace": "mcp__keep", "name": "x", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "c8", "output": "ok"},
			map[string]any{"type": "mcp_call", "server_label": "workchat", "call_id": "m1", "output": "x"},
			map[string]any{"type": "mcp_list_tools", "server_label": "keep", "id": "m2"},
			map[string]any{"type": "unknown_item", "server_label": "workchat", "data": "keep"},
			map[string]any{"type": "function_call_output", "call_id": "ghost", "output": "keep"},
		},
	}
	cfg := agentcontext.Config{
		Tools:  &agentcontext.ToolsConfig{Disabled: []string{"exec", "mcp__partial__drop", "mcp__solo__only"}},
		MCP:    &agentcontext.MCPConfig{DisabledServers: []string{"workchat"}},
		Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}},
	}
	if !agentcontext.RewriteRequest(agentcontext.RouteResponses, body, cfg) {
		t.Fatal("RewriteRequest = false, want true")
	}
	assertJSONEqual(t, body, `{
		"instructions": "be  helpful",
		"tools": [
			{"type": "function", "name": "plain"},
			{"type": "namespace", "name": "mcp__partial", "tools": [{"type": "function", "name": "stay"}]},
			{"type": "namespace", "name": "mcp__keep", "tools": [{"type": "function", "name": "x"}]},
			{"type": "custom", "name": "apply_patch"},
			{"type": "web_search"}
		],
		"input": [
			{"type": "additional_tools", "tools": [{"type": "custom", "name": "keep_custom"}]},
			{"type": "message", "role": "user", "content": "go "},
			{"type": "message", "role": "user", "content": [
				{"type": "input_text", "text": "keep text"},
				{"type": "input_image", "image_url": "x"}
			]},
			{"type": "function_call", "call_id": "c2", "name": "plain", "arguments": "{}"},
			{"type": "function_call_output", "call_id": "c2", "output": "only keep"},
			{"type": "custom_tool_call", "call_id": "c6", "name": "plain", "input": "patch"},
			{"type": "custom_tool_call_output", "call_id": "c6", "output": "ok"},
			{"type": "function_call", "call_id": "c8", "namespace": "mcp__keep", "name": "x", "arguments": "{}"},
			{"type": "function_call_output", "call_id": "c8", "output": "ok"},
			{"type": "mcp_list_tools", "server_label": "keep", "id": "m2"},
			{"type": "unknown_item", "server_label": "workchat", "data": "keep"},
			{"type": "function_call_output", "call_id": "ghost", "output": "keep"}
		]
	}`)
}

func TestFilterResponsesClearsEmptyMessageAndInput(t *testing.T) {
	body := map[string]any{
		"instructions": "<skill_content name=\"alpha\">secret</skill_content>",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "<skill_content name=\"alpha\">secret</skill_content>"},
			map[string]any{"type": "message", "role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "<skill_content name=\"alpha\">secret</skill_content>"},
			}},
			map[string]any{"type": "message", "role": "user", "content": "keep"},
		},
	}
	cfg := agentcontext.Config{Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}}}
	if !agentcontext.RewriteRequest(agentcontext.RouteResponses, body, cfg) {
		t.Fatal("RewriteRequest = false, want true")
	}
	assertJSONEqual(t, body, `{
		"instructions": "",
		"input": [{"type": "message", "role": "user", "content": "keep"}]
	}`)

	stringBody := map[string]any{"input": "<skill_content name=\"alpha\">secret</skill_content>"}
	if !agentcontext.RewriteRequest(agentcontext.RouteResponses, stringBody, cfg) {
		t.Fatal("RewriteRequest(string input) = false, want true")
	}
	if got := stringBody["input"]; got != "" {
		t.Fatalf("input = %q, want empty", got)
	}
}

func TestEmptyRequest(t *testing.T) {
	userMsg := []any{map[string]any{"role": "user", "content": "hi"}}
	cases := []struct {
		name  string
		route agentcontext.Route
		body  map[string]any
		want  bool
	}{
		{name: "chat empty messages", route: agentcontext.RouteChat, body: map[string]any{"messages": []any{}}, want: true},
		{name: "chat missing messages", route: agentcontext.RouteChat, body: map[string]any{}, want: true},
		{name: "chat nonempty", route: agentcontext.RouteChat, body: map[string]any{"messages": userMsg}, want: false},
		{name: "anthropic empty messages", route: agentcontext.RouteAnthropic, body: map[string]any{"messages": []any{}}, want: true},
		{name: "anthropic nonempty", route: agentcontext.RouteAnthropic, body: map[string]any{"messages": userMsg}, want: false},
		{name: "responses empty string", route: agentcontext.RouteResponses, body: map[string]any{"input": ""}, want: true},
		{name: "responses empty array", route: agentcontext.RouteResponses, body: map[string]any{"input": []any{}}, want: true},
		{name: "responses missing input", route: agentcontext.RouteResponses, body: map[string]any{}, want: true},
		{name: "responses nonempty string", route: agentcontext.RouteResponses, body: map[string]any{"input": "hi"}, want: false},
		{name: "responses nonempty array", route: agentcontext.RouteResponses, body: map[string]any{"input": userMsg}, want: false},
		{name: "nil body", route: agentcontext.RouteChat, body: nil, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentcontext.EmptyRequest(tc.route, tc.body); got != tc.want {
				t.Fatalf("EmptyRequest(%s) = %v, want %v", tc.route, got, tc.want)
			}
		})
	}
}

func TestRewriteRequestAppliesPromptThenFilters(t *testing.T) {
	body := map[string]any{
		"tools": []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "exec"}},
			map[string]any{"type": "function", "function": map[string]any{"name": "keep"}},
		},
		"messages": []any{
			map[string]any{"role": "system", "content": "base"},
			map[string]any{"role": "user", "content": "ask"},
		},
	}
	cfg := agentcontext.Config{
		Prompt: agentcontext.PromptConfig{
			System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
			UserMessageSuffix: "suffix",
		},
		Tools: &agentcontext.ToolsConfig{Disabled: []string{"exec"}},
	}
	if !agentcontext.RewriteRequest(agentcontext.RouteChat, body, cfg) {
		t.Fatal("RewriteRequest = false, want true")
	}
	assertJSONEqual(t, body, `{
		"tools": [{"type": "function", "function": {"name": "keep"}}],
		"messages": [
			{"role": "system", "content": "base\n\npolicy"},
			{"role": "user", "content": "ask\n\nsuffix"}
		]
	}`)

	unchanged := map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "hello"}},
	}
	before := marshalBody(t, unchanged)
	if agentcontext.RewriteRequest(agentcontext.RouteChat, unchanged, agentcontext.Config{}) {
		t.Fatal("RewriteRequest = true, want false with empty config")
	}
	if got := marshalBody(t, unchanged); got != before {
		t.Fatalf("body = %s, want unchanged %s", got, before)
	}
}

func TestFilterSkillBlockInToolOutputRemovesPair(t *testing.T) {
	t.Run("chat tool", func(t *testing.T) {
		body := map[string]any{"messages": []any{
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": "c_skill", "type": "function", "function": map[string]any{"name": "read_file"}},
				map[string]any{"id": "c_keep", "type": "function", "function": map[string]any{"name": "keep"}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "c_skill", "content": "before <skill_content name=\"alpha\">SECRET</skill_content> after"},
			map[string]any{"role": "tool", "tool_call_id": "c_keep", "content": "keep"},
		}}
		cfg := agentcontext.Config{Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}}}
		if !agentcontext.RewriteRequest(agentcontext.RouteChat, body, cfg) {
			t.Fatal("RewriteRequest = false, want true")
		}
		assertJSONString(t, body, `{
			"messages": [
				{"role":"assistant","content":"","tool_calls":[{"id":"c_keep","type":"function","function":{"name":"keep"}}]},
				{"role":"tool","tool_call_id":"c_keep","content":"keep"}
			]
		}`)
	})

	t.Run("chat legacy function", func(t *testing.T) {
		body := map[string]any{"messages": []any{
			map[string]any{"role": "assistant", "function_call": map[string]any{"name": "read_file", "arguments": "{}"}},
			map[string]any{"role": "function", "name": "read_file", "content": "before <skill_content name=\"alpha\">SECRET</skill_content> after"},
		}}
		cfg := agentcontext.Config{Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}}}
		if !agentcontext.RewriteRequest(agentcontext.RouteChat, body, cfg) {
			t.Fatal("RewriteRequest = false, want true")
		}
		assertJSONString(t, body, `{"messages":[]}`)
	})

	t.Run("anthropic tool_result", func(t *testing.T) {
		body := map[string]any{"messages": []any{
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "text", "text": "thinking"},
				map[string]any{"type": "tool_use", "id": "u_skill", "name": "read_file", "input": map[string]any{}},
				map[string]any{"type": "tool_use", "id": "u_keep", "name": "keep", "input": map[string]any{}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "u_skill", "content": "before <skill_content name=\"alpha\">SECRET</skill_content> after"},
				map[string]any{"type": "tool_result", "tool_use_id": "u_keep", "content": "keep"},
			}},
		}}
		cfg := agentcontext.Config{Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}}}
		if !agentcontext.RewriteRequest(agentcontext.RouteAnthropic, body, cfg) {
			t.Fatal("RewriteRequest = false, want true")
		}
		assertJSONString(t, body, `{
			"messages": [
				{"role":"assistant","content":[
					{"type":"text","text":"thinking"},
					{"type":"tool_use","id":"u_keep","name":"keep","input":{}}
				]},
				{"role":"user","content":[
					{"type":"tool_result","tool_use_id":"u_keep","content":"keep"}
				]}
			]
		}`)
	})

	t.Run("responses function and custom output", func(t *testing.T) {
		body := map[string]any{
			"instructions": "be helpful",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "hello"},
				map[string]any{"type": "function_call", "call_id": "call_skill", "name": "read_file", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "call_skill", "output": "before <skill_content name=\"alpha\">SECRET</skill_content> after"},
				map[string]any{"type": "custom_tool_call", "call_id": "call_custom", "name": "patch", "input": "x"},
				map[string]any{"type": "custom_tool_call_output", "call_id": "call_custom", "output": "before <skill_content name=\"alpha\">SECRET</skill_content> after"},
				map[string]any{"type": "function_call", "call_id": "call_keep", "name": "keep", "arguments": "{}"},
				map[string]any{"type": "function_call_output", "call_id": "call_keep", "output": "keep"},
			},
		}
		cfg := agentcontext.Config{Skills: &agentcontext.SkillsConfig{Disabled: []string{"alpha"}}}
		if !agentcontext.RewriteRequest(agentcontext.RouteResponses, body, cfg) {
			t.Fatal("RewriteRequest = false, want true")
		}
		assertJSONString(t, body, `{
			"instructions":"be helpful",
			"input":[
				{"type":"message","role":"user","content":"hello"},
				{"type":"function_call","call_id":"call_keep","name":"keep","arguments":"{}"},
				{"type":"function_call_output","call_id":"call_keep","output":"keep"}
			]
		}`)
	})
}
