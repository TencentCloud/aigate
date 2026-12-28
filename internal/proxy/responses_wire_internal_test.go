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

// 白盒单测：共享 Responses 归一化 helper。
// 覆盖 meta 提取与默认值、Response 骨架构造、item/usage/event 归一化、
// 错误体构造以及所有归一化函数的幂等性。

import (
	"reflect"
	"testing"
)

// wireTestClone 深拷贝断言用的 map/slice 结构，避免原地归一化干扰对比。
func wireTestClone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = wireTestClone(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = wireTestClone(val)
		}
		return out
	default:
		return v
	}
}

// TestResponsesWireMeta 校验 newResponsesMeta 的默认值与请求回显。
func TestResponsesWireMeta(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		meta := newResponsesMeta(map[string]any{}, "resp_meta", "gpt-test", true)
		if meta.ID != "resp_meta" || meta.Model != "gpt-test" || !meta.Store {
			t.Fatalf("meta identity = %+v, want id/model/store echoed", meta)
		}
		if meta.CreatedAt <= 0 {
			t.Fatalf("CreatedAt = %d, want positive unix seconds", meta.CreatedAt)
		}
		if meta.Instructions != nil {
			t.Fatalf("Instructions = %#v, want nil", meta.Instructions)
		}
		if meta.Tools == nil || len(meta.Tools) != 0 {
			t.Fatalf("Tools = %#v, want non-nil empty slice", meta.Tools)
		}
		if meta.ToolChoice != "auto" {
			t.Fatalf("ToolChoice = %#v, want \"auto\"", meta.ToolChoice)
		}
		if meta.Temperature != 1 || meta.TopP != 1 {
			t.Fatalf("Temperature/TopP = %v/%v, want 1/1", meta.Temperature, meta.TopP)
		}
		if !meta.ParallelToolCalls {
			t.Fatalf("ParallelToolCalls = false, want true")
		}
		if meta.Metadata == nil || len(meta.Metadata) != 0 {
			t.Fatalf("Metadata = %#v, want non-nil empty map", meta.Metadata)
		}
		if meta.PreviousResponseID != nil {
			t.Fatalf("PreviousResponseID = %#v, want nil", meta.PreviousResponseID)
		}
	})

	t.Run("request echo", func(t *testing.T) {
		tools := []any{map[string]any{"type": "function", "name": "f"}}
		toolChoice := map[string]any{"type": "function", "name": "f"}
		metadata := map[string]any{"trace": "t1"}
		meta := newResponsesMeta(map[string]any{
			"instructions":         "be brief",
			"tools":                tools,
			"tool_choice":          toolChoice,
			"temperature":          int(0), // 显式 0 不能被默认值 1 覆盖
			"top_p":                0.5,
			"parallel_tool_calls":  false,
			"metadata":             metadata,
			"previous_response_id": "resp_prev",
		}, "resp_echo", "gpt-echo", false)

		if meta.Instructions != "be brief" {
			t.Fatalf("Instructions = %#v, want \"be brief\"", meta.Instructions)
		}
		if !reflect.DeepEqual(meta.Tools, tools) {
			t.Fatalf("Tools = %#v, want %#v", meta.Tools, tools)
		}
		if !reflect.DeepEqual(meta.ToolChoice, toolChoice) {
			t.Fatalf("ToolChoice = %#v, want %#v", meta.ToolChoice, toolChoice)
		}
		if meta.Temperature != 0 {
			t.Fatalf("Temperature = %v, want explicit 0", meta.Temperature)
		}
		if meta.TopP != 0.5 {
			t.Fatalf("TopP = %v, want 0.5", meta.TopP)
		}
		if meta.ParallelToolCalls {
			t.Fatalf("ParallelToolCalls = true, want false")
		}
		if !reflect.DeepEqual(meta.Metadata, metadata) {
			t.Fatalf("Metadata = %#v, want %#v", meta.Metadata, metadata)
		}
		if meta.PreviousResponseID != "resp_prev" {
			t.Fatalf("PreviousResponseID = %#v, want \"resp_prev\"", meta.PreviousResponseID)
		}
		if meta.Store {
			t.Fatalf("Store = true, want false")
		}
	})
}

