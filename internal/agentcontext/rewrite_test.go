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

package agentcontext_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"aigate/internal/agentcontext"
)

func TestRewritePromptChat(t *testing.T) {
	body := map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "base"},
		map[string]any{"role": "developer", "content": "dev"},
		map[string]any{"role": "user", "content": "ask"},
		map[string]any{"role": "system", "content": "tail"},
	}}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
		UserMessageSuffix: "suffix",
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteChat, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	got, _ := json.Marshal(body)
	want := `{"messages":[{"content":"base","role":"system"},{"content":"dev\n\npolicy","role":"developer"},{"content":"ask\n\nsuffix","role":"user"},{"content":"tail","role":"system"}]}`
	if string(got) != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptChatSystemModes(t *testing.T) {
	cases := []struct {
		name string
		mode string
		text string
		body map[string]any
		want string
		ok   bool
	}{
		{
			name: "append prepends when no leading system",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{"messages": []any{
				map[string]any{"role": "user", "content": "ask"},
				map[string]any{"role": "system", "content": "tail"},
			}},
			want: `{"messages":[{"content":"policy","role":"system"},{"content":"ask","role":"user"},{"content":"tail","role":"system"}]}`,
			ok:   true,
		},
		{
			name: "append only targets leading contiguous systems",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{"messages": []any{
				map[string]any{"role": "user", "content": "ask"},
				map[string]any{"role": "system", "content": "mid"},
			}},
			want: `{"messages":[{"content":"policy","role":"system"},{"content":"ask","role":"user"},{"content":"mid","role":"system"}]}`,
			ok:   true,
		},
		{
			name: "replace removes only leading systems",
			mode: agentcontext.ModeReplace,
			text: "policy",
			body: map[string]any{"messages": []any{
				map[string]any{"role": "system", "content": "base"},
				map[string]any{"role": "developer", "content": "dev"},
				map[string]any{"role": "user", "content": "ask"},
				map[string]any{"role": "system", "content": "tail"},
			}},
			want: `{"messages":[{"content":"policy","role":"system"},{"content":"ask","role":"user"},{"content":"tail","role":"system"}]}`,
			ok:   true,
		},
		{
			name: "clear removes only leading systems",
			mode: agentcontext.ModeClear,
			body: map[string]any{"messages": []any{
				map[string]any{"role": "system", "content": "base"},
				map[string]any{"role": "developer", "content": "dev"},
				map[string]any{"role": "user", "content": "ask"},
				map[string]any{"role": "system", "content": "tail"},
			}},
			want: `{"messages":[{"content":"ask","role":"user"},{"content":"tail","role":"system"}]}`,
			ok:   true,
		},
		{
			name: "clear no-op without leading systems",
			mode: agentcontext.ModeClear,
			body: map[string]any{"messages": []any{
				map[string]any{"role": "user", "content": "ask"},
				map[string]any{"role": "system", "content": "mid"},
			}},
			want: `{"messages":[{"content":"ask","role":"user"},{"content":"mid","role":"system"}]}`,
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System: agentcontext.SystemPromptConfig{Mode: tc.mode, Text: tc.text},
			}}
			if got := agentcontext.RewritePrompt(agentcontext.RouteChat, tc.body, cfg); got != tc.ok {
				t.Fatalf("RewritePrompt = %v, want %v", got, tc.ok)
			}
			if got := marshalBody(t, tc.body); got != tc.want {
				t.Fatalf("body = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRewritePromptChatContentArrays(t *testing.T) {
	body := map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": []any{
			map[string]any{"type": "text", "text": "base"},
		}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "ask"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "x"}},
		}},
	}}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
		UserMessageSuffix: "suffix",
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteChat, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"messages":[{"content":[{"text":"base","type":"text"},{"text":"policy","type":"text"}],"role":"system"},{"content":[{"text":"ask","type":"text"},{"image_url":{"url":"x"},"type":"image_url"},{"text":"suffix","type":"text"}],"role":"user"}]}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptChatSuffixTargetsLastUser(t *testing.T) {
	body := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "first"},
		map[string]any{"role": "assistant", "content": "reply"},
		map[string]any{"role": "user", "content": "last"},
	}}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{UserMessageSuffix: "suffix"}}
	if !agentcontext.RewritePrompt(agentcontext.RouteChat, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"messages":[{"content":"first","role":"user"},{"content":"reply","role":"assistant"},{"content":"last\n\nsuffix","role":"user"}]}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptChatSkipSuffixWithoutUser(t *testing.T) {
	body := map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "base"},
		map[string]any{"role": "assistant", "content": "reply"},
	}}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
		UserMessageSuffix: "suffix",
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteChat, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"messages":[{"content":"base\n\npolicy","role":"system"},{"content":"reply","role":"assistant"}]}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptChatUnsupportedShapes(t *testing.T) {
	cases := []struct {
		name string
		cfg  agentcontext.Config
		body map[string]any
	}{
		{
			name: "missing messages",
			cfg: agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
				UserMessageSuffix: "suffix",
			}},
			body: map[string]any{},
		},
		{
			name: "messages not array",
			cfg: agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
				UserMessageSuffix: "suffix",
			}},
			body: map[string]any{"messages": "bad"},
		},
		{
			name: "system content unsupported",
			cfg: agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
				UserMessageSuffix: "suffix",
			}},
			body: map[string]any{"messages": []any{
				map[string]any{"role": "system", "content": 42},
			}},
		},
		{
			name: "user content unsupported",
			cfg: agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeKeep},
				UserMessageSuffix: "suffix",
			}},
			body: map[string]any{"messages": []any{
				map[string]any{"role": "user", "content": 42},
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := marshalBody(t, tc.body)
			if agentcontext.RewritePrompt(agentcontext.RouteChat, tc.body, tc.cfg) {
				t.Fatal("RewritePrompt returned true, want false")
			}
			if got := marshalBody(t, tc.body); got != before {
				t.Fatalf("body = %s, want unchanged %s", got, before)
			}
		})
	}
}

