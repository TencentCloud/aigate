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
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/proxy"
)

// 本文件：Responses 入口 × anthropic-messages 上游的 messages 路线黑盒用例
// （compat_options.responses_route=messages），以及数据面请求体上限。

// anthropicSSE 把 Anthropic 事件 JSON 拼成 SSE 文本。
func anthropicSSE(events ...string) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, "data: "+e+"\n\n")
	}
	return out
}

// claudeTextStream 是一条带思考与文本的最小成功流。
var claudeTextStream = anthropicSSE(
	`{"type":"message_start","message":{"usage":{"input_tokens":11,"output_tokens":0}}}`,
	`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}}`,
	`{"type":"content_block_stop","index":0}`,
	`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
	`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hi there"}}`,
	`{"type":"content_block_stop","index":1}`,
	`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
	`{"type":"message_stop"}`,
)

// newMessagesRouteModel 构造走 messages 路线的 Anthropic 模型。
func newMessagesRouteModel(modelID, upstreamURL string) *model.AIModel {
	m := newAnthropicProviderModel(modelID, upstreamURL)
	m.CompatOptions = `{"responses_route":"messages","default_max_output_tokens":64000,` +
		`"anthropic_thinking":{"type":"adaptive"},"default_reasoning_effort":"high",` +
		`"upstream_headers":{"anthropic-beta":"fine-grained-tool-streaming-2025-05-14"},"max_retries":2}`
	return m
}

// TestResponsesMessagesRoute_Stream 覆盖：上游收到 Messages 形状（system / thinking / effort /
// 默认 max_tokens / 固定 beta 头 / custom 工具投影），客户端收到 Responses SSE（思考封装 + 文本）。
func TestResponsesMessagesRoute_Stream(t *testing.T) {
	e := newEnv(t, respondSSE(claudeTextStream))
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","stream":true,"instructions":"sys",`+
		`"tools":[{"type":"custom","name":"apply_patch","description":"patch"}],`+
		`"input":[{"type":"message","role":"user","content":"hello"}]}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readStreamBody(t, resp)
	types := sseEventTypes(t, stream)
	if len(types) == 0 || types[0] != "response.created" || types[len(types)-1] != "response.completed" {
		t.Fatalf("event types = %v", types)
	}
	if !strings.Contains(stream, `"delta":"hi there"`) || !strings.Contains(stream, "aigate-anthropic-thinking-v1:") {
		t.Fatalf("stream missing text delta or thinking envelope: %s", stream)
	}

	up := waitUpstreamBody(t, e, 1)
	if e.rec.Path() != "/v1/messages" {
		t.Fatalf("upstream path = %q", e.rec.Path())
	}
	if up["system"] != "sys" || up["max_tokens"] != float64(64000) {
		t.Fatalf("system/max_tokens = %v/%v", up["system"], up["max_tokens"])
	}
	if th, _ := up["thinking"].(map[string]any); th["type"] != "adaptive" {
		t.Fatalf("thinking = %v", up["thinking"])
	}
	if cfg, _ := up["output_config"].(map[string]any); cfg["effort"] != "high" {
		t.Fatalf("output_config = %v", up["output_config"])
	}
	tools, _ := up["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "apply_patch" {
		t.Fatalf("tools = %v", tools)
	}
	if got := e.rec.Header("anthropic-beta"); got != "fine-grained-tool-streaming-2025-05-14" {
		t.Fatalf("anthropic-beta = %q", got)
	}

	row := responsesLatestUsage(t, e)
	if row.StatusCode != http.StatusOK || row.CompletionTokens != 4 {
		t.Fatalf("usage = %+v", row)
	}
}

// TestResponsesMessagesRoute_NonStream 覆盖非流式客户端：返回终态 JSON。
func TestResponsesMessagesRoute_NonStream(t *testing.T) {
	e := newEnv(t, respondSSE(claudeTextStream))
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","input":"hello"}`)
	assertStatus(t, resp, http.StatusOK)
	out := decodeResponsesBody(t, readBody(t, resp))
	if out["status"] != "completed" || out["model"] != "claude-x" {
		t.Fatalf("response = %v", out)
	}
	output, _ := out["output"].([]any)
	if len(output) != 2 || output[1].(map[string]any)["phase"] != "final_answer" {
		t.Fatalf("output = %v", output)
	}
}

