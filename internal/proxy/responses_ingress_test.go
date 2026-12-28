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

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/model"
)

// 本文件是 POST /v1/responses 无状态入口的黑盒用例（Task 6）。
// 有状态路径（previous_response_id / conversation / background / 落库）留到 Task 8/9，
// 本任务对这些字段一律 400。

// responsesPath 是被测网关的 Responses 入口路径。
const responsesPath = "/v1/responses"

// responsesOKChatBody 是一条最小 chat 响应（文本 + usage）。
const responsesOKChatBody = `{"id":"chatcmpl-1","object":"chat.completion","model":"mock-a","choices":[` +
	`{"index":0,"message":{"role":"assistant","content":"hello there"},"finish_reason":"stop"}],` +
	`"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`

// okResponsesBody 是一条最小 Responses 响应（上游直通用）。
const okResponsesBody = `{"id":"resp_upstream_1","object":"response","model":"mock-responses",` +
	`"status":"completed","output":[{"type":"message","role":"assistant",` +
	`"content":[{"type":"output_text","text":"native answer"}]}],` +
	`"usage":{"input_tokens":4,"output_tokens":6,"total_tokens":10}}`

// newResponsesProviderModel 构造一个 openai-responses 类型的上游模型（未入库）。
func newResponsesProviderModel(modelID, upstreamURL string) *model.AIModel {
	m := newProviderModel(modelID, upstreamURL)
	m.Protocols = []string{model.ModelTypeResponses}
	// Responses 上游路径已含 /v1，baseURL 直接拼接 /responses。
	m.URL = upstreamURL + "/v1"
	return m
}

// postResponses 向被测网关发出一次 /v1/responses 请求。
func (e *env) postResponses(t *testing.T, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+responsesPath, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build responses request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("do responses request: %v", err)
	}
	return resp
}

// decodeResponsesBody 解析 Responses 响应体。
func decodeResponsesBody(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode responses body %q: %v", body, err)
	}
	return out
}

// assertResponsesErrorEnvelope 断言 Responses 路由本地错误体符合官方 Error schema：
// error.message 为指定文案，error.type 为非空字符串，error.param / error.code 必须存在
// 且为 string 或 null（不接受数字 code）。返回 error 对象供扩展字段断言。
func assertResponsesErrorEnvelope(t *testing.T, body string, wantMessage string) map[string]any {
	t.Helper()
	var payload struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", body, err)
	}
	errObj := payload.Error
	if errObj == nil {
		t.Fatalf("error body missing error object: %q", body)
	}
	if wantMessage != "" {
		if msg, _ := errObj["message"].(string); msg != wantMessage {
			t.Fatalf("error.message = %v, want %q (body=%s)", errObj["message"], wantMessage, body)
		}
	} else if msg, _ := errObj["message"].(string); msg == "" {
		t.Fatalf("error.message = %v, want non-empty string (body=%s)", errObj["message"], body)
	}
	if typ, _ := errObj["type"].(string); typ == "" {
		t.Fatalf("error.type = %v, want non-empty string (body=%s)", errObj["type"], body)
	}
	for _, field := range []string{"param", "code"} {
		v, ok := errObj[field]
		if !ok {
			t.Fatalf("error.%s missing (body=%s)", field, body)
		}
		if v == nil {
			continue
		}
		if _, ok := v.(string); !ok {
			t.Fatalf("error.%s = %v (%T), want string or null (body=%s)", field, v, v, body)
		}
	}
	return errObj
}

// assertResponsesError 读取响应并断言状态码与 Responses 错误信封，返回 error 对象。
func assertResponsesError(t *testing.T, resp *http.Response, wantStatus int, wantMessage string) map[string]any {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d (body=%s)", resp.StatusCode, wantStatus, readBody(t, resp))
	}
	return assertResponsesErrorEnvelope(t, readBody(t, resp), wantMessage)
}

// responsesText 取出 output[0].content[0].text。
func responsesText(t *testing.T, resp map[string]any) string {
	t.Helper()
	output, _ := resp["output"].([]any)
	if len(output) == 0 {
		t.Fatalf("output empty: %v", resp)
	}
	item, _ := output[0].(map[string]any)
	content, _ := item["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("output[0].content empty: %v", item)
	}
	part, _ := content[0].(map[string]any)
	text, _ := part["text"].(string)
	return text
}

// sseEventTypes 按出现顺序返回 SSE 流中的事件类型（取 data 行的 type 字段）。
func sseEventTypes(t *testing.T, stream string) []string {
	t.Helper()
	var types []string
	for _, line := range strings.Split(stream, "\n") {
		rest, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		payload := strings.TrimSpace(rest)
		var ev map[string]any
		if json.Unmarshal([]byte(payload), &ev) != nil {
			continue
		}
		if typ, _ := ev["type"].(string); typ != "" {
			types = append(types, typ)
		}
	}
	return types
}

// responsesLatestUsage 返回最新一条用量记录（账本行已在成功终态前同步落库；e.stopUsage 现为 no-op）。
func responsesLatestUsage(t *testing.T, e *env) model.LLMUsageLog {
	t.Helper()
	e.stopUsage()
	return latestUsageLog(t, openReadDB(t, e.dsn))
}

// 观测说明：用量账本已在成功终态前同步落库，但 httptest 服务器在响应写完后才提交
// upstreamRequest 记录——这与客户端收到响应存在竞争。凡是「请求根本没有触达上游」
// 或「上游收到了第 N 次请求」的断言，都必须先等这条链路走完，否则会读到过期值。
// 等待手段：轮询 upstreamRequest.Calls()（e.stopUsage 现为 no-op，保留兼容）。

