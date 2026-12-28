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

// Package agentua 按可配置规则把 User-Agent 解析为归一化的 Agent 标识。
// 请求路径只读进程内规则快照，引擎通过存储加载与刷新规则，供用量记账按 Agent 维度聚合时调用。
package agentua

// maxAgentLen 是归一化后 Agent 标识的最大字节数。
const maxAgentLen = 64

// isTokenChar 判断字节是否为 RFC 9110 产品 token 字符。
func isTokenChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}