// TestResponsesMessagesRoute_RetryBeforeFirstByte 覆盖首字节前 529 重试后成功，客户端无感知。
func TestResponsesMessagesRoute_RetryBeforeFirstByte(t *testing.T) {
	var calls atomic.Int32
	ok := respondSSE(claudeTextStream)
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(529)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)
			return
		}
		ok(w, r)
	})
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","stream":true,"input":"hello"}`)
	assertStatus(t, resp, http.StatusOK)
	types := sseEventTypes(t, readStreamBody(t, resp))
	if types[len(types)-1] != "response.completed" || calls.Load() != 2 {
		t.Fatalf("types=%v calls=%d", types, calls.Load())
	}
}

// TestResponsesMessagesRoute_SignatureRetry 覆盖签名失效 400：丢弃历史思考后重试一次。
func TestResponsesMessagesRoute_SignatureRetry(t *testing.T) {
	var calls atomic.Int32
	var secondBody atomic.Value
	ok := respondSSE(claudeTextStream)
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"type":"error","error":{"message":"Invalid signature in thinking block"}}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		secondBody.Store(string(raw))
		ok(w, r)
	})
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	// 先拿到一条合法的思考封装（第一次调用直接成功的环境里取），这里直接构造一个可解码的封装。
	first := newEnv(t, respondSSE(claudeTextStream))
	fm := mustCreateProviderModel(t, first.store, newMessagesRouteModel("claude-x", first.upstream.URL))
	_, ftoken := mustCreateKey(t, first.store, first.user.ID, 0, primary(fm.ID, 0))
	prior := decodeResponsesBody(t, readBody(t, first.postResponses(t, ftoken, `{"model":"claude-x","input":"hello"}`)))
	reasoning := prior["output"].([]any)[0].(map[string]any)
	enc, _ := reasoning["encrypted_content"].(string)

	body := `{"model":"claude-x","stream":true,"input":[` +
		`{"type":"message","role":"user","content":"hello"},` +
		`{"type":"reasoning","encrypted_content":"` + enc + `","summary":[]},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]},` +
		`{"type":"message","role":"user","content":"again"}]}`
	resp := e.postResponses(t, token, body)
	assertStatus(t, resp, http.StatusOK)
	types := sseEventTypes(t, readStreamBody(t, resp))
	if types[len(types)-1] != "response.completed" || calls.Load() != 2 {
		t.Fatalf("types=%v calls=%d", types, calls.Load())
	}
	if s, _ := secondBody.Load().(string); strings.Contains(s, `"thinking":"hmm"`) {
		t.Fatalf("retry still carried history thinking: %s", s)
	}
}

// TestResponsesMessagesRoute_ContextLengthBecomesStreamFailure 覆盖上下文超限：流式下转成
// response.failed（code=context_length_exceeded），让 Codex 自动压缩后重试。
func TestResponsesMessagesRoute_ContextLengthBecomesStreamFailure(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusBadRequest,
		`{"error":{"message":"{\"error\":{\"message\":\"prompt is too long: 1242056 tokens > 1000000 maximum\"}}"}}`))
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","stream":true,"input":"hello"}`)
	assertStatus(t, resp, http.StatusOK)
	stream := readStreamBody(t, resp)
	if !strings.Contains(stream, `"code":"context_length_exceeded"`) {
		t.Fatalf("stream = %s", stream)
	}

	// 非流式：原样回写上游状态码与错误体。
	resp = e.postResponses(t, token, `{"model":"claude-x","input":"hello"}`)
	assertStatus(t, resp, http.StatusBadRequest)
	if body := readBody(t, resp); !strings.Contains(body, "prompt is too long") {
		t.Fatalf("body = %s", body)
	}
}

