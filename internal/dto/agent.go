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

// Agent 的对外结构：响应携带上游卡片快照，绝不回显上游凭据明文。

package dto

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"aigate/internal/model"
)

// AgentResponse 是一个上游 Agent 的对外表示。
// Card 为上游卡片原始快照；Description 为空串时回落到快照内的 description。
type AgentResponse struct {
	ID              uint            `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	CardURL         string          `json:"card_url"`
	JSONRPCURL      string          `json:"jsonrpc_url"`
	ProtocolVersion string          `json:"protocol_version"`
	Card            json.RawMessage `json:"card"`
	CardFetchedAt   time.Time       `json:"card_fetched_at"`
	AuthMode        string          `json:"auth_mode"`
	CredentialID    uint            `json:"credential_id"`
	TimeoutSeconds  int             `json:"timeout_seconds"`
	Enabled         bool            `json:"enabled"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// AgentInput 是创建与局部更新共用的入参。
// 指针字段用于区分「未传」与「零值」；缺省值由 handler 按实体默认补齐。
type AgentInput struct {
	Name           *string `json:"name"`
	Description    *string `json:"description"`
	CardURL        *string `json:"card_url"`
	AuthMode       *string `json:"auth_mode"`
	CredentialID   *uint   `json:"credential_id"`
	TimeoutSeconds *int    `json:"timeout_seconds"`
	Enabled        *bool   `json:"enabled"`
}

// AgentDiscoverRequest 是保存前探测上游卡片的入参。
type AgentDiscoverRequest struct {
	Name           string `json:"name"`
	CardURL        string `json:"card_url"`
	AuthMode       string `json:"auth_mode"`
	CredentialID   uint   `json:"credential_id"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// AgentDiscoverResponse 是保存前探测的预览结果：card 为上游原样快照，
// public_card 为按当前请求网关基地址替换接口后的下游可用卡片。
type AgentDiscoverResponse struct {
	Card            json.RawMessage `json:"card"`
	PublicCard      json.RawMessage `json:"public_card"`
	JSONRPCURL      string          `json:"jsonrpc_url"`
	ProtocolVersion string          `json:"protocol_version"`
}

// NewAgentResponse 把实体组装成对外表示；卡片快照不是合法 JSON 视为内部错误。
func NewAgentResponse(row *model.Agent) (AgentResponse, error) {
	card := json.RawMessage(row.CardJSON)
	if len(bytes.TrimSpace(card)) == 0 {
		card = json.RawMessage("{}")
	}
	if !json.Valid(card) {
		return AgentResponse{}, fmt.Errorf("decode agent card: invalid JSON")
	}
	description := row.Description
	if description == "" {
		description = agentCardDescription(card)
	}
	return AgentResponse{
		ID:              row.ID,
		Name:            row.Name,
		Description:     description,
		CardURL:         row.CardURL,
		JSONRPCURL:      row.JSONRPCURL,
		ProtocolVersion: row.ProtocolVersion,
		Card:            card,
		CardFetchedAt:   row.CardFetchedAt,
		AuthMode:        row.AuthMode,
		CredentialID:    row.CredentialID,
		TimeoutSeconds:  row.TimeoutSeconds,
		Enabled:         row.Enabled,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
	}, nil
}

// agentCardDescription 读取上游快照里的 description，缺失或类型不符时返回空串。
func agentCardDescription(card json.RawMessage) string {
	var doc struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(card, &doc); err != nil {
		return ""
	}
	return doc.Description
}
