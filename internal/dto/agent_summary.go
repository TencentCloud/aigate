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

// Agent Summary 的对外结构：只做健康缓存、调用汇总与密钥授权的字段映射，
// 不携带请求/响应正文，也不回显密钥明文。
package dto

import (
	"time"

	"aigate/internal/model"
)

// AgentProbeHealth 是最近一次卡片探测的健康缓存。
type AgentProbeHealth struct {
	ProbedAt   time.Time `json:"probed_at"`
	OK         bool      `json:"ok"`
	LatencyMS  int64     `json:"latency_ms"`
	SkillCount int       `json:"skill_count"`
	ErrorKind  string    `json:"error_kind"`
}

// AgentCallSummary 是一台 Agent 在区间内的调用汇总。
type AgentCallSummary struct {
	TotalCalls     int64                `json:"total_calls"`
	ErrorCalls     int64                `json:"error_calls"`
	AvgLatencyMS   int64                `json:"avg_latency_ms"`
	ByMethod       []AgentMethodStat    `json:"by_method"`
	ByErrorKind    []AgentErrorKindStat `json:"by_error_kind"`
	RecentFailures []AgentRecentFailure `json:"recent_failures"`
}

// AgentMethodStat 是按 JSON-RPC 方法分组的调用统计。
type AgentMethodStat struct {
	Method       string `json:"method"`
	Calls        int64  `json:"calls"`
	Errors       int64  `json:"errors"`
	AvgLatencyMS int64  `json:"avg_latency_ms"`
}

// AgentErrorKindStat 是按错误类型分组的失败统计。
type AgentErrorKindStat struct {
	ErrorKind string `json:"error_kind"`
	Calls     int64  `json:"calls"`
}

// AgentRecentFailure 是一条最近失败明细；error_kind 为调用错误封闭枚举之一，空串仅作兼容（历史数据）。
type AgentRecentFailure struct {
	CreatedAt  time.Time `json:"created_at"`
	Method     string    `json:"method"`
	ErrorKind  string    `json:"error_kind"`
	StatusCode int       `json:"status_code"`
	APIKeyID   uint      `json:"api_key_id"`
	APIKeyName string    `json:"api_key_name"`
	UserID     uint      `json:"user_id"`
	UserName   string    `json:"user_name"`
	UserType   string    `json:"user_type"`
	LatencyMS  int       `json:"latency_ms"`
	RequestID  string    `json:"request_id"`
}

// AgentKeyAuthorization 是一条当前有效的密钥授权及其所有者信息。
type AgentKeyAuthorization struct {
	APIKeyID      uint   `json:"api_key_id"`
	APIKeyName    string `json:"api_key_name"`
	APIKeyPrefix  string `json:"api_key_prefix"`
	APIKeyEnabled bool   `json:"api_key_enabled"`
	UserID        uint   `json:"user_id"`
	UserName      string `json:"user_name"`
	UserType      string `json:"user_type"`
}

// AgentSummaryResponse 是 Summary 接口的完整响应；只有 health 可以为 null。
type AgentSummaryResponse struct {
	Health         *AgentProbeHealth       `json:"health"`
	Calls          AgentCallSummary        `json:"calls"`
	Authorizations []AgentKeyAuthorization `json:"authorizations"`
}

// NewAgentSummaryResponse 把健康缓存、调用汇总与授权列表映射成对外表示。
// 所有数组至少初始化为空切片（JSON 输出 [] 而不是 null）；health 仅在曾探测过时非 nil。
func NewAgentSummaryResponse(
	row *model.Agent,
	calls model.AgentCallSummary,
	auths []model.AgentKeyAuthorization,
) AgentSummaryResponse {
	var health *AgentProbeHealth
	if row.LastProbeAt != nil {
		health = &AgentProbeHealth{
			ProbedAt:   row.LastProbeAt.UTC(),
			OK:         row.LastProbeOK,
			LatencyMS:  row.LastProbeLatencyMS,
			SkillCount: row.LastProbeSkillCount,
			ErrorKind:  row.LastProbeErrorKind,
		}
	}
	byMethod := make([]AgentMethodStat, 0, len(calls.ByMethod))
	for _, stat := range calls.ByMethod {
		byMethod = append(byMethod, AgentMethodStat{
			Method:       stat.Method,
			Calls:        stat.Calls,
			Errors:       stat.Errors,
			AvgLatencyMS: stat.AvgLatencyMS,
		})
	}
	byErrorKind := make([]AgentErrorKindStat, 0, len(calls.ByErrorKind))
	for _, stat := range calls.ByErrorKind {
		byErrorKind = append(byErrorKind, AgentErrorKindStat{
			ErrorKind: stat.ErrorKind,
			Calls:     stat.Calls,
		})
	}
	recentFailures := make([]AgentRecentFailure, 0, len(calls.RecentFailures))
	for _, failure := range calls.RecentFailures {
		recentFailures = append(recentFailures, AgentRecentFailure{
			CreatedAt:  failure.CreatedAt,
			Method:     failure.Method,
			ErrorKind:  failure.ErrorKind,
			StatusCode: failure.StatusCode,
			APIKeyID:   failure.APIKeyID,
			APIKeyName: failure.APIKeyName,
			UserID:     failure.UserID,
			UserName:   failure.UserName,
			UserType:   failure.UserType,
			LatencyMS:  failure.LatencyMS,
			RequestID:  failure.RequestID,
		})
	}
	authorizations := make([]AgentKeyAuthorization, 0, len(auths))
	for _, auth := range auths {
		authorizations = append(authorizations, AgentKeyAuthorization{
			APIKeyID:      auth.APIKeyID,
			APIKeyName:    auth.APIKeyName,
			APIKeyPrefix:  auth.APIKeyPrefix,
			APIKeyEnabled: auth.APIKeyEnabled,
			UserID:        auth.UserID,
			UserName:      auth.UserName,
			UserType:      auth.UserType,
		})
	}
	return AgentSummaryResponse{
		Health: health,
		Calls: AgentCallSummary{
			TotalCalls:     calls.TotalCalls,
			ErrorCalls:     calls.ErrorCalls,
			AvgLatencyMS:   calls.AvgLatencyMS,
			ByMethod:       byMethod,
			ByErrorKind:    byErrorKind,
			RecentFailures: recentFailures,
		},
		Authorizations: authorizations,
	}
}