// TestResponsesMessagesRoute_FailureErrorShape 校验 messages 路线上游错误事件经归一化后，
// response.failed 里的 error 同时具备 message/type 字符串与 param/code 字段。
func TestResponsesMessagesRoute_FailureErrorShape(t *testing.T) {
	stream := anthropicSSE(`{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)
	e := newEnv(t, respondSSE(stream))
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","stream":true,"input":"hello"}`)
	assertStatus(t, resp, http.StatusOK)
	errObj := assertResponseFailedErrorShape(t, sseEventPayloads(t, readStreamBody(t, resp)))
	if errObj["message"] != "busy" || errObj["code"] != "overloaded_error" {
		t.Fatalf("response.failed error = %v, want message=busy code=overloaded_error", errObj)
	}
	if errObj["type"] != "upstream_error" {
		t.Fatalf("response.failed error.type = %v, want upstream_error fallback", errObj["type"])
	}
	if errObj["param"] != nil {
		t.Fatalf("response.failed error.param = %v, want null", errObj["param"])
	}
}

// TestResponsesMessagesRoute_DefaultRouteUnchanged 覆盖未配置 compat_options 的 Anthropic 模型
// 仍走 chat 转换路线（行为不变）。
func TestResponsesMessagesRoute_DefaultRouteUnchanged(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK,
		`{"id":"msg_1","type":"message","role":"assistant","model":"c","content":[{"type":"text","text":"ok"}],`+
			`"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	m := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("claude-plain", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-plain","input":"hello","instructions":"sys"}`)
	assertStatus(t, resp, http.StatusOK)
	up := waitUpstreamBody(t, e, 1)
	if _, ok := up["thinking"]; ok {
		t.Fatalf("default route must not enable thinking: %v", up)
	}
}