// waitUpstreamBody 等待 mock 上游收到第 want 次请求并返回其请求体。
//
// 必要性：网关先写响应（记账已在响应前提交），而 httptest 服务器在响应写完后才提交
// upstreamRequest 记录——直接读 e.rec.Body() 会与这次提交竞争，读到最后一次尝试遗留的 nil 或旧值。
func waitUpstreamBody(t *testing.T, e *env, want int) map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if e.rec.Calls() >= want {
			if body := e.rec.Body(); body != nil {
				return body
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("upstream did not record %d request(s) with a parsed body (calls=%d)", want, e.rec.Calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// 1. 基础成功路径（chat 上游 → Responses 响应）
// ---------------------------------------------------------------------------

func TestResponsesIngress_BasicCompletion(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
	assertStatus(t, resp, http.StatusOK)
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}

	body := readBody(t, resp)
	out := decodeResponsesBody(t, body)
	if out["object"] != "response" {
		t.Fatalf("object = %v, want %q (body=%s)", out["object"], "response", body)
	}
	id, _ := out["id"].(string)
	if !strings.HasPrefix(id, "resp_") || len(id) != len("resp_")+32 {
		t.Fatalf("id = %q, want resp_ + 32 hex chars", id)
	}
	if text := responsesText(t, out); text != "hello there" {
		t.Fatalf("output[0].content[0].text = %q, want %q", text, "hello there")
	}
	if out["model"] != "mock-a" {
		t.Fatalf("model = %v, want the client-requested %q", out["model"], "mock-a")
	}

	// 上游必须收到 chat 形状的请求（messages），而不是 Responses 形状（input）。
	up := e.rec.Body()
	if _, ok := up["messages"]; !ok {
		t.Fatalf("upstream body missing messages: %v", up)
	}
	if _, ok := up["input"]; ok {
		t.Fatalf("chat upstream must not receive a Responses-shaped input: %v", up)
	}

	row := responsesLatestUsage(t, e)
	if row.StatusCode != http.StatusOK {
		t.Fatalf("usage.status_code = %d, want 200", row.StatusCode)
	}
	if row.PromptTokens != 3 || row.CompletionTokens != 2 || row.TotalTokens != 5 {
		t.Fatalf("usage tokens = %+v, want prompt=3 completion=2 total=5", row)
	}
}

// TestResponsesIngress_ContractEchoAndRequestFields 断言聊天转换路径的输出满足协议必填结构，
// 回显请求中的 instructions/tools/temperature/metadata，并接受 reasoning/include 字段。
func TestResponsesIngress_ContractEchoAndRequestFields(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	reqBody := `{"model":"mock-a","input":"hi",
		"instructions":"be brief",
		"temperature":0.4,
		"top_p":0.8,
		"parallel_tool_calls":false,
		"metadata":{"tag":"x"},
		"tools":[{"type":"function","name":"f","parameters":{"type":"object"}}],
		"tool_choice":"auto",
		"reasoning":{"effort":"low"},
		"include":["reasoning.encrypted_content"]}`
	resp := e.postResponses(t, token, reqBody)
	assertStatus(t, resp, http.StatusOK)
	body := readBody(t, resp)
	out := decodeResponsesBody(t, body)

	for _, field := range []string{
		"id", "object", "access_programs", "created_at", "error", "incomplete_details",
		"instructions", "model", "tools", "parallel_tool_calls", "metadata",
		"tool_choice", "temperature", "top_p", "status", "store", "output",
	} {
		if _, ok := out[field]; !ok {
			t.Fatalf("response missing required field %q: %s", field, body)
		}
	}
	if out["instructions"] != "be brief" {
		t.Fatalf("instructions = %#v, want echo", out["instructions"])
	}
	if out["temperature"] != 0.4 || out["top_p"] != 0.8 {
		t.Fatalf("temperature/top_p = %#v/%#v, want 0.4/0.8", out["temperature"], out["top_p"])
	}
	if out["parallel_tool_calls"] != false {
		t.Fatalf("parallel_tool_calls = %#v, want false", out["parallel_tool_calls"])
	}
	if out["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %#v, want auto", out["tool_choice"])
	}
	if metaMap, ok := out["metadata"].(map[string]any); !ok || metaMap["tag"] != "x" {
		t.Fatalf("metadata = %#v, want {tag:x}", out["metadata"])
	}
	if tools, ok := out["tools"].([]any); !ok || len(tools) != 1 {
		t.Fatalf("tools = %#v, want the echoed single tool", out["tools"])
	}

	output, ok := out["output"].([]any)
	if !ok || len(output) == 0 {
		t.Fatalf("output = %#v, want a message item", out["output"])
	}
	item, ok := output[0].(map[string]any)
	if !ok {
		t.Fatalf("output[0] = %#v, want object", output[0])
	}
	respID, _ := out["id"].(string)
	if item["id"] != respID+"_msg" {
		t.Fatalf("output[0].id = %#v, want %q", item["id"], respID+"_msg")
	}
	parts, ok := item["content"].([]any)
	if !ok || len(parts) == 0 {
		t.Fatalf("item.content = %#v, want parts", item["content"])
	}
	part, ok := parts[0].(map[string]any)
	if !ok {
		t.Fatalf("item.content[0] = %#v, want object", parts[0])
	}
	if _, ok := part["logprobs"].([]any); !ok {
		t.Fatalf("part.logprobs missing or wrong type: %#v", part)
	}

	usage, ok := out["usage"].(map[string]any)
	if !ok {
		t.Fatalf("usage = %#v, want object", out["usage"])
	}
	inDetails, ok := usage["input_tokens_details"].(map[string]any)
	if !ok {
		t.Fatalf("usage.input_tokens_details = %#v, want object", usage["input_tokens_details"])
	}
	if _, ok := inDetails["cache_write_tokens"]; !ok {
		t.Fatalf("usage.input_tokens_details missing cache_write_tokens: %#v", inDetails)
	}
}

// TestResponsesIngress_JSONSchemaResponseFormat 断言 text.format 的 json_schema 被转成
// Chat Completions 的嵌套 response_format，非 json_schema 原样透传。
func TestResponsesIngress_JSONSchemaResponseFormat(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	schResp := e.postResponses(t, token, `{"model":"mock-a","input":"hi",
		"text":{"format":{"type":"json_schema","name":"out","schema":{"type":"object"},"strict":true}}}`)
	assertStatus(t, schResp, http.StatusOK)
	_ = readBody(t, schResp)
	up := waitUpstreamBody(t, e, 1)
	rf, ok := up["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_schema" {
		t.Fatalf("upstream response_format = %#v, want nested json_schema", up["response_format"])
	}
	if _, exists := rf["name"]; exists {
		t.Fatalf("upstream response_format kept flat name field: %#v", rf)
	}
	js, ok := rf["json_schema"].(map[string]any)
	if !ok || js["name"] != "out" || js["strict"] != true {
		t.Fatalf("upstream response_format.json_schema = %#v, want name/strict", rf["json_schema"])
	}
	if _, ok := js["schema"].(map[string]any); !ok {
		t.Fatalf("upstream response_format.json_schema.schema = %#v, want schema object", js["schema"])
	}

	objResp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","text":{"format":{"type":"json_object"}}}`)
	assertStatus(t, objResp, http.StatusOK)
	_ = readBody(t, objResp)
	up2 := waitUpstreamBody(t, e, 2)
	rf2, ok := up2["response_format"].(map[string]any)
	if !ok || rf2["type"] != "json_object" {
		t.Fatalf("upstream response_format = %#v, want unchanged json_object", up2["response_format"])
	}
	if _, exists := rf2["json_schema"]; exists {
		t.Fatalf("json_object must not be wrapped into json_schema: %#v", rf2)
	}
}

// ---------------------------------------------------------------------------
// 2. 鉴权
// ---------------------------------------------------------------------------

func TestResponsesIngress_MissingAPIKey(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	t.Run("no Authorization header", func(t *testing.T) {
		resp := e.postResponses(t, "", `{"model":"mock-a","input":"hi"}`)
		errObj := assertResponsesError(t, resp, http.StatusUnauthorized, "missing API key")
		if errObj["type"] != "authentication_error" {
			t.Fatalf("error.type = %v, want authentication_error", errObj["type"])
		}
	})

	t.Run("unknown token", func(t *testing.T) {
		resp := e.postResponses(t, "sk-does-not-exist", `{"model":"mock-a","input":"hi"}`)
		assertResponsesError(t, resp, http.StatusUnauthorized, "invalid API key")
	})

	t.Run("valid token reaches upstream", func(t *testing.T) {
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
	})

	if e.rec.Calls() != 1 {
		t.Fatalf("upstream calls = %d, want 1 (unauthenticated requests must not be forwarded)", e.rec.Calls())
	}
}

// ---------------------------------------------------------------------------
// 3. 配额
// ---------------------------------------------------------------------------

func TestResponsesIngress_QuotaExceeded(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("quota-m", e.upstream.URL))
	key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	// 预置一条该密钥的用量，使密钥级 day=1 限额立即超限。
	if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
		"token_quota_rules": `[{"mode":"day","limit":1}]`,
	}); err != nil {
		t.Fatalf("update key rules: %v", err)
	}
	if err := e.store.InsertUsageLog(ctx(), &model.LLMUsageLog{
		APIKeyID:    key.ID,
		UserID:      e.user.ID,
		TotalTokens: 5,
		CreatedAt:   time.Now().UTC(),
	}); err != nil {
		t.Fatalf("insert usage: %v", err)
	}

	resp := e.postResponses(t, token, `{"model":"quota-m","input":"hi"}`)
	errObj := assertResponsesError(t, resp, http.StatusTooManyRequests, "Key token quota exceeded")
	if errObj["type"] != "rate_limit_error" {
		t.Fatalf("error.type = %v, want rate_limit_error", errObj["type"])
	}
	if errObj["unit"] != "token" {
		t.Fatalf("error.unit = %v, want token", errObj["unit"])
	}
	secs, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || secs <= 0 {
		t.Fatalf("Retry-After = %q, want a positive integer number of seconds", resp.Header.Get("Retry-After"))
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("quota-exceeded request must not reach upstream, got %d calls", e.rec.Calls())
	}
}