func TestRewritePromptAnthropicSystemString(t *testing.T) {
	body := map[string]any{
		"system": "base",
		"messages": []any{
			map[string]any{"role": "user", "content": "ask"},
			map[string]any{"role": "assistant", "content": "reply"},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "last"},
			}},
		},
	}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
		UserMessageSuffix: "suffix",
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteAnthropic, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"messages":[{"content":"ask","role":"user"},{"content":"reply","role":"assistant"},{"content":[{"text":"last","type":"text"},{"text":"suffix","type":"text"}],"role":"user"}],"system":"base\n\npolicy"}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptAnthropicSystemArray(t *testing.T) {
	body := map[string]any{
		"system": []any{
			map[string]any{"type": "text", "text": "first", "cache_control": map[string]any{"type": "ephemeral"}},
			map[string]any{"type": "text", "text": "second"},
		},
	}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System: agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteAnthropic, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"system":[{"cache_control":{"type":"ephemeral"},"text":"first","type":"text"},{"text":"second","type":"text"},{"text":"policy","type":"text"}]}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptAnthropicModes(t *testing.T) {
	cases := []struct {
		name string
		mode string
		text string
		body map[string]any
		want string
		ok   bool
	}{
		{
			name: "append missing system creates string",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{"messages": []any{}},
			want: `{"messages":[],"system":"policy"}`,
			ok:   true,
		},
		{
			name: "replace overwrites existing blocks",
			mode: agentcontext.ModeReplace,
			text: "policy",
			body: map[string]any{"system": []any{map[string]any{"type": "text", "text": "old"}}},
			want: `{"system":"policy"}`,
			ok:   true,
		},
		{
			name: "clear deletes system",
			mode: agentcontext.ModeClear,
			body: map[string]any{"system": "old", "messages": []any{}},
			want: `{"messages":[]}`,
			ok:   true,
		},
		{
			name: "clear missing system is no-op",
			mode: agentcontext.ModeClear,
			body: map[string]any{"messages": []any{}},
			want: `{"messages":[]}`,
			ok:   false,
		},
		{
			name: "append unsupported system type is no-op",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{"system": map[string]any{"text": "old"}},
			want: `{"system":{"text":"old"}}`,
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System: agentcontext.SystemPromptConfig{Mode: tc.mode, Text: tc.text},
			}}
			if got := agentcontext.RewritePrompt(agentcontext.RouteAnthropic, tc.body, cfg); got != tc.ok {
				t.Fatalf("RewritePrompt = %v, want %v", got, tc.ok)
			}
			if got := marshalBody(t, tc.body); got != tc.want {
				t.Fatalf("body = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRewritePromptAnthropicNoUser(t *testing.T) {
	body := map[string]any{
		"system":   "base",
		"messages": []any{map[string]any{"role": "assistant", "content": "reply"}},
	}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
		UserMessageSuffix: "suffix",
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteAnthropic, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"messages":[{"content":"reply","role":"assistant"}],"system":"base\n\npolicy"}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptResponsesInstructions(t *testing.T) {
	cases := []struct {
		name string
		mode string
		text string
		body map[string]any
		want string
		ok   bool
	}{
		{
			name: "append existing string",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{"instructions": "base"},
			want: `{"instructions":"base\n\npolicy"}`,
			ok:   true,
		},
		{
			name: "append missing creates string",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{},
			want: `{"instructions":"policy"}`,
			ok:   true,
		},
		{
			name: "replace overwrites",
			mode: agentcontext.ModeReplace,
			text: "policy",
			body: map[string]any{"instructions": "old"},
			want: `{"instructions":"policy"}`,
			ok:   true,
		},
		{
			name: "clear deletes",
			mode: agentcontext.ModeClear,
			body: map[string]any{"instructions": "old"},
			want: `{}`,
			ok:   true,
		},
		{
			name: "clear missing no-op",
			mode: agentcontext.ModeClear,
			body: map[string]any{},
			want: `{}`,
			ok:   false,
		},
		{
			name: "append unsupported type no-op",
			mode: agentcontext.ModeAppend,
			text: "policy",
			body: map[string]any{"instructions": []any{"old"}},
			want: `{"instructions":["old"]}`,
			ok:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
				System: agentcontext.SystemPromptConfig{Mode: tc.mode, Text: tc.text},
			}}
			if got := agentcontext.RewritePrompt(agentcontext.RouteResponses, tc.body, cfg); got != tc.ok {
				t.Fatalf("RewritePrompt = %v, want %v", got, tc.ok)
			}
			if got := marshalBody(t, tc.body); got != tc.want {
				t.Fatalf("body = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRewritePromptResponsesInputString(t *testing.T) {
	body := map[string]any{"input": "ask"}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{UserMessageSuffix: "suffix"}}
	if !agentcontext.RewritePrompt(agentcontext.RouteResponses, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"input":"ask\n\nsuffix"}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptResponsesInputItems(t *testing.T) {
	body := map[string]any{
		"instructions": "base",
		"input": []any{
			map[string]any{"role": "user", "content": "first"},
			map[string]any{"role": "assistant", "content": "reply"},
			map[string]any{"role": "user", "content": "last"},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": "tail"},
			}},
		},
	}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System:            agentcontext.SystemPromptConfig{Mode: agentcontext.ModeAppend, Text: "policy"},
		UserMessageSuffix: "suffix",
	}}
	if !agentcontext.RewritePrompt(agentcontext.RouteResponses, body, cfg) {
		t.Fatal("RewritePrompt returned false, want true")
	}
	want := `{"input":[{"content":"first","role":"user"},{"content":"reply","role":"assistant"},{"content":"last","role":"user"},{"content":[{"text":"tail","type":"input_text"},{"text":"suffix","type":"input_text"}],"role":"user"}],"instructions":"base\n\npolicy"}`
	if got := marshalBody(t, body); got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestRewritePromptResponsesNoTargets(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
	}{
		{name: "no user items", body: map[string]any{"input": []any{
			map[string]any{"role": "assistant", "content": "reply"},
		}}},
		{name: "input unsupported", body: map[string]any{"input": 42}},
		{name: "user content unsupported", body: map[string]any{"input": []any{
			map[string]any{"role": "user", "content": 42},
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{UserMessageSuffix: "suffix"}}
			before := marshalBody(t, tc.body)
			if agentcontext.RewritePrompt(agentcontext.RouteResponses, tc.body, cfg) {
				t.Fatal("RewritePrompt returned true, want false")
			}
			if got := marshalBody(t, tc.body); got != before {
				t.Fatalf("body = %s, want unchanged %s", got, before)
			}
		})
	}
}

