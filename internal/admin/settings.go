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

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"

	"aigate/internal/agentua"
	"aigate/internal/billing"
	"aigate/internal/crypto"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/notify"
	"aigate/internal/quota"
)

// 全局配额作用域取值。
const (
	quotaScopeSite  = "site"
	quotaScopeGroup = "group"
)

type settingsResponse struct {
	DefaultTokenQuotaRules string `json:"default_token_quota_rules"`
	GlobalTokenQuotaRules  string `json:"global_token_quota_rules"`
	QuotaUnit              string `json:"quota_unit"`
	GlobalQuotaScope       string `json:"global_quota_scope"`
	// GlobalRPMLimit / GlobalTPMLimit / GlobalMaxParallelRequests 全站限流与并发上限（0 = 不限）。
	GlobalRPMLimit            int `json:"global_rpm_limit"`
	GlobalTPMLimit            int `json:"global_tpm_limit"`
	GlobalMaxParallelRequests int `json:"global_max_parallel_requests"`
	UserKeyLimit              int `json:"user_key_limit"`
	// PlatformCurrency 平台结算币种（ISO 4217 三位大写，全局唯一）。
	PlatformCurrency string `json:"platform_currency"`
	// AgentUARules User-Agent 规范化规则；未初始化时以空数组返回，不返回 null。
	AgentUARules []agentua.Rule `json:"agent_ua_rules"`
	// SMTP 邮件通知配置；smtp_password 只写不读，仅暴露是否已设置。
	SMTPHost        string `json:"smtp_host"`
	SMTPPort        int    `json:"smtp_port"`
	SMTPUsername    string `json:"smtp_username"`
	SMTPPasswordSet bool   `json:"smtp_password_set"`
	SMTPFrom        string `json:"smtp_from"`
	SMTPSecurity    string `json:"smtp_security"`
	PublicBaseURL   string `json:"public_base_url"`
	// 成本告警配置：开关、预算消耗阈值（百分比）、消耗突增倍数与最小金额门槛。
	CostAlertEnabled         bool    `json:"cost_alert_enabled"`
	CostBurnThresholdPercent int     `json:"cost_burn_threshold_percent"`
	CostSpikeMultiplier      float64 `json:"cost_spike_multiplier"`
	CostSpikeMinAmount       int64   `json:"cost_spike_min_amount"`
}

// settingsUpdateRequest 是局部更新请求：指针字段用于区分「未传」与「零值」。
type settingsUpdateRequest struct {
	DefaultTokenQuotaRules    *string `json:"default_token_quota_rules"`
	GlobalTokenQuotaRules     *string `json:"global_token_quota_rules"`
	QuotaUnit                 *string `json:"quota_unit"`
	GlobalQuotaScope          *string `json:"global_quota_scope"`
	GlobalRPMLimit            *int    `json:"global_rpm_limit"`
	GlobalTPMLimit            *int    `json:"global_tpm_limit"`
	GlobalMaxParallelRequests *int    `json:"global_max_parallel_requests"`
	UserKeyLimit              *int    `json:"user_key_limit"`
	PlatformCurrency          *string `json:"platform_currency"`
	// AgentUARules 必须是 JSON 数组；RawMessage 用于区分「未传」（nil）与显式 null（"null"）。
	AgentUARules  json.RawMessage `json:"agent_ua_rules"`
	SMTPHost      *string         `json:"smtp_host"`
	SMTPPort      *int            `json:"smtp_port"`
	SMTPUsername  *string         `json:"smtp_username"`
	SMTPPassword  *string         `json:"smtp_password"`
	SMTPFrom      *string         `json:"smtp_from"`
	SMTPSecurity  *string         `json:"smtp_security"`
	PublicBaseURL *string         `json:"public_base_url"`
	// 成本告警配置；指针用于区分「未传」与零值。
	CostAlertEnabled         *bool    `json:"cost_alert_enabled"`
	CostBurnThresholdPercent *int     `json:"cost_burn_threshold_percent"`
	CostSpikeMultiplier      *float64 `json:"cost_spike_multiplier"`
	CostSpikeMinAmount       *int64   `json:"cost_spike_min_amount"`
}

func handleGetSettings(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		resp, err := toSettingsResponse(st)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	}
}

