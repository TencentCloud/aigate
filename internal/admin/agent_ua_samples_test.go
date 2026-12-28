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

package admin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/admin"
	"aigate/internal/agentua"
	"aigate/internal/billing"
	"aigate/internal/model"
)

// agentUASamplesPath 是观察列表读接口路径。
const agentUASamplesPath = "/admin/settings/agent-ua-samples"

type agentUASampleItemResp struct {
	UserAgent        string `json:"user_agent"`
	RequestCount     int64  `json:"request_count"`
	FirstSeenAt      string `json:"first_seen_at"`
	LastSeenAt       string `json:"last_seen_at"`
	Agent            string `json:"agent"`
	MatchedRuleIndex int    `json:"matched_rule_index"`
	MatchKind        string `json:"match_kind"`
}

type agentUASamplesResp struct {
	Samples   []agentUASampleItemResp `json:"samples"`
	RuleCount int                     `json:"rule_count"`
	Limit     int                     `json:"limit"`
}

// getAgentUASamples 读取观察列表并返回解码结果与原始响应体。
func getAgentUASamples(t *testing.T, srv *httptest.Server, token string) (agentUASamplesResp, []byte) {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodGet, agentUASamplesPath, token, nil)
	assertStatus(t, status, http.StatusOK, body)
	return mustDecode[agentUASamplesResp](t, body), body
}

// seedAgentUASample 经 model 层预置样本，count 为累加次数（决定列表排序）。
func seedAgentUASample(t *testing.T, store *model.Store, ua string, count int, at time.Time) {
	t.Helper()
	for i := 0; i < count; i++ {
		if err := store.RecordAgentUASample(context.Background(), ua, at); err != nil {
			t.Fatalf("record %q: %v", ua, err)
		}
	}
}

// sampleByUA 按 UA 原文索引响应项。
func sampleByUA(t *testing.T, resp agentUASamplesResp) map[string]agentUASampleItemResp {
	t.Helper()
	byUA := make(map[string]agentUASampleItemResp, len(resp.Samples))
	for _, item := range resp.Samples {
		byUA[item.UserAgent] = item
	}
	if len(byUA) != len(resp.Samples) {
		t.Fatalf("duplicate user_agent in samples: %+v", resp.Samples)
	}
	return byUA
}

// assertSampleTime 断言响应里的 RFC3339 时间与期望时刻一致。
func assertSampleTime(t *testing.T, raw string, want time.Time) {
	t.Helper()
	got, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatalf("parse time %q: %v", raw, err)
	}
	if !got.Equal(want) {
		t.Errorf("time = %v, want %v", got, want)
	}
}

// assertSampleKind 断言某一 UA 的分类结果（agent / 规则下标 / 分类类型）。
func assertSampleKind(t *testing.T, item agentUASampleItemResp, agent string, ruleIndex int, kind string) {
	t.Helper()
	if item.Agent != agent || item.MatchedRuleIndex != ruleIndex || item.MatchKind != kind {
		t.Errorf("classification = (%q, %d, %q), want (%q, %d, %q)",
			item.Agent, item.MatchedRuleIndex, item.MatchKind, agent, ruleIndex, kind)
	}
}

// newNilAgentUAServer 与 newAgentUAServer 同形，但装配 nil User-Agent 规则引擎。
func newNilAgentUAServer(t *testing.T) (*httptest.Server, *model.Store, string) {
	t.Helper()
	store := newTestStore(t)
	mux := http.NewServeMux()
	admin.Register(mux, store, billing.NewStoreSource(store), nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, token := seedAdmin(t, store)
	return srv, store, token
}

// saveAgentUARules 经 PUT /admin/settings 写入规则并触发引擎同步重载。
func saveAgentUARules(t *testing.T, srv *httptest.Server, token string, rules []agentua.Rule) {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"agent_ua_rules": rules,
	})
	assertStatus(t, status, http.StatusOK, body)
}

