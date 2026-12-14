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

package callback

// 本文件白盒断言共享配置解析器，锁死默认值、host 归一化、字段透传与校验边界。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// minimalLangfuseConfig 只含必填键，用于观察各可选字段的默认值。
const minimalLangfuseConfig = `{"public_key":"p","secret_key":"s"}`

func TestParseLangfuseConfigDefaults(t *testing.T) {
	cfg, err := parseLangfuseConfig(json.RawMessage(minimalLangfuseConfig))
	if err != nil {
		t.Fatalf("仅含必填键的配置应通过：%v", err)
	}
	if cfg.host != defaultLangfuseHost {
		t.Errorf("host = %q，want 默认 %q", cfg.host, defaultLangfuseHost)
	}
	if !cfg.logContent {
		t.Error("logContent 默认应为 true")
	}
	if cfg.timeout != 5*time.Second {
		t.Errorf("timeout = %v，want 5s", cfg.timeout)
	}
	if cfg.environment != "" {
		t.Errorf("environment = %q，want 空", cfg.environment)
	}
}

// TestParseLangfuseConfigRejectsEmptyConfig：public_key/secret_key 必填，{} 必须在启动阶段拒绝。
func TestParseLangfuseConfigRejectsEmptyConfig(t *testing.T) {
	_, err := parseLangfuseConfig(json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "public_key") {
		t.Fatalf("空配置应因缺 key 被拒，err = %v", err)
	}
}

func TestParseLangfuseConfigHostNormalization(t *testing.T) {
	cases := []struct{ name, host, want string }{
		{"trim spaces", "  https://x.example.com  ", "https://x.example.com"},
		{"trailing slash", "https://x.example.com/", "https://x.example.com"},
		{"trailing slashes", "https://x.example.com///", "https://x.example.com"},
		{"spaces and slash", "  https://x.example.com/  ", "https://x.example.com"},
		{"reverse proxy path", "https://x.example.com/langfuse/proxy", "https://x.example.com/langfuse/proxy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(`{"host":"` + tc.host + `","public_key":"p","secret_key":"s"}`)
			cfg, err := parseLangfuseConfig(raw)
			if err != nil {
				t.Fatalf("host %q 应通过：%v", tc.host, err)
			}
			if cfg.host != tc.want {
				t.Errorf("host = %q，want %q", cfg.host, tc.want)
			}
		})
	}
}

func TestParseLangfuseConfigFieldPassthrough(t *testing.T) {
	cfg, err := parseLangfuseConfig(json.RawMessage(`{
		"host":" https://x.example.com/prefix ",
		"public_key":" pk ",
		"secret_key":" sk ",
		"environment":" prod ",
		"log_content":false,
		"timeout":"250ms"
	}`))
	if err != nil {
		t.Fatalf("六字段配置应通过：%v", err)
	}
	if cfg.host != "https://x.example.com/prefix" {
		t.Errorf("host = %q", cfg.host)
	}
	if cfg.publicKey != "pk" || cfg.secretKey != "sk" {
		t.Errorf("key 应去空格：public=%q secret=%q", cfg.publicKey, cfg.secretKey)
	}
	if cfg.environment != "prod" {
		t.Errorf("environment = %q，want prod", cfg.environment)
	}
	if cfg.logContent {
		t.Error("log_content=false 应透传")
	}
	if cfg.timeout != 250*time.Millisecond {
		t.Errorf("timeout = %v，want 250ms", cfg.timeout)
	}
}

func TestParseLangfuseConfigRejectsUnknownField(t *testing.T) {
	_, err := parseLangfuseConfig(json.RawMessage(`{"public_key":"p","secret_key":"s","nope":1}`))
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("未知键应被 DisallowUnknownFields 拒绝，err = %v", err)
	}
}

func TestParseLangfuseConfigRejectsBadHostAndTimeout(t *testing.T) {
	cases := []struct{ name, cfg, want string }{
		{"host userinfo", `{"host":"https://pk:sk@x","public_key":"p","secret_key":"s"}`, "credentials"},
		{"host empty query", `{"host":"https://x?","public_key":"p","secret_key":"s"}`, "host"},
		{"host empty fragment", `{"host":"https://x#","public_key":"p","secret_key":"s"}`, "host"},
		{"zero timeout", `{"public_key":"p","secret_key":"s","timeout":"0s"}`, "timeout"},
		{"negative timeout", `{"public_key":"p","secret_key":"s","timeout":"-1s"}`, "timeout"},
		{"unparsable timeout", `{"public_key":"p","secret_key":"s","timeout":"3"}`, "timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseLangfuseConfig(json.RawMessage(tc.cfg))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v，want 含 %q", err, tc.want)
			}
		})
	}
}
