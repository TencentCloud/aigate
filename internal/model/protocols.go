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

package model

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"

	"aigate/internal/protocol"
)

// 本文件定义协议集合类型与选择/规范化纯函数。
// 协议集合以 JSON 字符串数组存于 ai_model.protocol_type；只有三种对话协议允许多值，
// 其它协议（生图/重排/决策/Gemini 等）保持单元素集合。

// chatProtocolOrder 是对话协议的固定优先级：Responses > Messages > Chat。
var chatProtocolOrder = []string{
	protocol.TypeOpenAIResponses,
	protocol.TypeAnthropicMessages,
	protocol.TypeOpenAICompletions,
}

// knownProtocols 汇总所有已定义协议，用于规范化时拒绝未知取值。
var knownProtocols = map[string]bool{
	protocol.TypeOpenAICompletions:     true,
	protocol.TypeAnthropicMessages:     true,
	protocol.TypeOpenAIResponses:       true,
	protocol.TypeOpenAIDecisions:       true,
	protocol.TypeSystemOne:             true,
	protocol.TypeGeminiGenerateContent: true,
	protocol.TypeOpenAIEmbeddings:      true,
	protocol.TypeOpenAIImages:          true,
	protocol.TypeCohereRerank:          true,
}

// ProtocolList 是一组上游协议类型。
type ProtocolList []string

// JSON 返回存储用的 JSON 数组文本；空集合返回空串（兼容历史空列）。
func (p ProtocolList) JSON() string {
	if len(p) == 0 {
		return ""
	}
	b, err := json.Marshal([]string(p))
	if err != nil {
		return ""
	}
	return string(b)
}

// Value 实现 driver.Valuer：列内容即 JSON 文本。
func (p ProtocolList) Value() (driver.Value, error) {
	return p.JSON(), nil
}

// Scan 实现 sql.Scanner：接受 nil、string、[]byte，解析 JSON 字符串数组并做语义校验；
// 其它取值（含旧裸字符串、非法 JSON、未知协议或混合协议族）一律置为空集合并返回 nil。
func (p *ProtocolList) Scan(src any) error {
	if p == nil {
		return fmt.Errorf("protocol list: scan into nil receiver")
	}
	*p = nil
	var raw []byte
	switch v := src.(type) {
	case nil:
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return nil
	}
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	normalized, err := NormalizeProtocols(out)
	if err != nil {
		return nil
	}
	*p = normalized
	return nil
}

// Contains 报告集合中是否包含指定协议。
func (p ProtocolList) Contains(protocolType string) bool {
	for _, candidate := range p {
		if candidate == protocolType {
			return true
		}
	}
	return false
}

// NormalizeProtocols 规范化协议集合：去空白、拒绝空/未知/混合协议族取值、去重，
// 并按对话协议优先级（Responses > Messages > Chat）排序。
func NormalizeProtocols(in []string) (ProtocolList, error) {
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if p == "" {
			return nil, fmt.Errorf("protocol list: empty protocol")
		}
		if !knownProtocols[p] {
			return nil, fmt.Errorf("protocol list: unknown protocol %q", p)
		}
		seen[p] = true
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("protocol list: at least one protocol is required")
	}
	if len(seen) == 1 {
		out := make(ProtocolList, 0, 1)
		for p := range seen {
			out = append(out, p)
		}
		return out, nil
	}
	for p := range seen {
		if !isChatProtocol(p) {
			return nil, fmt.Errorf("protocol list: protocol %q cannot be combined with others", p)
		}
	}
	out := make(ProtocolList, 0, len(seen))
	for _, p := range chatProtocolOrder {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

// isChatProtocol 报告协议是否属于三种可多值的对话协议。
func isChatProtocol(p string) bool {
	switch p {
	case protocol.TypeOpenAIResponses, protocol.TypeAnthropicMessages, protocol.TypeOpenAICompletions:
		return true
	default:
		return false
	}
}

// SelectProtocol 按期望协议与优先级从集合中选出一个协议：
// 期望命中则用期望；否则单元素集合直接取该元素；多元素按 Responses > Messages > Chat 选。
func SelectProtocol(desired string, supported ProtocolList) string {
	if len(supported) == 0 {
		return ""
	}
	if desired != "" && supported.Contains(desired) {
		return desired
	}
	if len(supported) == 1 {
		return supported[0]
	}
	for _, p := range chatProtocolOrder {
		if supported.Contains(p) {
			return p
		}
	}
	return supported[0]
}
