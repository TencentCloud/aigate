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

package admin

// 管理面的下游模型（ai_model 的 down 行）API：对外模型名的增删改查、关联边管理、
// 路由策略目录与策略预览。
//
// 策略是数据面的概念（internal/proxy），本包不 import 它——那样管理面就会依赖数据面的
// 内部结构。策略能力由装配方（cmd/aigate）经 SetServiceModelStrategies /
// SetServiceModelPreviewer 注入；未注入时策略相关端点返回 503，其余 CRUD 照常可用。
//
// 校验分工：
//   - 本包负责「结构性」校验：名字、能力声明取值、策略名存在、配置是合法 JSON；
//   - 策略的 ValidateConfig 负责「语义」校验（字段类型、必填项、取值范围）。
// 两者都过才落库。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"aigate/internal/dto"
	"aigate/internal/guardrail"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/provider"
)

// RouterStrategies 是可注入的策略能力集合。
type RouterStrategies interface {
	// List 返回全部可用策略（按名字排序）。
	List() []dto.RouterStrategy
	// ValidateConfig 校验并规范化配置；策略不存在时返回 ErrUnknownStrategy。
	ValidateConfig(ctx context.Context, strategy, raw string) (json.RawMessage, error)
	// DeriveTargets 返回策略配置派生的有序候选上游 ID；第二个返回值表示策略是否为派生策略。
	DeriveTargets(ctx context.Context, strategy, raw string) ([]uint, bool, error)
}

// ErrUnknownStrategy 是 dto.ErrUnknownStrategy 的别名（单一哨兵，见 dto/routers.go）。
// 策略实现（internal/proxy）返回它，本包据此在 validate 路径上明确按 400（而非 500）映射。
var ErrUnknownStrategy = dto.ErrUnknownStrategy

// RouterPreviewer 让管理面在不发真实转发请求的前提下跑一次路由判断。
//
// 对 decision 策略，预览会真实调用一次决策模型（否则结果与线上不一致），
// 因此「不发真实请求」只对纯本地策略成立。
type RouterPreviewer interface {
	// Preview 对指定下游模型执行其策略；返回选定的上游模型与该策略给出的原因。
	Preview(ctx context.Context, serviceModelID uint, keyID uint, reqBody map[string]any) (dto.RouterPreviewResult, error)
}

var (
	routerStrategies RouterStrategies
	routerPreviewer  RouterPreviewer
)

// SetServiceModelStrategies 装配策略能力（由 cmd/aigate 在 Register 之前调用）。
func SetServiceModelStrategies(s RouterStrategies) { routerStrategies = s }

// SetServiceModelPreviewer 装配路由预览能力（由 cmd/aigate 在 Register 之前调用）。
func SetServiceModelPreviewer(p RouterPreviewer) { routerPreviewer = p }

// serviceModelResponse 是下游模型的对外表示。
//
// name_key 只读（由 name 归一化派生）；routing_strategy_args 是策略私有配置 JSON 原文，
// 前端按策略描述渲染表单。
type serviceModelResponse struct {
	ID   uint   `json:"id"`
	Kind string `json:"kind"`
	// ProtocolType 仅为兼容旧响应保留：down 行没有协议集合，恒为空串。
	ProtocolType string `json:"protocol_type"`
	// Mode 是只读模型类型（chat / embedding / rerank / decisions / image），由直接 up 候选的上游协议族派生；
	// 只在列表响应返回，单资源响应无消费方、不额外查询。
	Mode                    string   `json:"mode,omitempty"`
	Name                    string   `json:"name"`
	NameKey                 string   `json:"name_key"`
	DisplayName             string   `json:"display_name"`
	Description             string   `json:"description"`
	Enabled                 bool     `json:"enabled"`
	RoutingStrategy         string   `json:"routing_strategy"`
	RoutingStrategyArgs     string   `json:"routing_strategy_args"`
	ClassificationFrequency string   `json:"classification_frequency"`
	ContextWindow           int      `json:"context_window"`
	MaxOutputTokens         int      `json:"max_output_tokens"`
	SupportsImage           bool     `json:"supports_image"`
	EffortLevels            []string `json:"effort_levels"`
	Aliases                 []string `json:"aliases"`
	CreatedAt               string   `json:"created_at"`
	UpdatedAt               string   `json:"updated_at"`
}

// serviceModelCreateRequest 是新建下游模型的请求体；enabled 缺省为 true。
type serviceModelCreateRequest struct {
	Name                    string    `json:"name"`
	DisplayName             string    `json:"display_name"`
	Description             string    `json:"description"`
	Enabled                 *bool     `json:"enabled"`
	RoutingStrategy         string    `json:"routing_strategy"`
	RoutingStrategyArgs     string    `json:"routing_strategy_args"`
	ClassificationFrequency string    `json:"classification_frequency"`
	ContextWindow           *int      `json:"context_window"`
	MaxOutputTokens         *int      `json:"max_output_tokens"`
	SupportsImage           *bool     `json:"supports_image"`
	EffortLevels            *[]string `json:"effort_levels"`
	Aliases                 []string  `json:"aliases"`
}

