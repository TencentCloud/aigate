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

package proxy_test

// 本文件是 Agent 上下文二期（工具、MCP 与 Skill 禁用）的数据面接入黑盒用例：
// 断言三个入口在转发前完成裁剪、裁剪早于护栏 pre_call、裁剪后无消息时返回 400，
// 以及 Responses 的 prompt/filter 分阶段接入与持久化快照语义。

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"aigate/internal/proxy"
)

const (
	agentToolsPolicyConfig = `{"tools":{"disabled":["exec_tool"]},` +
		`"mcp":{"disabled_servers":["workchat"]},"skills":{"disabled":["alpha-skill"]}}`
	agentToolsEmptyListsConfig = `{"tools":{"disabled":[]},"mcp":{"disabled_servers":[]},"skills":{"disabled":[]}}`
)

// agentContextToolsEnv 装配真实引擎并写入一条 codex 专属策略。
func agentContextToolsEnv(t *testing.T, respond func(http.ResponseWriter, *http.Request), config string) *env {
	t.Helper()
	e := newEnv(t, respond)
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", config)
	return e
}

// decodeAgentContextJSON 把字符串解析为通用 JSON 值，用于语义比较。
func decodeAgentContextJSON(t *testing.T, raw string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("decode json %q: %v", raw, err)
	}
	return v
}

func assertAgentToolsContains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Fatalf("上游 body = %s, want contain %q", body, want)
		}
	}
}

func assertAgentToolsNotContains(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, want := range unwanted {
		if strings.Contains(body, want) {
			t.Fatalf("上游 body = %s, want not contain %q", body, want)
		}
	}
}

// assertAgentToolsOpenAIError 断言 OpenAI 风格错误体（状态码、type 与 message）。
func assertAgentToolsOpenAIError(t *testing.T, resp *http.Response, wantStatus int, wantMessage string) {
	t.Helper()
	body := readBody(t, resp)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d (body=%s)", resp.StatusCode, wantStatus, body)
	}
	var eb struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &eb); err != nil {
		t.Fatalf("decode error body %q: %v", body, err)
	}
	if eb.Error.Type != "error" || eb.Error.Message != wantMessage {
		t.Fatalf("error = %+v, want type=error message=%q", eb.Error, wantMessage)
	}
}