// TestResponsesWireBuildResponse 校验 buildResponsesResponse 产出满足契约并回显 meta。
func TestResponsesWireBuildResponse(t *testing.T) {
	meta := newResponsesMeta(map[string]any{
		"instructions":         "echo instructions",
		"tools":                []any{map[string]any{"type": "function", "name": "lookup"}},
		"tool_choice":          "none",
		"temperature":          0.25,
		"top_p":                0.75,
		"parallel_tool_calls":  false,
		"metadata":             map[string]any{"trace": "build"},
		"previous_response_id": "resp_prev",
	}, "resp_build", "gpt-build", true)

	output := []any{map[string]any{
		"type":    "message",
		"role":    "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": "hi"}},
	}}
	usage := map[string]any{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5}
	resp := buildResponsesResponse(meta, "completed", output, usage)
	assertResponsesContract(t, "response", resp)

	for key, want := range map[string]any{
		"id":                   "resp_build",
		"object":               "response",
		"model":                "gpt-build",
		"store":                true,
		"instructions":         "echo instructions",
		"tool_choice":          "none",
		"temperature":          0.25,
		"top_p":                0.75,
		"parallel_tool_calls":  false,
		"metadata":             map[string]any{"trace": "build"},
		"previous_response_id": "resp_prev",
		"status":               "completed",
	} {
		if !reflect.DeepEqual(resp[key], want) {
			t.Fatalf("resp[%q] = %#v, want %#v", key, resp[key], want)
		}
	}
	if resp["created_at"] != meta.CreatedAt {
		t.Fatalf("created_at = %#v, want %d", resp["created_at"], meta.CreatedAt)
	}
	for _, key := range []string{"access_programs", "error", "incomplete_details"} {
		if v, ok := resp[key]; !ok || v != nil {
			t.Fatalf("resp[%q] = %#v (present=%v), want nil", key, v, ok)
		}
	}
	msg := resp["output"].([]any)[0].(map[string]any)
	if msg["id"] != "resp_build_msg" {
		t.Fatalf("message id = %#v, want \"resp_build_msg\"", msg["id"])
	}
	if msg["status"] != "completed" {
		t.Fatalf("message status = %#v, want \"completed\"", msg["status"])
	}
	part := msg["content"].([]any)[0].(map[string]any)
	if _, ok := part["annotations"].([]any); !ok {
		t.Fatalf("part annotations = %#v, want []any", part["annotations"])
	}
	if _, ok := part["logprobs"].([]any); !ok {
		t.Fatalf("part logprobs = %#v, want []any", part["logprobs"])
	}
	usageMap := resp["usage"].(map[string]any)
	inputDetails := usageMap["input_tokens_details"].(map[string]any)
	if inputDetails["cached_tokens"] != 0 || inputDetails["cache_write_tokens"] != 0 {
		t.Fatalf("input_tokens_details = %#v, want zero counts", inputDetails)
	}
	outputDetails := usageMap["output_tokens_details"].(map[string]any)
	if outputDetails["reasoning_tokens"] != 0 {
		t.Fatalf("output_tokens_details = %#v, want zero reasoning", outputDetails)
	}

	// 进行中事件：usage 必须是 null，output 缺失时补空数组。
	inProgress := buildResponsesResponse(meta, "in_progress", nil, usage)
	if v, ok := inProgress["usage"]; !ok || v != nil {
		t.Fatalf("in-progress usage = %#v (present=%v), want explicit nil", v, ok)
	}
	if out, ok := inProgress["output"].([]any); !ok || len(out) != 0 {
		t.Fatalf("in-progress output = %#v, want []any{}", inProgress["output"])
	}
	assertResponsesContract(t, "response", inProgress)
}