// TestResponsesErrors_LocalEnvelopes 断言 Responses 路由各类本地错误统一为官方 Error schema
// （message/type 为 string，param/code 为 string|null，不再出现数字 code）；同时确认
// /v1/chat/completions 的旧信封不变（回归）。
func TestResponsesErrors_LocalEnvelopes(t *testing.T) {
	newFixture := func(t *testing.T) (*env, string) {
		t.Helper()
		e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		return e, token
	}

	t.Run("400 invalid JSON", func(t *testing.T) {
		e, token := newFixture(t)
		resp := e.postResponses(t, token, `{"model":`)
		assertResponsesError(t, resp, http.StatusBadRequest, "invalid json body")
	})

	t.Run("400 unknown model", func(t *testing.T) {
		e, token := newFixture(t)
		resp := e.postResponses(t, token, `{"model":"no-such-model","input":"hi"}`)
		errObj := assertResponsesError(t, resp, http.StatusBadRequest, "unknown model")
		if errObj["type"] != "invalid_request_error" {
			t.Fatalf("error.type = %v, want invalid_request_error", errObj["type"])
		}
	})

	t.Run("413 request body too large", func(t *testing.T) {
		e, token := newFixture(t)
		e.handler.SetMaxRequestBodyBytes(8)
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
		errObj := assertResponsesError(t, resp, http.StatusRequestEntityTooLarge, "request body too large")
		if errObj["type"] != "invalid_request_error" {
			t.Fatalf("error.type = %v, want invalid_request_error", errObj["type"])
		}
	})

	t.Run("404 lifecycle not found", func(t *testing.T) {
		e, token := newFixture(t)
		missing := "resp_" + strings.Repeat("0", 32)
		resp := e.getResponse(t, token, missing)
		assertResponsesError(t, resp, http.StatusNotFound, "previous response not found")
	})

	t.Run("chat completions keeps legacy envelope", func(t *testing.T) {
		e, token := newFixture(t)
		resp := e.postChat(t, token, reqWithModel("no-such-model"), nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body=%s)", resp.StatusCode, readBody(t, resp))
		}
		var eb struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    int    `json:"code"`
				Param   any    `json:"param"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(readBody(t, resp)), &eb); err != nil {
			t.Fatalf("decode chat error body: %v", err)
		}
		if eb.Error.Type != "error" || eb.Error.Code != http.StatusBadRequest || eb.Error.Param != nil {
			t.Fatalf("chat error envelope changed: %+v", eb.Error)
		}
	})
}

// ---------------------------------------------------------------------------
// 3b. 密钥上限（★ 顺序契约 §5.4.1：Responses 形态 body 先压制，再转 chat）
// ---------------------------------------------------------------------------

// TestResponsesIngress_KeyMaxTokensCap：转换路径（Responses 请求 → chat 上游）上，
// 密钥上限必须最终体现为发往 chat 上游的 max_tokens。
//
// 判别力说明（重要，勿高估本用例）：本用例只能钉住「转换路径最终发出了上限值」，
// **不能**证明 §5.4.1 第 4 步（转换前对 Responses 形态 body 压制）执行过。
// 因为转换路径的第 6 步 prepareForward 还会对 chat 形态的 max_tokens 再压一次，
// 即使第 4 步被整段删掉，本用例依然通过（实测变异）。
// 真正钉住第 4 步的是 TestResponsesIngress_PassthroughCapsMaxOutputTokens
// （直通路径不经 chat 转换，第 6 步不参与）。
func TestResponsesIngress_KeyMaxTokensCap(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	const keyLimit = 16
	// 显式不限的组：排除全局默认配额规则对本用例的干扰（否则请求会在上游前被拦下或改值）。
	unlimited := &model.Group{Name: "responses-unlimited", TokenQuotaRules: `[]`}
	if err := e.store.CreateGroup(ctx(), unlimited); err != nil {
		t.Fatalf("create group: %v", err)
	}
	_, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, unlimited.ID, keyLimit, primary(m.ID, 0))

	t.Run("explicit max_output_tokens above the key limit is capped", func(t *testing.T) {
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","max_output_tokens":9000}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
		upstreamBody := waitUpstreamBody(t, e, 1)

		cap, _ := bodyNumber(t, upstreamBody, "max_tokens")
		if cap != keyLimit {
			t.Fatalf("upstream max_tokens = %v, want key limit %d (max_output_tokens must be capped before conversion)",
				cap, keyLimit)
		}
	})

	t.Run("non-positive max_output_tokens is capped", func(t *testing.T) {
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","max_output_tokens":-1}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
		upstreamBody := waitUpstreamBody(t, e, 2)

		cap, _ := bodyNumber(t, upstreamBody, "max_tokens")
		if cap != keyLimit {
			t.Fatalf("upstream max_tokens = %v, want key limit %d (-1 means unlimited upstream)", cap, keyLimit)
		}
	})

	t.Run("missing max_output_tokens gets the key limit", func(t *testing.T) {
		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
		upstreamBody := waitUpstreamBody(t, e, 3)

		cap, ok := bodyNumber(t, upstreamBody, "max_tokens")
		if !ok || cap != keyLimit {
			t.Fatalf("upstream max_tokens = %v (present=%v), want key limit %d", cap, ok, keyLimit)
		}
	})
}

// upstreamErrorBody 是 mock chat 上游返回的 4xx 错误体（含上游自己的错误详情）。
const upstreamErrorBody = `{"error":{"message":"max_tokens: 999999 exceeds the model limit",` +
	`"type":"invalid_request_error","param":"max_tokens","code":"context_length_exceeded"}}`

// TestResponsesIngress_UpstreamErrorBodyPassedThrough：转换路径上，上游非 200 时
// 状态码与响应体都要原样回给客户端——与流式路径、直通路径一致。
//
// 丢弃上游错误体会让调用方看不到真正原因（如 context_length_exceeded），
// 也造成「同一请求流式与非流式行为不一致」。
func TestResponsesIngress_UpstreamErrorBodyPassedThrough(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusBadRequest, upstreamErrorBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", resp.StatusCode, readBody(t, resp))
	}
	if got := readBody(t, resp); got != upstreamErrorBody {
		t.Fatalf("upstream error body must be passed through verbatim:\n got %q\nwant %q",
			got, upstreamErrorBody)
	}
}

// TestResponsesIngress_UpstreamErrorWithoutBody：上游返回 4xx 但**没有响应体**时，
// 网关必须回一个 OpenAI 风格的错误体（{"error":{...}}），而不是一段纯文本。
//
// 原因：这条响应恒定带 Content-Type: application/json；若回纯文本，客户端按 JSON 解析会失败，
// 拿到的错误信息随之丢失。回错误体也保持了「错误响应恒为 {"error":{...}}」的入口契约。
func TestResponsesIngress_UpstreamErrorWithoutBody(t *testing.T) {
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable) // 无 body
	})
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, readBody(t, resp))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}

	body := readBody(t, resp)
	var eb struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &eb); err != nil {
		t.Fatalf("body must be JSON when Content-Type is application/json, decode failed: %v (body=%q)", err, body)
	}
	if eb.Error.Message == "" {
		t.Fatalf("error.message must not be empty, body=%q", body)
	}
	if eb.Error.Type != "upstream_error" {
		t.Fatalf("error.type = %q, want %q", eb.Error.Type, "upstream_error")
	}
}

// TestResponsesIngress_ChatUpstreamCapOnlyOnce：转换路径上，客户端给的大值既不能透出，
// 也不能被二次改写；发往 chat 上游的 max_tokens 恰为密钥上限。
//
// 判别力边界（重要）：本用例**不能**单独证明转换路径那道兜底压制存在。
// 正常流下第 4 步已把 max_output_tokens 收敛为上限、转换器再映射成 max_tokens，
// 因此单删兜底压制（变异 D）时本用例仍然通过——那是两层压制互为掩护，不是缺口：
//
//	· 删第 4 步（变异 A）→ 由 TestResponsesIngress_PassthroughCapsMaxOutputTokens 捕获；
//	· 第 4 步与兜底压制同时删除（A+D）→ 本用例与 KeyMaxTokensCap 同时变红；
//	· 兜底压制单独存在时的真实价值是兜住「转换器漏映射 max_output_tokens」：
//	  实测仅在转换器漏映射时上游仍得到上限；转换器漏映射且兜底被删时上游 max_tokens
//	  直接缺失，本用例变红——那时兜底压制才是唯一在起作用的一道。
func TestResponsesIngress_ChatUpstreamCapOnlyOnce(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	const keyLimit = 16
	unlimited := &model.Group{Name: "responses-chat-cap", TokenQuotaRules: `[]`}
	if err := e.store.CreateGroup(ctx(), unlimited); err != nil {
		t.Fatalf("create group: %v", err)
	}
	_, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, unlimited.ID, keyLimit, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","max_output_tokens":9000}`)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	up := waitUpstreamBody(t, e, 1)
	if _, ok := up["max_output_tokens"]; ok {
		t.Fatalf("chat upstream must not receive max_output_tokens: %v", up)
	}
	capped, ok := bodyNumber(t, up, "max_tokens")
	if !ok {
		t.Fatalf("chat upstream body missing max_tokens: %v", up)
	}
	if capped != keyLimit {
		t.Fatalf("chat upstream max_tokens = %v, want key limit %d (client's 9000 must never be forwarded)",
			capped, keyLimit)
	}
}