// TestAgentContextToolsChatFiltersDisabledContext 断言 Chat 入口裁剪工具定义、
// 历史调用/结果与 skill 标记，同时保留未禁用内容。
func TestAgentContextToolsChatFiltersDisabledContext(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello), agentToolsPolicyConfig)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := e.postChat(t, token,
		`{"model":"mock-a",`+
			`"tools":[`+
			`{"type":"function","function":{"name":"exec_tool","description":"d1"}},`+
			`{"type":"function","function":{"name":"keep_tool","description":"d2"}},`+
			`{"type":"function","function":{"name":"mcp__workchat__ping","description":"d3"}}],`+
			`"tool_choice":{"type":"function","function":{"name":"exec_tool"}},`+
			`"messages":[`+
			`{"role":"system","content":"base <skill_content name=\"alpha-skill\">ALPHA_SECRET</skill_content> keep"},`+
			`{"role":"user","content":"hello\n<available_skills>\n- `+"`alpha-skill`"+`: d\n- `+"`beta-skill`"+`: d\n</available_skills>"},`+
			`{"role":"assistant","content":"","tool_calls":[`+
			`{"id":"call_exec","type":"function","function":{"name":"exec_tool","arguments":"{}"}},`+
			`{"id":"call_keep","type":"function","function":{"name":"keep_tool","arguments":"{}"}},`+
			`{"id":"call_mcp","type":"function","function":{"name":"mcp__workchat__ping","arguments":"{}"}}]},`+
			`{"role":"tool","tool_call_id":"call_exec","content":"exec output"},`+
			`{"role":"tool","tool_call_id":"call_keep","content":"keep output <skill_content name=\"alpha-skill\">SECRET2</skill_content>"},`+
			`{"role":"tool","tool_call_id":"call_mcp","content":"mcp output"}]}`,
		map[string]string{"User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	body := string(e.rec.RawBody())
	assertAgentToolsContains(t, body, "keep_tool", "beta-skill", "base ")
	assertAgentToolsNotContains(t, body, "exec_tool", "workchat", "alpha-skill", "ALPHA_SECRET", "SECRET2", "call_exec", "call_keep", "keep output", "call_mcp", "mcp output")
}

// TestAgentContextToolsAnthropicFiltersDisabledContext 断言 Anthropic 入口裁剪
// tool_use/tool_result 配对与 system 中的 skill 内容。
func TestAgentContextToolsAnthropicFiltersDisabledContext(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okAnthropicMessage), agentToolsPolicyConfig)
	m := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("mock-claude", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postMessages(t,
		`{"model":"mock-claude","max_tokens":64,`+
			`"system":[{"type":"text","text":"base <skill_content name=\"alpha-skill\">ALPHA_SECRET</skill_content> keep"}],`+
			`"tools":[{"name":"exec_tool"},{"name":"keep_tool"},{"name":"mcp__workchat__ping"}],`+
			`"tool_choice":{"type":"tool","name":"exec_tool"},`+
			`"messages":[`+
			`{"role":"user","content":"hello\n<available_skills>\n- `+"`alpha-skill`"+`: d\n- `+"`beta-skill`"+`: d\n</available_skills>"},`+
			`{"role":"assistant","content":[`+
			`{"type":"tool_use","id":"use_exec","name":"exec_tool","input":{}},`+
			`{"type":"tool_use","id":"use_keep","name":"keep_tool","input":{}}]},`+
			`{"role":"user","content":[`+
			`{"type":"tool_result","tool_use_id":"use_exec","content":"exec output"},`+
			`{"type":"tool_result","tool_use_id":"use_keep","content":"keep output <skill_content name=\"alpha-skill\">SECRET2</skill_content>"}]}]}`,
		map[string]string{"x-api-key": token, "User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	body := string(e.rec.RawBody())
	assertAgentToolsContains(t, body, "keep_tool", "beta-skill", "base ")
	assertAgentToolsNotContains(t, body, "exec_tool", "workchat", "alpha-skill", "ALPHA_SECRET", "SECRET2", "use_exec", "use_keep", "keep output")
}

// TestAgentContextToolsResponsesFiltersDisabledContext 断言 Responses 入口裁剪
// namespace MCP 工具、function 工具及历史调用/输出。
func TestAgentContextToolsResponsesFiltersDisabledContext(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody), agentToolsPolicyConfig)
	token := bindResponsesPassthrough(t, e)

	resp := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-responses","store":true,`+
			`"tools":[`+
			`{"type":"namespace","name":"mcp__workchat","tools":[{"type":"function","name":"ping","parameters":{}}]},`+
			`{"type":"function","name":"exec_tool","parameters":{}},`+
			`{"type":"function","name":"keep_tool","parameters":{}}],`+
			`"input":[`+
			`{"role":"user","content":[{"type":"input_text","text":"hello <skill_content name=\"alpha-skill\">ALPHA_SECRET</skill_content>"}]},`+
			`{"type":"function_call","call_id":"call_keep","name":"keep_tool","arguments":"{}"},`+
			`{"type":"function_call_output","call_id":"call_keep","output":"keep output"},`+
			`{"type":"function_call","call_id":"call_exec","name":"exec_tool","arguments":"{}"},`+
			`{"type":"function_call_output","call_id":"call_exec","output":"exec output"},`+
			`{"type":"function_call","call_id":"call_mcp","namespace":"mcp__workchat","name":"ping","arguments":"{}"},`+
			`{"type":"function_call_output","call_id":"call_mcp","output":"mcp output"}]}`,
		"codex/1.0")
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := waitUpstreamBody(t, e, 1)
	raw, err := json.Marshal(up)
	if err != nil {
		t.Fatalf("marshal upstream body: %v", err)
	}
	body := string(raw)
	assertAgentToolsContains(t, body, "keep_tool", "call_keep", "keep output")
	assertAgentToolsNotContains(t, body, "exec_tool", "workchat", "alpha-skill", "ALPHA_SECRET", "call_exec", "call_mcp", "mcp output")
}

// TestAgentContextToolsResponsesFiltersMergedHistory 断言 Responses 的 filter 阶段发生在
// prepareResponsesState 合并历史之后：上一轮已落库的禁用调用在续写时也会被清理。
func TestAgentContextToolsResponsesFiltersMergedHistory(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody), agentToolsPolicyConfig)
	token := bindResponsesPassthrough(t, e)

	first := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-responses","store":true,"input":[`+
			`{"role":"user","content":"hello"},`+
			`{"type":"function_call","call_id":"call_exec","name":"exec_tool","arguments":"{}"},`+
			`{"type":"function_call_output","call_id":"call_exec","output":"exec output"}]}`,
		"curl/8.0")
	firstBody := readBody(t, first)
	assertStatus(t, first, http.StatusOK)
	firstID, _ := decodeAgentContextJSON(t, firstBody).(map[string]any)["id"].(string)
	if firstID == "" {
		t.Fatal("first response has no id")
	}
	_ = waitUpstreamBody(t, e, 1)
	_ = waitStoredResponses(t, e, 1)

	second := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-responses","store":true,"previous_response_id":"`+firstID+`",`+
			`"input":[{"role":"user","content":"follow up"}]}`,
		"codex/1.0")
	defer second.Body.Close()
	assertStatus(t, second, http.StatusOK)

	up := waitUpstreamBody(t, e, 2)
	raw, err := json.Marshal(up["input"])
	if err != nil {
		t.Fatalf("marshal upstream input: %v", err)
	}
	input := string(raw)
	assertAgentToolsContains(t, input, "hello", "follow up")
	assertAgentToolsNotContains(t, input, "exec_tool", "call_exec", "exec output")
}

