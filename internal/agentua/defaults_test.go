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
	"strings"
	"testing"

	"aigate/internal/agentua"
)

func compileDefaultRules(t *testing.T) *agentua.Rules {
	t.Helper()
	rules, err := agentua.DecodeRules(agentua.DefaultRulesJSON())
	if err != nil {
		t.Fatalf("DecodeRules(DefaultRulesJSON()) error = %v", err)
	}
	compiled, err := agentua.CompileRules(rules)
	if err != nil {
		t.Fatalf("CompileRules(DefaultRulesJSON()) error = %v", err)
	}
	return compiled
}

func TestDefaultRulesLoad(t *testing.T) {
	rules, err := agentua.DecodeRules(agentua.DefaultRulesJSON())
	if err != nil {
		t.Fatalf("DecodeRules(DefaultRulesJSON()) error = %v", err)
	}
	if len(rules) == 0 {
		t.Fatalf("DefaultRulesJSON() decoded to no rules")
	}
	if _, err := agentua.CompileRules(rules); err != nil {
		t.Fatalf("CompileRules(DefaultRulesJSON()) error = %v", err)
	}
}

func TestDefaultRulesMatchLegacyCases(t *testing.T) {
	cases := []struct {
		name string
		ua   string
		want string
	}{
		{name: "codex_cli_rs", ua: "codex_cli_rs/0.55.0 (Ubuntu 24.04; x86_64) codex_cli_rs", want: "codex"},
		{name: "codex-tui", ua: "codex-tui/0.55.0 (Linux; x86_64)", want: "codex"},
		{name: "Codex_CLI", ua: "Codex_CLI/1.0", want: "codex"},
		{name: "deepseek-harness", ua: "deepseek-harness/0.9.1 (+https://github.com/deepseek-ai/deepseek-harness) dsh-profile/web", want: "dsh"},
		{name: "dsh", ua: "dsh/1.0", want: "dsh"},
		{name: "codebuddy cli", ua: "CLI/2.189.0 CodeBuddy/2.189.0", want: "codebuddy-code"},
		{name: "codebuddy cli reversed tokens", ua: "CodeBuddy/2.185.0 CLI/2.185.0", want: "codebuddy-code"},
		{name: "codebuddy ide", ua: "CodeBuddyIDE/5.0.0 CodeBuddy/2.188.1 Agent/CBC/0.2.0", want: "codebuddy-ide"},
		{name: "codebuddy plain", ua: "CodeBuddy/2.185.0", want: "codebuddy-ide"},
		{name: "codex with codebuddy token", ua: "codex_exec/0.175.0 (Linux Unknown; x86_64) codebuddy/1.122.1 (codex_exec; 0.175.0)", want: "codex"},
		{name: "codex tui with codebuddy token", ua: "codex-tui/0.175.0 (Linux Unknown; x86_64) codebuddy/1.122.1 (codex-tui; 0.175.0)", want: "codex"},
		{name: "cli without codebuddy", ua: "CLI/2.0 SomethingElse/1.0", want: "cli"},
		{name: "workbuddy", ua: "WorkBuddy/5.11.3 WorkBuddy/5.11.3 CLI/2.176.0", want: "workbuddy"},
		{name: "workbuddy bare", ua: "WorkBuddy", want: "workbuddy"},
		{name: "cursor", ua: "cursor/0.42", want: "cursor"},
		{name: "curl", ua: "curl/8.5.0", want: "curl"},
		{name: "go-http-client", ua: "Go-http-client/1.1", want: "go-http-client"},
		{name: "openai", ua: "OpenAI/1.2", want: "openai"},
		{name: "bad product", ua: "bad product/1.0", want: "bad"},
		{name: "drop invalid token chars", ua: "foo@bar/1", want: "foobar"},
		{name: "truncate to 64 bytes", ua: strings.Repeat("a", 80) + "/1", want: strings.Repeat("a", 64)},
		{name: "empty", ua: "", want: ""},
		{name: "spaces only", ua: "   ", want: ""},
		{name: "no product", ua: "/1.0", want: ""},
		{name: "comment only", ua: "(X11)", want: ""},
		{name: "codebuddy ide with cli", ua: "codebuddy-ide/1.0 CLI/2.0", want: "codebuddy-ide"},
	}
	rules := compileDefaultRules(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rules.Parse(tc.ua); got != tc.want {
				t.Errorf("Parse(%q) = %q, want %q", tc.ua, got, tc.want)
			}
		})
	}
}

func TestDefaultRulesCanonicalIDs(t *testing.T) {
	cases := []struct{ ua, want string }{
		{"codex", "codex"},
		{"dsh", "dsh"},
		{"codebuddy-code", "codebuddy-code"},
		{"codebuddy-ide", "codebuddy-ide"},
		{"workbuddy", "workbuddy"},
		{"codebuddy-code/1.0", "codebuddy-code"},
		{"codebuddy-ide/1.0 CLI/2.0", "codebuddy-ide"},
	}
	rules := compileDefaultRules(t)
	for _, tc := range cases {
		t.Run(tc.ua, func(t *testing.T) {
			if got := rules.Parse(tc.ua); got != tc.want {
				t.Errorf("Parse(%q) = %q, want %q", tc.ua, got, tc.want)
			}
		})
	}
}
