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

// 本文件用同包白盒测试钉住 keyword 策略（关键字路由）：
// 描述字段（type=keyword_rules、required）、配置严格校验与规范化（去空白、丢空串、
// 大小写不敏感去重、保留首见大小写与规则顺序）、匹配语义（ASCII Unicode 词边界、
// 非 ASCII 与含空白子串、标点边界）、候选顺序决定胜者、未知目标跳过、
// 单候选短路、只认 LatestAsk（不读 SystemPrompt/LastUser，chat reminder 已剥离，
// 非 chat 入口无人类输入）。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"aigate/internal/model"
)

func TestKeywordStrategyDescribe(t *testing.T) {
	d := keywordStrategy{}.Describe()
	if d.Name != "keyword" || d.Title != "Keyword routing" || d.Category != StrategyCategoryAuto {
		t.Fatalf("descriptor = %+v, want name=keyword title=Keyword routing category=auto", d)
	}
	if len(d.Fields) != 1 {
		t.Fatalf("fields = %+v, want exactly one rules field", d.Fields)
	}
	f := d.Fields[0]
	if f.Key != "rules" || f.Type != "keyword_rules" || f.Title != "Keyword rules" || !f.Required {
		t.Fatalf("rules field = %+v, want key=rules type=keyword_rules title=Keyword rules required", f)
	}
	if f.Description != "Rules mapping keywords to candidate upstreams; evaluated against the latest human message." {
		t.Fatalf("rules description = %q", f.Description)
	}
}

func TestKeywordValidateConfig(t *testing.T) {
	s := keywordStrategy{}

	t.Run("normalizes keywords", func(t *testing.T) {
		raw := `{"rules":[{"keywords":["  Refund "," refund ",""],"provider_model_id":2},` +
			`{"keywords":["退款","  "],"provider_model_id":3}]}`
		got, err := s.ValidateConfig(context.Background(), raw)
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		var cfg keywordConfig
		if err := json.Unmarshal(got, &cfg); err != nil {
			t.Fatalf("decode normalized config: %v", err)
		}
		if len(cfg.Rules) != 2 {
			t.Fatalf("rules = %+v, want 2 rules in original order", cfg.Rules)
		}
		want0 := []string{"Refund"}
		if strings.Join(cfg.Rules[0].Keywords, ",") != strings.Join(want0, ",") {
			t.Fatalf("rule 0 keywords = %v, want %v", cfg.Rules[0].Keywords, want0)
		}
		if cfg.Rules[0].ProviderModelID != 2 {
			t.Fatalf("rule 0 provider_model_id = %d, want 2", cfg.Rules[0].ProviderModelID)
		}
		if cfg.Rules[1].ProviderModelID != 3 || len(cfg.Rules[1].Keywords) != 1 || cfg.Rules[1].Keywords[0] != "退款" {
			t.Fatalf("rule 1 = %+v, want keywords=[退款] provider_model_id=3", cfg.Rules[1])
		}
		if !strings.Contains(string(got), `"keywords":["Refund"]`) {
			t.Fatalf("normalized config = %s, want trimmed and deduplicated keywords", got)
		}
	})

	t.Run("rejects invalid configs", func(t *testing.T) {
		cases := []struct {
			name     string
			raw      string
			contains string
		}{
			{"missing rules", `{}`, "rules"},
			{"empty config", ``, "rules"},
			{"empty rules array", `{"rules":[]}`, "rules"},
			{"null rules", `{"rules":null}`, "rules"},
			{"rule without keywords", `{"rules":[{"provider_model_id":2}]}`, "keywords"},
			{"rule with empty keywords", `{"rules":[{"keywords":[],"provider_model_id":2}]}`, "keywords"},
			{"rule with blank keyword only", `{"rules":[{"keywords":["  "],"provider_model_id":2}]}`, "keywords"},
			{"rule with empty string keyword", `{"rules":[{"keywords":[""],"provider_model_id":2}]}`, "keywords"},
			{"zero provider_model_id", `{"rules":[{"keywords":["a"],"provider_model_id":0}]}`, "provider_model_id"},
			{"missing provider_model_id", `{"rules":[{"keywords":["a"]}]}`, "provider_model_id"},
			{"top-level unknown field", `{"rules":[{"keywords":["a"],"provider_model_id":2}],"bogus":1}`, "unknown field"},
			{"rule unknown field", `{"rules":[{"keywords":["a"],"provider_model_id":2,"bogus":1}]}`, "unknown field"},
			{"rule not an object", `{"rules":["a"]}`, "must be a JSON object"},
			{"rules not an array", `{"rules":"x"}`, ""},
			{"null rule", `{"rules":[null]}`, "must be a JSON object"},
			{"literal null", `null`, "JSON object"},
			{"top-level array", `[]`, ""},
			{"top-level string", `"x"`, ""},
			{"trailing data", `{"rules":[{"keywords":["a"],"provider_model_id":2}]} {}`, "unexpected data"},
			{"malformed", `{not json`, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := s.ValidateConfig(context.Background(), tc.raw)
				if err == nil {
					t.Fatalf("ValidateConfig(%q) = %s, want error", tc.raw, got)
				}
				if !strings.HasPrefix(err.Error(), "invalid config:") {
					t.Fatalf("error = %q, want prefix %q", err.Error(), "invalid config:")
				}
				if tc.contains != "" && !strings.Contains(err.Error(), tc.contains) {
					t.Fatalf("error = %q, want it to contain %q", err.Error(), tc.contains)
				}
			})
		}
	})
}