// TestAgentContextToolsFilteringPrecedesGuardrail 断言禁用裁剪早于护栏 pre_call：
// 只匹配被裁剪 skill 正文的 keyword block 规则不再命中。
func TestAgentContextToolsFilteringPrecedesGuardrail(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentToolsPolicyConfig)
	guard := proxy.StartGuardrailEngineForTest(t, e.store)
	e.handler.SetGuardrailEngine(guard)
	proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
		Name:     "alpha-skill-body",
		Hooks:    `["pre_call"]`,
		Config:   `{"words":[{"value":"ALPHA_ONLY","action":"block"}]}`,
		BindSite: true,
	})
	proxy.ReloadGuardrailEngineForTest(t, guard)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := e.postChat(t, token,
		`{"model":"mock-a","messages":[{"role":"user","content":"hello <skill_content name=\"alpha-skill\">ALPHA_ONLY</skill_content> tail"}]}`,
		map[string]string{"User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	body := string(e.rec.RawBody())
	assertAgentToolsContains(t, body, "hello ", "tail")
	assertAgentToolsNotContains(t, body, "ALPHA_ONLY", "alpha-skill")
}

// TestAgentContextToolsEmptyContainerRejected 断言裁剪后没有任何消息时返回 400，
// 文案符合约定，且请求不会发起上游调用。
func TestAgentContextToolsEmptyContainerRejected(t *testing.T) {
	const wantMessage = "no messages remain after filtering disabled context"

	t.Run("chat", func(t *testing.T) {
		e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello), agentToolsPolicyConfig)
		_, _, token := bindMockModel(t, e, "mock-a")

		resp := e.postChat(t, token,
			`{"model":"mock-a","messages":[{"role":"user","content":"<skill_content name=\"alpha-skill\">ALPHA_ONLY</skill_content>"}]}`,
			map[string]string{"User-Agent": "codex/1.0"})
		assertAgentToolsOpenAIError(t, resp, http.StatusBadRequest, wantMessage)
		if calls := e.rec.Calls(); calls != 0 {
			t.Fatalf("上游调用次数 = %d, want 0", calls)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okAnthropicMessage), agentToolsPolicyConfig)
		m := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("mock-claude", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		resp := e.postMessages(t,
			`{"model":"mock-claude","max_tokens":64,"messages":[{"role":"user","content":"<skill_content name=\"alpha-skill\">ALPHA_ONLY</skill_content>"}]}`,
			map[string]string{"x-api-key": token, "User-Agent": "codex/1.0"})
		if msg := assertAnthropicError(t, resp, http.StatusBadRequest, "invalid_request_error"); msg != wantMessage {
			t.Fatalf("error.message = %q, want %q", msg, wantMessage)
		}
		if calls := e.rec.Calls(); calls != 0 {
			t.Fatalf("上游调用次数 = %d, want 0", calls)
		}
	})

	t.Run("responses", func(t *testing.T) {
		e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody), agentToolsPolicyConfig)
		token := bindResponsesPassthrough(t, e)

		resp := postResponsesWithUserAgent(t, e, token,
			`{"model":"mock-responses","input":[{"role":"user","content":[{"type":"input_text","text":"<skill_content name=\"alpha-skill\">ALPHA_ONLY</skill_content>"}]}]}`,
			"codex/1.0")
		assertAgentToolsOpenAIError(t, resp, http.StatusBadRequest, wantMessage)
		if calls := e.rec.Calls(); calls != 0 {
			t.Fatalf("上游调用次数 = %d, want 0", calls)
		}
	})
}

