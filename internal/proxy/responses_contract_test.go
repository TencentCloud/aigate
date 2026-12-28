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

// 白盒单测与契约校验 helper：Responses 协议字段对齐。
// 断言校验器能识别缺失的 required 字段，同时接受完整的最小对象。

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
)

// responsesContractFixture 是协议契约快照相对路径；go test 的工作目录为当前包目录。
const responsesContractFixture = "testdata/responses_protocol_contract.json"

// responsesContractSchema 是快照中校验所需的 required 字段集合。
type responsesContractSchema struct {
	ResponseRequired       []string                     `json:"response_required"`
	UsageRequired          []string                     `json:"usage_required"`
	UsageDetailsRequired   []string                     `json:"usage_details_required"`
	OutputTextPartRequired []string                     `json:"output_text_part_required"`
	ItemsRequired          map[string][]string          `json:"items_required"`
	EventsRequired         map[string][]string          `json:"events_required"`
	Types                  map[string]map[string]string `json:"types"`
	Enums                  map[string][]string          `json:"enums"`
}

var (
	responsesContractOnce sync.Once
	responsesContract     responsesContractSchema
	responsesContractErr  error
)

// loadResponsesContract 读取并解析一次契约快照，避免每个用例重复读文件。
func loadResponsesContract() (responsesContractSchema, error) {
	responsesContractOnce.Do(func() {
		raw, err := os.ReadFile(responsesContractFixture)
		if err != nil {
			responsesContractErr = fmt.Errorf("read responses contract fixture %s: %w", responsesContractFixture, err)
			return
		}
		if err := json.Unmarshal(raw, &responsesContract); err != nil {
			responsesContractErr = fmt.Errorf("parse responses contract fixture %s: %w", responsesContractFixture, err)
		}
	})
	return responsesContract, responsesContractErr
}