// handleUpdateSettings 局部更新全局设置；改动平台结算币种后失效数据面的结算币种缓存，
// 改动 User-Agent 规则后同步刷新规则引擎快照。
func handleUpdateSettings(store *model.Store, src *billing.StoreSource, agentUA *agentua.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req settingsUpdateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		before, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		// 存量空值按缺省 token 处理，作为「是否切换单位」的比较基准。
		effectiveUnit := before.QuotaUnit
		if effectiveUnit == "" {
			effectiveUnit = model.QuotaUnitToken
		}
		targetUnit := effectiveUnit
		fields := make(map[string]any)
		// 成本告警字段先整体校验范围，再写入待更新字段，避免非法值部分落库。
		if req.CostBurnThresholdPercent != nil {
			if *req.CostBurnThresholdPercent < 1 || *req.CostBurnThresholdPercent > 100 {
				httpx.WriteError(w, http.StatusBadRequest,
					"cost_burn_threshold_percent must be between 1 and 100")
				return
			}
		}
		if req.CostSpikeMultiplier != nil {
			if *req.CostSpikeMultiplier < 1 || *req.CostSpikeMultiplier > 1000 {
				httpx.WriteError(w, http.StatusBadRequest,
					"cost_spike_multiplier must be between 1 and 1000")
				return
			}
		}
		if req.CostSpikeMinAmount != nil && *req.CostSpikeMinAmount < 0 {
			httpx.WriteError(w, http.StatusBadRequest,
				"cost_spike_min_amount must not be negative")
			return
		}
		if req.CostAlertEnabled != nil {
			fields["cost_alert_enabled"] = *req.CostAlertEnabled
		}
		if req.CostBurnThresholdPercent != nil {
			fields["cost_burn_threshold_percent"] = *req.CostBurnThresholdPercent
		}
		if req.CostSpikeMultiplier != nil {
			fields["cost_spike_multiplier"] = *req.CostSpikeMultiplier
		}
		if req.CostSpikeMinAmount != nil {
			fields["cost_spike_min_amount"] = *req.CostSpikeMinAmount
		}
		if req.QuotaUnit != nil {
			unit := *req.QuotaUnit
			if unit != model.QuotaUnitToken && unit != model.QuotaUnitCost {
				httpx.WriteError(w, http.StatusBadRequest, "quota_unit must be token or cost")
				return
			}
			targetUnit = unit
			fields["quota_unit"] = unit
		}
		// 切换单位前确认其它预算作用域没有任何规则：只忽略本请求显式提供了的
		// settings 规则字段（随后按新单位重校验），避免旧单位规则被静默改写。
		if targetUnit != effectiveUnit {
			scopes, err := store.ListQuotaRuleScopes(r.Context())
			if err != nil {
				writeInternalError(w, err)
				return
			}
			ignored := make(map[string]struct{}, 2)
			if req.DefaultTokenQuotaRules != nil {
				ignored[model.QuotaRuleFieldSettingsDefault] = struct{}{}
			}
			if req.GlobalTokenQuotaRules != nil {
				ignored[model.QuotaRuleFieldSettingsGlobal] = struct{}{}
			}
			blocking := make([]string, 0)
			for _, scope := range scopes {
				if scope.Rules <= 0 {
					continue
				}
				if _, ok := ignored[scope.Field]; ok {
					continue
				}
				blocking = append(blocking, scope.Field)
			}
			if len(blocking) > 0 {
				httpx.WriteError(w, http.StatusBadRequest,
					"quota_unit cannot be changed while quota rules exist in "+strings.Join(blocking, ", "))
				return
			}
		}
		if req.DefaultTokenQuotaRules != nil {
			normalized, err := normalizeRulesJSON("default_token_quota_rules", *req.DefaultTokenQuotaRules, targetUnit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["default_token_quota_rules"] = normalized
		}
		if req.GlobalTokenQuotaRules != nil {
			normalized, err := normalizeRulesJSON("global_token_quota_rules", *req.GlobalTokenQuotaRules, targetUnit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["global_token_quota_rules"] = normalized
		}
		if req.GlobalQuotaScope != nil {
			scope := *req.GlobalQuotaScope
			if scope != quotaScopeSite && scope != quotaScopeGroup {
				httpx.WriteError(w, http.StatusBadRequest, "global_quota_scope must be site or group")
				return
			}
			fields["global_quota_scope"] = scope
		}
		if req.UserKeyLimit != nil {
			if *req.UserKeyLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "user_key_limit must be >= 0")
				return
			}
			fields["user_key_limit"] = *req.UserKeyLimit
		}
		if req.GlobalRPMLimit != nil {
			if *req.GlobalRPMLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "global_rpm_limit must be >= 0")
				return
			}
			fields["global_rpm_limit"] = *req.GlobalRPMLimit
		}
		if req.GlobalTPMLimit != nil {
			if *req.GlobalTPMLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "global_tpm_limit must be >= 0")
				return
			}
			fields["global_tpm_limit"] = *req.GlobalTPMLimit
		}
		if req.GlobalMaxParallelRequests != nil {
			if *req.GlobalMaxParallelRequests < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "global_max_parallel_requests must be >= 0")
				return
			}
			fields["global_max_parallel_requests"] = *req.GlobalMaxParallelRequests
		}
		// 结算币种必须显式给出（空串不是「未配置」，而是非法值）。
		if req.PlatformCurrency != nil {
			currency, ok := normalizeCurrency(*req.PlatformCurrency)
			if !ok || currency == "" {
				httpx.WriteError(w, http.StatusBadRequest, "platform_currency must be a 3-letter ISO 4217 code")
				return
			}
			fields["platform_currency"] = currency
		}
		if req.AgentUARules != nil {
			rules, err := agentua.DecodeRules(req.AgentUARules)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["agent_ua_rules"] = agentua.MarshalRules(rules)
		}

		// SMTP 配置按「当前配置 + 本次字段」构造候选态整体校验，校验失败不落库。
		// 仅在本次请求涉及 SMTP 字段时才校验：无关字段更新不得读取或解密已保存密码，
		// 否则主密钥不匹配/旧密码密文损坏会让设置更新都失败。
		// 候选态从原始设置行构造，已保存密码只按「是否存在」参与校验、不解密。
		smtpSubmitted := req.SMTPHost != nil || req.SMTPPort != nil || req.SMTPUsername != nil ||
			req.SMTPPassword != nil || req.SMTPFrom != nil || req.SMTPSecurity != nil || req.PublicBaseURL != nil
		// 密码只在非空时更新；空串/省略保持原明文，避免误清空。
		newPassword := ""
		if req.SMTPPassword != nil && *req.SMTPPassword != "" {
			newPassword = *req.SMTPPassword
		}
		if smtpSubmitted {
			candidate := model.SMTPSettings{
				Host:          before.SMTPHost,
				Port:          before.SMTPPort,
				Username:      before.SMTPUsername,
				Password:      newPassword,
				From:          before.SMTPFrom,
				Security:      before.SMTPSecurity,
				PublicBaseURL: before.PublicBaseURL,
			}
			if req.SMTPHost != nil {
				host := strings.TrimSpace(*req.SMTPHost)
				candidate.Host = host
				fields["smtp_host"] = host
			}
			if req.SMTPPort != nil {
				candidate.Port = *req.SMTPPort
				fields["smtp_port"] = *req.SMTPPort
			}
			if req.SMTPUsername != nil {
				username := strings.TrimSpace(*req.SMTPUsername)
				candidate.Username = username
				fields["smtp_username"] = username
			}
			if req.SMTPFrom != nil {
				from := strings.TrimSpace(*req.SMTPFrom)
				candidate.From = from
				fields["smtp_from"] = from
			}
			if req.SMTPSecurity != nil {
				security := strings.TrimSpace(*req.SMTPSecurity)
				candidate.Security = security
				fields["smtp_security"] = security
			}
			if req.PublicBaseURL != nil {
				baseURL := strings.TrimRight(strings.TrimSpace(*req.PublicBaseURL), "/")
				candidate.PublicBaseURL = baseURL
				fields["public_base_url"] = baseURL
			}
			if err := notify.ValidateSMTPSettingsCandidate(&candidate, newPassword != "" || before.SMTPPassword != ""); err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if newPassword != "" {
			sealed, err := crypto.Seal(newPassword)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			fields["smtp_password"] = sealed
		}
		st, err := store.UpdateSettings(r.Context(), fields)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceSettings, 0, "settings",
			settingsAuditChanges(before, st)...)
		// 结算币种是独立缓存的；其余字段变更时该失效是无害的幂等操作。
		if req.PlatformCurrency != nil {
			invalidatePlatformCurrency(src)
		}
		if req.AgentUARules != nil && agentUA != nil {
			if err := agentUA.Reload(r.Context()); err != nil {
				slog.Error("user-agent rules reload failed after admin write", "error", err)
				httpx.WriteError(w, http.StatusInternalServerError,
					"settings saved, but this instance failed to reload user-agent rules: "+err.Error())
				return
			}
		}
		resp, err := toSettingsResponse(st)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	}
}

