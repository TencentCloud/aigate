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

package agentua_test

import (
	"reflect"
	"strings"
	"testing"

	"aigate/internal/agentua"
)

func TestDecodeRulesValid(t *testing.T) {
	rules, err := agentua.DecodeRules([]byte(`[{"pattern":"^(codex)"}]`))
	if err != nil {
		t.Fatalf("DecodeRules() error = %v", err)
	}
	if len(rules) != 1 || rules[0].Name != "" {
		t.Fatalf("DecodeRules() = %+v, want one rule with empty name", rules)
	}

	rules, err = agentua.DecodeRules([]byte(`[{"pattern":"^codex","name":"codex"}]`))
	if err != nil {
		t.Fatalf("DecodeRules() error = %v", err)
	}
	if len(rules) != 1 || rules[0].Name != "codex" {
		t.Fatalf("DecodeRules() = %+v, want one rule named codex", rules)
	}

	rules, err = agentua.DecodeRules([]byte(`[]`))
	if err != nil {
		t.Fatalf("DecodeRules([]) error = %v", err)
	}
	if rules == nil || len(rules) != 0 {
		t.Fatalf("DecodeRules([]) = %#v, want non-nil empty slice", rules)
	}
}

func TestDecodeRulesInvalid(t *testing.T) {
	cases := []struct{ name, raw, wantErr string }{
		{"not array", `{}`, "agent_ua_rules must be a JSON array"},
		{"null", `null`, "agent_ua_rules must be a JSON array"},
		{"empty pattern", `[{"pattern":""}]`, "agent_ua_rules[0].pattern must not be empty"},
		{"space pattern", `[{"pattern":"   "}]`, "agent_ua_rules[0].pattern must not be empty"},
		{"bad regex", `[{"pattern":"("}]`, "agent_ua_rules[0].pattern is not a valid regular expression"},
		{"no group", `[{"pattern":"^codex"}]`, "a rule without name must contain exactly one capture group"},
		{"two groups", `[{"pattern":"^(a)(b)"}]`, "a rule without name must contain exactly one capture group"},
		{"fixed with group", `[{"pattern":"^(codex)","name":"codex"}]`, "a rule with a fixed name must not contain capture groups"},
		{"fixed bad name", `[{"pattern":"^codex","name":"Codex"}]`, "agent_ua_rules[0].name must be a canonical agent name"},
		{"fixed overlong", `[{"pattern":"^x","name":"` + strings.Repeat("a", 65) + `"}]`, "agent_ua_rules[0].name must be a canonical agent name"},
		{"unknown field", `[{"pattern":"^(codex)","unknown":1}]`, "unknown field"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := agentua.DecodeRules([]byte(tc.raw))
			if err == nil {
				t.Fatalf("DecodeRules(%s) error = nil, want error containing %q", tc.raw, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("DecodeRules(%s) error = %q, want error containing %q", tc.raw, err.Error(), tc.wantErr)
			}
		})
	}
}

func TestMarshalRules(t *testing.T) {
	if got := agentua.MarshalRules(nil); got != "[]" {
		t.Fatalf("MarshalRules(nil) = %q, want %q", got, "[]")
	}
	rules := []agentua.Rule{{Pattern: "^x"}, {Pattern: "^y", Name: "y"}}
	if got, want := agentua.MarshalRules(rules), `[{"pattern":"^x"},{"pattern":"^y","name":"y"}]`; got != want {
		t.Fatalf("MarshalRules() = %q, want %q", got, want)
	}
	valid := []agentua.Rule{{Pattern: "^(x)"}, {Pattern: "^y", Name: "y"}}
	decoded, err := agentua.DecodeRules([]byte(agentua.MarshalRules(valid)))
	if err != nil {
		t.Fatalf("DecodeRules() error = %v", err)
	}
	if !reflect.DeepEqual(decoded, valid) {
		t.Fatalf("round trip = %+v, want %+v", decoded, valid)
	}
}