// ---------------------------------------------------------------------------
// 4. 格 7：openai-responses 上游直通（非流式）
// ---------------------------------------------------------------------------

func TestResponsesIngress_PassthroughToResponsesUpstream(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","store":true}`)
	assertStatus(t, resp, http.StatusOK)
	body := readBody(t, resp)

	// 上游必须收到 Responses 形状的请求（input，不含 messages），且 store 被强制改写为 false。
	up := e.rec.Body()
	if _, ok := up["input"]; !ok {
		t.Fatalf("responses upstream body missing input: %v", up)
	}
	if _, ok := up["messages"]; ok {
		t.Fatalf("responses upstream must NOT receive chat messages (no conversion allowed): %v", up)
	}
	if store, ok := up["store"]; !ok || store != false {
		t.Fatalf("upstream body.store = %v (present=%v), want forced false", store, ok)
	}

	// 响应原样透出，仅 id 改写为网关 ID。
	out := decodeResponsesBody(t, body)
	id, _ := out["id"].(string)
	if !strings.HasPrefix(id, "resp_") || id == "resp_upstream_1" {
		t.Fatalf("response.id = %q, want a gateway-generated resp_ id", id)
	}
	if text := responsesText(t, out); text != "native answer" {
		t.Fatalf("passthrough output text = %q, want %q", text, "native answer")
	}

	row := responsesLatestUsage(t, e)
	if row.PromptTokens != 4 || row.CompletionTokens != 6 || row.TotalTokens != 10 {
		t.Fatalf("usage tokens = %+v, want prompt=4 completion=6 total=10", row)
	}
}

// TestResponsesIngress_PassthroughCapsMaxOutputTokens：直通路径上 max_output_tokens 同样受密钥上限保护。
//
// 这条用例与 TestResponsesIngress_KeyMaxTokensCap 互补：转换路径上 prepareForward 会对 chat 形态的
// max_tokens 再压一次，掩盖第 4 步是否执行；直通路径不经过 chat 转换，字段自始至终是 max_output_tokens，
// 因此只有「§5.4.1 第 4 步对 Responses 形态 body 压制」能把它收敛到上限。
func TestResponsesIngress_PassthroughCapsMaxOutputTokens(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	unlimited := &model.Group{Name: "responses-passthrough-unlimited", TokenQuotaRules: `[]`}
	if err := e.store.CreateGroup(ctx(), unlimited); err != nil {
		t.Fatalf("create group: %v", err)
	}
	const keyLimit = 16
	_, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, unlimited.ID, keyLimit, primary(m.ID, 0))

	t.Run("explicit max_output_tokens above the key limit is capped", func(t *testing.T) {
		resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","max_output_tokens":9000}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)

		cap, ok := bodyNumber(t, waitUpstreamBody(t, e, 1), "max_output_tokens")
		if !ok || cap != keyLimit {
			t.Fatalf("upstream max_output_tokens = %v (present=%v), want key limit %d", cap, ok, keyLimit)
		}
	})

	t.Run("missing max_output_tokens gets the key limit", func(t *testing.T) {
		resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi"}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)

		cap, ok := bodyNumber(t, waitUpstreamBody(t, e, 2), "max_output_tokens")
		if !ok || cap != keyLimit {
			t.Fatalf("upstream max_output_tokens = %v (present=%v), want key limit %d", cap, ok, keyLimit)
		}
	})
}

// ---------------------------------------------------------------------------
// 5. 有状态字段本轮一律 400（Task 8/9 放开）
// ---------------------------------------------------------------------------

// TestResponsesIngress_BackgroundAbsentIsSynchronous：background 缺省 / false / null 与不传等价，
// 走同步路径并直接返回 completed。
//
// 本用例原名 TestResponsesIngress_BackgroundRejected（Task 9 之前 background 一律 400）。
// 那两条 400 断言描述的是「尚未实现」的临时状态，本任务有意推翻（Ruling 14 的同一条理由），
// 因此改写而不是保留；background:true 的完整验收见 responses_background_test.go。
func TestResponsesIngress_BackgroundAbsentIsSynchronous(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	for name, body := range map[string]string{
		"false": `{"model":"mock-a","input":"hi","background":false}`,
		"null":  `{"model":"mock-a","input":"hi","background":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			resp := e.postResponses(t, token, body)
			assertStatus(t, resp, http.StatusOK)
			out := decodeResponsesBody(t, readBody(t, resp))
			if got, _ := out["status"].(string); got != "completed" {
				t.Fatalf("status = %q, want completed (synchronous path)", got)
			}
		})
	}
	if e.rec.Calls() != 2 {
		t.Fatalf("upstream calls = %d, want 2 (both requests run synchronously)", e.rec.Calls())
	}
}

// ---------------------------------------------------------------------------
// 6. 流式（chat 上游 → 合成的 Responses 事件序列）
// ---------------------------------------------------------------------------

// chatSSEStream 是 mock chat 上游的流式响应：两个内容分片 + 收尾分片 + [DONE]。
const chatSSEStream = "data: {\"id\":\"chatcmpl-s\",\"object\":\"chat.completion.chunk\",\"choices\":[" +
	"{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hel\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"id\":\"chatcmpl-s\",\"object\":\"chat.completion.chunk\",\"choices\":[" +
	"{\"index\":0,\"delta\":{\"content\":\"lo\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"id\":\"chatcmpl-s\",\"object\":\"chat.completion.chunk\",\"choices\":[" +
	"{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
	"data: {\"id\":\"chatcmpl-s\",\"object\":\"chat.completion.chunk\",\"choices\":[]," +
	"\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2,\"total_tokens\":9}}\n\n" +
	"data: [DONE]\n\n"

// respondChatSSE 返回一个流式 chat 上游处理器。
func respondChatSSE() func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(chatSSEStream))
		w.(http.Flusher).Flush()
	}
}

func TestResponsesIngress_Streaming(t *testing.T) {
	e := newEnv(t, respondChatSSE())
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	stream := readBody(t, resp)

	if strings.Contains(stream, "[DONE]") {
		t.Fatalf("responses stream must never contain [DONE], got:\n%s", stream)
	}

	types := sseEventTypes(t, stream)
	if len(types) < 2 {
		t.Fatalf("event types = %v, want at least created + completed (stream=%s)", types, stream)
	}
	if types[0] != "response.created" {
		t.Fatalf("first event = %q, want response.created (types=%v)", types[0], types)
	}
	if last := types[len(types)-1]; last != "response.completed" {
		t.Fatalf("last event = %q, want response.completed (types=%v)", last, types)
	}

	// created 与 completed 的 id 必须一致，且为网关生成的 resp_ ID。
	createdID := sseResponseID(t, stream, "response.created")
	completedID := sseResponseID(t, stream, "response.completed")
	if !strings.HasPrefix(createdID, "resp_") {
		t.Fatalf("created response.id = %q, want resp_ prefix", createdID)
	}
	if createdID != completedID {
		t.Fatalf("created id %q != completed id %q", createdID, completedID)
	}
	if !strings.Contains(stream, `"delta":"Hel"`) || !strings.Contains(stream, `"delta":"lo"`) {
		t.Fatalf("stream should carry both text deltas, got:\n%s", stream)
	}

	row := responsesLatestUsage(t, e)
	if row.PromptTokens != 7 || row.CompletionTokens != 2 || row.TotalTokens != 9 {
		t.Fatalf("usage tokens = %+v, want prompt=7 completion=2 total=9", row)
	}
}

// sseResponseID 取出指定事件类型所在的 response 对象 id（兼容扁平与 response 嵌套两种形状）。
func sseResponseID(t *testing.T, stream, eventType string) string {
	t.Helper()
	for _, line := range strings.Split(stream, "\n") {
		rest, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(rest)), &ev) != nil {
			continue
		}
		if ev["type"] != eventType {
			continue
		}
		if nested, ok := ev["response"].(map[string]any); ok {
			id, _ := nested["id"].(string)
			return id
		}
		id, _ := ev["id"].(string)
		return id
	}
	t.Fatalf("event %q not found in stream:\n%s", eventType, stream)
	return ""
}

// TestResponsesIngress_StreamingWithoutDeltas_stillCompletes：上游 2xx 但零增量（只发 [DONE]）时，
// 仍按 SSE 收尾为完整事件序列，绝不回退 502。
//
// 钉住 T5 契约：502 的依据是「上游状态码异常」，不是 Wrote() 为假——Finish() 在零增量时
// 依然会写出 created/in_progress/completed，若据此回退就会得到「既有 SSE 事件体、又带 502」的矛盾响应。
func TestResponsesIngress_StreamingWithoutDeltas_stillCompletes(t *testing.T) {
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		w.(http.Flusher).Flush()
	})
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readBody(t, resp)

	// 不能直接匹配 "502"：随机 response id 与 created_at 都可能恰好包含这三个数字。
	if strings.Contains(stream, "failed to connect") {
		t.Fatalf("upstream 2xx must not fall back to 502, got:\n%s", stream)
	}
	types := sseEventTypes(t, stream)
	if len(types) == 0 || types[0] != "response.created" {
		t.Fatalf("first event = %v, want response.created (stream=%s)", types, stream)
	}
	if last := types[len(types)-1]; last != "response.completed" {
		t.Fatalf("last event = %q, want response.completed (types=%v)", last, types)
	}
	if strings.Contains(stream, "[DONE]") {
		t.Fatalf("responses stream must never contain [DONE], got:\n%s", stream)
	}
}

// TestResponsesIngress_StreamingFailureNormalizesError：chat 转换路线的 response.failed
// 错误对象必须归一化为协议 Error 形状（message/type 字符串，param/code 存在且为 string|null），
// 覆盖上游原始 error 分片与网关合成兜底两种来源。
func TestResponsesIngress_StreamingFailureNormalizesError(t *testing.T) {
	t.Run("upstream error chunk", func(t *testing.T) {
		e := newEnv(t, respondSSE([]string{
			"data: {\"error\":{\"message\":\"upstream exploded\",\"code\":503}}\n\n",
			"data: [DONE]\n\n",
		}))
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","stream":true}`)
		assertStatus(t, resp, http.StatusOK)
		errObj := assertResponseFailedErrorShape(t, sseEventPayloads(t, readStreamBody(t, resp)))
		if errObj["message"] != "upstream exploded" || errObj["type"] != "upstream_error" {
			t.Fatalf("error = %v, want message=upstream exploded type=upstream_error", errObj)
		}
		if errObj["code"] != "503" || errObj["param"] != nil {
			t.Fatalf("error code/param = %v/%v, want \"503\"/null", errObj["code"], errObj["param"])
		}
	})

	t.Run("synthetic abort", func(t *testing.T) {
		e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`data: {"id":"chatcmpl-x","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}` + "\n\n"))
			w.(http.Flusher).Flush()
			// 超长行触发读错误，走网关合成失败响应的兜底分支。
			_, _ = w.Write([]byte("data: " + strings.Repeat("x", 2*1024*1024) + "\n\n"))
			w.(http.Flusher).Flush()
		})
		m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
		_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

		resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi","stream":true}`)
		assertStatus(t, resp, http.StatusOK)
		errObj := assertResponseFailedErrorShape(t, sseEventPayloads(t, readStreamBody(t, resp)))
		if errObj["type"] != "upstream_error" || errObj["code"] != nil || errObj["param"] != nil {
			t.Fatalf("synthetic failure error = %v, want upstream_error with null code/param", errObj)
		}
	})
}

