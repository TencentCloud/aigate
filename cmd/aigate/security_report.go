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

package main

import (
	"log/slog"

	"aigate/internal/config"
	"aigate/internal/crypto"
	"aigate/internal/model"
)

// bootstrapOutcome 表示 bootstrapAdmin 对初始管理员采取的处置。
type bootstrapOutcome string

const (
	// bootstrapExisting 已存在管理员，跳过创建。
	bootstrapExisting bootstrapOutcome = "existing"
	// bootstrapConfigured 使用 -init-admin-token 指定的 token 创建。
	bootstrapConfigured bootstrapOutcome = "configured"
	// bootstrapGenerated 自动生成 token 创建并打印一次。
	bootstrapGenerated bootstrapOutcome = "generated"
)

// securityFinding 是启动安全自检的一项结论。
type securityFinding struct {
	Check string
	Warn  bool
	Attrs []any
}

// buildSecurityFindings 按固定顺序汇总启动安全自检结论：
// mode、encryption、ssrf、admin_bootstrap、逐列 secret_rows（扫描失败时仅一条错误告警）、risky_flags。
func buildSecurityFindings(
	cfg *config.Config,
	boot bootstrapOutcome,
	counts []model.SecretColumnCounts,
	countsErr error,
) []securityFinding {
	enabled := crypto.Enabled()
	encryptionAttrs := []any{
		"enabled", enabled,
		"key_id", crypto.KeyID(),
		"previous_key_id", crypto.PreviousKeyID(),
	}
	if crypto.PreviousKeyID() != "" {
		// 旧密钥在场时启动即会运行后台轮换，提示运维等待完成后再移除旧密钥。
		encryptionAttrs = append(encryptionAttrs, "rotation", "on-startup")
	}
	adminAttrs := []any{"outcome", string(boot)}
	if boot == bootstrapGenerated {
		// 自动生成的管理员令牌只在启动 stdout 打印一次，这里只记录提示，绝不回显令牌。
		adminAttrs = append(adminAttrs, "token", "printed once")
	}
	findings := []securityFinding{
		{Check: "mode", Attrs: []any{"dev", cfg.Dev}},
		{Check: "encryption", Warn: !enabled, Attrs: encryptionAttrs},
		{Check: "ssrf", Warn: cfg.AllowPrivateUpstreams, Attrs: []any{
			"allow_private_upstreams", cfg.AllowPrivateUpstreams,
			"source", cfg.AllowPrivateUpstreamsSource,
		}},
		{Check: "admin_bootstrap", Attrs: adminAttrs},
	}
	if countsErr != nil {
		// 扫描失败时 counts 可能只是部分结果，逐列结论不可信，只保留错误告警。
		findings = append(findings, securityFinding{
			Check: "secret_rows", Warn: true, Attrs: []any{"error", countsErr.Error()},
		})
	} else {
		for _, c := range counts {
			hasCiphertext := c.CurrentKey+c.LegacyV1+c.UnknownKey > 0
			attrs := []any{
				"table", c.Table,
				"column", c.Column,
				"plaintext", c.Plaintext,
				"current_key", c.CurrentKey,
				"legacy_v1", c.LegacyV1,
				"unknown_key", c.UnknownKey,
			}
			if c.Plaintext > 0 {
				// 明文行不会自动加密：提示运维执行一次性迁移，不打印任何明文值。
				attrs = append(attrs, "action", "run -migrate-encrypt")
			}
			findings = append(findings, securityFinding{
				Check: "secret_rows",
				Warn:  c.Plaintext > 0 || c.LegacyV1 > 0 || c.UnknownKey > 0 || (hasCiphertext && !enabled),
				Attrs: attrs,
			})
		}
	}
	findings = append(findings, securityFinding{
		Check: "risky_flags", Warn: cfg.MetricsPublic, Attrs: []any{"metrics_public", cfg.MetricsPublic},
	})
	return findings
}

// logSecurityFindings 逐条输出自检结论，并汇总告警条数。
func logSecurityFindings(findings []securityFinding) {
	warnings := 0
	for _, f := range findings {
		if f.Warn {
			warnings++
		}
		args := append([]any{"check", f.Check, "warn", f.Warn}, f.Attrs...)
		slog.Info("security self-check", args...)
	}
	slog.Info("security self-check complete", "warnings", warnings)
}
