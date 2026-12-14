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

// 本文件抽出 langfuse 与 langfuse_otel 两个实现共用的配置解析/校验与内容脱敏，
// 端点后缀由各实现自行拼接。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// defaultLangfuseHost 是 Langfuse Cloud EU 的默认地址。
const defaultLangfuseHost = "https://cloud.langfuse.com"

// redactedContent 是 log_content=false 时统一替换上报内容的标记串。
const redactedContent = "redacted-by-aigate"

// langfuseConfig 是两个实现共用的已校验配置。
type langfuseConfig struct {
	host        string
	publicKey   string
	secretKey   string
	environment string
	logContent  bool
	timeout     time.Duration
}

// parseLangfuseConfig 解析并校验配置；任何非法配置都在启动阶段拒绝。
func parseLangfuseConfig(raw json.RawMessage) (*langfuseConfig, error) {
	var cfg struct {
		Host        string `json:"host"`
		PublicKey   string `json:"public_key"`
		SecretKey   string `json:"secret_key"`
		Environment string `json:"environment"`
		LogContent  *bool  `json:"log_content"`
		Timeout     string `json:"timeout"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse langfuse config: %w", err)
	}
	host := strings.TrimRight(strings.TrimSpace(cfg.Host), "/")
	if host == "" {
		host = defaultLangfuseHost
	}
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid langfuse host %q", cfg.Host)
	}
	// 保留 u.Path 以支持反代前缀，但 query/fragment/opaque 会让端点拼接产生歧义；
	// ForceQuery 与 String()!=host 覆盖 "https://x?" 与 "https://x#" 这类空 query/fragment。
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.String() != host {
		return nil, fmt.Errorf("invalid langfuse host %q", cfg.Host)
	}
	if u.User != nil {
		return nil, errors.New("langfuse host must not contain credentials")
	}
	out := &langfuseConfig{
		host:        host,
		publicKey:   strings.TrimSpace(cfg.PublicKey),
		secretKey:   strings.TrimSpace(cfg.SecretKey),
		environment: strings.TrimSpace(cfg.Environment),
		logContent:  true,
		timeout:     5 * time.Second,
	}
	if out.publicKey == "" || out.secretKey == "" {
		return nil, errors.New("langfuse public_key and secret_key are required")
	}
	if cfg.LogContent != nil {
		out.logContent = *cfg.LogContent
	}
	if cfg.Timeout != "" {
		d, err := time.ParseDuration(cfg.Timeout)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("invalid langfuse timeout %q", cfg.Timeout)
		}
		out.timeout = d
	}
	return out, nil
}

// redactContent 按 log_content 配置对已解码内容脱敏；关闭内容上报时统一替换为标记串。
func redactContent(v any, logContent bool) any {
	if !logContent {
		return redactedContent
	}
	return v
}