// ---------------------------------------------------------------------------
// 7. 格 7 流式：openai-responses 上游直通 SSE + 终态 id 改写 + 用量记账
// ---------------------------------------------------------------------------

// responsesSSEStream 是 mock Responses 上游的 SSE：原样透传，终态事件带 usage。
const responsesSSEStream = "event: response.created\n" +
	"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_up_1\",\"object\":\"response\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
	"event: response.output_text.delta\n" +
	"data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"output_index\":0,\"delta\":\"nat\"}\n\n" +
	"event: response.completed\n" +
	"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_up_1\",\"object\":\"response\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":13,\"total_tokens\":24}}}\n\n"

// TestResponsesIngress_StreamingPassthroughKeepsUpstreamDone：上游**自己发了** [DONE] 时，
// 直通路径原样转发，不主动删除。
//
// 取舍理由：§5.4.2 第 4 条只管「上游没发 [DONE] 时不补发」；上游既然发了，那就是上游的数据，
// 网关的职责是透传而非裁剪——静默删掉上游数据属于「转换丢字段却不报错」的反目标。
// 注意这与转换路径不同：转换路径（chat 上游）的 [DONE] 由 chat→responses 翻译器吞掉，
// 因为 Responses 客户端不认这个终止符；直通路径没有翻译器，故不做此处理。
func TestResponsesIngress_StreamingPassthroughKeepsUpstreamDone(t *testing.T) {
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(responsesSSEStream + "data: [DONE]\n\n"))
		w.(http.Flusher).Flush()
	})
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readBody(t, resp)

	if !strings.Contains(stream, "data: [DONE]") {
		t.Fatalf("upstream-sent [DONE] must be forwarded verbatim, got:\n%s", stream)
	}
	// 透传不应影响终态事件的改写与用量抓取。
	if id := sseResponseID(t, stream, "response.completed"); !strings.HasPrefix(id, "resp_") || id == "resp_up_1" {
		t.Fatalf("completed response.id = %q, want a gateway-generated resp_ id", id)
	}
	row := responsesLatestUsage(t, e)
	if row.PromptTokens != 11 || row.CompletionTokens != 13 || row.TotalTokens != 24 {
		t.Fatalf("usage tokens = %+v, want prompt=11 completion=13 total=24", row)
	}
}

func TestResponsesIngress_StreamingPassthrough(t *testing.T) {
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(responsesSSEStream))
		w.(http.Flusher).Flush()
	})
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readBody(t, resp)

	// event:/data: 行原样透传。
	if !strings.Contains(stream, "event: response.output_text.delta") {
		t.Fatalf("passthrough must keep upstream event: lines, got:\n%s", stream)
	}
	if !strings.Contains(stream, `"delta":"nat"`) {
		t.Fatalf("passthrough must keep upstream data payloads, got:\n%s", stream)
	}
	// 上游本次没有发 [DONE]：网关不得「凭空补发」。
	// （上游真发了 [DONE] 时会原样转发，见 TestResponsesIngress_StreamingPassthroughKeepsUpstreamDone。）
	if strings.Contains(stream, "[DONE]") {
		t.Fatalf("gateway must not append [DONE] when upstream sent none, got:\n%s", stream)
	}

	// 上游模型名已替换、store 强制 false。
	up := e.rec.Body()
	if up["model"] != "mock-responses" {
		t.Fatalf("upstream body.model = %v, want %q", up["model"], "mock-responses")
	}
	if store, ok := up["store"]; !ok || store != false {
		t.Fatalf("upstream body.store = %v (present=%v), want forced false", store, ok)
	}
	if _, ok := up["input"]; !ok {
		t.Fatalf("responses upstream body missing input: %v", up)
	}

	// 终态事件的 id 改写为网关 resp_ ID。
	id := sseResponseID(t, stream, "response.completed")
	if !strings.HasPrefix(id, "resp_") || id == "resp_up_1" {
		t.Fatalf("completed response.id = %q, want a gateway-generated resp_ id", id)
	}

	row := responsesLatestUsage(t, e)
	if row.PromptTokens != 11 || row.CompletionTokens != 13 || row.TotalTokens != 24 {
		t.Fatalf("usage tokens = %+v, want prompt=11 completion=13 total=24", row)
	}
}

// ---------------------------------------------------------------------------
// 7. 回显口径：response_states.request_model 与响应体 model 一律是下游名
// ---------------------------------------------------------------------------

