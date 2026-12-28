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

// 白盒单测：provider.ModeForProtocols 的族优先级必须由写死优先级决定、不依赖入参切片顺序。
// 黑盒 HTTP 用例（models_mode_test.go）的入参顺序由库的 Distinct 查询决定，无法稳定区分
// 「任一命中立即返回」的旧实现；这里直接构造两种排列钉住核心不变量。

import (
	"testing"

	"aigate/internal/provider"
)

// TestModeForProtocols_PriorityMatrix 覆盖族优先级矩阵 image > embedding > rerank > decisions > chat：
// 每个混合池都按两种排列断言同一结果，空池与纯 chat 兜底为 chat。
func TestModeForProtocols_PriorityMatrix(t *testing.T) {
	cases := []struct {
		name      string
		protocols []string
		want      string
	}{
		// image 最高：只要命中 image 即返回 image，与其余族及排列无关。
		{name: "image+embeddings", protocols: []string{"openai-images", "openai-embeddings"}, want: "image"},
		{name: "embeddings+image", protocols: []string{"openai-embeddings", "openai-images"}, want: "image"},
		{name: "image+decisions", protocols: []string{"openai-images", "openai-decisions"}, want: "image"},
		{name: "decisions+image", protocols: []string{"openai-decisions", "openai-images"}, want: "image"},
		{name: "image+rerank", protocols: []string{"openai-images", "cohere-rerank"}, want: "image"},
		{name: "rerank+image", protocols: []string{"cohere-rerank", "openai-images"}, want: "image"},
		// embedding 高于 decisions。
		{name: "decisions+embeddings", protocols: []string{"openai-decisions", "openai-embeddings"}, want: "embedding"},
		{name: "embeddings+decisions", protocols: []string{"openai-embeddings", "openai-decisions"}, want: "embedding"},
		// embedding 高于 rerank。
		{name: "rerank+embeddings", protocols: []string{"cohere-rerank", "openai-embeddings"}, want: "embedding"},
		{name: "embeddings+rerank", protocols: []string{"openai-embeddings", "cohere-rerank"}, want: "embedding"},
		// rerank 高于 decisions 与 chat。
		{name: "rerank+decisions", protocols: []string{"cohere-rerank", "openai-decisions"}, want: "rerank"},
		{name: "decisions+rerank", protocols: []string{"openai-decisions", "cohere-rerank"}, want: "rerank"},
		{name: "rerank+chat", protocols: []string{"cohere-rerank", "openai-completions"}, want: "rerank"},
		{name: "chat+rerank", protocols: []string{"openai-completions", "cohere-rerank"}, want: "rerank"},
		// decisions 高于 chat（含未知/空串按 chat 兜底的协议）。
		{name: "decisions+chat", protocols: []string{"openai-decisions", "openai-completions"}, want: "decisions"},
		{name: "chat+decisions", protocols: []string{"openai-completions", "openai-decisions"}, want: "decisions"},
		{name: "image+chat", protocols: []string{"openai-images", "openai-completions"}, want: "image"},
		// 单族与兜底。
		{name: "image-only", protocols: []string{"openai-images"}, want: "image"},
		{name: "rerank-only", protocols: []string{"cohere-rerank"}, want: "rerank"},
		{name: "decisions-only", protocols: []string{"systemone"}, want: "decisions"},
		{name: "chat-only", protocols: []string{"openai-completions"}, want: "chat"},
		{name: "empty", protocols: nil, want: "chat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := provider.ModeForProtocols(tc.protocols); got != tc.want {
				t.Errorf("ModeForProtocols(%v) = %q, want %q", tc.protocols, got, tc.want)
			}
		})
	}
}