// TestResponsesWireEnsureResponseShape 校验历史存储体只补缺失 required 字段且幂等。
func TestResponsesWireEnsureResponseShape(t *testing.T) {
	t.Run("fills required defaults", func(t *testing.T) {
		resp := map[string]any{}
		ensureResponsesResponseShape(resp)
		assertResponsesContract(t, "response", resp)
		if len(resp) != 14 {
			t.Fatalf("ensure added %d keys, want only the 14 required keys: %#v", len(resp), resp)
		}
		if resp["object"] != "response" || resp["id"] != "" || resp["model"] != "" {
			t.Fatalf("defaults = %#v", resp)
		}
		if resp["temperature"] != 1.0 || resp["top_p"] != 1.0 || resp["parallel_tool_calls"] != true {
			t.Fatalf("numeric/bool defaults = %#v", resp)
		}
		if resp["created_at"] != int64(0) {
			t.Fatalf("created_at = %#v, want int64(0)", resp["created_at"])
		}
		for _, key := range []string{"access_programs", "error", "incomplete_details", "instructions"} {
			if v, ok := resp[key]; !ok || v != nil {
				t.Fatalf("resp[%q] = %#v (present=%v), want nil", key, v, ok)
			}
		}
		tools, ok := resp["tools"].([]any)
		if !ok || len(tools) != 0 {
			t.Fatalf("tools = %#v, want []any{}", resp["tools"])
		}
		metadata, ok := resp["metadata"].(map[string]any)
		if !ok || len(metadata) != 0 {
			t.Fatalf("metadata = %#v, want map[string]any{}", resp["metadata"])
		}

		before := wireTestClone(resp)
		ensureResponsesResponseShape(resp)
		if !reflect.DeepEqual(resp, before) {
			t.Fatalf("ensure not idempotent: got %#v, want %#v", resp, before)
		}
	})

	t.Run("keeps existing fields", func(t *testing.T) {
		resp := map[string]any{
			"id":                  "resp_x",
			"object":              "response",
			"access_programs":     []any{"p"},
			"created_at":          int64(123),
			"error":               map[string]any{"message": "m"},
			"incomplete_details":  map[string]any{"reason": "r"},
			"instructions":        "ins",
			"model":               "m",
			"tools":               []any{"t"},
			"parallel_tool_calls": false,
			"metadata":            map[string]any{"k": "v"},
			"tool_choice":         "none",
			"temperature":         0.5,
			"top_p":               0.8,
		}
		before := wireTestClone(resp)
		ensureResponsesResponseShape(resp)
		if !reflect.DeepEqual(resp, before) {
			t.Fatalf("ensure overwrote existing fields: got %#v, want %#v", resp, before)
		}
	})
}

