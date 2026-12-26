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

package proxy

import (
	"errors"
	"fmt"
)

// 数据面错误文案（恒英文，不做 i18n）。
const (
	msgMissingAPIKey      = "missing API key"
	msgInvalidAPIKey      = "invalid API key"
	msgReadRequestBody    = "failed to read request body"
	msgBodyTooLarge       = "request body too large"
	msgInvalidJSON        = "invalid json body"
	msgModelRequired      = "model is required"
	msgUnknownModel       = "unknown model"
	msgModelNotAllowed    = "model not allowed for this key"
	msgNoUsableTarget     = "no available upstream model for this model"
	msgRoutingConfig      = "routing strategy is not available"
	msgRoutingLoop        = "routing loop detected"
	msgRoutingDepth       = "routing depth limit exceeded"
	msgInternalError      = "internal server error"
	msgStreamNotSupported = "streaming not supported by server"
	msgUpstreamConnect    = "failed to connect to LLM backend"
	// msgQuotaUnavailable 是配额/记账基础设施不可用时的统一对外英文文案（503）。
	msgQuotaUnavailable    = "Quota check temporarily unavailable"
	msgGlobalQuotaExceeded = "Global token quota exceeded"
	msgGroupQuotaExceeded  = "Group token quota exceeded"
	msgModelQuotaExceeded  = "Model daily token quota exceeded"
	msgUserQuotaExceeded   = "User token quota exceeded"
	msgKeyQuotaExceeded    = "Key token quota exceeded"

	// Agent 上下文裁剪相关（三个对话入口共用）。
	msgAgentContextEmptyRequest = "no messages remain after filtering disabled context"

	// 决策模型相关（/v1/decisions 与 /v1/systemone）。
	msgDecisionStreaming     = "streaming is not supported on decision models"
	msgNotDecisionModel      = "model type %s does not support decisions"
	msgDecisionOnChatRoute   = "model type %s does not support chat completions"
	msgNotEmbeddingModel     = "model type %s does not support embeddings"
	msgNotImageModel         = "model type %s does not support image generations"
	msgNotRerankModel        = "model type %s does not support rerank"
	msgInvalidDecisionInput  = "invalid decisions request: %s"
	msgInvalidSystemOneInput = "invalid system one request: %s"
)

// msgUpstreamStreamReadError 是上游流读取中断时返回给客户端的固定文案。
// 原始 err 可能包含上游地址等内部细节，只允许记录到服务端日志。
const msgUpstreamStreamReadError = "upstream stream read error"

// errQuotaUnavailable 是记账/配额基础设施失败的哨兵：路由策略链据它把记账失败与
// 普通路由失败区分开，响应层映射为 503 与 msgQuotaUnavailable。
var errQuotaUnavailable = errors.New(msgQuotaUnavailable)

// wrapQuotaUnavailable 给底层记账/配额错误包上哨兵，保留原始错误链便于日志与 errors.Is。
func wrapQuotaUnavailable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errQuotaUnavailable, err)
}
