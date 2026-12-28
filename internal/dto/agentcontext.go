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

package dto

import (
	"encoding/json"
	"time"

	"aigate/internal/model"
)

// AgentContextPolicyResponse 是一条 Agent 提示词策略的对外表示。
// Config 是规范化后的 JSON 对象；存储态非法时退化为 `{}`。
type AgentContextPolicyResponse struct {
	ID        uint            `json:"id"`
	Agent     string          `json:"agent"`
	Enabled   bool            `json:"enabled"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// AgentContextPolicyInput 是创建与局部更新共用的入参。
// Agent 与 Enabled 用指针区分「未传」与零值；Config 省略时为 nil（更新时保持不变）。
type AgentContextPolicyInput struct {
	Agent   *string         `json:"agent"`
	Enabled *bool           `json:"enabled"`
	Config  json.RawMessage `json:"config"`
}

// NewAgentContextPolicyResponse 把存储行映射为对外表示。
func NewAgentContextPolicyResponse(row *model.AgentContextPolicy) AgentContextPolicyResponse {
	config := json.RawMessage(row.Config)
	if !json.Valid(config) {
		config = json.RawMessage(`{}`)
	}
	return AgentContextPolicyResponse{
		ID:        row.ID,
		Agent:     row.Agent,
		Enabled:   row.Enabled,
		Config:    config,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}