// TestResponsesWireNormalizeResponse 校验上游响应字段优先级、嵌套归一化与幂等。
func TestResponsesWireNormalizeResponse(t *testing.T) {
	meta := newResponsesMeta(map[string]any{
		"instructions":         "local instructions",
		"tools":                []any{map[string]any{"type": "local"}},
		"tool_choice":          "auto",
		"temperature":          0.5,
		"top_p":                0.6,
		"parallel_tool_calls":  false,
		"metadata":             map[string]any{"local": "yes"},
		"previous_response_id": "resp_local_prev",
	}, "resp_local", "local-model", true)
	resp := map[string]any{
		"id":                   "resp_upstream",
		"object":               "response",
		"created_at":           1,
		"model":                "upstream-model",
		"store":                false,
		"instructions":         "upstream instructions",
		"tools":                []any{map[string]any{"type": "upstream"}},
		"tool_choice":          "required",
		"temperature":          0.9,
		"top_p":                0.8,
		"parallel_tool_calls":  true,
		"metadata":             map[string]any{"upstream": "yes"},
		"previous_response_id": "resp_upstream_prev",
		"custom_extension":     map[string]any{"keep": true},
		"status":               "completed",
		"output": []any{
			map[string]any{
				"type":    "message",
				"content": []any{map[string]any{"type": "output_text", "text": "hi"}},
			},
		},
		"usage": map[string]any{
			"input_tokens":  10,
			"output_tokens": 5,
			"total_tokens":  15,
		},
	}
	normalizeResponsesResponse(resp, meta)
	assertResponsesContract(t, "response", resp)

	for key, want := range map[string]any{
		"id":                   "resp_local",
		"model":                "local-model",
		"store":                true,
		"created_at":           meta.CreatedAt,
		"instructions":         "local instructions",
		"tools":                []any{map[string]any{"type": "local"}},
		"tool_choice":          "auto",
		"temperature":          0.5,
		"top_p":                0.6,
		"parallel_tool_calls":  false,
		"metadata":             map[string]any{"local": "yes"},
		"previous_response_id": "resp_local_prev",
		"status":               "completed",
	} {
		if !reflect.DeepEqual(resp[key], want) {
			t.Fatalf("resp[%q] = %#v, want %#v", key, resp[key], want)
		}
	}
	if !reflect.DeepEqual(resp["custom_extension"], map[string]any{"keep": true}) {
		t.Fatalf("unknown field not preserved: %#v", resp["custom_extension"])
	}
	msg := resp["output"].([]any)[0].(map[string]any)
	if msg["id"] != "resp_local_msg" || msg["role"] != "assistant" || msg["status"] != "completed" {
		t.Fatalf("normalized message = %#v", msg)
	}
	part := msg["content"].([]any)[0].(map[string]any)
	if _, ok := part["annotations"].([]any); !ok {
		t.Fatalf("part annotations = %#v, want []any", part["annotations"])
	}
	if _, ok := part["logprobs"].([]any); !ok {
		t.Fatalf("part logprobs = %#v, want []any", part["logprobs"])
	}
	usageMap := resp["usage"].(map[string]any)
	inputDetails := usageMap["input_tokens_details"].(map[string]any)
	if inputDetails["cached_tokens"] != 0 || inputDetails["cache_write_tokens"] != 0 {
		t.Fatalf("input_tokens_details = %#v, want zero counts", inputDetails)
	}
	outputDetails := usageMap["output_tokens_details"].(map[string]any)
	if outputDetails["reasoning_tokens"] != 0 {
		t.Fatalf("output_tokens_details = %#v, want zero reasoning", outputDetails)
	}

	before := wireTestClone(resp)
	normalizeResponsesResponse(resp, meta)
	if !reflect.DeepEqual(resp, before) {
		t.Fatalf("normalize response not idempotent: got %#v, want %#v", resp, before)
	}
}

// TestResponsesWireNormalizeItem 校验 item id/status 与 output_text part 归一化。
func TestResponsesWireNormalizeItem(t *testing.T) {
	t.Run("message defaults", func(t *testing.T) {
		item := map[string]any{
			"type":    "message",
			"content": []any{map[string]any{"type": "output_text", "text": "hi"}},
		}
		normalizeResponsesItem(item, "resp_item")
		assertResponsesContract(t, "item", item)
		if item["id"] != "resp_item_msg" || item["role"] != "assistant" || item["status"] != "completed" {
			t.Fatalf("normalized item = %#v", item)
		}
		part := item["content"].([]any)[0].(map[string]any)
		if _, ok := part["annotations"].([]any); !ok {
			t.Fatalf("annotations = %#v, want []any", part["annotations"])
		}
		if _, ok := part["logprobs"].([]any); !ok {
			t.Fatalf("logprobs = %#v, want []any", part["logprobs"])
		}
		before := wireTestClone(item)
		normalizeResponsesItem(item, "resp_item")
		if !reflect.DeepEqual(item, before) {
			t.Fatalf("normalize item not idempotent: got %#v, want %#v", item, before)
		}
	})

	t.Run("preserves existing fields", func(t *testing.T) {
		item := map[string]any{
			"id":     "msg_custom",
			"type":   "message",
			"role":   "user",
			"status": "in_progress",
			"content": []any{map[string]any{
				"type":        "output_text",
				"text":        "hi",
				"annotations": []any{map[string]any{"type": "url_citation"}},
				"logprobs":    []any{map[string]any{"token": "h"}},
			}},
		}
		before := wireTestClone(item)
		normalizeResponsesItem(item, "resp_item")
		if !reflect.DeepEqual(item, before) {
			t.Fatalf("normalize item overwrote existing fields: got %#v, want %#v", item, before)
		}
	})

	t.Run("tool and reasoning item defaults", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			item map[string]any
		}{
			{"function_call", map[string]any{"type": "function_call"}},
			{"custom_tool_call", map[string]any{"type": "custom_tool_call"}},
			{"reasoning", map[string]any{"type": "reasoning"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				normalizeResponsesItem(tc.item, "resp_item")
				assertResponsesContract(t, "item", tc.item)
				if tc.name != "reasoning" {
					if tc.item["id"] == "" || tc.item["status"] != "completed" {
						t.Fatalf("normalized %s item = %#v", tc.name, tc.item)
					}
				} else if tc.item["id"] != "resp_item_rs" {
					t.Fatalf("normalized reasoning item = %#v", tc.item)
				}
				before := wireTestClone(tc.item)
				normalizeResponsesItem(tc.item, "resp_item")
				if !reflect.DeepEqual(tc.item, before) {
					t.Fatalf("normalize %s not idempotent: got %#v, want %#v", tc.name, tc.item, before)
				}
			})
		}
	})
}