// TestResponsesState_RequestModelIsDownstreamName：客户端用**归一化后的另一种拼写**
// （小写 + 不同分隔符）请求下游名时，落库的 request_model 与回包的 model 都必须是
// ai_model.name 的原样值，而不是客户端的原始拼写。
//
// 为什么必须钉住：responses_lifecycle 的 GET 直接回显 request_model 作为 out["model"]，
// 若它写的是客户端拼写，同一份响应在 POST 与后续 GET 上会给出两个不同的 model 值，
// 「请求什么就回什么」这条回显不变量在大小写/分隔符差异下就断了。
func TestResponsesState_RequestModelIsDownstreamName(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	svc := mustCreateServiceModel(t, e.store, "Public-Responses")
	mustAddTarget(t, e.store, svc.ID, m.ID, 0)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)

	// 客户端用「小写 + '-'」的归一化拼写请求；下游名的原样值是 Public-Responses。
	resp := e.postResponses(t, token, `{"model":"public-responses","input":"hi"}`)
	assertStatus(t, resp, http.StatusOK)
	out := decodeResponsesBody(t, readBody(t, resp))
	if got, _ := out["model"].(string); got != "Public-Responses" {
		t.Fatalf("body model = %q, want the downstream name Public-Responses", got)
	}

	respID, _ := out["id"].(string)
	row, ok := storedResponse(t, e, respID)
	if !ok {
		t.Fatalf("response_states row %q missing after a stored request", respID)
	}
	if row.RequestModel != "Public-Responses" {
		t.Fatalf("stored request_model = %q, want the downstream name Public-Responses", row.RequestModel)
	}

	// GET 回显同一口径（lifecycle 用 request_model 填 out["model"]）。
	getResp := e.getResponse(t, token, respID)
	assertStatus(t, getResp, http.StatusOK)
	if got, _ := decodeResponsesBody(t, readBody(t, getResp))["model"].(string); got != "Public-Responses" {
		t.Fatalf("GET model = %q, want the downstream name Public-Responses", got)
	}
}

