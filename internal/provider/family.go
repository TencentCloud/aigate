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

// 本文件定义协议族（chat / decision / embedding / image / rerank）判定与模型类型 mode 的派生：
// 入口守卫、候选过滤、跨族变更校验与 /v1/models、管理面响应共用同一口径，
// 避免散落的布尔判断出现分歧。

import (
	"aigate/internal/protocol"
)

// 协议族取值。
const (
	// FamilyChat 是对话类协议族（含未知/空串，按既有兜底行为归入）。
	FamilyChat = "chat"
	// FamilyDecision 是决策协议族（openai-decisions / systemone）。
	FamilyDecision = "decision"
	// FamilyEmbedding 是嵌入协议族（openai-embeddings）。
	FamilyEmbedding = "embedding"
	// FamilyImage 是生图协议族（openai-images）。
	FamilyImage = "image"
	// FamilyRerank 是重排协议族（cohere-rerank）。
	FamilyRerank = "rerank"
)

// ProtocolFamily 返回协议所属的族。空串与未知协议按 chat 处理（与 GetProvider 的兜底一致）。
func ProtocolFamily(modelType string) string {
	switch modelType {
	case protocol.TypeOpenAIDecisions, protocol.TypeSystemOne:
		return FamilyDecision
	case protocol.TypeOpenAIEmbeddings:
		return FamilyEmbedding
	case protocol.TypeOpenAIImages:
		return FamilyImage
	case protocol.TypeCohereRerank:
		return FamilyRerank
	default:
		return FamilyChat
	}
}

// HasProtocolFamily 报告协议列表中是否有任一协议属于指定协议族。
func HasProtocolFamily(protocols []string, family string) bool {
	for _, p := range protocols {
		if ProtocolFamily(p) == family {
			return true
		}
	}
	return false
}

// 模型类型（mode）的对外取值，与 GET /v1/models 的 mode 契约一致。
const (
	ModeChat      = "chat"
	ModeEmbedding = "embedding"
	ModeDecisions = "decisions"
	ModeImage     = "image"
	ModeRerank    = "rerank"
)

// ModeForProtocol 把单个上游协议映射为模型类型 mode。
// ProtocolFamily 返回单数 "decision"，对外契约沿用复数 "decisions"，转换只此一处。
func ModeForProtocol(protocolType string) string {
	switch ProtocolFamily(protocolType) {
	case FamilyEmbedding:
		return ModeEmbedding
	case FamilyDecision:
		return ModeDecisions
	case FamilyImage:
		return ModeImage
	case FamilyRerank:
		return ModeRerank
	default:
		return ModeChat
	}
}

// ModeForProtocols 把下游模型候选上游的协议列表映射为 mode，按写死优先级
// image > embedding > rerank > decisions > chat 返回（含无候选、未知协议）。
// 必须先收集各族命中标记再按优先级返回：协议列表顺序不确定，任一命中立即返回
// 会让同一配置在不同库上得到不同 mode。
func ModeForProtocols(protocols []string) string {
	hasImage := false
	hasEmbedding := false
	hasRerank := false
	hasDecision := false
	for _, p := range protocols {
		switch ModeForProtocol(p) {
		case ModeImage:
			hasImage = true
		case ModeEmbedding:
			hasEmbedding = true
		case ModeRerank:
			hasRerank = true
		case ModeDecisions:
			hasDecision = true
		}
	}
	switch {
	case hasImage:
		return ModeImage
	case hasEmbedding:
		return ModeEmbedding
	case hasRerank:
		return ModeRerank
	case hasDecision:
		return ModeDecisions
	default:
		return ModeChat
	}
}

// IsEmbeddingModelType 报告 model_type 是否属于嵌入协议族。
func IsEmbeddingModelType(modelType string) bool {
	return ProtocolFamily(modelType) == FamilyEmbedding
}

// IsImageModelType 报告 model_type 是否属于生图协议族。
func IsImageModelType(modelType string) bool {
	return ProtocolFamily(modelType) == FamilyImage
}

// IsRerankModelType 报告 model_type 是否属于重排协议族。
func IsRerankModelType(modelType string) bool {
	return ProtocolFamily(modelType) == FamilyRerank
}