// TestResponsesPassthrough_ReasoningHistoryOpenAIOnly 覆盖直通路线按 reasoning_history 过滤外来推理项。
func TestResponsesPassthrough_ReasoningHistoryOpenAIOnly(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okResponsesBody))
	rm := newResponsesProviderModel("gpt-x", e.upstream.URL)
	rm.CompatOptions = `{"reasoning_history":"openai_only"}`
	m := mustCreateProviderModel(t, e.store, rm)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"gpt-x","input":[`+
		`{"type":"message","role":"user","content":"hi"},`+
		`{"type":"reasoning","id":"rs_ds","content":[{"type":"reasoning_text","text":"deepseek"}],"summary":[]},`+
		`{"type":"reasoning","id":"rs_oa","encrypted_content":"gAAAAok","summary":[]}]}`)
	assertStatus(t, resp, http.StatusOK)
	up := waitUpstreamBody(t, e, 1)
	input, _ := up["input"].([]any)
	if len(input) != 2 || input[1].(map[string]any)["id"] != "rs_oa" {
		t.Fatalf("upstream input = %v", input)
	}
}

// TestDataPlane_MaxRequestBody 覆盖数据面请求体上限：默认 1 MiB 超限 413，调大后放行。
func TestDataPlane_MaxRequestBody(t *testing.T) {
	big := `{"model":"mock-a","input":"` + strings.Repeat("x", 2<<20) + `"}`

	e := newEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	resp := e.postResponses(t, token, big)
	assertStatus(t, resp, http.StatusRequestEntityTooLarge)
	_ = readBody(t, resp)

	raised := newSteerableEnv(t, respondConstantJSON(http.StatusOK, responsesOKChatBody), func(h *proxy.Handler) {
		h.SetMaxRequestBodyBytes(8 << 20)
	})
	rm := mustCreateProviderModel(t, raised.store, newProviderModel("mock-a", raised.upstream.URL))
	_, rtoken := mustCreateKey(t, raised.store, raised.user.ID, 0, primary(rm.ID, 0))
	resp = raised.postResponses(t, rtoken, big)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
}

// TestResponsesPassthrough_RetryBeforeFirstByte 覆盖直通路线的 max_retries：首个 429 被重试，客户端拿到 200。
func TestResponsesPassthrough_RetryBeforeFirstByte(t *testing.T) {
	var calls atomic.Int32
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"slow down"}}`)
			return
		}
		respondConstantJSON(http.StatusOK, okResponsesBody)(w, r)
	})
	rm := newResponsesProviderModel("gpt-x", e.upstream.URL)
	rm.CompatOptions = `{"max_retries":1}`
	m := mustCreateProviderModel(t, e.store, rm)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"gpt-x","input":"hi"}`)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if calls.Load() != 2 {
		t.Fatalf("upstream calls = %d, want 2", calls.Load())
	}
}

// sseEventPayloads 按出现顺序返回 SSE 流中每个 data 帧的 JSON 对象。
func sseEventPayloads(t *testing.T, stream string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, line := range strings.Split(stream, "\n") {
		rest, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(rest)), &ev) != nil {
			continue
		}
		events = append(events, ev)
	}
	return events
}

// assertResponseFailedErrorShape 在 SSE 事件里找 response.failed，并断言其 response.error
// 满足协议 Error 形状：message/type 为非空字符串，param/code 字段存在且为 string 或 null。
func assertResponseFailedErrorShape(t *testing.T, events []map[string]any) map[string]any {
	t.Helper()
	for _, ev := range events {
		if typ, _ := ev["type"].(string); typ != "response.failed" {
			continue
		}
		resp, _ := ev["response"].(map[string]any)
		if resp == nil {
			t.Fatalf("response.failed event missing response object: %v", ev)
		}
		errObj, ok := resp["error"].(map[string]any)
		if !ok {
			t.Fatalf("response.failed response.error = %v, want object", resp["error"])
		}
		if msg, _ := errObj["message"].(string); msg == "" {
			t.Fatalf("response.failed error.message = %v, want non-empty string", errObj["message"])
		}
		if typ, _ := errObj["type"].(string); typ == "" {
			t.Fatalf("response.failed error.type = %v, want non-empty string", errObj["type"])
		}
		for _, field := range []string{"param", "code"} {
			v, exists := errObj[field]
			if !exists {
				t.Fatalf("response.failed error missing %q: %v", field, errObj)
			}
			if v != nil {
				if _, ok := v.(string); !ok {
					t.Fatalf("response.failed error.%s = %v (%T), want string or null", field, v, v)
				}
			}
		}
		return errObj
	}
	t.Fatalf("no response.failed event found in %v", events)
	return nil
}

// TestResponsesMessagesRoute_EchoUsageAndSequence 校验 messages 路线回显请求标准字段、
// 事件 sequence_number 连续，且 usage 归一化后包含 cache_write_tokens。
func TestResponsesMessagesRoute_EchoUsageAndSequence(t *testing.T) {
	stream := anthropicSSE(
		`{"type":"message_start","message":{"usage":{"input_tokens":11,"cache_read_input_tokens":4,"cache_creation_input_tokens":2,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
		`{"type":"message_stop"}`,
	)
	e := newEnv(t, respondSSE(stream))
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","stream":true,"instructions":"echo me",`+
		`"temperature":0.3,"top_p":0.8,"parallel_tool_calls":false,"metadata":{"trace":"m1"},`+
		`"input":"hello"}`)
	assertStatus(t, resp, http.StatusOK)
	events := sseEventPayloads(t, readStreamBody(t, resp))
	if len(events) == 0 {
		t.Fatal("no SSE events received")
	}
	for i, ev := range events {
		if got, _ := ev["sequence_number"].(float64); got != float64(i) {
			t.Fatalf("event %d sequence_number = %v, want %d", i, ev["sequence_number"], i)
		}
	}
	if typ, _ := events[0]["type"].(string); typ != "response.created" {
		t.Fatalf("first event type = %q, want response.created", typ)
	}
	created, _ := events[0]["response"].(map[string]any)
	last := events[len(events)-1]
	if typ, _ := last["type"].(string); typ != "response.completed" {
		t.Fatalf("last event type = %q, want response.completed", typ)
	}
	terminal, _ := last["response"].(map[string]any)
	for _, payload := range []map[string]any{created, terminal} {
		if payload["instructions"] != "echo me" || payload["temperature"] != 0.3 ||
			payload["top_p"] != 0.8 || payload["parallel_tool_calls"] != false {
			t.Fatalf("echo fields not preserved: %v", payload)
		}
		meta, _ := payload["metadata"].(map[string]any)
		if meta["trace"] != "m1" {
			t.Fatalf("metadata = %v", payload["metadata"])
		}
	}
	usage, _ := terminal["usage"].(map[string]any)
	if usage["input_tokens"] != float64(17) || usage["output_tokens"] != float64(3) || usage["total_tokens"] != float64(20) {
		t.Fatalf("usage = %v", usage)
	}
	details, _ := usage["input_tokens_details"].(map[string]any)
	if details["cache_write_tokens"] != float64(2) || details["cached_tokens"] != float64(4) {
		t.Fatalf("input_tokens_details = %v", details)
	}
}