// TestAgentContextToolsPromptOnlyRewriteNotBlocked 断言仅有 prompt 改写（filter 未改动）
// 时不会误触发空消息拦截。
func TestAgentContextToolsPromptOnlyRewriteNotBlocked(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okAnthropicMessage),
		`{"prompt":{"system":{"mode":"append","text":"PROMPT_ONLY"}}}`)
	m := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("mock-claude", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postMessages(t,
		`{"model":"mock-claude","max_tokens":64,"messages":[]}`,
		map[string]string{"x-api-key": token, "User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)
}

// TestAgentContextToolsResponsesSnapshotKeepsFilterAndPrompt 断言 Responses 落库快照
// 对应已裁剪且在转发前完成 prompt 注入的 reqBody：禁用调用被移除、suffix 保留。
func TestAgentContextToolsResponsesSnapshotKeepsFilterAndPrompt(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody),
		`{"prompt":{"user_message_suffix":"AGENT_USER_SUFFIX"},"tools":{"disabled":["exec_tool"]},`+
			`"skills":{"disabled":["alpha-skill"]}}`)
	token := bindResponsesPassthrough(t, e)

	resp := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-responses","store":true,"input":[`+
			`{"role":"user","content":"hello <skill_content name=\"alpha-skill\">HIDDEN_SKILL</skill_content>"},`+
			`{"type":"function_call","call_id":"call_exec","name":"exec_tool","arguments":"{}"},`+
			`{"type":"function_call_output","call_id":"call_exec","output":"exec output"},`+
			`{"type":"function_call","call_id":"call_keep","name":"keep_tool","arguments":"{}"},`+
			`{"type":"function_call_output","call_id":"call_keep","output":"keep output"}]}`,
		"codex/1.0")
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := waitUpstreamBody(t, e, 1)
	rawUp, err := json.Marshal(up)
	if err != nil {
		t.Fatalf("marshal upstream body: %v", err)
	}
	assertAgentToolsNotContains(t, string(rawUp), "exec_tool", "call_exec", "exec output", "alpha-skill", "HIDDEN_SKILL")
	assertAgentToolsContains(t, string(rawUp), "AGENT_USER_SUFFIX", "keep_tool", "keep output")

	rows := waitStoredResponses(t, e, 1)
	if len(rows) != 1 {
		t.Fatalf("response_states rows = %d, want 1", len(rows))
	}
	items := string(rows[0].Items)
	assertAgentToolsNotContains(t, items, "exec_tool", "call_exec", "exec output", "alpha-skill", "HIDDEN_SKILL")
	assertAgentToolsContains(t, items, "AGENT_USER_SUFFIX", "keep_tool", "keep output")
	if got := strings.Count(items, "AGENT_USER_SUFFIX"); got != 1 {
		t.Fatalf("stored suffix count = %d, want 1: %s", got, items)
	}
}

// TestAgentContextToolsResponsesSnapshotKeepsGuardrailMask 断言护栏对 input 的 mask
// 仍进入持久化快照（快照来源未被改成 pre-apply 副本）。
func TestAgentContextToolsResponsesSnapshotKeepsGuardrailMask(t *testing.T) {
	e := agentContextToolsEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody),
		`{"prompt":{"user_message_suffix":"AGENT_USER_SUFFIX"}}`)
	guard := proxy.StartGuardrailEngineForTest(t, e.store)
	e.handler.SetGuardrailEngine(guard)
	proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
		Name:     "mask-secret",
		Hooks:    `["pre_call"]`,
		Config:   `{"mask_tag":"[MASKED]","words":[{"value":"topsecretvalue","action":"mask"}]}`,
		BindSite: true,
	})
	proxy.ReloadGuardrailEngineForTest(t, guard)
	token := bindResponsesPassthrough(t, e)

	resp := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-responses","store":true,"input":"key is topsecretvalue ok"}`, "codex/1.0")
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	rows := waitStoredResponses(t, e, 1)
	if len(rows) != 1 {
		t.Fatalf("response_states rows = %d, want 1", len(rows))
	}
	items := string(rows[0].Items)
	assertAgentToolsNotContains(t, items, "topsecretvalue")
	assertAgentToolsContains(t, items, "[MASKED]", "AGENT_USER_SUFFIX")
}