func TestRewritePromptNoOpAndUnknownRoute(t *testing.T) {
	body := map[string]any{
		"messages": []any{map[string]any{"role": "system", "content": "base"}},
	}
	before := marshalBody(t, body)
	if agentcontext.RewritePrompt(agentcontext.RouteChat, body, agentcontext.Config{}) {
		t.Fatal("zero config should not rewrite")
	}
	if got := marshalBody(t, body); got != before {
		t.Fatalf("body = %s, want unchanged %s", got, before)
	}
	cfg := agentcontext.Config{Prompt: agentcontext.PromptConfig{
		System: agentcontext.SystemPromptConfig{Mode: agentcontext.ModeKeep, Text: "ignored"},
	}}
	if agentcontext.RewritePrompt(agentcontext.RouteChat, body, cfg) {
		t.Fatal("ModeKeep should not rewrite")
	}
	if agentcontext.RewritePrompt("unknown", body, agentcontext.Config{
		Prompt: agentcontext.PromptConfig{UserMessageSuffix: "suffix"},
	}) {
		t.Fatal("unknown route should not rewrite")
	}
	if got := marshalBody(t, body); got != before {
		t.Fatalf("body = %s, want unchanged %s", got, before)
	}
	if agentcontext.RewritePrompt(agentcontext.RouteChat, nil, agentcontext.Config{
		Prompt: agentcontext.PromptConfig{UserMessageSuffix: "suffix"},
	}) {
		t.Fatal("nil body should not rewrite")
	}
}

