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

// 本文件是 Agent 上下文提示词数据面接入的黑盒用例：
// 断言 chat / Anthropic / Responses 三个入口在转发前完成注入，注入早于护栏 pre_call，
// 且无策略时请求体保持原样。引擎经 SetAgentContextEngine 装配，与生产路径一致。

import (
	"net/http"
	"strings"
	"testing"

	"aigate/internal/agentcontext"
	"aigate/internal/model"
	"aigate/internal/proxy"
)

const (
	agentSystemMarker = "AGENT_SYSTEM_MARKER"
	agentSuffixMarker = "AGENT_USER_SUFFIX"
	agentPolicyConfig = `{"prompt":{"system":{"mode":"append","text":"AGENT_SYSTEM_MARKER"},` +
		`"user_message_suffix":"AGENT_USER_SUFFIX"}}`
)

// attachAgentContextEngine 装配真实 Agent 上下文引擎并刷新一次快照。
func attachAgentContextEngine(t *testing.T, e *env) *agentcontext.Engine {
	t.Helper()
	eng := agentcontext.NewEngine(e.store)
	if err := eng.Reload(ctx()); err != nil {
		t.Fatalf("reload agent context engine: %v", err)
	}
	e.handler.SetAgentContextEngine(eng)
	return eng
}

// createAgentContextPolicy 入库一条启用策略并通知引擎刷新。
func createAgentContextPolicy(t *testing.T, e *env, eng *agentcontext.Engine, agent, config string) {
	t.Helper()
	row := &model.AgentContextPolicy{Agent: agent, Enabled: true, Config: config}
	if err := e.store.CreateAgentContextPolicy(ctx(), row); err != nil {
		t.Fatalf("create agent context policy: %v", err)
	}
	if err := eng.Reload(ctx()); err != nil {
		t.Fatalf("reload agent context engine: %v", err)
	}
}