// keywordCandidates 是 keyword 策略用例的公共候选集：id 1 priority 0，id 2 priority 1。
func keywordCandidates() []model.Candidate {
	return []model.Candidate{
		{ProviderModelID: 1, ModelID: "first", Priority: 0},
		{ProviderModelID: 2, ModelID: "second", Priority: 1},
	}
}

// keywordRuleConfig 构造一条规则（目标候选 2、给定关键字）的配置 JSON。
func keywordRuleConfig(keyword string, targetID uint) json.RawMessage {
	return json.RawMessage(`{"rules":[{"keywords":["` + keyword + `"],"provider_model_id":` +
		uintString(targetID) + `}]}`)
}

// uintString 是测试里拼 JSON 的十进制转换。
func uintString(v uint) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestKeywordSelectMatchSemantics(t *testing.T) {
	cases := []struct {
		name    string
		keyword string
		ask     string
		match   bool
	}{
		{"api word hit", "api", "use the api now", true},
		{"api not in word", "api", "capital of france", false},
		{"api unicode boundary", "api", "中文api中文", false},
		{"api followed by digit", "api", "api2", false},
		{"api followed by underscore", "api", "api_x", false},
		{"api preceded by letter", "api", "xapi", false},
		{"api followed by hyphen", "api", "api-foo", true},
		{"api preceded by hyphen", "api", "x-api", true},
		{"c++ punctuation boundary", "c++", "write c++ code", true},
		{"dotnet punctuation boundary", ".net", "use .net now", true},
		{"a+b metachar literal", "a+b", "1 a+b 2", true},
		{"chinese substring", "代码", "请帮我优化代码", true},
		{"phrase with space", "step by step", "explain step by step", true},
		{"non-ascii case insensitive", "ПРИВЕТ", "привет мир", true},
		{"case insensitive", "todo", "TODO list", true},
		{"empty keyword never matches", "", "anything", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := RouteInput{
				Candidates: keywordCandidates(),
				Request:    RequestShape{LatestAsk: tc.ask},
			}
			res, err := keywordStrategy{}.Select(context.Background(), keywordRuleConfig(tc.keyword, 2), in, StrategyDeps{})
			if err != nil {
				t.Fatalf("Select: %v", err)
			}
			if tc.match {
				if res.ProviderModelID != 2 || res.Cause != "keyword_match" {
					t.Fatalf("result = %+v, want id=2 cause=keyword_match", res)
				}
				if res.Detail["keyword"] != tc.keyword {
					t.Fatalf("Detail[keyword] = %v, want original keyword %q", res.Detail["keyword"], tc.keyword)
				}
			} else {
				if res.ProviderModelID != 1 || res.Cause != "keyword_no_match" {
					t.Fatalf("result = %+v, want id=1 cause=keyword_no_match", res)
				}
				if res.Detail != nil {
					t.Fatalf("Detail = %+v, want nil on no match", res.Detail)
				}
			}
		})
	}
}

func TestKeywordSelectCandidatePriorityWins(t *testing.T) {
	cfg := json.RawMessage(`{"rules":[` +
		`{"keywords":["refund"],"provider_model_id":2},` +
		`{"keywords":["refund"],"provider_model_id":1}]}`)
	in := RouteInput{
		Candidates: keywordCandidates(),
		Request:    RequestShape{LatestAsk: "please refund my order"},
	}
	res, err := keywordStrategy{}.Select(context.Background(), cfg, in, StrategyDeps{})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 1 || res.Cause != "keyword_match" {
		t.Fatalf("result = %+v, want id=1 cause=keyword_match (first candidate in candidate order wins)", res)
	}
	if res.Detail["keyword"] != "refund" {
		t.Fatalf("Detail[keyword] = %v, want refund", res.Detail["keyword"])
	}
}