// TestResponsesPassthrough_RetryBudgetNotDoubled 回归「/v1/responses 直通路线与
// provider 重试预算叠加成嵌套重试」：持续 503 时上游调用次数必须恰好为 max_retries+1。
func TestResponsesPassthrough_RetryBudgetNotDoubled(t *testing.T) {
	for _, maxRetries := range []int{1, 2} {
		t.Run("max_retries_"+strconv.Itoa(maxRetries), func(t *testing.T) {
			var calls atomic.Int32
			e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":{"message":"down"}}`)
			})
			rm := newResponsesProviderModel("gpt-x", e.upstream.URL)
			rm.CompatOptions = `{"max_retries":` + strconv.Itoa(maxRetries) + `}`
			m := mustCreateProviderModel(t, e.store, rm)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token, `{"model":"gpt-x","input":"hi"}`)
			assertStatus(t, resp, http.StatusServiceUnavailable)
			_ = readBody(t, resp)
			if got, want := calls.Load(), int32(maxRetries+1); got != want {
				t.Fatalf("upstream calls = %d, want %d (retry budget must be consumed once)", got, want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 8. 直通路径归一化：同步 JSON 与 SSE 事件
// ---------------------------------------------------------------------------

// passthroughNormalizeSSEStream 是 mock Responses 上游的 SSE：事件字段故意不全
// （缺 sequence_number / logprobs），且 id/model/store 均为上游值。
const passthroughNormalizeSSEStream = `event: response.created
data: {"type":"response.created","sequence_number":90,"response":{"id":"resp_up_1","object":"response","status":"in_progress","model":"upstream-model","store":false,"output":[]}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","sequence_number":91,"item_id":"msg_up","output_index":0,"content_index":0,"delta":"nat"}

event: response.output_text.done
data: {"type":"response.output_text.done","sequence_number":92,"item_id":"msg_up","output_index":0,"content_index":0,"text":"nat"}

event: response.completed
data: {"type":"response.completed","sequence_number":93,"response":{"id":"resp_up_1","object":"response","status":"completed","model":"upstream-model","store":false,"output":[{"id":"msg_up","type":"message","content":[{"type":"output_text","text":"nat"}]}],"usage":{"input_tokens":11,"output_tokens":13,"total_tokens":24}}}

`

// waitPassthroughRow 轮询表侧行，直到直通请求的终态落库完成。
func waitPassthroughRow(t *testing.T, e *env, id string) model.ResponseState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if row, ok := storedResponse(t, e, id); ok {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("response_states row %q was not persisted", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestResponsesPassthroughStream_NormalizesEvents 校验直通 SSE 的每个 response.* 事件都被
// 归一化：id/model/store 取网关口径、sequence_number 从 0 连续编号、delta/done 补 logprobs，
// 且落库终态使用归一化后的 response。
func TestResponsesPassthroughStream_NormalizesEvents(t *testing.T) {
	e := newEnv(t, respondSSE([]string{passthroughNormalizeSSEStream}))
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","stream":true,"store":true,`+
		`"instructions":"echo me","temperature":0.3,"top_p":0.8,"parallel_tool_calls":false,"metadata":{"trace":"m1"}}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readStreamBody(t, resp)

	events := sseEventPayloads(t, stream)
	wantTypes := []string{"response.created", "response.output_text.delta", "response.output_text.done", "response.completed"}
	if len(events) != len(wantTypes) {
		t.Fatalf("event count = %d, want %d; stream:\n%s", len(events), len(wantTypes), stream)
	}
	for i, ev := range events {
		if got, _ := ev["type"].(string); got != wantTypes[i] {
			t.Fatalf("event %d type = %q, want %q", i, got, wantTypes[i])
		}
		if got, _ := ev["sequence_number"].(float64); got != float64(i) {
			t.Fatalf("event %d sequence_number = %v, want %d", i, ev["sequence_number"], i)
		}
	}

	created, _ := events[0]["response"].(map[string]any)
	terminal, _ := events[3]["response"].(map[string]any)
	if created == nil || terminal == nil {
		t.Fatalf("missing response snapshot in stream:\n%s", stream)
	}
	createdID, _ := created["id"].(string)
	if !strings.HasPrefix(createdID, "resp_") || createdID == "resp_up_1" {
		t.Fatalf("created response.id = %q, want a gateway-generated id", createdID)
	}
	if terminal["id"] != createdID {
		t.Fatalf("terminal response.id = %v, want %q (same as created)", terminal["id"], createdID)
	}
	for _, payload := range []map[string]any{created, terminal} {
		if payload["model"] != "mock-responses" {
			t.Fatalf("response.model = %v, want mock-responses", payload["model"])
		}
		if payload["store"] != true {
			t.Fatalf("response.store = %v, want true (gateway state)", payload["store"])
		}
		if payload["instructions"] != "echo me" || payload["temperature"] != 0.3 ||
			payload["top_p"] != 0.8 || payload["parallel_tool_calls"] != false {
			t.Fatalf("echo fields not preserved: %v", payload)
		}
		meta, _ := payload["metadata"].(map[string]any)
		if meta["trace"] != "m1" {
			t.Fatalf("metadata = %v", payload["metadata"])
		}
		for _, field := range []string{"access_programs", "error", "incomplete_details", "tools"} {
			if _, ok := payload[field]; !ok {
				t.Fatalf("response missing required field %q: %v", field, payload)
			}
		}
	}
	for _, idx := range []int{1, 2} {
		if _, ok := events[idx]["logprobs"].([]any); !ok {
			t.Fatalf("event %d logprobs = %v, want array", idx, events[idx]["logprobs"])
		}
	}

	row := waitPassthroughRow(t, e, createdID)
	stored := decodeResponsesBody(t, string(row.ResponseBody))
	if stored["id"] != createdID || stored["model"] != "mock-responses" || stored["store"] != true {
		t.Fatalf("stored terminal identity = %v/%v/%v, want %q/mock-responses/true",
			stored["id"], stored["model"], stored["store"], createdID)
	}
	if stored["instructions"] != "echo me" {
		t.Fatalf("stored terminal instructions = %v, want echo me", stored["instructions"])
	}
	if stored["status"] != "completed" {
		t.Fatalf("stored terminal status = %v, want completed", stored["status"])
	}

	up := waitUpstreamBody(t, e, 1)
	if store, ok := up["store"]; !ok || store != false {
		t.Fatalf("upstream body.store = %v (present=%v), want forced false", store, ok)
	}
}

// TestResponsesPassthroughStream_ForwardsUnrecognizedFrames 校验上游扩展事件帧、注释帧与
// 非 JSON 帧按原字节转发，且不占用网关的 sequence_number。
func TestResponsesPassthroughStream_ForwardsUnrecognizedFrames(t *testing.T) {
	const pingFrame = "event: custom.ping\ndata: {\"type\":\"custom.ping\",\"ping\":\"pong\"}\n\n"
	const commentFrame = ": keep-alive\n\n"
	const nonJSONFrame = "data: not-json-at-all\n\n"
	const deltaFrame = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":50,\"item_id\":\"msg_1\",\"delta\":\"hi\"}\n\n"
	const doneFrame = "event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":51,\"response\":{\"id\":\"resp_up\",\"output\":[]}}\n\n"
	stream := pingFrame + commentFrame + nonJSONFrame + deltaFrame + doneFrame

	e := newEnv(t, respondSSE([]string{stream}))
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	out := readStreamBody(t, resp)

	for _, frame := range []string{pingFrame, commentFrame, nonJSONFrame} {
		if !strings.Contains(out, frame) {
			t.Fatalf("unrecognized frame was not forwarded verbatim:\nwant %q\nin:\n%s", frame, out)
		}
	}
	events := sseEventPayloads(t, out)
	var official []map[string]any
	for _, ev := range events {
		if typ, _ := ev["type"].(string); strings.HasPrefix(typ, "response.") || typ == "error" {
			official = append(official, ev)
		}
	}
	if len(official) != 2 {
		t.Fatalf("official event count = %d, want 2; stream:\n%s", len(official), out)
	}
	if got, _ := official[0]["sequence_number"].(float64); got != 0 {
		t.Fatalf("first official event sequence_number = %v, want 0 (unknown frames must not count)", official[0]["sequence_number"])
	}
	if got, _ := official[1]["sequence_number"].(float64); got != 1 {
		t.Fatalf("second official event sequence_number = %v, want 1", official[1]["sequence_number"])
	}
}

// TestResponsesIngress_PassthroughNormalizesJSON 校验直通同步响应补齐 required 字段、
// 网关字段覆盖上游、请求回显字段取原始请求，并保留未知扩展字段。
func TestResponsesIngress_PassthroughNormalizesJSON(t *testing.T) {
	const body = `{"id":"resp_upstream_1","object":"response","status":"completed","model":"upstream-model",` +
		`"instructions":"upstream-instructions","output":[{"type":"message","role":"assistant",` +
		`"content":[{"type":"output_text","text":"native answer"}]}],` +
		`"usage":{"input_tokens":4,"output_tokens":6,"total_tokens":10},"x_vendor_meta":{"keep":true}}`
	e := newEnv(t, respondConstantJSON(http.StatusOK, body))
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("mock-responses", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"mock-responses","input":"hi","store":true,`+
		`"instructions":"gateway-instructions","temperature":0.2,"top_p":0.7,`+
		`"parallel_tool_calls":false,"metadata":{"trace":"sync"}}`)
	assertStatus(t, resp, http.StatusOK)
	out := decodeResponsesBody(t, readBody(t, resp))

	id, _ := out["id"].(string)
	if !strings.HasPrefix(id, "resp_") || id == "resp_upstream_1" {
		t.Fatalf("response.id = %q, want a gateway-generated id", id)
	}
	if out["model"] != "mock-responses" {
		t.Fatalf("response.model = %v, want mock-responses", out["model"])
	}
	if out["store"] != true {
		t.Fatalf("response.store = %v, want true (gateway state)", out["store"])
	}
	if out["instructions"] != "gateway-instructions" {
		t.Fatalf("response.instructions = %v, want gateway echo", out["instructions"])
	}
	meta, _ := out["metadata"].(map[string]any)
	if meta["trace"] != "sync" {
		t.Fatalf("metadata = %v", out["metadata"])
	}
	for _, field := range []string{"access_programs", "error", "incomplete_details", "tools", "tool_choice", "parallel_tool_calls", "temperature", "top_p", "created_at", "usage"} {
		if _, ok := out[field]; !ok {
			t.Fatalf("response missing required field %q: %v", field, out)
		}
	}
	vendor, _ := out["x_vendor_meta"].(map[string]any)
	if vendor["keep"] != true {
		t.Fatalf("unknown extension field was not preserved: %v", out["x_vendor_meta"])
	}
	// 输出 item 与文本 part 的 required 字段补齐（message item 补 id，part 补 annotations/logprobs）。
	output, _ := out["output"].([]any)
	if len(output) != 1 {
		t.Fatalf("output length = %d, want 1: %v", len(output), out["output"])
	}
	item, _ := output[0].(map[string]any)
	if itemID, _ := item["id"].(string); !strings.HasPrefix(itemID, id) {
		t.Fatalf("output item id = %v, want gateway-derived id", item["id"])
	}
	content, _ := item["content"].([]any)
	part, _ := content[0].(map[string]any)
	if _, ok := part["annotations"].([]any); !ok {
		t.Fatalf("text part annotations = %v, want array", part["annotations"])
	}
	if _, ok := part["logprobs"].([]any); !ok {
		t.Fatalf("text part logprobs = %v, want array", part["logprobs"])
	}
	usage, _ := out["usage"].(map[string]any)
	details, _ := usage["input_tokens_details"].(map[string]any)
	if _, ok := details["cached_tokens"]; !ok {
		t.Fatalf("usage missing cached_tokens: %v", usage)
	}
	if _, ok := details["cache_write_tokens"]; !ok {
		t.Fatalf("usage missing cache_write_tokens: %v", usage)
	}

	up := waitUpstreamBody(t, e, 1)
	if store, ok := up["store"]; !ok || store != false {
		t.Fatalf("upstream body.store = %v (present=%v), want forced false", store, ok)
	}
}

// strictResponsesUpstream 模拟 HaiHub 的严格校验：Responses 顶层出现 max_tokens /
// max_completion_tokens 就按线上原文回 400；否则返回成功的 Responses 响应。
//
// startUpstream 会先完整读取并记录请求体，再调用业务处理器，因此这里直接读取
// e.rec.Body()，不能二次读取已读空的 r.Body。
func strictResponsesUpstream(t *testing.T, envRef **env, stream bool) func(http.ResponseWriter, *http.Request) {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		e := *envRef
		if e == nil {
			t.Errorf("env not bound yet")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		body := e.rec.Body()
		if body == nil {
			t.Errorf("upstream request body was not recorded")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		for _, key := range []string{"max_tokens", "max_completion_tokens"} {
			if _, ok := body[key]; !ok {
				continue
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"Invalid JSON data: Failed to deserialize the JSON body `+
				`into the target type: `+key+`: unknown field \"`+key+`\"","type":"invalid_request_error",`+
				`"param":"`+key+`","code":"unknown_parameter"}}`)
			return
		}
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, responsesSSEStream)
			w.(http.Flusher).Flush()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, okResponsesBody)
	}
}

// TestResponsesIngress_ResponsesPassthroughNeverInjectsChatMaxTokens 是线上 HaiHub
// deepseek-flash 故障的回归：Codex 的合法 Responses 请求既没有 max_output_tokens
// 也没有 max_tokens，模型声明 max_output_tokens=65535 时，网关绝不能向 /v1/responses
// 顶层写入 chat 专用的 max_tokens，也不允许凭空补一个客户端没要过的 max_output_tokens。
func TestResponsesIngress_ResponsesPassthroughNeverInjectsChatMaxTokens(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		// wantOutput 为 nil 表示上游请求体里必须没有 max_output_tokens。
		wantOutput any
	}{
		{
			name:       "codex shape without any budget field stays absent",
			raw:        `{"model":"deepseek-flash","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`,
			wantOutput: nil,
		},
		{
			name:       "over-reported client budget is tightened to the model limit",
			raw:        `{"model":"deepseek-flash","input":"hi","max_output_tokens":1024000}`,
			wantOutput: float64(65535),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
			m := newResponsesProviderModel("deepseek-flash", e.upstream.URL)
			m.ContextWindow = 1000000
			m.MaxOutputTokens = 65535
			m = mustCreateProviderModel(t, e.store, m)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token, tc.raw)
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)

			up := waitUpstreamBody(t, e, 1)
			if _, ok := up["max_tokens"]; ok {
				t.Fatalf("Responses upstream must never receive chat max_tokens: %v", up)
			}
			if _, ok := up["max_completion_tokens"]; ok {
				t.Fatalf("Responses upstream must never receive chat max_completion_tokens: %v", up)
			}
			got, present := up["max_output_tokens"]
			if tc.wantOutput == nil {
				if present {
					t.Fatalf("upstream gained max_output_tokens the client never sent: %v", up)
				}
				return
			}
			if !present || got != tc.wantOutput {
				t.Fatalf("upstream max_output_tokens = %v (present=%v), want %v", got, present, tc.wantOutput)
			}
		})
	}
}