// TestListAgentUASamples_Empty 断言空列表编码为 []，并回显初始规则数与容量上限。
func TestListAgentUASamples_Empty(t *testing.T) {
	srv, _, token, _ := newAgentUAServer(t)

	got, body := getAgentUASamples(t, srv, token)
	if !strings.Contains(string(body), `"samples":[]`) {
		t.Errorf("samples must encode as empty array, body: %s", body)
	}
	if got.Samples == nil || len(got.Samples) != 0 {
		t.Errorf("samples want empty array, got %+v", got.Samples)
	}
	if got.RuleCount != 9 {
		t.Errorf("rule_count want 9 (initial rules), got %d", got.RuleCount)
	}
	if got.Limit != 2000 {
		t.Errorf("limit want 2000, got %d", got.Limit)
	}
}

// TestListAgentUASamples_Kinds 断言排序、计数、时间与 rule/prefix/none 三类现场分类。
func TestListAgentUASamples_Kinds(t *testing.T) {
	srv, store, token, _ := newAgentUAServer(t)
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	seedAgentUASample(t, store, "codex/1.0", 1, base)
	seedAgentUASample(t, store, "UnknownTool/1.0 (Linux)", 2, base.Add(time.Minute))
	seedAgentUASample(t, store, "/1.0", 3, base.Add(2*time.Minute))

	got, body := getAgentUASamples(t, srv, token)
	if strings.Contains(string(body), `"samples":null`) {
		t.Errorf("samples must never be null, body: %s", body)
	}
	if len(got.Samples) != 3 {
		t.Fatalf("got %d samples, want 3, body: %s", len(got.Samples), body)
	}
	if got.RuleCount != 9 || got.Limit != 2000 {
		t.Errorf("rule_count/limit want 9/2000, got %d/%d", got.RuleCount, got.Limit)
	}
	// 排序：request_count DESC, last_seen_at DESC, id ASC。
	wantOrder := []string{"/1.0", "UnknownTool/1.0 (Linux)", "codex/1.0"}
	for i, ua := range wantOrder {
		if got.Samples[i].UserAgent != ua {
			t.Errorf("samples[%d].user_agent = %q, want %q", i, got.Samples[i].UserAgent, ua)
		}
	}
	byUA := sampleByUA(t, got)
	codex := byUA["codex/1.0"]
	if codex.RequestCount != 1 {
		t.Errorf("codex/1.0 request_count want 1, got %d", codex.RequestCount)
	}
	assertSampleTime(t, codex.FirstSeenAt, base)
	assertSampleTime(t, codex.LastSeenAt, base)
	assertSampleKind(t, codex, "codex", 0, "rule")

	unknown := byUA["UnknownTool/1.0 (Linux)"]
	if unknown.RequestCount != 2 {
		t.Errorf("UnknownTool request_count want 2, got %d", unknown.RequestCount)
	}
	assertSampleTime(t, unknown.FirstSeenAt, base.Add(time.Minute))
	assertSampleTime(t, unknown.LastSeenAt, base.Add(time.Minute))
	assertSampleKind(t, unknown, "unknowntool", 8, "prefix")

	slash := byUA["/1.0"]
	if slash.RequestCount != 3 {
		t.Errorf("/1.0 request_count want 3, got %d", slash.RequestCount)
	}
	assertSampleTime(t, slash.FirstSeenAt, base.Add(2*time.Minute))
	assertSampleTime(t, slash.LastSeenAt, base.Add(2*time.Minute))
	assertSampleKind(t, slash, "", -1, "none")
}