func TestCanonicalName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Codex_CLI", "codex_cli"},
		{"foo@bar baz", "foobarbaz"},
		{"my.agent/1.0", "my.agent1.0"},
		{strings.Repeat("a", 70), strings.Repeat("a", 64)},
		{"", ""},
	}
	for _, tc := range cases {
		if got := agentua.CanonicalName(tc.in); got != tc.want {
			t.Errorf("CanonicalName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func compileRules(t *testing.T, raw string) *agentua.Rules {
	t.Helper()
	rules, err := agentua.DecodeRules([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeRules(%s) error = %v", raw, err)
	}
	compiled, err := agentua.CompileRules(rules)
	if err != nil {
		t.Fatalf("CompileRules(%s) error = %v", raw, err)
	}
	return compiled
}

func TestRulesParse(t *testing.T) {
	t.Run("capture rule has priority over fixed rule", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"^(foo)"},{"pattern":"^foo","name":"fixed"}]`)
		if got := rules.Parse("foo/1"); got != "foo" {
			t.Errorf("Parse(%q) = %q, want %q", "foo/1", got, "foo")
		}
	})
	t.Run("fixed rule has priority over capture rule", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"^foo","name":"fixed"},{"pattern":"^(foo)"}]`)
		if got := rules.Parse("foo/1"); got != "fixed" {
			t.Errorf("Parse(%q) = %q, want %q", "foo/1", got, "fixed")
		}
	})
	t.Run("empty capture continues to next rule", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"^cli(apple)?"},{"pattern":"^([^/;]+)"}]`)
		if got := rules.Parse("cli-1.0"); got != "cli-1.0" {
			t.Errorf("Parse(%q) = %q, want %q", "cli-1.0", got, "cli-1.0")
		}
	})
	t.Run("capture is canonicalized", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"^(.*)"}]`)
		if got := rules.Parse("  My.Agent@X/1  "); got != "my.agentx1" {
			t.Errorf("Parse(%q) = %q, want %q", "  My.Agent@X/1  ", got, "my.agentx1")
		}
		if got, want := rules.Parse(strings.Repeat("A", 70)), strings.Repeat("a", 64); got != want {
			t.Errorf("Parse(70 A) = %q, want %q", got, want)
		}
	})
	t.Run("user agent is trimmed", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"^(codex)"}]`)
		if got := rules.Parse(" codex/1"); got != "codex" {
			t.Errorf("Parse(%q) = %q, want %q", " codex/1", got, "codex")
		}
	})
	t.Run("fixed name rule ignores case", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"(?i)^codebuddy[-_ ]?ide","name":"codebuddy-ide"}]`)
		if got := rules.Parse("CodeBuddyIDE/2"); got != "codebuddy-ide" {
			t.Errorf("Parse(%q) = %q, want %q", "CodeBuddyIDE/2", got, "codebuddy-ide")
		}
	})
	t.Run("no match returns empty", func(t *testing.T) {
		rules := compileRules(t, `[{"pattern":"^(codex)"}]`)
		for _, ua := range []string{"curl/8.5.0", "", "   "} {
			if got := rules.Parse(ua); got != "" {
				t.Errorf("Parse(%q) = %q, want %q", ua, got, "")
			}
		}
	})
	t.Run("nil receiver returns empty", func(t *testing.T) {
		var r *agentua.Rules
		if got := r.Parse("x"); got != "" {
			t.Errorf("nil Parse(%q) = %q, want %q", "x", got, "")
		}
	})
}

// TestRulesMatch 覆盖命中结果带上规则下标与原始正则，以及未命中时的零值结果。
func TestRulesMatch(t *testing.T) {
	const codexPattern = "(?i)^(codex)(?:[-_]|[/;(\\s]|$)"
	raw := agentua.MarshalRules([]agentua.Rule{
		{Pattern: codexPattern},
		{Pattern: "^Keep/", Name: "keep"},
		{Pattern: agentua.DefaultCatchAllPattern},
	})
	rules, err := agentua.DecodeRules([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeRules(%s) error = %v", raw, err)
	}
	compiled, err := agentua.CompileRules(rules)
	if err != nil {
		t.Fatalf("CompileRules(%s) error = %v", raw, err)
	}

	cases := []struct {
		name string
		ua   string
		want agentua.MatchResult
	}{
		{"capture rule", "Codex/1.0", agentua.MatchResult{Name: "codex", RuleIndex: 0, Pattern: codexPattern}},
		{"fixed name rule", "Keep/1.0", agentua.MatchResult{Name: "keep", RuleIndex: 1, Pattern: "^Keep/"}},
		{"catch all", "Unknown/1.0 (Linux)", agentua.MatchResult{Name: "unknown", RuleIndex: 2, Pattern: agentua.DefaultCatchAllPattern}},
		{"empty", "", agentua.MatchResult{RuleIndex: -1}},
		{"spaces only", "   ", agentua.MatchResult{RuleIndex: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := compiled.Match(tc.ua); got != tc.want {
				t.Errorf("Match(%q) = %+v, want %+v", tc.ua, got, tc.want)
			}
		})
	}
}

// TestRulesMatch_ParseUnchanged 覆盖：Parse 与 Match 对默认规则既有用例的结果一致。
func TestRulesMatch_ParseUnchanged(t *testing.T) {
	rules := compileDefaultRules(t)
	// 与 defaults_test.go 的 TestDefaultRulesMatchLegacyCases 相同的 User-Agent 用例。
	uas := []string{
		"codex_cli_rs/0.55.0 (Ubuntu 24.04; x86_64) codex_cli_rs",
		"codex-tui/0.55.0 (Linux; x86_64)",
		"Codex_CLI/1.0",
		"deepseek-harness/0.9.1 (+https://github.com/deepseek-ai/deepseek-harness) dsh-profile/web",
		"dsh/1.0",
		"CLI/2.189.0 CodeBuddy/2.189.0",
		"CodeBuddy/2.185.0 CLI/2.185.0",
		"CodeBuddyIDE/5.0.0 CodeBuddy/2.188.1 Agent/CBC/0.2.0",
		"CodeBuddy/2.185.0",
		"codex_exec/0.175.0 (Linux Unknown; x86_64) codebuddy/1.122.1 (codex_exec; 0.175.0)",
		"codex-tui/0.175.0 (Linux Unknown; x86_64) codebuddy/1.122.1 (codex-tui; 0.175.0)",
		"CLI/2.0 SomethingElse/1.0",
		"WorkBuddy/5.11.3 WorkBuddy/5.11.3 CLI/2.176.0",
		"WorkBuddy",
		"cursor/0.42",
		"curl/8.5.0",
		"Go-http-client/1.1",
		"OpenAI/1.2",
		"bad product/1.0",
		"foo@bar/1",
		strings.Repeat("a", 80) + "/1",
		"",
		"   ",
		"/1.0",
		"(X11)",
		"codebuddy-ide/1.0 CLI/2.0",
	}
	for _, ua := range uas {
		t.Run(ua, func(t *testing.T) {
			if got, want := rules.Match(ua).Name, rules.Parse(ua); got != want {
				t.Errorf("Match(%q).Name = %q, Parse(%q) = %q", ua, got, ua, want)
			}
		})
	}
}