// contentText 汇总消息 content 的文本：字符串原样，内容块数组拼接 text 字段。
func contentText(v any) string {
	switch content := v.(type) {
	case string:
		return content
	case []any:
		var parts []string
		for _, raw := range content {
			part, _ := raw.(map[string]any)
			if text, ok := part["text"].(string); ok {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

// messageText 汇总 chat messages 中指定下标消息的文本。
func messageText(t *testing.T, body map[string]any, idx int) string {
	t.Helper()
	messages, ok := body["messages"].([]any)
	if !ok || len(messages) <= idx {
		t.Fatalf("messages[%d] missing in upstream body: %#v", idx, body)
	}
	msg, ok := messages[idx].(map[string]any)
	if !ok {
		t.Fatalf("messages[%d] = %#v, want object", idx, messages[idx])
	}
	return contentText(msg["content"])
}

func postResponsesWithUserAgent(t *testing.T, e *env, token, body, userAgent string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+responsesPath, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build responses request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("do responses request: %v", err)
	}
	return resp
}

func TestAgentContextChatAppendAndSuffix(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := e.postChat(t, token,
		`{"model":"mock-a","messages":[{"role":"system","content":"base system"},{"role":"user","content":"hello"}]}`,
		map[string]string{"User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatal("上游未收到可解析的 JSON body")
	}
	if got := messageText(t, up, 0); !strings.Contains(got, "base system") || !strings.Contains(got, agentSystemMarker) {
		t.Fatalf("上游 system = %q, want 保留原内容并追加标记", got)
	}
	if got := messageText(t, up, 1); !strings.Contains(got, "hello") || !strings.Contains(got, agentSuffixMarker) {
		t.Fatalf("上游 user = %q, want 保留原内容并追加后缀", got)
	}
}

func TestAgentContextChatNonMatchingUserAgentUnchanged(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := e.postChat(t, token,
		`{"model":"mock-a","messages":[{"role":"system","content":"base system"},{"role":"user","content":"hello"}]}`,
		map[string]string{"User-Agent": "curl/8.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatal("上游未收到可解析的 JSON body")
	}
	if got := messageText(t, up, 0); got != "base system" {
		t.Fatalf("上游 system = %q, want 原样 base system", got)
	}
	if got := messageText(t, up, 1); got != "hello" {
		t.Fatalf("上游 user = %q, want 原样 hello", got)
	}
}

func TestAgentContextAnthropicSystemString(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okOpenAIChatForAnthropic))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-gpt", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postMessages(t,
		`{"model":"mock-gpt","max_tokens":64,"system":"base system","messages":[{"role":"user","content":"hello"}]}`,
		map[string]string{"x-api-key": token, "User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatal("上游未收到可解析的 JSON body")
	}
	if got := messageText(t, up, 0); !strings.Contains(got, "base system") || !strings.Contains(got, agentSystemMarker) {
		t.Fatalf("上游 system = %q, want 保留原内容并追加标记", got)
	}
	if got := messageText(t, up, 1); !strings.Contains(got, "hello") || !strings.Contains(got, agentSuffixMarker) {
		t.Fatalf("上游 user = %q, want 保留原内容并追加后缀", got)
	}
}

func TestAgentContextAnthropicSystemBlocks(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okAnthropicMessage))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	m := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("mock-claude", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postMessages(t,
		`{"model":"mock-claude","max_tokens":64,"system":[{"type":"text","text":"base system"}],`+
			`"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`,
		map[string]string{"x-api-key": token, "User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatalf("上游未收到可解析的 JSON body: %s", e.rec.RawBody())
	}
	sysBlocks, ok := up["system"].([]any)
	if !ok {
		t.Fatalf("上游 system = %#v, want 内容块数组", up["system"])
	}
	sysText := contentText(sysBlocks)
	if !strings.Contains(sysText, "base system") || !strings.Contains(sysText, agentSystemMarker) {
		t.Fatalf("上游 system blocks = %q, want 保留原内容并追加标记", sysText)
	}
	msgs, ok := up["messages"].([]any)
	if !ok || len(msgs) == 0 {
		t.Fatalf("上游 messages 缺失: %#v", up["messages"])
	}
	userMsg, _ := msgs[0].(map[string]any)
	userText := contentText(userMsg["content"])
	if !strings.Contains(userText, "hello") || !strings.Contains(userText, agentSuffixMarker) {
		t.Fatalf("上游 user = %q, want 保留原内容并追加后缀", userText)
	}
}

func TestAgentContextResponsesInstructionsAndStringInput(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-a","instructions":"base instructions","input":"hello"}`, "codex/1.0")
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatal("上游未收到可解析的 JSON body")
	}
	if got := messageText(t, up, 0); !strings.Contains(got, "base instructions") || !strings.Contains(got, agentSystemMarker) {
		t.Fatalf("上游 instructions 消息 = %q, want 保留原内容并追加标记", got)
	}
	if got := messageText(t, up, 1); !strings.Contains(got, "hello") || !strings.Contains(got, agentSuffixMarker) {
		t.Fatalf("上游 user = %q, want 保留原内容并追加后缀", got)
	}
}

func TestAgentContextResponsesArrayInputSuffix(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-a","input":[{"role":"user","content":"hello"}]}`, "codex/1.0")
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatal("上游未收到可解析的 JSON body")
	}
	if got := messageText(t, up, 0); !strings.Contains(got, agentSystemMarker) {
		t.Fatalf("上游 system = %q, want 缺少 instructions 时新建注入消息", got)
	}
	if got := messageText(t, up, 1); !strings.Contains(got, "hello") || !strings.Contains(got, agentSuffixMarker) {
		t.Fatalf("上游 user = %q, want 保留原内容并追加后缀", got)
	}
}

func TestAgentContextGuardrailSeesInjectedText(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)

	guard := proxy.StartGuardrailEngineForTest(t, e.store)
	e.handler.SetGuardrailEngine(guard)
	proxy.CreateKeywordGuardrailForTest(t, e.store, proxy.KeywordGuardrailSpec{
		Name:     "injected-suffix-block",
		Hooks:    `["pre_call"]`,
		Config:   `{"words":[{"value":"AGENT_USER_SUFFIX","action":"block"}]}`,
		BindSite: true,
	})
	proxy.ReloadGuardrailEngineForTest(t, guard)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := e.postChat(t, token, reqWithModel("mock-a"), map[string]string{"User-Agent": "codex/1.0"})
	assertStatus(t, resp, http.StatusBadRequest)
	detail := decodeGuardrailError(t, resp)
	if detail.Error.Type != "guardrail_violation" || detail.Error.GuardrailName != "injected-suffix-block" {
		t.Fatalf("guardrail error = %+v, want pre_call block on injected suffix", detail)
	}
	if calls := e.rec.Calls(); calls != 0 {
		t.Fatalf("上游调用次数 = %d, want 0（注入文本被 pre_call 拦截）", calls)
	}
}