// TestResponsesMessagesRoute_BackgroundEchoMeta 校验后台 messages 路径同样用 reqBody 构建 meta，
// 落库终态带请求回显字段与归一化 usage。
func TestResponsesMessagesRoute_BackgroundEchoMeta(t *testing.T) {
	release := make(chan struct{})
	e := newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		respondSSE(claudeTextStream)(w, r)
	})
	m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("claude-x", e.upstream.URL))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postResponses(t, token, `{"model":"claude-x","background":true,"instructions":"bg-inst",`+
		`"temperature":0.4,"top_p":0.7,"parallel_tool_calls":false,"metadata":{"trace":"bg"},`+
		`"input":"hello"}`)
	assertStatus(t, resp, http.StatusOK)
	queued := decodeResponsesBody(t, readBody(t, resp))
	id, _ := queued["id"].(string)
	if !strings.HasPrefix(id, "resp_") {
		t.Fatalf("queued response id = %q", id)
	}
	queuedCreatedAt, ok := queued["created_at"].(float64)
	if !ok {
		t.Fatalf("queued response missing numeric created_at: %v", queued)
	}
	// 跨过秒边界再放行上游：终态若重新构造 meta，created_at 会漂移到下一拍。
	for time.Now().Unix() <= int64(queuedCreatedAt) {
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	out := waitTerminal(t, e, token, id)
	if out["status"] != "completed" {
		t.Fatalf("terminal status = %v, want completed", out["status"])
	}
	if out["created_at"] != queued["created_at"] {
		t.Fatalf("created_at drifted: queued=%v terminal=%v", queued["created_at"], out["created_at"])
	}
	meta, _ := out["metadata"].(map[string]any)
	if out["instructions"] != "bg-inst" || out["temperature"] != 0.4 ||
		out["top_p"] != 0.7 || out["parallel_tool_calls"] != false || meta["trace"] != "bg" {
		t.Fatalf("background terminal meta = %v", out)
	}
	if out["id"] != id || out["model"] != "claude-x" {
		t.Fatalf("background terminal identity = %v / %v, want %s / claude-x", out["id"], out["model"], id)
	}
	usage, _ := out["usage"].(map[string]any)
	details, _ := usage["input_tokens_details"].(map[string]any)
	if _, ok := details["cache_write_tokens"]; !ok {
		t.Fatalf("background usage missing cache_write_tokens: %v", usage)
	}
}