// TestResponsesWireNormalizeUsage 校验缺失 details 补齐、已有值保留与幂等。
func TestResponsesWireNormalizeUsage(t *testing.T) {
	if got := normalizeResponsesUsage(nil); got != nil {
		t.Fatalf("normalizeResponsesUsage(nil) = %#v, want nil", got)
	}

	t.Run("fills missing details", func(t *testing.T) {
		got := normalizeResponsesUsage(map[string]any{
			"input_tokens":  3,
			"output_tokens": 2,
			"total_tokens":  5,
		})
		assertResponsesContract(t, "usage", got)
		inputDetails := got["input_tokens_details"].(map[string]any)
		if inputDetails["cached_tokens"] != 0 || inputDetails["cache_write_tokens"] != 0 {
			t.Fatalf("input_tokens_details = %#v", inputDetails)
		}
		outputDetails := got["output_tokens_details"].(map[string]any)
		if outputDetails["reasoning_tokens"] != 0 {
			t.Fatalf("output_tokens_details = %#v", outputDetails)
		}
	})

	t.Run("keeps existing details and extras", func(t *testing.T) {
		usage := map[string]any{
			"input_tokens":  3.0,
			"output_tokens": 2.0,
			"total_tokens":  9.0,
			"input_tokens_details": map[string]any{
				"cached_tokens":      1,
				"cache_write_tokens": 2,
				"extra":              "keep",
			},
			"output_tokens_details": map[string]any{
				"reasoning_tokens": 4,
			},
			"custom_usage_field": true,
		}
		before := wireTestClone(usage)
		got := normalizeResponsesUsage(usage)
		assertResponsesContract(t, "usage", got)
		if got["input_tokens"] != 3 || got["output_tokens"] != 2 || got["total_tokens"] != 9 {
			t.Fatalf("normalize usage altered counts: got %#v", got)
		}
		if !reflect.DeepEqual(got["input_tokens_details"], before.(map[string]any)["input_tokens_details"]) ||
			!reflect.DeepEqual(got["output_tokens_details"], before.(map[string]any)["output_tokens_details"]) {
			t.Fatalf("normalize usage altered details: got %#v, want %#v", got, before)
		}
		normalized := wireTestClone(got)
		again := normalizeResponsesUsage(got)
		if !reflect.DeepEqual(again, normalized) {
			t.Fatalf("normalize usage not idempotent: got %#v, want %#v", again, normalized)
		}
	})
}