func TestAgentContextNoPolicyBodyUnchanged(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBodyHello))
	_ = attachAgentContextEngine(t, e)
	_, _, token := bindMockModel(t, e, "mock-a")

	resp := e.postChat(t, token,
		`{"model":"mock-a","messages":[{"role":"system","content":"base system"},{"role":"user","content":"hello"}]}`,
		map[string]string{"User-Agent": "codex/1.0"})
	defer resp.Body.Close()
	assertStatus(t, resp, http.StatusOK)

	up := e.rec.Body()
	if up == nil {
		t.Fatal("上游未收到可解析的 JSON body")
	}
	if got := messageText(t, up, 0); got != "base system" {
		t.Fatalf("上游 system = %q, want 原样 base system", got)
	}
	if got := messageText(t, up, 1); got != "hello" {
		t.Fatalf("上游 user = %q, want 原样 hello", got)
	}
}

// TestAgentContextResponsesContinuationDoesNotDuplicateSuffix 回归：
// 后缀注入必须发生在历史合并之前；续写请求只带 function_call_output 时，
// 历史里的用户消息不能被再次追加后缀，上游与落库快照都只能出现一次。
func TestAgentContextResponsesContinuationDoesNotDuplicateSuffix(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesAnswerBody("first answer")))
	eng := attachAgentContextEngine(t, e)
	createAgentContextPolicy(t, e, eng, "codex", agentPolicyConfig)
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	first := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-a","input":[{"role":"user","content":"first user message"}]}`, "codex/1.0")
	assertStatus(t, first, http.StatusOK)
	firstID, _ := decodeResponsesBody(t, readBody(t, first))["id"].(string)
	if firstID == "" {
		t.Fatal("first response has no id")
	}
	upFirst := waitUpstreamBody(t, e, 1)
	firstMessages := upstreamMessagesJSON(t, upFirst)
	if got := strings.Count(firstMessages, agentSuffixMarker); got != 1 {
		t.Fatalf("first turn upstream suffix count = %d, want 1: %s", got, firstMessages)
	}

	second := postResponsesWithUserAgent(t, e, token,
		`{"model":"mock-a","previous_response_id":"`+firstID+`",`+
			`"input":[{"type":"function_call_output","call_id":"call_1","output":"sunny"}]}`, "codex/1.0")
	assertStatus(t, second, http.StatusOK)
	_ = readBody(t, second)

	upSecond := waitUpstreamBody(t, e, 2)
	secondMessages := upstreamMessagesJSON(t, upSecond)
	if !strings.Contains(secondMessages, "first user message") {
		t.Fatalf("continuation upstream messages missing history: %s", secondMessages)
	}
	if got := strings.Count(secondMessages, agentSuffixMarker); got != 1 {
		t.Fatalf("continuation upstream suffix count = %d, want 1: %s", got, secondMessages)
	}

	rows := waitStoredResponses(t, e, 2)
	if len(rows) != 2 {
		t.Fatalf("response_states rows = %d, want 2", len(rows))
	}
	if got := strings.Count(string(rows[1].Items), agentSuffixMarker); got != 1 {
		t.Fatalf("continuation stored suffix count = %d, want 1: %s", got, rows[1].Items)
	}
}
