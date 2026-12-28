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

package provider

import (
	"net/url"
	"strings"

	"aigate/internal/protocol"
)

// 三种对话协议在归一 base 后的协议尾路径。
const (
	chatCompletionsPath = "/chat/completions"
	chatResponsesPath   = "/responses"
	chatMessagesPath    = "/messages"
)

// NormalizeChatBaseURL 归一三种对话协议的共享 base URL：
// 去掉尾 /；若路径以版本段 /v<数字> 结尾（如 /v1、/v4）则保留该版本段，
// 否则补上 /v1。返回的 base 可直接拼接协议尾路径。
func NormalizeChatBaseURL(raw string) string {
	base := strings.TrimRight(raw, "/")
	if hasVersionSegment(base) {
		return base
	}
	return base + "/v1"
}

// hasVersionSegment 报告 raw 的路径是否以 /v<数字> 结尾。
func hasVersionSegment(raw string) bool {
	path := raw
	if parsed, err := url.Parse(raw); err == nil {
		path = parsed.Path
	}
	idx := strings.LastIndex(path, "/")
	if idx < 0 {
		return false
	}
	segment := path[idx+1:]
	if len(segment) < 2 || segment[0] != 'v' {
		return false
	}
	for _, r := range segment[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ChatEndpoint 按协议返回对话上游端点：
//   - openai-completions → <base>/chat/completions
//   - openai-responses   → <base>/responses
//   - anthropic-messages → <base>/messages
//
// <base> 经 NormalizeChatBaseURL 归一：裸 host 或无版本前缀会补 /v1，
// 已带 /v<数字> 版本段则直接沿用。未知协议返回空串，调用方需自行兜底，
// 避免拼出相对 URL 发往上游。
func ChatEndpoint(rawBaseURL, protocolType string) string {
	var tail string
	switch protocolType {
	case protocol.TypeOpenAICompletions:
		tail = chatCompletionsPath
	case protocol.TypeOpenAIResponses:
		tail = chatResponsesPath
	case protocol.TypeAnthropicMessages:
		tail = chatMessagesPath
	default:
		return ""
	}
	return NormalizeChatBaseURL(rawBaseURL) + tail
}