func TestParseConfig(t *testing.T) {
	cfg, err := agentcontext.ParseConfig(`{"prompt":{"system":{"mode":"append","text":"policy"},"user_message_suffix":"suffix"}}`)
	if err != nil {
		t.Fatalf("ParseConfig returned error: %v", err)
	}
	if cfg.Prompt.System.Mode != agentcontext.ModeAppend || cfg.Prompt.System.Text != "policy" || cfg.Prompt.UserMessageSuffix != "suffix" {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	cfg, err = agentcontext.ParseConfig(`{"prompt":{"system":{}}}`)
	if err != nil {
		t.Fatalf("ParseConfig default mode returned error: %v", err)
	}
	if cfg.Prompt.System.Mode != agentcontext.ModeKeep {
		t.Fatalf("default mode = %q, want %q", cfg.Prompt.System.Mode, agentcontext.ModeKeep)
	}

	cfg, err = agentcontext.ParseConfig(`{}`)
	if err != nil {
		t.Fatalf("ParseConfig empty object returned error: %v", err)
	}
	if cfg.Prompt.System.Mode != agentcontext.ModeKeep {
		t.Fatalf("empty object mode = %q, want %q", cfg.Prompt.System.Mode, agentcontext.ModeKeep)
	}
	if cfg.Tools != nil || cfg.MCP != nil || cfg.Skills != nil {
		t.Fatalf("empty object tool config = (%+v, %+v, %+v), want nil fields", cfg.Tools, cfg.MCP, cfg.Skills)
	}

	cfg, err = agentcontext.ParseConfig(`{"prompt":{"system":{}}}`)
	if err != nil {
		t.Fatalf("ParseConfig prompt-only returned error: %v", err)
	}
	if cfg.Tools != nil || cfg.MCP != nil || cfg.Skills != nil {
		t.Fatalf("prompt-only tool config = (%+v, %+v, %+v), want nil fields", cfg.Tools, cfg.MCP, cfg.Skills)
	}

	cfg, err = agentcontext.ParseConfig(`{"tools":{"disabled":["exec","exec"]},"mcp":{"disabled_servers":["workchat"]},"skills":{"disabled":["alpha"]}}`)
	if err != nil {
		t.Fatalf("ParseConfig tool config returned error: %v", err)
	}
	if cfg.Tools == nil || !slices.Equal(cfg.Tools.Disabled, []string{"exec"}) {
		t.Fatalf("tools.disabled = %+v, want [exec]", cfg.Tools)
	}
	if cfg.MCP == nil || !slices.Equal(cfg.MCP.DisabledServers, []string{"workchat"}) {
		t.Fatalf("mcp.disabled_servers = %+v, want [workchat]", cfg.MCP)
	}
	if cfg.Skills == nil || !slices.Equal(cfg.Skills.Disabled, []string{"alpha"}) {
		t.Fatalf("skills.disabled = %+v, want [alpha]", cfg.Skills)
	}

	cfg, err = agentcontext.ParseConfig(`{"tools":{"disabled":["exec","shell","exec","apply"]},"mcp":{"disabled_servers":["workchat","files","workchat"]},"skills":{"disabled":["alpha","beta","alpha"]}}`)
	if err != nil {
		t.Fatalf("ParseConfig duplicate lists returned error: %v", err)
	}
	if !slices.Equal(cfg.Tools.Disabled, []string{"exec", "shell", "apply"}) {
		t.Fatalf("tools.disabled order = %v, want [exec shell apply]", cfg.Tools.Disabled)
	}
	if !slices.Equal(cfg.MCP.DisabledServers, []string{"workchat", "files"}) {
		t.Fatalf("mcp.disabled_servers order = %v, want [workchat files]", cfg.MCP.DisabledServers)
	}
	if !slices.Equal(cfg.Skills.Disabled, []string{"alpha", "beta"}) {
		t.Fatalf("skills.disabled order = %v, want [alpha beta]", cfg.Skills.Disabled)
	}

	cfg, err = agentcontext.ParseConfig(`{"tools":{"disabled":[" exec ","exec","  shell "]},"mcp":{"disabled_servers":[" workchat "]},"skills":{"disabled":[" alpha "]}}`)
	if err != nil {
		t.Fatalf("ParseConfig padded lists returned error: %v", err)
	}
	if !slices.Equal(cfg.Tools.Disabled, []string{"exec", "shell"}) {
		t.Fatalf("padded tools.disabled = %v, want [exec shell]", cfg.Tools.Disabled)
	}
	if !slices.Equal(cfg.MCP.DisabledServers, []string{"workchat"}) {
		t.Fatalf("padded mcp.disabled_servers = %v, want [workchat]", cfg.MCP.DisabledServers)
	}
	if !slices.Equal(cfg.Skills.Disabled, []string{"alpha"}) {
		t.Fatalf("padded skills.disabled = %v, want [alpha]", cfg.Skills.Disabled)
	}
}

func TestParseConfigErrors(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{name: "empty", raw: ``},
		{name: "malformed", raw: `{"prompt":`},
		{name: "null", raw: `null`},
		{name: "unknown top-level field", raw: `{"prompt":{},"unknown":{}}`},
		{name: "unknown prompt field", raw: `{"prompt":{"tools":{}}}`},
		{name: "unknown system field", raw: `{"prompt":{"system":{"mode":"keep","extra":"x"}}}`},
		{name: "unknown tools field", raw: `{"tools":{"disabled":[],"extra":true}}`},
		{name: "unknown mcp field", raw: `{"mcp":{"disabled_servers":[],"extra":true}}`},
		{name: "unknown skills field", raw: `{"skills":{"extra":true}}`},
		{name: "invalid mode", raw: `{"prompt":{"system":{"mode":"prepend"}}}`},
		{name: "append missing text", raw: `{"prompt":{"system":{"mode":"append"}}}`},
		{name: "replace missing text", raw: `{"prompt":{"system":{"mode":"replace","text":""}}}`},
		{name: "keep with text", raw: `{"prompt":{"system":{"mode":"keep","text":"x"}}}`},
		{name: "clear with text", raw: `{"prompt":{"system":{"mode":"clear","text":"x"}}}`},
		{name: "trailing data", raw: `{} {}`},
		{name: "empty tools entry", raw: `{"tools":{"disabled":["exec","exec",""]}}`, wantErr: "empty"},
		{name: "empty mcp server", raw: `{"mcp":{"disabled_servers":[""]}}`, wantErr: "empty"},
		{name: "empty skill", raw: `{"skills":{"disabled":["alpha",""]}}`, wantErr: "empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := agentcontext.ParseConfig(tc.raw)
			if err == nil {
				t.Fatalf("ParseConfig(%q) returned nil error", tc.raw)
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ParseConfig(%q) error = %q, want mention of %q", tc.raw, err.Error(), tc.wantErr)
			}
		})
	}

	for _, raw := range []string{
		`{"prompt":{"system":{"mode":"keep"}}}`,
		`{"prompt":{"system":{"mode":"clear"}}}`,
	} {
		if _, err := agentcontext.ParseConfig(raw); err != nil {
			t.Fatalf("ParseConfig(%q) returned error: %v", raw, err)
		}
	}
}

func TestValidateAgentID(t *testing.T) {
	valid := []string{"", "codex", "codebuddy-code", "codebuddy-ide", "dsh", "deepseek-harness", "workbuddy", "cursor", "my-agent", strings.Repeat("a", 64)}
	for _, agent := range valid {
		if err := agentcontext.ValidateAgentID(agent); err != nil {
			t.Errorf("ValidateAgentID(%q) returned error: %v", agent, err)
		}
	}
	invalid := []string{"Codex", "codex/1.0", "codex_cli_rs/1.0", "foo@bar", "foo bar", strings.Repeat("a", 65)}
	for _, agent := range invalid {
		if err := agentcontext.ValidateAgentID(agent); err == nil {
			t.Errorf("ValidateAgentID(%q) returned nil error", agent)
		}
	}
}

func marshalBody(t *testing.T, body map[string]any) string {
	t.Helper()
	got, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(got)
}
