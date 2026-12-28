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

package agentcontext

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestStripSkillMarkup(t *testing.T) {
	disabled := map[string]struct{}{"alpha": {}}
	cases := []struct {
		name     string
		text     string
		disabled map[string]struct{}
		want     string
		changed  bool
	}{
		{
			name:     "removes matching directory entry line",
			text:     "<available_skills>\n- `alpha`: desc alpha\n- `beta`: desc beta\n</available_skills>",
			disabled: disabled,
			want:     "<available_skills>\n- `beta`: desc beta\n</available_skills>",
			changed:  true,
		},
		{
			name:     "removes matching skill element",
			text:     "<available_skills>\n<skill><name>alpha</name><location>/x</location></skill>\n<skill><name>beta</name><location>/y</location></skill>\n</available_skills>",
			disabled: disabled,
			want:     "<available_skills>\n<skill><name>beta</name><location>/y</location></skill>\n</available_skills>",
			changed:  true,
		},
		{
			name:     "removes matching skill content block",
			text:     "intro\n<skill_content name=\"alpha\">secret</skill_content>\n<skill_content name=\"beta\">keep</skill_content>\n",
			disabled: disabled,
			want:     "intro\n<skill_content name=\"beta\">keep</skill_content>\n",
			changed:  true,
		},
		{
			name:     "keeps unclosed skill content block",
			text:     "<skill_content name=\"alpha\">secret",
			disabled: disabled,
			want:     "<skill_content name=\"alpha\">secret",
			changed:  false,
		},
		{
			name:     "removes indented multiline skill content block",
			text:     "before\n  <skill_content name=\"alpha\">\n  secret\n  </skill_content>\n  <skill_content name=\"beta\">\n  keep\n  </skill_content>\nafter\n",
			disabled: disabled,
			want:     "before\n  <skill_content name=\"beta\">\n  keep\n  </skill_content>\nafter\n",
			changed:  true,
		},
		{
			name:     "keeps entries outside available skills block",
			text:     "- `alpha`: desc alpha\nplain mention alpha",
			disabled: disabled,
			want:     "- `alpha`: desc alpha\nplain mention alpha",
			changed:  false,
		},
		{
			name:     "keeps unclosed available skills block",
			text:     "<available_skills>\n- `alpha`: desc alpha\n",
			disabled: disabled,
			want:     "<available_skills>\n- `alpha`: desc alpha\n",
			changed:  false,
		},
		{
			name:     "matches disabled name exactly",
			text:     "<available_skills>\n- `Alpha`: desc alpha\n</available_skills>",
			disabled: disabled,
			want:     "<available_skills>\n- `Alpha`: desc alpha\n</available_skills>",
			changed:  false,
		},
		{
			name:     "keeps markup when nothing disabled",
			text:     "<available_skills>\n- `alpha`: desc alpha\n</available_skills>\n<skill_content name=\"alpha\">secret</skill_content>",
			disabled: map[string]struct{}{},
			want:     "<available_skills>\n- `alpha`: desc alpha\n</available_skills>\n<skill_content name=\"alpha\">secret</skill_content>",
			changed:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := stripSkillMarkup(tc.text, tc.disabled)
			if got != tc.want || changed != tc.changed {
				t.Fatalf("stripSkillMarkup() = (%q, %v), want (%q, %v)", got, changed, tc.want, tc.changed)
			}
		})
	}
}

func TestStripSkillMarkupMalformedRepetition(t *testing.T) {
	disabled := map[string]struct{}{"alpha": {}}
	cases := []struct {
		name string
		text string
	}{
		{
			name: "repeated malformed skill_content openings",
			text: strings.Repeat("<skill_content x", 500000),
		},
		{
			name: "repeated malformed skill elements in directory",
			text: "<available_skills>" + strings.Repeat("<skill x", 500000) + "</available_skills>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			got, changed := stripSkillMarkup(tc.text, disabled)
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Fatalf("stripSkillMarkup took %s, want under 1s", elapsed)
			}
			if changed {
				t.Fatal("stripSkillMarkup changed malformed markup")
			}
			if got != tc.text {
				t.Fatal("stripSkillMarkup returned different malformed markup")
			}
		})
	}
}

func TestStripSkillMarkupLogsMalformedWarningOnce(t *testing.T) {
	prev := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	text := strings.Repeat("<skill_content x", 50)
	got, changed := stripSkillMarkup(text, map[string]struct{}{"alpha": {}})
	if changed || got != text {
		t.Fatal("stripSkillMarkup should leave malformed markup unchanged")
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("warning lines = %d, want 1: %s", len(lines), buf.String())
	}
	var record struct {
		Level string `json:"level"`
		Msg   string `json:"msg"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("decode warning: %v", err)
	}
	if record.Level != "WARN" || !strings.Contains(record.Msg, "skill 标记") || record.Count <= 0 {
		t.Fatalf("warning record = %+v, want WARN with skill marker message and count", record)
	}
}