// toSettingsResponse 组装响应；未初始化的规则字段返回空数组（非 nil，JSON 编码为 []）。
func toSettingsResponse(st *model.Setting) (settingsResponse, error) {
	rules := []agentua.Rule{}
	if st.AgentUARules != "" {
		var err error
		rules, err = agentua.DecodeRules([]byte(st.AgentUARules))
		if err != nil {
			return settingsResponse{}, err
		}
	}
	return settingsResponse{
		DefaultTokenQuotaRules:    st.DefaultTokenQuotaRules,
		GlobalTokenQuotaRules:     st.GlobalTokenQuotaRules,
		QuotaUnit:                 quotaUnitOrDefault(st.QuotaUnit),
		GlobalQuotaScope:          st.GlobalQuotaScope,
		GlobalRPMLimit:            st.GlobalRPMLimit,
		GlobalTPMLimit:            st.GlobalTPMLimit,
		GlobalMaxParallelRequests: st.GlobalMaxParallelRequests,
		UserKeyLimit:              st.UserKeyLimit,
		PlatformCurrency:          st.PlatformCurrency,
		AgentUARules:              rules,
		SMTPHost:                  st.SMTPHost,
		SMTPPort:                  st.SMTPPort,
		SMTPUsername:              st.SMTPUsername,
		SMTPPasswordSet:           st.SMTPPassword != "",
		SMTPFrom:                  st.SMTPFrom,
		SMTPSecurity:              st.SMTPSecurity,
		PublicBaseURL:             st.PublicBaseURL,
		CostAlertEnabled:          st.CostAlertEnabled,
		CostBurnThresholdPercent:  st.CostBurnThresholdPercent,
		CostSpikeMultiplier:       st.CostSpikeMultiplier,
		CostSpikeMinAmount:        st.CostSpikeMinAmount,
	}, nil
}