// serviceModelUpdateRequest 是局部更新请求；nil 字段表示不变。
type serviceModelUpdateRequest struct {
	Name                    *string   `json:"name"`
	DisplayName             *string   `json:"display_name"`
	Description             *string   `json:"description"`
	Enabled                 *bool     `json:"enabled"`
	RoutingStrategy         *string   `json:"routing_strategy"`
	RoutingStrategyArgs     *string   `json:"routing_strategy_args"`
	ClassificationFrequency *string   `json:"classification_frequency"`
	ContextWindow           *int      `json:"context_window"`
	MaxOutputTokens         *int      `json:"max_output_tokens"`
	SupportsImage           *bool     `json:"supports_image"`
	EffortLevels            *[]string `json:"effort_levels"`
	Aliases                 *[]string `json:"aliases"`
}

// serviceModelTargetResponse 是关联边的对外表示。
//
// auto_created 只读（由自动创建/维护流程落库）：创建/更新请求体没有该字段，
// 未知 JSON 字段被忽略，因此写入接口改不动它。
type serviceModelTargetResponse struct {
	ID              uint   `json:"id"`
	ServiceModelID  uint   `json:"service_model_id"`
	ProviderModelID uint   `json:"provider_model_id"`
	Priority        int    `json:"priority"`
	Tier            string `json:"tier"`
	Enabled         bool   `json:"enabled"`
	AutoCreated     bool   `json:"auto_created"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// serviceModelTargetCreateRequest 是新建关联边的请求体；enabled 缺省 true。
type serviceModelTargetCreateRequest struct {
	ProviderModelID uint   `json:"provider_model_id"`
	Priority        int    `json:"priority"`
	Tier            string `json:"tier"`
	Enabled         *bool  `json:"enabled"`
}

// serviceModelTargetUpdateRequest 是局部更新关联边的请求体；nil 字段表示不变。
type serviceModelTargetUpdateRequest struct {
	ProviderModelID *uint   `json:"provider_model_id"`
	Priority        *int    `json:"priority"`
	Tier            *string `json:"tier"`
	Enabled         *bool   `json:"enabled"`
}

// maxTargetTierLength 是候选边 tier 标签的字符数上限（与数据库列宽一致）。
const maxTargetTierLength = 64

// targetTierTooLongMsg 是 tier 超长的错误文案。
const targetTierTooLongMsg = "tier must not exceed 64 characters"

// normalizeClassificationFrequency 归一化读路径的分类频率：空串与未知值按 every_request 返回，
// 与写路径（applyServiceModelValidation）和数据面 classifyFrequency 同一口径。
func normalizeClassificationFrequency(freq string) string {
	switch freq {
	case model.ClassificationFrequencyPerMessage, model.ClassificationFrequencyPerSession:
		return freq
	default:
		return model.ClassificationFrequencyEveryRequest
	}
}

func toServiceModelResponse(m *model.AIModel) serviceModelResponse {
	return serviceModelResponse{
		ID:                      m.ID,
		Kind:                    kindOf(*m),
		ProtocolType:            "",
		Name:                    m.Name,
		NameKey:                 m.NameKey,
		DisplayName:             m.DisplayName,
		Description:             m.Description,
		Enabled:                 m.Enabled,
		RoutingStrategy:         m.RoutingStrategy,
		RoutingStrategyArgs:     m.RoutingStrategyArgs,
		ClassificationFrequency: normalizeClassificationFrequency(m.ClassificationFrequency),
		ContextWindow:           m.ContextWindow,
		MaxOutputTokens:         m.MaxOutputTokens,
		SupportsImage:           m.SupportsImage,
		EffortLevels:            model.SplitEffortLevels(m.EffortLevels),
		Aliases:                 model.ParseServiceModelAliases(m.Aliases),
		CreatedAt:               m.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:               m.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func toServiceModelTargetResponse(t *model.AIModelTarget) serviceModelTargetResponse {
	return serviceModelTargetResponse{
		ID:              t.ID,
		ServiceModelID:  t.RouterID,
		ProviderModelID: t.UpstreamID,
		Priority:        t.Priority,
		Tier:            t.Tier,
		Enabled:         t.Enabled,
		AutoCreated:     t.AutoCreated,
		CreatedAt:       t.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:       t.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// handleListServiceModels 实现 GET /admin/service-models。
func handleListServiceModels(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := store.ListServiceModels(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		out := make([]serviceModelResponse, 0, len(rows))
		ids := make([]uint, 0, len(rows))
		for i := range rows {
			out = append(out, toServiceModelResponse(&rows[i]))
			ids = append(ids, rows[i].ID)
		}
		// 一次批量查询取候选上游协议，避免逐行 N+1；无候选的服务对应空切片，按 chat 兜底。
		protocols, err := store.ServiceModelProtocols(r.Context(), ids)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		for i := range out {
			out[i].Mode = provider.ModeForProtocols(protocols[out[i].ID])
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"service_models": out}) // renamed:asserts-absence
	}
}

// handleGetServiceModel 实现 GET /admin/service-models/{id}。
func handleGetServiceModel(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		row, err := store.GetServiceModel(r.Context(), id)
		if err != nil {
			writeServiceModelError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, toServiceModelResponse(row))
	}
}

// handleCreateServiceModel 实现 POST /admin/service-models。
func handleCreateServiceModel(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req serviceModelCreateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		m := &model.AIModel{
			ModelType:               model.AIModelKindDown,
			Name:                    strings.TrimSpace(req.Name),
			DisplayName:             strings.TrimSpace(req.DisplayName),
			Description:             strings.TrimSpace(req.Description),
			Enabled:                 true,
			RoutingStrategy:         strings.TrimSpace(req.RoutingStrategy),
			RoutingStrategyArgs:     req.RoutingStrategyArgs,
			ClassificationFrequency: strings.TrimSpace(req.ClassificationFrequency),
		}
		if m.ClassificationFrequency == "" {
			m.ClassificationFrequency = model.ClassificationFrequencyEveryRequest
		}
		if req.Enabled != nil {
			m.Enabled = *req.Enabled
		}
		if req.ContextWindow != nil {
			m.ContextWindow = *req.ContextWindow
		}
		if req.MaxOutputTokens != nil {
			m.MaxOutputTokens = *req.MaxOutputTokens
		}
		if req.SupportsImage != nil {
			m.SupportsImage = *req.SupportsImage
		}
		if req.EffortLevels != nil {
			// 先校验原值再归一化：JoinEffortLevels 会静默丢弃未知等级，先校验才报得出来。
			if msg := model.ValidateEffortLevels(*req.EffortLevels); msg != "" {
				httpx.WriteError(w, http.StatusBadRequest, msg)
				return
			}
			m.EffortLevels = model.JoinEffortLevels(*req.EffortLevels)
		}
		m.Aliases = model.EncodeServiceModelAliases(req.Aliases)
		if !validateServiceModelFields(w, r, m) {
			return
		}
		derivedIDs, derived, deriveMsg, err := deriveStrategyTargets(
			r.Context(), store, 0, m.RoutingStrategy, m.RoutingStrategyArgs)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if deriveMsg != "" {
			httpx.WriteError(w, http.StatusBadRequest, deriveMsg)
			return
		}
		msg, err := validateDecisionRouteTargets(r.Context(), store, 0, m.RoutingStrategyArgs)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if msg != "" {
			httpx.WriteError(w, http.StatusBadRequest, msg)
			return
		}
		if err := store.CreateServiceModel(r.Context(), m); err != nil {
			writeServiceModelError(w, err)
			return
		}
		if derived {
			// 服务行已创建；派生候选边同步失败返回 500，客户端重试 PUT 即可补齐。
			if err := store.SyncAIModelTargets(r.Context(), m.ID, derivedIDs); err != nil {
				writeInternalError(w, err)
				return
			}
		}
		setAudit(r, auditActionCreate, auditResourceServiceModel, m.ID, serviceModelAuditName(m),
			serviceModelCreateAuditChanges(m)...)
		httpx.WriteJSON(w, http.StatusCreated, toServiceModelResponse(m))
	}
}

// handleUpdateServiceModel 实现 PUT /admin/service-models/{id}。
func handleUpdateServiceModel(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		var req serviceModelUpdateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		// 先读出既有行：策略校验需要知道最终生效的策略名与配置。
		current, err := store.GetServiceModel(r.Context(), id)
		if err != nil {
			writeServiceModelError(w, err)
			return
		}
		merged := *current
		fields := map[string]any{}
		if req.Name != nil {
			merged.Name = strings.TrimSpace(*req.Name)
			fields["name"] = merged.Name
		}
		if req.DisplayName != nil {
			merged.DisplayName = strings.TrimSpace(*req.DisplayName)
			fields["display_name"] = merged.DisplayName
		}
		if req.Description != nil {
			merged.Description = strings.TrimSpace(*req.Description)
			fields["description"] = merged.Description
		}
		if req.Enabled != nil {
			merged.Enabled = *req.Enabled
			fields["enabled"] = merged.Enabled
		}
		if req.RoutingStrategy != nil {
			merged.RoutingStrategy = strings.TrimSpace(*req.RoutingStrategy)
			fields["routing_strategy"] = merged.RoutingStrategy
		}
		if req.RoutingStrategyArgs != nil {
			merged.RoutingStrategyArgs = *req.RoutingStrategyArgs
			fields["routing_strategy_args"] = merged.RoutingStrategyArgs
		}
		if req.ClassificationFrequency != nil {
			merged.ClassificationFrequency = strings.TrimSpace(*req.ClassificationFrequency)
			fields["classification_frequency"] = merged.ClassificationFrequency
		}
		if req.ContextWindow != nil {
			merged.ContextWindow = *req.ContextWindow
			fields["context_window"] = merged.ContextWindow
		}
		if req.MaxOutputTokens != nil {
			merged.MaxOutputTokens = *req.MaxOutputTokens
			fields["max_output_tokens"] = merged.MaxOutputTokens
		}
		if req.SupportsImage != nil {
			merged.SupportsImage = *req.SupportsImage
			fields["supports_image"] = merged.SupportsImage
		}
		if req.EffortLevels != nil {
			if msg := model.ValidateEffortLevels(*req.EffortLevels); msg != "" {
				httpx.WriteError(w, http.StatusBadRequest, msg)
				return
			}
			merged.EffortLevels = model.JoinEffortLevels(*req.EffortLevels)
			fields["effort_levels"] = merged.EffortLevels
		}
		if req.Aliases != nil {
			merged.Aliases = model.EncodeServiceModelAliases(*req.Aliases)
		}
		if !validateServiceModelFields(w, r, &merged) {
			return
		}
		derivedIDs, derived, deriveMsg, err := deriveStrategyTargets(
			r.Context(), store, id, merged.RoutingStrategy, merged.RoutingStrategyArgs)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if deriveMsg != "" {
			httpx.WriteError(w, http.StatusBadRequest, deriveMsg)
			return
		}
		// 校验已就地规范化别名：写库字段必须是编码后的存储值。
		if req.Aliases != nil {
			fields["aliases"] = merged.Aliases
		}
		msg, err := validateDecisionRouteTargets(r.Context(), store, id, merged.RoutingStrategyArgs)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if msg != "" {
			httpx.WriteError(w, http.StatusBadRequest, msg)
			return
		}
		// 策略可能规范化了配置：任何更新都把校验后的配置写回（幂等）。
		if len(fields) > 0 {
			fields["routing_strategy_args"] = merged.RoutingStrategyArgs
		}
		updated, err := store.UpdateServiceModel(r.Context(), id, fields)
		if err != nil {
			writeServiceModelError(w, err)
			return
		}
		if derived {
			// 更新已落库；派生候选边同步失败返回 500，客户端重试 PUT 即可补齐。
			if err := store.SyncAIModelTargets(r.Context(), updated.ID, derivedIDs); err != nil {
				writeInternalError(w, err)
				return
			}
		}
		setAudit(r, auditActionUpdate, auditResourceServiceModel, updated.ID, serviceModelAuditName(updated),
			serviceModelUpdateAuditChanges(current, updated)...)
		httpx.WriteJSON(w, http.StatusOK, toServiceModelResponse(updated))
	}
}

// handleDeleteServiceModel 实现 DELETE /admin/service-models/{id}：
// 同事务级联清理关联边、密钥绑定与 scope=model 的护栏绑定（见 model.DeleteServiceModel）。
//
// 该删除会改到 guardrail_bindings，因此与其它护栏写路径一样必须同步 Reload 引擎快照
// （设计 §6.4）——否则本实例的旧快照里仍留着已删下游名的绑定。
func handleDeleteServiceModel(store *model.Store, eng *guardrail.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		target, err := store.GetServiceModel(r.Context(), id)
		if err != nil {
			writeServiceModelError(w, err)
			return
		}
		if err := store.DeleteServiceModel(r.Context(), id); err != nil {
			writeServiceModelError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceServiceModel, target.ID, serviceModelAuditName(target))
		if !reloadGuardrails(w, r, eng) {
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleListRouterStrategies 实现 GET /admin/service-models/strategies：
// 返回可用策略及其配置字段，供前端渲染表单。
func handleListRouterStrategies() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if routerStrategies == nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, "routing strategies are not available")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"strategies": routerStrategies.List()})
	}
}

// handlePreviewServiceModel 实现 POST /admin/service-models/{id}/preview：
// 对一个真实密钥与一段请求体跑一次策略判断，不发出转发请求。
func handlePreviewServiceModel(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if routerPreviewer == nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, "service model preview is not available")
			return
		}
		id, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		if _, err := store.GetServiceModel(r.Context(), id); err != nil {
			writeServiceModelError(w, err)
			return
		}
		var req struct {
			APIKeyID uint           `json:"api_key_id"`
			Request  map[string]any `json:"request"`
		}
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.APIKeyID == 0 {
			httpx.WriteError(w, http.StatusBadRequest, "api_key_id is required")
			return
		}
		if req.Request == nil {
			req.Request = map[string]any{}
		}
		result, err := routerPreviewer.Preview(r.Context(), id, req.APIKeyID, req.Request)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		httpx.WriteJSON(w, http.StatusOK, result)
	}
}

// handleListServiceModelTargets 实现 GET /admin/service-models/{id}/targets。
func handleListServiceModelTargets(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		if _, err := store.GetServiceModel(r.Context(), id); err != nil {
			writeServiceModelError(w, err)
			return
		}
		rows, err := store.ListAIModelTargets(r.Context(), id)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		out := make([]serviceModelTargetResponse, 0, len(rows))
		for i := range rows {
			out = append(out, toServiceModelTargetResponse(&rows[i]))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"targets": out})
	}
}

// handleCreateServiceModelTarget 实现 POST /admin/service-models/{id}/targets。
func handleCreateServiceModelTarget(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serviceModelID, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		if _, err := store.GetServiceModel(r.Context(), serviceModelID); err != nil {
			writeServiceModelError(w, err)
			return
		}
		var req serviceModelTargetCreateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.ProviderModelID == 0 {
			httpx.WriteError(w, http.StatusBadRequest, "provider_model_id is required")
			return
		}
		tier := strings.TrimSpace(req.Tier)
		if utf8.RuneCountInString(tier) > maxTargetTierLength {
			httpx.WriteError(w, http.StatusBadRequest, targetTierTooLongMsg)
			return
		}
		if _, err := store.GetAIModelByID(r.Context(), req.ProviderModelID); err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusBadRequest,
					fmt.Sprintf("upstream model %d not found", req.ProviderModelID))
				return
			}
			writeInternalError(w, err)
			return
		}
		target := &model.AIModelTarget{
			RouterID:   serviceModelID,
			UpstreamID: req.ProviderModelID,
			Priority:   req.Priority,
			Tier:       tier,
			Enabled:    true,
		}
		if req.Enabled != nil {
			target.Enabled = *req.Enabled
		}
		if err := store.CreateAIModelTarget(r.Context(), target); err != nil {
			writeServiceModelTargetError(w, err)
			return
		}
		setAudit(r, auditActionCreate, auditResourceServiceModelTarget, target.ID,
			serviceModelTargetAuditName(serviceModelID, target.ID), serviceModelTargetCreateAuditChanges(target)...)
		httpx.WriteJSON(w, http.StatusCreated, toServiceModelTargetResponse(target))
	}
}

// handleUpdateServiceModelTarget 实现 PUT /admin/service-models/{id}/targets/{targetID}。
func handleUpdateServiceModelTarget(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serviceModelID, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		targetID, ok := httpx.ParseUintID(r, "target_id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid target id")
			return
		}
		var req serviceModelTargetUpdateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		current, err := store.GetAIModelTarget(r.Context(), targetID)
		if err != nil {
			writeServiceModelTargetError(w, err)
			return
		}
		// 边只在其所属下游名下可写：避免跨下游名改边。
		if current.RouterID != serviceModelID {
			httpx.WriteError(w, http.StatusNotFound, "target not found")
			return
		}
		fields := map[string]any{}
		if req.ProviderModelID != nil {
			if *req.ProviderModelID == 0 {
				httpx.WriteError(w, http.StatusBadRequest, "provider_model_id must be > 0")
				return
			}
			if _, err := store.GetAIModelByID(r.Context(), *req.ProviderModelID); err != nil {
				if model.IsNotFound(err) {
					httpx.WriteError(w, http.StatusBadRequest,
						fmt.Sprintf("upstream model %d not found", *req.ProviderModelID))
					return
				}
				writeInternalError(w, err)
				return
			}
			fields["upstream_id"] = *req.ProviderModelID
		}
		if req.Priority != nil {
			fields["priority"] = *req.Priority
		}
		if req.Tier != nil {
			tier := strings.TrimSpace(*req.Tier)
			if utf8.RuneCountInString(tier) > maxTargetTierLength {
				httpx.WriteError(w, http.StatusBadRequest, targetTierTooLongMsg)
				return
			}
			fields["tier"] = tier
		}
		if req.Enabled != nil {
			fields["enabled"] = *req.Enabled
		}
		updated, err := store.UpdateAIModelTarget(r.Context(), targetID, fields)
		if err != nil {
			writeServiceModelTargetError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceServiceModelTarget, updated.ID,
			serviceModelTargetAuditName(serviceModelID, updated.ID),
			serviceModelTargetUpdateAuditChanges(current, updated)...)
		httpx.WriteJSON(w, http.StatusOK, toServiceModelTargetResponse(updated))
	}
}

// handleDeleteServiceModelTarget 实现 DELETE /admin/service-models/{id}/targets/{targetID}。
//
// 删边可能使自动下游模型候选边归零并被级联删除（连带 scope=model 护栏绑定），
// 必须同步 Reload 引擎快照（设计 §6.4）。
func handleDeleteServiceModelTarget(store *model.Store, eng *guardrail.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		serviceModelID, ok := parseServiceModelID(w, r)
		if !ok {
			return
		}
		targetID, ok := httpx.ParseUintID(r, "target_id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid target id")
			return
		}
		current, err := store.GetAIModelTarget(r.Context(), targetID)
		if err != nil {
			writeServiceModelTargetError(w, err)
			return
		}
		if current.RouterID != serviceModelID {
			httpx.WriteError(w, http.StatusNotFound, "target not found")
			return
		}
		if _, err := store.DeleteAIModelTarget(r.Context(), targetID); err != nil {
			writeServiceModelTargetError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceServiceModelTarget, current.ID,
			serviceModelTargetAuditName(serviceModelID, current.ID))
		if !reloadGuardrails(w, r, eng) {
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// serviceModelAuditName 返回下游模型的审计标识（展示名优先）。
func serviceModelAuditName(m *model.AIModel) string {
	if m == nil {
		return ""
	}
	if m.Name != "" {
		return m.Name
	}
	return m.DisplayName
}

// serviceModelCreateAuditChanges 描述新建下游模型的初始可配置字段（Before 恒为 nil）。
func serviceModelCreateAuditChanges(m *model.AIModel) []auditChange {
	return []auditChange{
		{Field: "name", Before: nil, After: m.Name},
		{Field: "display_name", Before: nil, After: m.DisplayName},
		{Field: "description", Before: nil, After: m.Description},
		{Field: "enabled", Before: nil, After: m.Enabled},
		{Field: "routing_strategy", Before: nil, After: m.RoutingStrategy},
		{Field: "routing_strategy_args", Before: nil, After: m.RoutingStrategyArgs},
		{Field: "classification_frequency", Before: nil, After: m.ClassificationFrequency},
		{Field: "context_window", Before: nil, After: m.ContextWindow},
		{Field: "max_output_tokens", Before: nil, After: m.MaxOutputTokens},
		{Field: "supports_image", Before: nil, After: m.SupportsImage},
		{Field: "effort_levels", Before: nil, After: model.SplitEffortLevels(m.EffortLevels)},
		{Field: "aliases", Before: nil, After: model.ParseServiceModelAliases(m.Aliases)},
	}
}

// serviceModelUpdateAuditChanges 只记录更新前后实际发生变化的字段。
func serviceModelUpdateAuditChanges(before, after *model.AIModel) []auditChange {
	if before == nil || after == nil {
		return nil
	}
	changes := make([]auditChange, 0, 12)
	add := func(field string, b, a any, changed bool) {
		if changed {
			changes = append(changes, auditChange{Field: field, Before: b, After: a})
		}
	}
	add("name", before.Name, after.Name, before.Name != after.Name)
	add("display_name", before.DisplayName, after.DisplayName, before.DisplayName != after.DisplayName)
	add("description", before.Description, after.Description, before.Description != after.Description)
	add("enabled", before.Enabled, after.Enabled, before.Enabled != after.Enabled)
	add("routing_strategy", before.RoutingStrategy, after.RoutingStrategy,
		before.RoutingStrategy != after.RoutingStrategy)
	add("routing_strategy_args", before.RoutingStrategyArgs, after.RoutingStrategyArgs,
		before.RoutingStrategyArgs != after.RoutingStrategyArgs)
	add("classification_frequency", before.ClassificationFrequency, after.ClassificationFrequency,
		before.ClassificationFrequency != after.ClassificationFrequency)
	add("context_window", before.ContextWindow, after.ContextWindow,
		before.ContextWindow != after.ContextWindow)
	add("max_output_tokens", before.MaxOutputTokens, after.MaxOutputTokens,
		before.MaxOutputTokens != after.MaxOutputTokens)
	add("supports_image", before.SupportsImage, after.SupportsImage,
		before.SupportsImage != after.SupportsImage)
	beforeEffort := model.SplitEffortLevels(before.EffortLevels)
	afterEffort := model.SplitEffortLevels(after.EffortLevels)
	add("effort_levels", beforeEffort, afterEffort, !slices.Equal(beforeEffort, afterEffort))
	beforeAliases := model.ParseServiceModelAliases(before.Aliases)
	afterAliases := model.ParseServiceModelAliases(after.Aliases)
	add("aliases", beforeAliases, afterAliases, !slices.Equal(beforeAliases, afterAliases))
	return changes
}

// serviceModelTargetAuditName 返回关联边的审计标识。
func serviceModelTargetAuditName(serviceModelID, targetID uint) string {
	return fmt.Sprintf("service_model:%d/target:%d", serviceModelID, targetID)
}

// serviceModelTargetCreateAuditChanges 描述新建关联边的初始字段（Before 恒为 nil）。
func serviceModelTargetCreateAuditChanges(t *model.AIModelTarget) []auditChange {
	return []auditChange{
		{Field: "provider_model_id", Before: nil, After: t.UpstreamID},
		{Field: "priority", Before: nil, After: t.Priority},
		{Field: "tier", Before: nil, After: t.Tier},
		{Field: "enabled", Before: nil, After: t.Enabled},
	}
}

// serviceModelTargetUpdateAuditChanges 只记录关联边实际发生变化的字段。
func serviceModelTargetUpdateAuditChanges(before, after *model.AIModelTarget) []auditChange {
	if before == nil || after == nil {
		return nil
	}
	changes := make([]auditChange, 0, 3)
	add := func(field string, b, a any, changed bool) {
		if changed {
			changes = append(changes, auditChange{Field: field, Before: b, After: a})
		}
	}
	add("provider_model_id", before.UpstreamID, after.UpstreamID, before.UpstreamID != after.UpstreamID)
	add("priority", before.Priority, after.Priority, before.Priority != after.Priority)
	add("tier", before.Tier, after.Tier, before.Tier != after.Tier)
	add("enabled", before.Enabled, after.Enabled, before.Enabled != after.Enabled)
	return changes
}

// decisionRouteTierConfig 是 decision 路由配置中与候选边引用校验相关的字段。
type decisionRouteTierConfig struct {
	tiers          map[string]struct{}
	defaultModelID uint
}

// parseDecisionRouteTierConfig 解析 decision 路由配置；配置不可解析或未含 tiers 时返回 false，
// 此时层级引用校验不生效，保持旧配置与其他策略的写入行为不变。
func parseDecisionRouteTierConfig(args string) (decisionRouteTierConfig, bool) {
	var raw struct {
		Tiers *[]struct {
			ID string `json:"id"`
		} `json:"tiers"`
		DefaultModelID uint `json:"default_model_id"`
	}
	if err := json.Unmarshal([]byte(args), &raw); err != nil || raw.Tiers == nil {
		return decisionRouteTierConfig{}, false
	}
	cfg := decisionRouteTierConfig{
		tiers:          make(map[string]struct{}, len(*raw.Tiers)),
		defaultModelID: raw.DefaultModelID,
	}
	for _, tier := range *raw.Tiers {
		cfg.tiers[strings.TrimSpace(tier.ID)] = struct{}{}
	}
	return cfg, true
}

// validateDecisionRouteTargetsList 按给定候选边集合校验 decision 路由的层级引用完整性：
// 启用中的边必须标注已定义层级，default_model_id 非 0 时必须指向该路由的某条边。
// 空边集合法（新建路由尚无候选边）。
func validateDecisionRouteTargetsList(args string, targets []model.AIModelTarget) string {
	cfg, ok := parseDecisionRouteTierConfig(args)
	if !ok {
		return ""
	}
	for _, target := range targets {
		if !target.Enabled {
			continue
		}
		if msg := validateDecisionRouteTier(cfg, target.Tier, target.ID, target.UpstreamID); msg != "" {
			return msg
		}
	}
	if cfg.defaultModelID != 0 {
		found := false
		for _, target := range targets {
			if target.UpstreamID == cfg.defaultModelID {
				found = true
				break
			}
		}
		if !found {
			return "invalid config: default_model_id must be a target of this route"
		}
	}
	return ""
}

// validateDecisionRouteTier 校验单条候选边的 tier 是否在路由配置的 tiers 中。
// 错误文案同时带上候选边 id、上游 id 与 tier 标签，导入时边尚未落库（id 为 0）也能定位。
func validateDecisionRouteTier(cfg decisionRouteTierConfig, tier string, targetID, upstreamID uint) string {
	tier = strings.TrimSpace(tier)
	if tier != "" {
		if _, defined := cfg.tiers[tier]; defined {
			return ""
		}
	}
	return fmt.Sprintf("invalid config: tier of target %d (provider_model_id %d, tier %q) is not defined",
		targetID, upstreamID, tier)
}

// validateDecisionRouteTargets 读取路由既有候选边并校验层级引用完整性。
// 新建路由（routerID 为 0、尚无候选边）同样适用，因此 default_model_id 必须为 0。
func validateDecisionRouteTargets(
	ctx context.Context, store *model.Store, routerID uint, args string,
) (string, error) {
	if _, ok := parseDecisionRouteTierConfig(args); !ok {
		return "", nil
	}
	targets, err := store.ListAIModelTargets(ctx, routerID)
	if err != nil {
		return "", fmt.Errorf("list service model targets: %w", err)
	}
	return validateDecisionRouteTargetsList(args, targets), nil
}

// deriveStrategyTargets 返回策略配置派生的有序候选上游 ID。
// 第二个返回值表示该策略是否属于派生策略；msg 为英文校验错误文案，空串表示通过。
func deriveStrategyTargets(
	ctx context.Context, store *model.Store, routerID uint, strategy, args string,
) (ids []uint, derived bool, msg string, err error) {
	if routerStrategies == nil {
		return nil, false, "", nil
	}
	ids, derived, err = routerStrategies.DeriveTargets(ctx, strategy, args)
	if err != nil {
		return nil, false, "", fmt.Errorf("derive strategy targets: %w", err)
	}
	if !derived {
		return nil, false, "", nil
	}
	for _, upstreamID := range ids {
		if upstreamID == routerID {
			return nil, true, "invalid config: rule target cannot be the router itself", nil
		}
		if _, err := store.GetAIModelByID(ctx, upstreamID); err != nil {
			if model.IsNotFound(err) {
				return nil, true, fmt.Sprintf("invalid config: rule target upstream model %d not found", upstreamID), nil
			}
			return nil, true, "", fmt.Errorf("lookup rule target upstream model %d: %w", upstreamID, err)
		}
	}
	return ids, true, "", nil
}

// validateServiceModelFields 做结构性校验并调用策略的语义校验；失败时已写出 400。
func validateServiceModelFields(w http.ResponseWriter, r *http.Request, m *model.AIModel) bool {
	if msg := applyServiceModelValidation(r.Context(), m); msg != "" {
		httpx.WriteError(w, http.StatusBadRequest, msg)
		return false
	}
	return true
}

// applyServiceModelValidation 校验下游模型字段并就地规范化策略配置（不写 HTTP 响应），
// 返回英文错误文案，空串表示通过。管理面端点与导入（POST /admin/import）共用本函数，
// 避免两条写路径的校验口径漂移。
func applyServiceModelValidation(ctx context.Context, m *model.AIModel) string {
	// 别名统一在写路径入口规范化：管理面 POST/PUT 与导入共用本函数，避免口径漂移。
	aliases, err := model.NormalizeServiceModelAliases(model.ParseServiceModelAliases(m.Aliases))
	if err != nil {
		return err.Error()
	}
	m.Aliases = model.EncodeServiceModelAliases(aliases)
	if m.ClassificationFrequency == "" {
		// 缺省按 every_request 落库（列默认值同口径）。
		m.ClassificationFrequency = model.ClassificationFrequencyEveryRequest
	}
	switch m.ClassificationFrequency {
	case model.ClassificationFrequencyEveryRequest,
		model.ClassificationFrequencyPerMessage,
		model.ClassificationFrequencyPerSession:
	default:
		return "classification_frequency must be one of every_request, per_message, per_session"
	}
	if strings.TrimSpace(m.Name) == "" {
		return "name is required"
	}
	if m.RoutingStrategy == "" {
		return "routing_strategy is required"
	}
	if m.ContextWindow < 0 {
		return "context_window must not be negative"
	}
	if m.MaxOutputTokens < 0 {
		return "max_output_tokens must not be negative"
	}
	if routerStrategies == nil {
		// 未装配策略能力（仅测试环境可能）：只校验 JSON 合法。
		if m.RoutingStrategyArgs != "" && !json.Valid([]byte(m.RoutingStrategyArgs)) {
			return "routing_strategy_args must be valid json"
		}
		return ""
	}
	normalized, err := routerStrategies.ValidateConfig(ctx, m.RoutingStrategy, m.RoutingStrategyArgs)
	if err != nil {
		// 未知策略与非法配置都是调用方的输入问题，一律 400；这里显式区分出
		// 共享哨兵 dto.ErrUnknownStrategy（经 ErrUnknownStrategy 别名），保证装配方
		// 换了包装方式也不会退化成 500。
		if errors.Is(err, ErrUnknownStrategy) {
			return ErrUnknownStrategy.Error() + ": " + m.RoutingStrategy
		}
		return err.Error()
	}
	m.RoutingStrategyArgs = string(normalized)
	return ""
}

// writeServiceModelError 把 model 层错误映射成 HTTP 响应。
func writeServiceModelError(w http.ResponseWriter, err error) {
	var refErr *model.ServiceModelTargetRefsError
	if errors.As(err, &refErr) {
		httpx.WriteError(w, http.StatusConflict,
			fmt.Sprintf("this service model is a target of %d service model(s); detach it before deleting", refErr.Count))
		return
	}
	switch {
	case errors.Is(err, model.ErrServiceModelNotFound), errors.Is(err, model.ErrNotDownstreamModel):
		httpx.WriteError(w, http.StatusNotFound, "service model not found")
	case errors.Is(err, model.ErrNameKeyTaken):
		httpx.WriteError(w, http.StatusConflict, "a service model with the same name already exists")
	case model.IsNotFound(err):
		httpx.WriteError(w, http.StatusNotFound, "service model not found")
	case errors.Is(err, model.ErrServiceModelConflict):
		// 冲突错误同时是 ValidationError；只回清洗后的英文冲突原因。
		httpx.WriteError(w, http.StatusBadRequest, cleanServiceModelConflict(err))
	case model.IsValidationError(err):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	default:
		writeInternalError(w, err)
	}
}

// cleanServiceModelConflict 去掉冲突错误冗余的内部哨兵后缀，只保留英文冲突原因。
// 管理面错误响应与导入明细（真实导入与 dry-run）共用同一份文案口径。
func cleanServiceModelConflict(err error) string {
	return strings.TrimSuffix(err.Error(), ": "+model.ErrServiceModelConflict.Error())
}

// writeServiceModelTargetError 把关联边的 model 层错误映射成 HTTP 响应。
//
// 重复边由唯一约束报出，按 409 处理：它是「资源已存在」而非参数非法。
func writeServiceModelTargetError(w http.ResponseWriter, err error) {
	switch {
	case model.IsDuplicated(err):
		httpx.WriteError(w, http.StatusConflict,
			"this upstream model is already a target")
	case model.IsNotFound(err):
		httpx.WriteError(w, http.StatusNotFound, "target not found")
	case model.IsValidationError(err):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	default:
		writeInternalError(w, err)
	}
}

// parseServiceModelID 解析路径里的下游模型 ID；非法时写出 400。
func parseServiceModelID(w http.ResponseWriter, r *http.Request) (uint, bool) {
	id, ok := httpx.ParseUintID(r, "id")
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "invalid service model id")
		return 0, false
	}
	return id, true
}
