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
	"strings"
	"testing"

	"aigate/internal/model"
)

// 本文件是「模型声明的输出/上下文上限必须参与转发」的白盒用例。
// 回归的真实故障：管理端把 max_output_tokens 配成 1024000 后，Codex 按能力表自报同样大小的
// max_output_tokens，上游直接 400；网关只在密钥级上限处收敛，模型级声明被当成展示字段。

func TestCapOutputBudgetByModelResponses(t *testing.T) {
	body := map[string]any{"input": "hi", "max_output_tokens": float64(1024000)}
	capOutputBudgetByModel(body, &model.Resolved{ContextWindow: 1000000, MaxOutputTokens: 128000})
	if got := body["max_output_tokens"]; got != float64(128000) {
		t.Fatalf("max_output_tokens = %v, want 128000", got)
	}
}

func TestCapOutputBudgetByModelShrinksToContextRoom(t *testing.T) {
	// 300k 字符按 2 字符/token 估算 150k 输入，窗口 200k 只剩 200k-150k-4096=45904。
	body := map[string]any{"input": strings.Repeat("a", 300000), "max_output_tokens": float64(65536)}
	capOutputBudgetByModel(body, &model.Resolved{ContextWindow: 200000, MaxOutputTokens: 65536})
	if got := body["max_output_tokens"]; got != float64(45903) {
		t.Fatalf("max_output_tokens = %v, want 45903", got)
	}
}

func TestCapOutputBudgetByModelCapsChatShape(t *testing.T) {
	body := map[string]any{"messages": []any{map[string]any{"content": "hi"}}, "max_tokens": float64(1024000)}
	capOutputBudgetByModel(body, &model.Resolved{ContextWindow: 1000000, MaxOutputTokens: 64000})
	if got := body["max_tokens"]; got != float64(64000) {
		t.Fatalf("max_tokens = %v, want 64000", got)
	}
}

func TestCapOutputBudgetByModelNeverRaises(t *testing.T) {
	body := map[string]any{"input": "hi", "max_output_tokens": float64(512)}
	capOutputBudgetByModel(body, &model.Resolved{ContextWindow: 1000000, MaxOutputTokens: 128000})
	if got := body["max_output_tokens"]; got != float64(512) {
		t.Fatalf("max_output_tokens = %v, want 512 kept", got)
	}
}

func TestCapOutputBudgetByModelKeepsFloor(t *testing.T) {
	body := map[string]any{"input": strings.Repeat("a", 500000), "max_output_tokens": float64(65536)}
	capOutputBudgetByModel(body, &model.Resolved{ContextWindow: 200000, MaxOutputTokens: 65536})
	if got := body["max_output_tokens"]; got != float64(outputBudgetMinFloor) {
		t.Fatalf("max_output_tokens = %v, want floor %d", got, outputBudgetMinFloor)
	}
}

func TestCapOutputBudgetByModelWithoutDeclarations(t *testing.T) {
	body := map[string]any{"input": "hi", "max_output_tokens": float64(1024000)}
	capOutputBudgetByModel(body, &model.Resolved{})
	if got := body["max_output_tokens"]; got != float64(1024000) {
		t.Fatalf("max_output_tokens = %v, want untouched", got)
	}
}