// quotaUnitOrDefault 把存量空值回退为缺省 token，避免对外暴露空单位。
func quotaUnitOrDefault(unit string) string {
	if unit == "" {
		return model.QuotaUnitToken
	}
	return unit
}

// normalizeRulesJSON 校验并规范化配额规则文本。
//
// 入参必须是非空的 JSON 数组文本（拒绝空串、null 与非数组），并通过 quota.NormalizeRules
// 完成规则级校验（重复 mode、limit<-1、end<=start、custom start 自动填充）与规范化序列化；
// 同时要求每条规则的有效计量单位与全局预算单位 unit 一致。
func normalizeRulesJSON(name, raw, unit string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%s must not be empty (use [] for explicit unlimited)", name)
	}
	var arr []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &arr); err != nil || arr == nil {
		return "", fmt.Errorf("%s must be a valid JSON array", name)
	}
	normalized, err := quota.NormalizeRulesForUnit(trimmed, unit)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return normalized, nil
}

// currentQuotaUnit 读取当前全局预算计量单位；存量空值按缺省 token 处理。
func currentQuotaUnit(ctx context.Context, store *model.Store) (string, error) {
	st, err := store.GetSettings(ctx)
	if err != nil {
		return "", err
	}
	if st.QuotaUnit == "" {
		return model.QuotaUnitToken, nil
	}
	return st.QuotaUnit, nil
}