// TestResponsesIngress_StrictUpstreamAcceptsCodexShape 用严格上游端到端复现线上故障：
// 模型声明 max_output_tokens=65535、Codex 请求不带任何预算字段。修复前网关注入
// max_tokens=65535，上游回 400 unknown field；修复后必须 200，且上游看不到任何
// 客户端没有发送过的预算字段。
func TestResponsesIngress_StrictUpstreamAcceptsCodexShape(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "non_streaming"
		if stream {
			name = "streaming"
		}
		t.Run(name, func(t *testing.T) {
			var e *env
			e = newEnv(t, strictResponsesUpstream(t, &e, stream))
			m := newResponsesProviderModel("deepseek-flash", e.upstream.URL)
			m.ContextWindow = 1000000
			m.MaxOutputTokens = 65535
			m = mustCreateProviderModel(t, e.store, m)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token,
				`{"model":"deepseek-flash","stream":`+strconv.FormatBool(stream)+
					`,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
			assertStatus(t, resp, http.StatusOK)
			if body := readBody(t, resp); strings.Contains(body, "unknown field") {
				t.Fatalf("strict upstream rejected the request: %s", body)
			}

			up := waitUpstreamBody(t, e, 1)
			for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
				if _, ok := up[field]; ok {
					t.Fatalf("strict upstream gained unexpected field %q: %v", field, up)
				}
			}
		})
	}
}

func TestResponsesIngress_ResponsesPassthroughNormalizesAliases(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want float64
	}{
		{
			name: "client max_tokens converts to max_output_tokens",
			raw:  `{"model":"deepseek-flash","input":"hi","max_tokens":321}`,
			want: 321,
		},
		{
			name: "client max_completion_tokens converts to max_output_tokens",
			raw:  `{"model":"deepseek-flash","input":"hi","max_completion_tokens":654}`,
			want: 654,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
			m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("deepseek-flash", e.upstream.URL))
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token, tc.raw)
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)

			up := waitUpstreamBody(t, e, 1)
			if _, ok := up["max_tokens"]; ok {
				t.Fatalf("Responses upstream must not receive max_tokens: %v", up)
			}
			if _, ok := up["max_completion_tokens"]; ok {
				t.Fatalf("Responses upstream must not receive max_completion_tokens: %v", up)
			}
			if got, ok := bodyNumber(t, up, "max_output_tokens"); !ok || got != tc.want {
				t.Fatalf("upstream max_output_tokens = %v (present=%v), want %v", got, ok, tc.want)
			}
		})
	}
}

func TestResponsesIngress_PassthroughRespectsKeyMaxTokens(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
	m := mustCreateProviderModel(t, e.store, newResponsesProviderModel("deepseek-flash", e.upstream.URL))
	token, _ := setupKeyLimit(t, e, m, 77)

	resp := e.postResponses(t, token, `{"model":"deepseek-flash","input":"hi"}`)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	up := waitUpstreamBody(t, e, 1)
	if _, ok := up["max_tokens"]; ok {
		t.Fatalf("Responses upstream must not receive max_tokens: %v", up)
	}
	if got, ok := bodyNumber(t, up, "max_output_tokens"); !ok || got != 77 {
		t.Fatalf("upstream max_output_tokens = %v (present=%v), want key limit 77", got, ok)
	}
}

func setupKeyLimit(t *testing.T, e *env, m *model.AIModel, limit int) (string, *model.APIKey) {
	t.Helper()
	group := &model.Group{Name: "responses-key-limit", TokenQuotaRules: "[]"}
	if err := e.store.CreateGroup(ctx(), group); err != nil {
		t.Fatalf("create group: %v", err)
	}
	key, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, group.ID, limit, primary(m.ID, 0))
	return token, key
}

// TestResponsesIngress_StreamingPassthroughNeverInjectsChatMaxTokens 覆盖流式直通：
// Codex 风格的合法 Responses 请求同样不能收到顶层 max_tokens。
func TestResponsesIngress_StreamingPassthroughNeverInjectsChatMaxTokens(t *testing.T) {
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(responsesSSEStream))
		w.(http.Flusher).Flush()
	})
	m := newResponsesProviderModel("deepseek-flash", e.upstream.URL)
	m.ContextWindow = 1000000
	m.MaxOutputTokens = 65535
	m = mustCreateProviderModel(t, e.store, m)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"deepseek-flash","input":"hi","stream":true}`)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	up := waitUpstreamBody(t, e, 1)
	for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if _, ok := up[field]; ok {
			t.Fatalf("streaming Responses upstream gained unexpected field %q: %v", field, up)
		}
	}
}

// TestResponsesIngress_DropToolFieldsForStrictUpstream 复现 HaiHub DeepSeek 的严格工具校验：
// Codex 给托管 web_search 工具带上 search_content_types，严格上游回
// 400 unknown field。模型配置 drop_tool_fields 后，网关在直通前删除该字段，工具本身保留；
// 未配置时请求体原样转发（向后兼容）。
func TestResponsesIngress_DropToolFieldsForStrictUpstream(t *testing.T) {
	const raw = `{"model":"deepseek-flash","input":"hi","tools":[` +
		`{"type":"function","name":"shell","parameters":{"type":"object","properties":{}}},` +
		`{"type":"web_search","external_web_access":true,"search_content_types":["text","image"]},` +
		`{"type":"namespace","name":"ns","tools":[{"type":"web_search","search_content_types":["text"]}]}]}`
	strict := func(envRef **env) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			body := (*envRef).rec.Body()
			if strings.Contains(fmt.Sprint(body["tools"]), "search_content_types") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"tools[1]: unknown field `+"`search_content_types`"+`",`+
					`"type":"invalid_request_error","param":"tools[1].search_content_types","code":"unknown_parameter"}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, okResponsesBody)
		}
	}
	for _, tc := range []struct {
		name   string
		compat string
		want   int
	}{
		{"configured drops the field", `{"drop_tool_fields":{"web_search":["search_content_types"]}}`, http.StatusOK},
		{"unconfigured passes through unchanged", `{}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var e *env
			e = newEnv(t, strict(&e))
			m := newResponsesProviderModel("deepseek-flash", e.upstream.URL)
			m.CompatOptions = tc.compat
			m = mustCreateProviderModel(t, e.store, m)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token, raw)
			assertStatus(t, resp, tc.want)
			_ = readBody(t, resp)
			if tc.want != http.StatusOK {
				return
			}
			up := waitUpstreamBody(t, e, 1)
			tools, _ := up["tools"].([]any)
			if len(tools) != 3 {
				t.Fatalf("tools must be kept, got %v", up["tools"])
			}
			ws := tools[1].(map[string]any)
			if ws["type"] != "web_search" || ws["external_web_access"] != true {
				t.Fatalf("other web_search fields must be kept: %v", ws)
			}
		})
	}
}

// TestResponsesIngress_NullHistoryFieldsForStrictUpstream：Codex 回放的推理项带
// `content: null` / `encrypted_content: null`，严格上游拒收 null；网关必须在直通前删掉，
// 且不依赖模型是否配置了 compat_options。
func TestResponsesIngress_NullHistoryFieldsForStrictUpstream(t *testing.T) {
	const raw = `{"model":"deepseek-flash","input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},` +
		`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"s"}],"content":null,"encrypted_content":null},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]},` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"again"}]}]}`
	strict := func(envRef **env) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if hasNullItemField((*envRef).rec.Body()["input"]) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"input: data did not match any variant of untagged enum ResponseInput","type":"invalid_request_error","param":"input","code":"invalid_type"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, okResponsesBody)
		}
	}
	for _, compat := range []string{`{}`, `{"repair_history":true}`} {
		t.Run(compat, func(t *testing.T) {
			var e *env
			e = newEnv(t, strict(&e))
			m := newResponsesProviderModel("deepseek-flash", e.upstream.URL)
			m.CompatOptions = compat
			m = mustCreateProviderModel(t, e.store, m)
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postResponses(t, token, raw)
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)
		})
	}
}

func hasNullItemField(input any) bool {
	items, _ := input.([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		for _, v := range item {
			if v == nil {
				return true
			}
		}
	}
	return false
}