// TestResponsesWireNormalizeEvent 校验事件序号覆盖、logprobs 补齐、错误事件归一化与未知事件保留。
func TestResponsesWireNormalizeEvent(t *testing.T) {
	meta := newResponsesMeta(map[string]any{}, "resp_evt", "gpt-evt", true)

	t.Run("response.created fills nested response", func(t *testing.T) {
		ev := map[string]any{
			"type":            "response.created",
			"sequence_number": 7,
			"response": map[string]any{
				"id":     "upstream",
				"model":  "upstream-model",
				"output": []any{},
				"usage": map[string]any{
					"input_tokens":  1,
					"output_tokens": 2,
					"total_tokens":  3,
				},
			},
		}
		normalizeResponsesEvent(ev, 7, meta)
		assertResponsesContract(t, "event", ev)
		if ev["sequence_number"] != 7 {
			t.Fatalf("sequence_number = %#v, want 7", ev["sequence_number"])
		}
		resp := ev["response"].(map[string]any)
		if resp["id"] != "resp_evt" || resp["model"] != "gpt-evt" || resp["store"] != true {
			t.Fatalf("nested response authority fields = %#v", resp)
		}
		if resp["status"] != "in_progress" {
			t.Fatalf("created nested status = %#v, want in_progress", resp["status"])
		}
		if resp["created_at"] != meta.CreatedAt {
			t.Fatalf("nested created_at = %#v, want %d", resp["created_at"], meta.CreatedAt)
		}
		before := wireTestClone(ev)
		normalizeResponsesEvent(ev, 7, meta)
		if !reflect.DeepEqual(ev, before) {
			t.Fatalf("normalize event not idempotent: got %#v, want %#v", ev, before)
		}
	})

	t.Run("response.completed synthesizes missing nested response", func(t *testing.T) {
		ev := map[string]any{"type": "response.completed", "sequence_number": 0}
		normalizeResponsesEvent(ev, 4, meta)
		assertResponsesContract(t, "event", ev)
		resp, ok := ev["response"].(map[string]any)
		if !ok {
			t.Fatalf("response = %#v, want map", ev["response"])
		}
		if resp["status"] != "completed" || resp["id"] != "resp_evt" || resp["model"] != "gpt-evt" {
			t.Fatalf("synthesized response = %#v", resp)
		}
	})

	t.Run("output_text delta fills missing logprobs", func(t *testing.T) {
		ev := map[string]any{
			"type":          "response.output_text.delta",
			"item_id":       "msg_1",
			"output_index":  0,
			"content_index": 0,
			"delta":         "hi",
		}
		normalizeResponsesEvent(ev, 0, meta)
		assertResponsesContract(t, "event", ev)
		logprobs, ok := ev["logprobs"].([]any)
		if !ok || len(logprobs) != 0 {
			t.Fatalf("logprobs = %#v, want []any{}", ev["logprobs"])
		}
	})

	t.Run("output_text done keeps existing logprobs", func(t *testing.T) {
		existing := []any{map[string]any{"token": "hi", "logprob": -0.1}}
		ev := map[string]any{
			"type":          "response.output_text.done",
			"item_id":       "msg_1",
			"output_index":  0,
			"content_index": 0,
			"text":          "hi",
			"logprobs":      existing,
		}
		normalizeResponsesEvent(ev, 1, meta)
		assertResponsesContract(t, "event", ev)
		if !reflect.DeepEqual(ev["logprobs"], existing) {
			t.Fatalf("logprobs = %#v, want existing %#v", ev["logprobs"], existing)
		}
	})

	t.Run("error event fills code message param", func(t *testing.T) {
		ev := map[string]any{
			"type":            "error",
			"sequence_number": 12,
			"error": map[string]any{
				"type":    "server_error",
				"message": "upstream unavailable",
				"code":    500,
			},
		}
		normalizeResponsesEvent(ev, 3, meta)
		assertResponsesContract(t, "event", ev)
		if ev["sequence_number"] != 3 {
			t.Fatalf("sequence_number = %#v, want 3", ev["sequence_number"])
		}
		if ev["message"] != "upstream unavailable" {
			t.Fatalf("message = %#v, want upstream unavailable", ev["message"])
		}
		if ev["code"] != "500" {
			t.Fatalf("code = %#v, want string \"500\"", ev["code"])
		}
		if v, ok := ev["param"]; !ok || v != nil {
			t.Fatalf("param = %#v (ok=%v), want nil", v, ok)
		}
		if _, hasLegacy := ev["error"]; hasLegacy {
			t.Fatalf("legacy nested error key should be removed: %#v", ev)
		}
	})

	t.Run("error event top-level nulls", func(t *testing.T) {
		ev := map[string]any{
			"type":    "error",
			"message": "bad request",
		}
		normalizeResponsesEvent(ev, 0, meta)
		assertResponsesContract(t, "event", ev)
		if ev["code"] != nil || ev["param"] != nil {
			t.Fatalf("code/param = %#v/%#v, want nil/nil", ev["code"], ev["param"])
		}
	})

	t.Run("unknown event only rewrites sequence", func(t *testing.T) {
		ev := map[string]any{
			"type":            "custom.ping",
			"sequence_number": 7,
			"payload":         map[string]any{"keep": true},
			"logprobs":        []any{"keep"},
		}
		normalizeResponsesEvent(ev, 2, meta)
		want := map[string]any{
			"type":            "custom.ping",
			"sequence_number": 2,
			"payload":         map[string]any{"keep": true},
			"logprobs":        []any{"keep"},
		}
		if !reflect.DeepEqual(ev, want) {
			t.Fatalf("unknown event = %#v, want %#v", ev, want)
		}
	})
}