// settingsAuditChanges 逐字段比较更新前后的全局设置，只记录实际变化项。
func settingsAuditChanges(before, after *model.Setting) []auditChange {
	changes := make([]auditChange, 0, 16)
	if before.DefaultTokenQuotaRules != after.DefaultTokenQuotaRules {
		changes = append(changes, auditChange{
			Field:  "default_token_quota_rules",
			Before: before.DefaultTokenQuotaRules,
			After:  after.DefaultTokenQuotaRules,
		})
	}
	if before.GlobalTokenQuotaRules != after.GlobalTokenQuotaRules {
		changes = append(changes, auditChange{
			Field:  "global_token_quota_rules",
			Before: before.GlobalTokenQuotaRules,
			After:  after.GlobalTokenQuotaRules,
		})
	}
	if before.QuotaUnit != after.QuotaUnit {
		changes = append(changes, auditChange{
			Field:  "quota_unit",
			Before: before.QuotaUnit,
			After:  after.QuotaUnit,
		})
	}
	if before.GlobalQuotaScope != after.GlobalQuotaScope {
		changes = append(changes, auditChange{
			Field:  "global_quota_scope",
			Before: before.GlobalQuotaScope,
			After:  after.GlobalQuotaScope,
		})
	}
	if before.GlobalRPMLimit != after.GlobalRPMLimit {
		changes = append(changes, auditChange{
			Field:  "global_rpm_limit",
			Before: before.GlobalRPMLimit,
			After:  after.GlobalRPMLimit,
		})
	}
	if before.GlobalTPMLimit != after.GlobalTPMLimit {
		changes = append(changes, auditChange{
			Field:  "global_tpm_limit",
			Before: before.GlobalTPMLimit,
			After:  after.GlobalTPMLimit,
		})
	}
	if before.GlobalMaxParallelRequests != after.GlobalMaxParallelRequests {
		changes = append(changes, auditChange{
			Field:  "global_max_parallel_requests",
			Before: before.GlobalMaxParallelRequests,
			After:  after.GlobalMaxParallelRequests,
		})
	}
	if before.UserKeyLimit != after.UserKeyLimit {
		changes = append(changes, auditChange{
			Field:  "user_key_limit",
			Before: before.UserKeyLimit,
			After:  after.UserKeyLimit,
		})
	}
	if before.PlatformCurrency != after.PlatformCurrency {
		changes = append(changes, auditChange{
			Field:  "platform_currency",
			Before: before.PlatformCurrency,
			After:  after.PlatformCurrency,
		})
	}
	if before.AgentUARules != after.AgentUARules {
		changes = append(changes, auditChange{
			Field:  "agent_ua_rules",
			Before: before.AgentUARules,
			After:  after.AgentUARules,
		})
	}
	if before.SMTPHost != after.SMTPHost {
		changes = append(changes, auditChange{
			Field:  "smtp_host",
			Before: before.SMTPHost,
			After:  after.SMTPHost,
		})
	}
	if before.SMTPPort != after.SMTPPort {
		changes = append(changes, auditChange{
			Field:  "smtp_port",
			Before: before.SMTPPort,
			After:  after.SMTPPort,
		})
	}
	if before.SMTPUsername != after.SMTPUsername {
		changes = append(changes, auditChange{
			Field:  "smtp_username",
			Before: before.SMTPUsername,
			After:  after.SMTPUsername,
		})
	}
	// 密码永不以明文/密文形式进入审计，只记录发生过变更。
	if before.SMTPPassword != after.SMTPPassword {
		changes = append(changes, auditChange{
			Field:  "smtp_password",
			Before: "***",
			After:  "***",
		})
	}
	if before.SMTPFrom != after.SMTPFrom {
		changes = append(changes, auditChange{
			Field:  "smtp_from",
			Before: before.SMTPFrom,
			After:  after.SMTPFrom,
		})
	}
	if before.SMTPSecurity != after.SMTPSecurity {
		changes = append(changes, auditChange{
			Field:  "smtp_security",
			Before: before.SMTPSecurity,
			After:  after.SMTPSecurity,
		})
	}
	if before.PublicBaseURL != after.PublicBaseURL {
		changes = append(changes, auditChange{
			Field:  "public_base_url",
			Before: before.PublicBaseURL,
			After:  after.PublicBaseURL,
		})
	}
	if before.CostAlertEnabled != after.CostAlertEnabled {
		changes = append(changes, auditChange{
			Field:  "cost_alert_enabled",
			Before: before.CostAlertEnabled,
			After:  after.CostAlertEnabled,
		})
	}
	if before.CostBurnThresholdPercent != after.CostBurnThresholdPercent {
		changes = append(changes, auditChange{
			Field:  "cost_burn_threshold_percent",
			Before: before.CostBurnThresholdPercent,
			After:  after.CostBurnThresholdPercent,
		})
	}
	if before.CostSpikeMultiplier != after.CostSpikeMultiplier {
		changes = append(changes, auditChange{
			Field:  "cost_spike_multiplier",
			Before: before.CostSpikeMultiplier,
			After:  after.CostSpikeMultiplier,
		})
	}
	if before.CostSpikeMinAmount != after.CostSpikeMinAmount {
		changes = append(changes, auditChange{
			Field:  "cost_spike_min_amount",
			Before: before.CostSpikeMinAmount,
			After:  after.CostSpikeMinAmount,
		})
	}
	return changes
}

// testEmailRequest 是测试邮件请求体。
type testEmailRequest struct {
	To string `json:"to"`
}

// handleTestEmail 用当前已保存的 SMTP 配置同步发送一封测试邮件（不写 notifications 表）。
func handleTestEmail(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req testEmailRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		addr, err := mail.ParseAddress(req.To)
		if err != nil || addr.Address == "" {
			httpx.WriteError(w, http.StatusBadRequest, "invalid email address")
			return
		}
		cfg, err := store.GetSMTPSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if !notify.SMTPConfigured(cfg) {
			httpx.WriteError(w, http.StatusBadRequest, "smtp is not configured")
			return
		}
		if err := notify.SendTestEmail(r.Context(), cfg, addr.Address); err != nil {
			slog.Warn("send test email failed", "error", err)
			httpx.WriteError(w, http.StatusBadGateway, "failed to send test email")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
