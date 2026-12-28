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

package metrics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCollectorCardinalityOverflow(t *testing.T) {
	c := NewCollector()
	for i := range maxSeries {
		c.ObserveTokens("/v1/chat/completions", fmt.Sprintf("model-%d", i), 1, 0)
	}
	// 第 maxSeries+1 个标签值必须归入 overflow 序列。
	c.ObserveTokens("/v1/chat/completions", "model-overflow", 7, 0)

	if n := c.series.limiter("model").n.Load(); n != maxSeries {
		t.Fatalf("model 序列数 = %d, want %d", n, maxSeries)
	}
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `aigate_tokens_total{endpoint="/v1/chat/completions",kind="input",model="overflow"} 7`) {
		t.Error("超限标签未归入 overflow 序列")
	}
	if strings.Contains(body, "model-overflow") {
		t.Error("超限标签仍以原值出现在指标中")
	}

	// 同一维度下真实生成的序列数不得超过上限（排除冷启动零值序列与 overflow）。
	seen := make(map[string]struct{})
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "aigate_tokens_total{") {
			continue
		}
		start := strings.Index(line, `model="`)
		if start < 0 {
			continue
		}
		rest := line[start+len(`model="`):]
		end := strings.IndexByte(rest, '"')
		if end < 0 {
			t.Fatalf("样本行缺少闭合引号: %q", line)
		}
		value := rest[:end]
		if strings.HasPrefix(value, "model-") {
			seen[value] = struct{}{}
		}
	}
	if len(seen) != maxSeries {
		t.Errorf("model 标签序列数 = %d, want %d", len(seen), maxSeries)
	}
	if !strings.Contains(body, `model="overflow"`) {
		t.Error("缺少 overflow 序列")
	}
}

func TestLatencyBucketBounds(t *testing.T) {
	want := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	if len(latencyBucketBounds) != len(want) {
		t.Fatalf("桶边界数 = %d, want %d", len(latencyBucketBounds), len(want))
	}
	for i, bound := range want {
		if latencyBucketBounds[i] != bound {
			t.Errorf("桶边界[%d] = %v, want %v", i, latencyBucketBounds[i], bound)
		}
	}
}