// responsesContractMissingError 返回 obj 相对 required 缺失的字段列表。
func responsesContractMissingError(scope string, obj map[string]any, required []string) error {
	var missing []string
	for _, field := range required {
		if _, ok := obj[field]; !ok {
			missing = append(missing, field)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s: missing required field(s): %s", scope, strings.Join(missing, ", "))
	}
	return nil
}

// responsesContractNumberValue 把 JSON 解码值或 Go 字面量统一识别为数值。
func responsesContractNumberValue(value any) (float64, bool) {
	switch n := value.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// responsesContractTypeError 按类型规则（如 "string|null"、"non_negative_integer"）校验字段值。
func responsesContractTypeError(scope, field string, value any, rule string) error {
	if rule == "any" {
		return nil
	}
	for _, want := range strings.Split(rule, "|") {
		switch want {
		case "null":
			if value == nil {
				return nil
			}
		case "string":
			if _, ok := value.(string); ok {
				return nil
			}
		case "boolean":
			if _, ok := value.(bool); ok {
				return nil
			}
		case "object":
			if _, ok := value.(map[string]any); ok {
				return nil
			}
		case "array":
			if _, ok := value.([]any); ok {
				return nil
			}
		case "number":
			if _, ok := responsesContractNumberValue(value); ok {
				return nil
			}
		case "integer":
			if n, ok := responsesContractNumberValue(value); ok && n == math.Trunc(n) {
				return nil
			}
		case "non_negative_integer":
			if n, ok := responsesContractNumberValue(value); ok && n == math.Trunc(n) && n >= 0 {
				return nil
			}
		}
	}
	return fmt.Errorf("%s.%s: want type %s, got %T", scope, field, rule, value)
}

// responsesContractTypesError 逐字段校验快照中声明的类型规则；未在对象中出现的字段跳过。
func responsesContractTypesError(scope string, obj map[string]any, rules map[string]string) error {
	for field, rule := range rules {
		value, ok := obj[field]
		if !ok {
			continue
		}
		if err := responsesContractTypeError(scope, field, value, rule); err != nil {
			return err
		}
	}
	return nil
}

// responsesContractEnumError 校验字符串值是否落在快照枚举内。
func responsesContractEnumError(scope, field, value string, allowed []string) error {
	for _, want := range allowed {
		if value == want {
			return nil
		}
	}
	return fmt.Errorf("%s.%s = %q: not in contract enum", scope, field, value)
}

// responsesContractError 按 kind（response / usage / item / event）校验对象是否满足契约快照。
func responsesContractError(kind string, obj map[string]any) error {
	schema, err := loadResponsesContract()
	if err != nil {
		return err
	}
	if obj == nil {
		return fmt.Errorf("%s: object is nil", kind)
	}
	switch kind {
	case "response":
		return responsesContractResponseError(schema, obj)
	case "usage":
		return responsesContractUsageError(schema, obj)
	case "item":
		return responsesContractItemError(schema, obj)
	case "event":
		return responsesContractEventError(schema, obj)
	default:
		return fmt.Errorf("unknown responses contract kind %q", kind)
	}
}

// responsesContractResponseError 校验 Response 顶层必填字段，并递归校验 output 内的 item 与 usage。
func responsesContractResponseError(schema responsesContractSchema, obj map[string]any) error {
	if err := responsesContractMissingError("response", obj, schema.ResponseRequired); err != nil {
		return err
	}
	if err := responsesContractTypesError("response", obj, schema.Types["response"]); err != nil {
		return err
	}
	if status, ok := obj["status"].(string); ok {
		if err := responsesContractEnumError("response", "status", status, schema.Enums["response.status"]); err != nil {
			return err
		}
	}
	if errObj, ok := obj["error"].(map[string]any); ok {
		if err := responsesContractTypesError("response.error", errObj, schema.Types["error"]); err != nil {
			return err
		}
	}
	if rawOutput, ok := obj["output"]; ok {
		output, ok := rawOutput.([]any)
		if !ok {
			return fmt.Errorf("response.output: want array, got %T", rawOutput)
		}
		for i, rawItem := range output {
			item, ok := rawItem.(map[string]any)
			if !ok {
				return fmt.Errorf("response.output[%d]: want object, got %T", i, rawItem)
			}
			if err := responsesContractItemError(schema, item); err != nil {
				return fmt.Errorf("response.output[%d]: %w", i, err)
			}
		}
	}
	if rawUsage, ok := obj["usage"]; ok && rawUsage != nil {
		usage, ok := rawUsage.(map[string]any)
		if !ok {
			return fmt.Errorf("response.usage: want object or null, got %T", rawUsage)
		}
		if err := responsesContractUsageError(schema, usage); err != nil {
			return fmt.Errorf("response.usage: %w", err)
		}
	}
	return nil
}

// responsesContractUsageError 校验 ResponseUsage 必填字段与 input_tokens_details 的细分字段。
func responsesContractUsageError(schema responsesContractSchema, obj map[string]any) error {
	if err := responsesContractMissingError("usage", obj, schema.UsageRequired); err != nil {
		return err
	}
	if err := responsesContractTypesError("usage", obj, schema.Types["usage"]); err != nil {
		return err
	}
	rawDetails, ok := obj["input_tokens_details"]
	if !ok {
		return nil
	}
	details, ok := rawDetails.(map[string]any)
	if !ok {
		return fmt.Errorf("usage.input_tokens_details: want object, got %T", rawDetails)
	}
	if err := responsesContractTypesError("usage.input_tokens_details", details, schema.Types["usage_details"]); err != nil {
		return err
	}
	return responsesContractMissingError("usage.input_tokens_details", details, schema.UsageDetailsRequired)
}

// responsesContractItemError 按 item.type 校验必填字段；message 的 output_text part 逐个校验。
func responsesContractItemError(schema responsesContractSchema, obj map[string]any) error {
	rawType, ok := obj["type"]
	if !ok {
		return fmt.Errorf("item: missing required field(s): type")
	}
	itemType, ok := rawType.(string)
	if !ok || itemType == "" {
		return fmt.Errorf("item.type: want non-empty string, got %T", rawType)
	}
	if err := responsesContractEnumError("item", "type", itemType, schema.Enums["item.type"]); err != nil {
		return err
	}
	required, ok := schema.ItemsRequired[itemType]
	if !ok {
		return fmt.Errorf("item.type = %q: not registered in contract snapshot", itemType)
	}
	if err := responsesContractMissingError("item(type="+itemType+")", obj, required); err != nil {
		return err
	}
	if err := responsesContractTypesError("item(type="+itemType+")", obj, schema.Types["item"]); err != nil {
		return err
	}
	if itemType != "message" {
		return nil
	}
	rawContent, ok := obj["content"]
	if !ok {
		return nil
	}
	content, ok := rawContent.([]any)
	if !ok {
		return fmt.Errorf("item(type=message).content: want array, got %T", rawContent)
	}
	for i, rawPart := range content {
		part, ok := rawPart.(map[string]any)
		if !ok {
			return fmt.Errorf("item(type=message).content[%d]: want object, got %T", i, rawPart)
		}
		if partType, _ := part["type"].(string); partType == "output_text" {
			scope := fmt.Sprintf("item(type=message).content[%d](output_text)", i)
			if err := responsesContractOutputTextPartError(schema, scope, part); err != nil {
				return err
			}
		}
	}
	return nil
}

// responsesContractOutputTextPartError 校验 output_text part 的 required 与类型。
func responsesContractOutputTextPartError(schema responsesContractSchema, scope string, part map[string]any) error {
	if err := responsesContractMissingError(scope, part, schema.OutputTextPartRequired); err != nil {
		return err
	}
	return responsesContractTypesError(scope, part, schema.Types["output_text_part"])
}

// responsesContractEventError 按 event.type 校验必填字段，并递归校验内嵌 response、item 与 part。
func responsesContractEventError(schema responsesContractSchema, obj map[string]any) error {
	rawType, ok := obj["type"]
	if !ok {
		return fmt.Errorf("event: missing required field(s): type")
	}
	eventType, ok := rawType.(string)
	if !ok || eventType == "" {
		return fmt.Errorf("event.type: want non-empty string, got %T", rawType)
	}
	if err := responsesContractEnumError("event", "type", eventType, schema.Enums["event.type"]); err != nil {
		return err
	}
	required, ok := schema.EventsRequired[eventType]
	if !ok {
		return fmt.Errorf("event.type = %q: not registered in contract snapshot", eventType)
	}
	scope := "event(type=" + eventType + ")"
	if err := responsesContractMissingError(scope, obj, required); err != nil {
		return err
	}
	typeRules := schema.Types["event"]
	if eventType == "error" {
		typeRules = schema.Types["error"]
	}
	if err := responsesContractTypesError(scope, obj, typeRules); err != nil {
		return err
	}
	if rawResponse, ok := obj["response"]; ok {
		response, ok := rawResponse.(map[string]any)
		if !ok {
			return fmt.Errorf("%s.response: want object, got %T", scope, rawResponse)
		}
		if err := responsesContractResponseError(schema, response); err != nil {
			return fmt.Errorf("%s.response: %w", scope, err)
		}
	}
	if rawItem, ok := obj["item"]; ok {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return fmt.Errorf("%s.item: want object, got %T", scope, rawItem)
		}
		if err := responsesContractItemError(schema, item); err != nil {
			return fmt.Errorf("%s.item: %w", scope, err)
		}
	}
	if rawPart, ok := obj["part"]; ok {
		part, ok := rawPart.(map[string]any)
		if !ok {
			return fmt.Errorf("%s.part: want object, got %T", scope, rawPart)
		}
		if partType, _ := part["type"].(string); partType == "output_text" {
			if err := responsesContractOutputTextPartError(schema, scope+".part(output_text)", part); err != nil {
				return err
			}
		}
	}
	return nil
}

// assertResponsesContract 在契约校验失败时终止当前测试。
func assertResponsesContract(t *testing.T, kind string, obj map[string]any) {
	t.Helper()
	if err := responsesContractError(kind, obj); err != nil {
		t.Fatalf("responses contract (%s): %v", kind, err)
	}
}

// requireContractError 断言校验器返回错误，且错误文案包含指定字段名。
func requireContractError(t *testing.T, kind string, obj map[string]any, want string) {
	t.Helper()
	err := responsesContractError(kind, obj)
	if err == nil {
		t.Fatalf("responsesContractError(%s) = nil, want error mentioning %q", kind, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to mention %q", err.Error(), want)
	}
}

// contractTestUsage 返回满足快照的最小 usage。
func contractTestUsage() map[string]any {
	return map[string]any{
		"input_tokens": 3,
		"input_tokens_details": map[string]any{
			"cached_tokens":      0,
			"cache_write_tokens": 0,
		},
		"output_tokens": 2,
		"output_tokens_details": map[string]any{
			"reasoning_tokens": 0,
		},
		"total_tokens": 5,
	}
}

// contractTestOutputTextPart 返回满足快照的最小 output_text part。
func contractTestOutputTextPart() map[string]any {
	return map[string]any{
		"type":        "output_text",
		"text":        "hello",
		"annotations": []any{},
		"logprobs":    []any{},
	}
}

// contractTestMessageItem 返回满足快照的最小 message item。
func contractTestMessageItem() map[string]any {
	return map[string]any{
		"id":      "msg_1",
		"type":    "message",
		"role":    "assistant",
		"content": []any{contractTestOutputTextPart()},
	}
}

// contractTestResponse 返回满足快照的最小 response。
func contractTestResponse() map[string]any {
	return map[string]any{
		"id":                  "resp_1",
		"object":              "response",
		"access_programs":     nil,
		"created_at":          1710000000,
		"error":               nil,
		"incomplete_details":  nil,
		"instructions":        nil,
		"model":               "gpt-test",
		"tools":               []any{},
		"parallel_tool_calls": true,
		"metadata":            map[string]any{},
		"tool_choice":         "auto",
		"temperature":         1.0,
		"top_p":               1.0,
		"status":              "completed",
		"output":              []any{contractTestMessageItem()},
		"usage":               contractTestUsage(),
	}
}

// contractTestEvent 返回满足快照的最小 response.created 事件。
func contractTestEvent() map[string]any {
	return map[string]any{
		"type":            "response.created",
		"response":        contractTestResponse(),
		"sequence_number": 0,
	}
}

// contractTestErrorEvent 返回满足快照的最小 error 事件（code/param 为 null）。
func contractTestErrorEvent() map[string]any {
	return map[string]any{
		"type":            "error",
		"code":            nil,
		"message":         "upstream unavailable",
		"param":           nil,
		"sequence_number": 0,
	}
}

// TestResponsesContractValidatorRejectsMissingRequiredFields 证明校验器能抓住各层缺失的必填字段。
func TestResponsesContractValidatorRejectsMissingRequiredFields(t *testing.T) {
	t.Run("event missing sequence_number", func(t *testing.T) {
		broken := contractTestEvent()
		delete(broken, "sequence_number")
		requireContractError(t, "event", broken, "sequence_number")
	})

	t.Run("usage missing cache_write_tokens", func(t *testing.T) {
		broken := contractTestUsage()
		delete(broken["input_tokens_details"].(map[string]any), "cache_write_tokens")
		requireContractError(t, "usage", broken, "cache_write_tokens")
	})

	t.Run("message item missing id", func(t *testing.T) {
		broken := contractTestMessageItem()
		delete(broken, "id")
		requireContractError(t, "item", broken, "id")
	})

	t.Run("nested output_text part missing logprobs", func(t *testing.T) {
		broken := contractTestMessageItem()
		part := broken["content"].([]any)[0].(map[string]any)
		delete(part, "logprobs")
		requireContractError(t, "item", broken, "logprobs")
	})

	for _, tc := range []struct {
		kind  string
		build func() map[string]any
	}{
		{kind: "response", build: contractTestResponse},
		{kind: "event", build: contractTestEvent},
		{kind: "item", build: contractTestMessageItem},
		{kind: "usage", build: contractTestUsage},
	} {
		t.Run("complete minimal "+tc.kind, func(t *testing.T) {
			obj := tc.build()
			if err := responsesContractError(tc.kind, obj); err != nil {
				t.Fatalf("responsesContractError(%s) = %v, want nil", tc.kind, err)
			}
			assertResponsesContract(t, tc.kind, obj)
		})
	}

	t.Run("complete minimal error event with null code and param", func(t *testing.T) {
		ev := contractTestErrorEvent()
		if err := responsesContractError("event", ev); err != nil {
			t.Fatalf("responsesContractError(event) = %v, want nil", err)
		}
		assertResponsesContract(t, "event", ev)
	})
}

// TestResponsesContractValidatorRejectsWrongTypesAndEnums 证明校验器能抓住类型与枚举错误（含嵌套路径）。
func TestResponsesContractValidatorRejectsWrongTypesAndEnums(t *testing.T) {
	t.Run("error event numeric code", func(t *testing.T) {
		ev := contractTestErrorEvent()
		ev["code"] = 400
		requireContractError(t, "event", ev, "code")
	})

	t.Run("error event numeric param", func(t *testing.T) {
		ev := contractTestErrorEvent()
		ev["param"] = 1
		requireContractError(t, "event", ev, "param")
	})

	t.Run("error event numeric message", func(t *testing.T) {
		ev := contractTestErrorEvent()
		ev["message"] = 123
		requireContractError(t, "event", ev, "message")
	})

	t.Run("negative sequence_number", func(t *testing.T) {
		ev := contractTestEvent()
		ev["sequence_number"] = -1
		requireContractError(t, "event", ev, "sequence_number")
	})

	t.Run("fractional sequence_number", func(t *testing.T) {
		ev := contractTestEvent()
		ev["sequence_number"] = 1.5
		requireContractError(t, "event", ev, "sequence_number")
	})

	t.Run("output_text logprobs wrong type", func(t *testing.T) {
		item := contractTestMessageItem()
		part := item["content"].([]any)[0].(map[string]any)
		part["logprobs"] = "not-an-array"
		requireContractError(t, "item", item, "logprobs")
	})

	t.Run("output_text annotations wrong type", func(t *testing.T) {
		item := contractTestMessageItem()
		part := item["content"].([]any)[0].(map[string]any)
		part["annotations"] = "not-an-array"
		requireContractError(t, "item", item, "annotations")
	})

	t.Run("response id wrong type", func(t *testing.T) {
		resp := contractTestResponse()
		resp["id"] = 42
		requireContractError(t, "response", resp, "id")
	})

	t.Run("response status outside enum", func(t *testing.T) {
		resp := contractTestResponse()
		resp["status"] = "made-up"
		requireContractError(t, "response", resp, "status")
	})

	t.Run("nested event response missing model", func(t *testing.T) {
		ev := contractTestEvent()
		delete(ev["response"].(map[string]any), "model")
		requireContractError(t, "event", ev, "model")
	})

	t.Run("nested event response output item wrong type", func(t *testing.T) {
		ev := contractTestEvent()
		resp := ev["response"].(map[string]any)
		item := resp["output"].([]any)[0].(map[string]any)
		item["content"] = "not-an-array"
		requireContractError(t, "event", ev, "content")
	})

	t.Run("response output wrong type", func(t *testing.T) {
		resp := contractTestResponse()
		resp["output"] = "not-an-array"
		requireContractError(t, "response", resp, "output")
	})

	t.Run("unknown event type", func(t *testing.T) {
		ev := contractTestEvent()
		ev["type"] = "response.made-up"
		requireContractError(t, "event", ev, "response.made-up")
	})

	t.Run("unknown item type", func(t *testing.T) {
		item := contractTestMessageItem()
		item["type"] = "mystery"
		requireContractError(t, "item", item, "mystery")
	})
}
