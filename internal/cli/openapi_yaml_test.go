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

package cli_test

import (
	"os"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestOpenAPIDocumentParses 用标准 YAML 解析器解析 docs/openapi.yaml，防止未加引号的冒号等
// 语法错误让编辑器/代码生成器无法解析（TestOpenAPICoverage 只按行或缩进解析，发现不了）。
func TestOpenAPIDocumentParses(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("读 docs/openapi.yaml 失败: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("docs/openapi.yaml 不是合法 YAML: %v", err)
	}
	if _, ok := doc["openapi"]; !ok {
		t.Fatal("docs/openapi.yaml 缺少 openapi 根字段")
	}
	if _, ok := doc["paths"]; !ok {
		t.Fatal("docs/openapi.yaml 缺少 paths 根字段")
	}
}