// TestListAgentUASamples_FallbackRuleIdentity 断言兜底分类按规则原文识别，与所在下标无关。
func TestListAgentUASamples_FallbackRuleIdentity(t *testing.T) {
	const codexRule = "(?i)^(codex)(?:[-_]|[/;(\\s]|$)"
	const dshRule = "(?i)^(dsh)(?:[-_]|[/;(\\s]|$)"

	t.Run("fallback moved to middle", func(t *testing.T) {
		srv, store, token, _ := newAgentUAServer(t)
		at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		seedAgentUASample(t, store, "UnknownTool/1.0 (Linux)", 1, at)
		seedAgentUASample(t, store, "codex/1.0", 1, at)
		saveAgentUARules(t, srv, token, []agentua.Rule{
			{Pattern: codexRule},
			{Pattern: agentua.DefaultCatchAllPattern},
			{Pattern: dshRule},
		})

		got, _ := getAgentUASamples(t, srv, token)
		if got.RuleCount != 3 {
			t.Errorf("rule_count want 3, got %d", got.RuleCount)
		}
		byUA := sampleByUA(t, got)
		// 兜底规则不在末位，仍按规则原文判为 prefix。
		assertSampleKind(t, byUA["UnknownTool/1.0 (Linux)"], "unknowntool", 1, "prefix")
		assertSampleKind(t, byUA["codex/1.0"], "codex", 0, "rule")
	})

	t.Run("fallback removed", func(t *testing.T) {
		srv, store, token, _ := newAgentUAServer(t)
		at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		seedAgentUASample(t, store, "UnknownTool/1.0 (Linux)", 1, at)
		seedAgentUASample(t, store, "codex/1.0", 1, at)
		saveAgentUARules(t, srv, token, []agentua.Rule{{Pattern: codexRule}})

		got, _ := getAgentUASamples(t, srv, token)
		if got.RuleCount != 1 {
			t.Errorf("rule_count want 1, got %d", got.RuleCount)
		}
		byUA := sampleByUA(t, got)
		assertSampleKind(t, byUA["UnknownTool/1.0 (Linux)"], "", -1, "none")
		assertSampleKind(t, byUA["codex/1.0"], "codex", 0, "rule")
	})
}

// TestListAgentUASamples_ClassificationFollowsReload 断言保存新规则后同一 UA 的分类立即变化。
func TestListAgentUASamples_ClassificationFollowsReload(t *testing.T) {
	srv, store, token, _ := newAgentUAServer(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	seedAgentUASample(t, store, "UnknownTool/1.0 (Linux)", 1, at)

	got, _ := getAgentUASamples(t, srv, token)
	assertSampleKind(t, sampleByUA(t, got)["UnknownTool/1.0 (Linux)"], "unknowntool", 8, "prefix")

	saveAgentUARules(t, srv, token, []agentua.Rule{
		{Pattern: "^UnknownTool/", Name: "unknown-tool"},
		{Pattern: agentua.DefaultCatchAllPattern},
	})

	got, _ = getAgentUASamples(t, srv, token)
	if got.RuleCount != 2 {
		t.Errorf("rule_count want 2 after reload, got %d", got.RuleCount)
	}
	assertSampleKind(t, sampleByUA(t, got)["UnknownTool/1.0 (Linux)"], "unknown-tool", 0, "rule")
}

// TestListAgentUASamples_NilEngine 断言未装配规则引擎时全为 none，规则数为 0。
func TestListAgentUASamples_NilEngine(t *testing.T) {
	srv, store, token := newNilAgentUAServer(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	seedAgentUASample(t, store, "codex/1.0", 1, at)
	seedAgentUASample(t, store, "UnknownTool/1.0 (Linux)", 1, at)
	seedAgentUASample(t, store, "/1.0", 1, at)

	got, body := getAgentUASamples(t, srv, token)
	if strings.Contains(string(body), `"samples":null`) {
		t.Errorf("samples must never be null, body: %s", body)
	}
	if len(got.Samples) != 3 {
		t.Fatalf("got %d samples, want 3, body: %s", len(got.Samples), body)
	}
	if got.RuleCount != 0 || got.Limit != 2000 {
		t.Errorf("rule_count/limit want 0/2000, got %d/%d", got.RuleCount, got.Limit)
	}
	for _, item := range got.Samples {
		assertSampleKind(t, item, "", -1, "none")
	}
}
