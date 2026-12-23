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
	"testing"

	"aigate/internal/model"
)

// TestCompatOptions_DropToolFieldsValidation 断言 drop_tool_fields 的写错配置在管理面被拒绝。
func TestCompatOptions_DropToolFieldsValidation(t *testing.T) {
	for _, raw := range []string{
		`{"drop_tool_fields":{"web_search":[]}}`,
		`{"drop_tool_fields":{"":["x"]}}`,
		`{"drop_tool_fields":{"web_search":["type"]}}`,
		`{"drop_tool_fields":{"web_search":[""]}}`,
		`{"drop_tool_fields":{"web_search":"search_content_types"}}`,
	} {
		if _, err := model.ParseCompatOptions([]byte(raw)); err == nil {
			t.Fatalf("ParseCompatOptions(%s) = nil error, want rejection", raw)
		}
	}
	o, err := model.ParseCompatOptions([]byte(`{"drop_tool_fields":{"web_search":["search_content_types"]}}`))
	if err != nil || o.IsZero() {
		t.Fatalf("valid drop_tool_fields rejected: %v (zero=%v)", err, o.IsZero())
	}
}