func TestKeywordSelectSkipsUnknownTarget(t *testing.T) {
	t.Run("only unknown target", func(t *testing.T) {
		in := RouteInput{
			Candidates: keywordCandidates(),
			Request:    RequestShape{LatestAsk: "please refund my order"},
		}
		res, err := keywordStrategy{}.Select(context.Background(), keywordRuleConfig("refund", 99), in, StrategyDeps{})
		if err != nil {
			t.Fatalf("Select: %v", err)
		}
		if res.ProviderModelID != 1 || res.Cause != "keyword_no_match" {
			t.Fatalf("result = %+v, want id=1 cause=keyword_no_match", res)
		}
	})

	t.Run("unknown target ignored, known target matches", func(t *testing.T) {
		cfg := json.RawMessage(`{"rules":[` +
			`{"keywords":["refund"],"provider_model_id":99},` +
			`{"keywords":["refund"],"provider_model_id":2}]}`)
		in := RouteInput{
			Candidates: keywordCandidates(),
			Request:    RequestShape{LatestAsk: "please refund my order"},
		}
		res, err := keywordStrategy{}.Select(context.Background(), cfg, in, StrategyDeps{})
		if err != nil {
			t.Fatalf("Select: %v", err)
		}
		if res.ProviderModelID != 2 || res.Cause != "keyword_match" {
			t.Fatalf("result = %+v, want id=2 cause=keyword_match", res)
		}
	})
}

func TestKeywordSelectSingleCandidate(t *testing.T) {
	in := RouteInput{
		Candidates: []model.Candidate{{ProviderModelID: 1, ModelID: "first"}},
		Request:    RequestShape{LatestAsk: "please refund my order"},
	}
	res, err := keywordStrategy{}.Select(context.Background(), keywordRuleConfig("refund", 2), in, StrategyDeps{})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 1 || res.Cause != "single_candidate" {
		t.Fatalf("result = %+v, want id=1 cause=single_candidate", res)
	}
}

func TestKeywordSelectIgnoresSystemPromptAndRequiresLatestAsk(t *testing.T) {
	t.Run("only LatestAsk counts", func(t *testing.T) {
		in := RouteInput{
			Candidates: keywordCandidates(),
			Request: RequestShape{
				SystemPrompt: "refund",
				LastUser:     "refund",
				LatestAsk:    "",
			},
		}
		res, err := keywordStrategy{}.Select(context.Background(), keywordRuleConfig("refund", 2), in, StrategyDeps{})
		if err != nil {
			t.Fatalf("Select: %v", err)
		}
		if res.ProviderModelID != 1 || res.Cause != "keyword_no_match" {
			t.Fatalf("result = %+v, want id=1 cause=keyword_no_match", res)
		}
	})

	t.Run("chat reminder stripped from LatestAsk", func(t *testing.T) {
		body := map[string]any{
			"messages": []any{map[string]any{
				"role":    "user",
				"content": "<system-reminder>refund</system-reminder>real text",
			}},
		}
		shape := requestShapeForKind(body, KindChat)
		in := RouteInput{Candidates: keywordCandidates(), Request: shape}
		res, err := keywordStrategy{}.Select(context.Background(), keywordRuleConfig("refund", 2), in, StrategyDeps{})
		if err != nil {
			t.Fatalf("Select: %v", err)
		}
		if res.ProviderModelID != 1 || res.Cause != "keyword_no_match" {
			t.Fatalf("result = %+v, want id=1 cause=keyword_no_match (reminder must be stripped)", res)
		}
	})

	t.Run("rerank entry has no LatestAsk", func(t *testing.T) {
		shape := requestShapeForKind(map[string]any{"query": "refund"}, KindRerank)
		if shape.LatestAsk != "" {
			t.Fatalf("rerank LatestAsk = %q, want empty", shape.LatestAsk)
		}
		in := RouteInput{Candidates: keywordCandidates(), Request: shape}
		res, err := keywordStrategy{}.Select(context.Background(), keywordRuleConfig("refund", 2), in, StrategyDeps{})
		if err != nil {
			t.Fatalf("Select: %v", err)
		}
		if res.ProviderModelID != 1 || res.Cause != "keyword_no_match" {
			t.Fatalf("result = %+v, want id=1 cause=keyword_no_match", res)
		}
	})
}

func TestKeywordStrategyDescribeCandidateSource(t *testing.T) {
	d := keywordStrategy{}.Describe()
	if d.CandidateSource != "derived" {
		t.Fatalf("candidate_source = %q, want derived", d.CandidateSource)
	}
}

func TestKeywordDeriveTargetsOrderAndDedupe(t *testing.T) {
	cfg := json.RawMessage(`{"rules":[` +
		`{"keywords":["a"],"provider_model_id":7},` +
		`{"keywords":["b"],"provider_model_id":3},` +
		`{"keywords":["c"],"provider_model_id":7},` +
		`{"keywords":["d"],"provider_model_id":5}]}`)
	got := keywordStrategy{}.DeriveTargets(cfg)
	if len(got) != 3 || got[0] != 7 || got[1] != 3 || got[2] != 5 {
		t.Fatalf("DeriveTargets = %v, want [7 3 5]", got)
	}
}
