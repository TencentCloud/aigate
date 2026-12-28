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

package agentgw

import (
	"context"
	"encoding/json"
	"errors"
	"net"
)

// 卡片探测失败归类枚举（健康缓存 last_probe_error_kind 的封闭集合）。
const (
	ProbeErrorTimeout       = "timeout"
	ProbeErrorUnauthorized  = "unauthorized"
	ProbeErrorUnreachable   = "unreachable"
	ProbeErrorInvalidCard   = "invalid_card"
	ProbeErrorInvalidConfig = "invalid_config"
)

// cardError 为卡片探测错误附加内部分类信息：kinds 在请求前配置错误或单点失败时只有一个，
// 候选回退失败时按候选尝试顺序记录全部候选的分类；Error()/Unwrap() 保持原有错误文本与错误链不变。
type cardError struct {
	kinds []string
	err   error
}

// Error 返回被包装错误的原始文本，不新增对外文案。
func (e *cardError) Error() string { return e.err.Error() }

// Unwrap 暴露原错误链，供 errors.Is/errors.As 继续判定。
func (e *cardError) Unwrap() error { return e.err }

// classifiedCardError 为一次失败附加内部分类；Error() 文本与原错误一致。
func classifiedCardError(kind string, err error) error {
	if err == nil {
		return nil
	}
	return &cardError{kinds: []string{kind}, err: err}
}

// ClassifyCardProbeError 把 DiscoverCard 返回的错误归类为上述封闭枚举之一。
// DiscoverCard 在错误上携带了内部分类信息：候选回退失败时按
// timeout > unauthorized > unreachable > invalid_card 的优先级汇总；请求取消归为 unreachable。
// nil 或未识别错误归为 invalid_card，绝不兜底为 invalid_config。
func ClassifyCardProbeError(err error) string {
	if err == nil {
		return ProbeErrorInvalidCard
	}
	var ce *cardError
	if errors.As(err, &ce) {
		return aggregateCardKinds(ce.kinds)
	}
	if isCardTimeout(err) {
		return ProbeErrorTimeout
	}
	if errors.Is(err, context.Canceled) {
		return ProbeErrorUnreachable
	}
	return ProbeErrorInvalidCard
}

// aggregateCardKinds 汇总候选分类：单点分类直接返回，候选回退按固定优先级取最具体者。
func aggregateCardKinds(kinds []string) string {
	if len(kinds) == 0 {
		return ProbeErrorInvalidCard
	}
	if len(kinds) == 1 {
		return kinds[0]
	}
	for _, priority := range []string{ProbeErrorTimeout, ProbeErrorUnauthorized, ProbeErrorUnreachable} {
		for _, kind := range kinds {
			if kind == priority {
				return priority
			}
		}
	}
	return ProbeErrorInvalidCard
}

// isCardTimeout 判断错误链是否表达超时：context deadline 或 net.Error.Timeout()。
func isCardTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// transportErrorKind 把发起请求/读取响应阶段的错误归为超时或不可达；
// 建连/DNS/TLS/读响应失败、SSRF 拒绝、重定向被拒或超限与请求取消都归为 unreachable。
func transportErrorKind(err error) string {
	if isCardTimeout(err) {
		return ProbeErrorTimeout
	}
	return ProbeErrorUnreachable
}

// CardSkillCount 返回卡片顶层 skills 数组长度；JSON 非法、缺失或非数组返回 0。
func CardSkillCount(card json.RawMessage) int {
	var doc struct {
		Skills []json.RawMessage `json:"skills"`
	}
	if err := json.Unmarshal(card, &doc); err != nil {
		return 0
	}
	return len(doc.Skills)
}