// TestResponsesWireErrorBody 校验错误体必填键、string|null 约束与扩展键保留。
func TestResponsesWireErrorBody(t *testing.T) {
	body := responsesErrorBody("invalid_request_error", "bad request", nil, nil, nil)
	if len(body) != 1 {
		t.Fatalf("body keys = %#v, want only error", body)
	}
	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("error = %#v, want map", body["error"])
	}
	for _, key := range []string{"type", "message", "param", "code"} {
		if _, ok := errObj[key]; !ok {
			t.Fatalf("missing key %q in %#v", key, errObj)
		}
	}
	if errObj["type"] != "invalid_request_error" || errObj["message"] != "bad request" {
		t.Fatalf("type/message = %#v/%#v", errObj["type"], errObj["message"])
	}
	if errObj["param"] != nil || errObj["code"] != nil {
		t.Fatalf("param/code = %#v/%#v, want nil/nil", errObj["param"], errObj["code"])
	}

	body = responsesErrorBody("guardrail_violation", "blocked", "tools[0]", 400, map[string]any{
		"guardrail_name": "gd-1",
		"unit":           "token",
		"currency":       "USD",
	})
	errObj = body["error"].(map[string]any)
	if errObj["param"] != "tools[0]" {
		t.Fatalf("param = %#v, want tools[0]", errObj["param"])
	}
	if errObj["code"] != "400" {
		t.Fatalf("code = %#v, want string \"400\"", errObj["code"])
	}
	for key, want := range map[string]any{
		"guardrail_name": "gd-1",
		"unit":           "token",
		"currency":       "USD",
	} {
		if errObj[key] != want {
			t.Fatalf("extras[%q] = %#v, want %#v", key, errObj[key], want)
		}
	}

	// 空 type 允许由 extras 的 type 兜底（如配额自定义类型），并保留该键。
	body = responsesErrorBody("", "quota", nil, "insufficient_quota", map[string]any{
		"type": "insufficient_quota",
		"unit": "token",
	})
	errObj = body["error"].(map[string]any)
	if errObj["type"] != "insufficient_quota" || errObj["code"] != "insufficient_quota" {
		t.Fatalf("type/code = %#v/%#v", errObj["type"], errObj["code"])
	}
	if errObj["unit"] != "token" {
		t.Fatalf("unit = %#v, want token", errObj["unit"])
	}

	// 空 type 且 extras 无 type 时兜底为 invalid_request_error。
	body = responsesErrorBody("", "no type", nil, nil, nil)
	if body["error"].(map[string]any)["type"] != "invalid_request_error" {
		t.Fatalf("fallback type = %#v", body["error"].(map[string]any)["type"])
	}
}

// TestResponsesWireErrorType 校验状态码到错误类型的映射。
func TestResponsesWireErrorType(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{400, "invalid_request_error"},
		{404, "invalid_request_error"},
		{413, "invalid_request_error"},
		{422, "invalid_request_error"},
		{401, "authentication_error"},
		{403, "permission_error"},
		{429, "rate_limit_error"},
		{500, "server_error"},
		{502, "server_error"},
		{503, "server_error"},
		{418, "invalid_request_error"},
		{200, "invalid_request_error"},
	} {
		if got := responsesErrorType(tc.status); got != tc.want {
			t.Errorf("responsesErrorType(%d) = %q, want %q", tc.status, got, tc.want)
		}
	}
}
