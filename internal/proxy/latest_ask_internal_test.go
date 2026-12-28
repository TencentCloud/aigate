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

// 本文件钉住「最新人类输入」抽取（LatestAsk）与 decision 策略的 Responses 兼容：
// chat / Anthropic（转 OpenAI 后）/ Responses 原生 input 三种形态都要抽到最新人类输入，
// 嵌入/生图/重排入口的 input 不得当成人输入；decision 仅在「原判定非 chat 且 LatestAsk 非空」
// 的窄路径上按 chat 处理。

import (
	"context"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// TestLatestHumanAskMessages：messages 形态从后往前找最新一条非空的 user 文本。
func TestLatestHumanAskMessages(t *testing.T) {
	// 最新 user 文本含 reminder 块：剥离后 trim。
	body := map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": "old ask"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "<system-reminder>r</system-reminder>refund please"},
		}},
	}}
	if got := latestHumanAsk(body, KindChat); got != "refund please" {
		t.Fatalf("LatestAsk = %q, want %q", got, "refund please")
	}

	// 最新 user 是纯 tool_result：向前回退到上一条人类提问。
	body = map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "old ask"},
		map[string]any{"role": "assistant", "content": "calling tool"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t", "content": "x"},
		}},
	}}
	if got := latestHumanAsk(body, KindChat); got != "old ask" {
		t.Fatalf("LatestAsk = %q, want fallback to %q", got, "old ask")
	}

	// Anthropic 转 OpenAI 后的形态：顶层 system 块 + messages 的 text 块。
	// SystemPrompt 仍由既有 requestShape 负责，不进 LatestAsk。
	body = map[string]any{
		"system": []any{map[string]any{"type": "text", "text": "you are a reviewer"}},
		"messages": []any{
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "old ask"},
			}},
			map[string]any{"role": "assistant", "content": "sure"},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "review this diff"},
			}},
		},
	}
	if got := latestHumanAsk(body, KindChat); got != "review this diff" {
		t.Fatalf("LatestAsk = %q, want %q", got, "review this diff")
	}
	if got := requestShape(body).SystemPrompt; got != "you are a reviewer" {
		t.Fatalf("SystemPrompt = %q, want top-level system block", got)
	}
}

