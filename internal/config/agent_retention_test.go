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

package config_test

import (
	"strings"
	"testing"

	"aigate/internal/config"
)

// Agent 调用记录保留期默认 30 天（0 = 永久保留）。
func TestConfigAgentRetentionDefaults(t *testing.T) {
	t.Setenv("AIGATE_AGENT_CALL_RETENTION_DAYS", "")
	cfg, err := config.Load(nil)
	if err != nil {
		t.Fatalf("Load(nil) 失败：%v", err)
	}
	if cfg.AgentCallRetentionDays != 30 {
		t.Fatalf("默认 AgentCallRetentionDays = %d，want 30", cfg.AgentCallRetentionDays)
	}
}

// Agent 调用记录保留期遵循 flag > env > 默认。
func TestConfigAgentRetentionEnvAndFlag(t *testing.T) {
	t.Setenv("AIGATE_AGENT_CALL_RETENTION_DAYS", "90")
	cfg, err := config.Load(nil)
	if err != nil {
		t.Fatalf("Load(nil) 失败：%v", err)
	}
	if cfg.AgentCallRetentionDays != 90 {
		t.Fatalf("env 未生效：retention=%d", cfg.AgentCallRetentionDays)
	}

	cfg, err = config.Load([]string{"-agent-call-retention-days", "0"})
	if err != nil {
		t.Fatalf("Load(flags) 失败：%v", err)
	}
	if cfg.AgentCallRetentionDays != 0 {
		t.Fatalf("flag 未覆盖 env：retention=%d", cfg.AgentCallRetentionDays)
	}
}

// Agent 调用记录保留期与 MCP 共用上下界校验。
func TestConfigAgentRetentionValidation(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"negative", []string{"-agent-call-retention-days", "-1"}, "agent-call-retention-days must be >= 0"},
		{"just above bound", []string{"-agent-call-retention-days", "36501"}, "agent-call-retention-days must be <= 36500"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.Load(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Load(%v) err = %v，want 含 %q", tc.args, err, tc.wantSub)
			}
		})
	}
	cfg, err := config.Load([]string{"-agent-call-retention-days", "36500"})
	if err != nil {
		t.Fatalf("上界值未生效：%v", err)
	}
	if cfg.AgentCallRetentionDays != 36500 {
		t.Fatalf("上界值未生效：retention=%d", cfg.AgentCallRetentionDays)
	}
}