// TestAgentContextToolsResponsesSnapshotNoMatchingPolicy 断言引擎已装配但无匹配策略
// （或名单为空）时既有行为不变：上游 body 与落库 input 都不被改写。
func TestAgentContextToolsResponsesSnapshotNoMatchingPolicy(t *testing.T) {
	cases := []struct {
		name   string
		agent  string
		config string
	}{
		{
			name: "no policy",
		},
		{
			name:   "no matching policy",
			agent:  "other-agent",
			config: agentToolsPolicyConfig,
		},
		{
			name:   "empty lists",
			agent:  "codex",
			config: agentToolsEmptyListsConfig,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
			eng := attachAgentContextEngine(t, e)
			if tc.config != "" {
				createAgentContextPolicy(t, e, eng, tc.agent, tc.config)
			}
			token := bindResponsesPassthrough(t, e)

			const inputJSON = `[{"role":"user","content":"hello"},` +
				`{"type":"function_call","call_id":"call_exec","name":"exec_tool","arguments":"{}"},` +
				`{"type":"function_call_output","call_id":"call_exec","output":"exec output"}]`
			const requestBody = `{"model":"mock-responses","store":true,"input":` + inputJSON + `}`
			resp := postResponsesWithUserAgent(t, e, token, requestBody, "codex/1.0")
			defer resp.Body.Close()
			assertStatus(t, resp, http.StatusOK)

			up := waitUpstreamBody(t, e, 1)
			wantInput, ok := decodeAgentContextJSON(t, inputJSON).([]any)
			if !ok {
				t.Fatalf("decode want input failed: %s", inputJSON)
			}
			if !reflect.DeepEqual(up["input"], wantInput) {
				t.Fatalf("上游 input = %#v, want %#v", up["input"], wantInput)
			}
			wantBody, ok := decodeAgentContextJSON(t, requestBody).(map[string]any)
			if !ok {
				t.Fatalf("decode request body failed: %s", requestBody)
			}
			// Responses 直通路径按安全口径把上游 store 强制为 false，其余字段应保持原样。
			wantBody["store"] = false
			if !reflect.DeepEqual(up, wantBody) {
				t.Fatalf("上游 body = %#v, want entire request body %#v", up, wantBody)
			}

			rows := waitStoredResponses(t, e, 1)
			if len(rows) != 1 {
				t.Fatalf("response_states rows = %d, want 1", len(rows))
			}
			var stored []any
			if err := json.Unmarshal(rows[0].Items, &stored); err != nil {
				t.Fatalf("decode stored items: %v", err)
			}
			if len(stored) < len(wantInput) || !reflect.DeepEqual(stored[:len(wantInput)], wantInput) {
				t.Fatalf("stored input = %#v, want original %#v", stored, wantInput)
			}
		})
	}
}

// TestAgentContextToolsChatNoPolicyRegression 断言 Chat 入口在无策略/空名单时
// 上游 body 与客户端请求 JSON 语义一致。
func TestAgentContextToolsChatNoPolicyRegression(t *testing.T) {
	const requestBody = `{"model":"mock-a","messages":[{"role":"user","content":"hello"},` +
		`{"role":"assistant","content":"hi"}],"tools":[{"type":"function","function":{"name":"exec_tool"}}]}`
	cases := []struct {
		name   string
		config string
	}{
		{name: "no policy", config: ""},
		{name: "empty lists", config: agentToolsEmptyListsConfig},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello))
			eng := attachAgentContextEngine(t, e)
			if tc.config != "" {
				createAgentContextPolicy(t, e, eng, "codex", tc.config)
			}
			_, _, token := bindMockModel(t, e, "mock-a")

			resp := e.postChat(t, token, requestBody, map[string]string{"User-Agent": "codex/1.0"})
			defer resp.Body.Close()
			assertStatus(t, resp, http.StatusOK)

			got := decodeAgentContextJSON(t, string(e.rec.RawBody()))
			want := decodeAgentContextJSON(t, requestBody)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("上游 body = %#v, want %#v", got, want)
			}
		})
	}
}

// TestAgentContextToolsAnthropicNoPolicyRegression 断言 Anthropic 入口在无策略/空名单时
// 上游 body 与客户端请求 JSON 语义一致。
func TestAgentContextToolsAnthropicNoPolicyRegression(t *testing.T) {
	const requestBody = `{"model":"mock-claude","max_tokens":64,"system":"base system",` +
		`"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"}],` +
		`"tools":[{"name":"exec_tool"}]}`
	cases := []struct {
		name   string
		config string
	}{
		{name: "no policy", config: ""},
		{name: "empty lists", config: agentToolsEmptyListsConfig},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, respondConstantJSON(http.StatusOK, okAnthropicMessage))
			eng := attachAgentContextEngine(t, e)
			if tc.config != "" {
				createAgentContextPolicy(t, e, eng, "codex", tc.config)
			}
			m := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("mock-claude", e.upstream.URL))
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postMessages(t, requestBody, map[string]string{"x-api-key": token, "User-Agent": "codex/1.0"})
			defer resp.Body.Close()
			assertStatus(t, resp, http.StatusOK)

			got := decodeAgentContextJSON(t, string(e.rec.RawBody()))
			want := decodeAgentContextJSON(t, requestBody)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("上游 body = %#v, want %#v", got, want)
			}
		})
	}
}