// TestLatestHumanAskResponses：Responses 原生 input（字符串 / item 数组）与
// 非 chat 入口不得当人类输入。
func TestLatestHumanAskResponses(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
		kind IngressKind
		want string
	}{
		{"string input", map[string]any{"input": "hello"}, KindChat, "hello"},
		{"string input strips reminder", map[string]any{
			"input": "<system-reminder>r</system-reminder>hello tail",
		}, KindChat, "hello tail"},
		{"item array picks latest user message", map[string]any{"input": []any{
			map[string]any{"role": "user", "content": "old"},
			map[string]any{"type": "message", "role": "assistant", "content": []any{
				map[string]any{"type": "output_text", "text": "ok"},
			}},
			map[string]any{"type": "function_call_output", "call_id": "c", "output": "x"},
			map[string]any{"type": "message", "role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "<system-reminder>r</system-reminder>do it"},
			}},
		}}, KindChat, "do it"},
		{"embedding input is not human input", map[string]any{"input": "embed me"}, KindEmbedding, ""},
		{"image input is not human input", map[string]any{"input": "hi"}, KindImage, ""},
		{"image prompt is not human input", map[string]any{"prompt": "a cat"}, KindImage, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := latestHumanAsk(tc.body, tc.kind); got != tc.want {
				t.Fatalf("LatestAsk = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRequestShapeForKindSetsLatestAsk：requestShapeForKind 保留 requestShape 既有字段，
// 只补 LatestAsk；Responses 形状的 body 上 LastUser 与 MessageCount 保持原样（空/0）。
func TestRequestShapeForKindSetsLatestAsk(t *testing.T) {
	body := map[string]any{"instructions": "be brief", "input": []any{
		map[string]any{"type": "message", "role": "user", "content": []any{
			map[string]any{"type": "input_text", "text": "do it"},
		}},
	}}
	shape := requestShapeForKind(body, KindChat)
	if shape.LatestAsk != "do it" {
		t.Fatalf("LatestAsk = %q, want %q", shape.LatestAsk, "do it")
	}
	if shape.LastUser != "" {
		t.Fatalf("LastUser = %q, want empty for a Responses-shaped body", shape.LastUser)
	}
	if shape.MessageCount != 0 {
		t.Fatalf("MessageCount = %d, want 0 for a Responses-shaped body", shape.MessageCount)
	}
	if shape.SystemPrompt != "be brief" {
		t.Fatalf("SystemPrompt = %q, want instructions", shape.SystemPrompt)
	}
}

// recordingDecider 记录 decision 策略下发的 state 并返回指定的层级选择。
type recordingDecider struct {
	calls  int
	state  string
	choice string
}

func (d *recordingDecider) Decide(
	ctx context.Context, serviceModelID, decisionModelID uint,
	state string, options []DecisionOption, timeout time.Duration,
) (string, error) {
	d.calls++
	d.state = state
	return d.choice, nil
}

// TestDecisionStrategyRoutesResponsesHumanInput：Responses 原生请求（无 messages、
// 有 human input）在 decision 策略里按 chat 处理，题面 state 含 SystemPrompt 与 LatestAsk。
func TestDecisionStrategyRoutesResponsesHumanInput(t *testing.T) {
	d := &recordingDecider{choice: "complex"}
	cands := []model.Candidate{
		{ProviderModelID: 1, ModelID: "a", Tier: "simple"},
		{ProviderModelID: 2, ModelID: "b", Tier: "complex"},
	}
	in := RouteInput{
		Candidates: cands,
		Request:    requestShapeForKind(map[string]any{"instructions": "be brief", "input": "hello"}, KindChat),
		Now:        time.Now(),
	}
	got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0), in, StrategyDeps{Decide: d})
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if d.calls != 1 {
		t.Fatalf("decision calls = %d, want 1", d.calls)
	}
	if !strings.Contains(d.state, "be brief") || !strings.Contains(d.state, "hello") {
		t.Fatalf("decision state = %q, want it to contain both instructions and latest human ask", d.state)
	}
	if got.ProviderModelID != 2 {
		t.Fatalf("ProviderModelID = %d, want 2 (the decider's choice)", got.ProviderModelID)
	}
	if got.Cause != "llm_classifier" {
		t.Fatalf("Cause = %q, want llm_classifier", got.Cause)
	}
	if got.Detail["tier"] != "complex" {
		t.Fatalf("Detail[tier] = %v, want complex", got.Detail["tier"])
	}
}

// TestDecisionStrategySkipsEmbeddingRequestWithInput：嵌入入口的 input 不是人类输入，
// decision 策略维持「非 chat」分支，不调用决策模型。
func TestDecisionStrategySkipsEmbeddingRequestWithInput(t *testing.T) {
	decider := &panickingDecider{}
	cands := []model.Candidate{
		{ProviderModelID: 1, ModelID: "embed-a", Protocols: []string{model.ModelTypeEmbeddings}},
		{ProviderModelID: 2, ModelID: "embed-b", Protocols: []string{model.ModelTypeEmbeddings}},
	}
	in := RouteInput{
		Candidates: cands,
		Request:    requestShapeForKind(map[string]any{"input": "hello"}, KindEmbedding),
		Now:        time.Now(),
	}
	got, err := decisionStrategy{}.Select(context.Background(), tierSelectTestConfig(0), in, StrategyDeps{Decide: decider})
	if err != nil {
		t.Fatalf("Select err = %v", err)
	}
	if decider.called {
		t.Fatal("decision model was called for an embedding request")
	}
	if got.ProviderModelID != 1 {
		t.Fatalf("ProviderModelID = %d, want first candidate 1", got.ProviderModelID)
	}
	if got.Cause != "non-chat request" {
		t.Fatalf("Cause = %q, want non-chat request", got.Cause)
	}
}
