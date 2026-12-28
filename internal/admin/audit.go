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

// 管理面统一写操作审计：中间件兜底 + handler 语义补充。
//
// withAudit 在鉴权通过后把可变的 *auditMeta 注入请求 context，handler 成功后通过
// setAudit 补充动作、资源与字段级差异；未埋点的写路由仍会落一条请求级兜底记录。
// 只读 POST 在注册处包 withoutAudit 标记跳过，或由 handler 调用 skipAudit。
// 记录中的敏感字段（密钥、token、头配置、带凭据的 URL）经 sanitizeAuditChanges 脱敏，
// 任何情况下都不落明文。

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"aigate/internal/auth"
	"aigate/internal/model"
)

// 审计动作取值（与设计稿一致）。
const (
	auditActionCreate      = "create"
	auditActionUpdate      = "update"
	auditActionDelete      = "delete"
	auditActionRotate      = "rotate"
	auditActionCorrect     = "correct"
	auditActionInstantiate = "instantiate"
	auditActionImport      = "import"
)

// 审计资源类型取值（与设计稿一致）。
const (
	auditResourceProviderModel           = "provider_model"
	auditResourceProviderModelPrice      = "provider_model_price"
	auditResourceProviderModelGroup      = "provider_model_group"
	auditResourceProviderModelGroupPrice = "provider_model_group_price"
	auditResourceServiceModel            = "service_model"
	auditResourceServiceModelTarget      = "service_model_target"
	auditResourceBillingCalendar         = "billing_calendar"
	auditResourceCurrencyRate            = "currency_rate"
	auditResourceCredential              = "credential"
	auditResourceAPIKey                  = "api_key"
	auditResourceUser                    = "user"
	auditResourceProject                 = "project"
	auditResourceUserGroup               = "user_group"
	auditResourceSettings                = "settings"
	auditResourceWebhook                 = "webhook"
	auditResourceMCPServer               = "mcp_server"
	auditResourceAgent                   = "agent"
	auditResourceGuardrail               = "guardrail"
	auditResourceGuardrailBinding        = "guardrail_binding"
	auditResourceGuardrailTemplate       = "guardrail_template"
	auditResourceAgentContextPolicy      = "agent_context_policy"
	auditResourceImport                  = "import"
	auditResourceQuotaRequest            = "quota_request"
)

// auditChange 是一条字段级差异；Before/After 保留 JSON 原生类型。
type auditChange struct {
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

// auditMeta 是中间件注入 context 的请求级审计信息，handler 通过 setAudit 写入。
type auditMeta struct {
	skip         bool
	described    bool
	action       string
	resourceType string
	resourceName string
	resourceID   uint
	changes      []auditChange
}

// auditMetaKey 是 context 中 *auditMeta 的私有键类型。
type auditMetaKey struct{}

// auditSensitiveFields 是大小写不敏感、精确匹配即整体置 "***" 的敏感键集合。
// 刻意不做子串匹配，避免误伤 max_tokens、token_quota_rules 等正常字段。
var auditSensitiveFields = map[string]struct{}{
	"secret":              {},
	"secrets":             {},
	"password":            {},
	"token":               {},
	"api_key":             {},
	"authorization":       {},
	"cookie":              {},
	"set-cookie":          {},
	"headers":             {},
	"custom_headers":      {},
	"custom_http_headers": {},
	"upstream_headers":    {},
}

// setAudit 记录本次请求的审计描述；后一次调用覆盖前一次，未装配中间件时 no-op。
func setAudit(r *http.Request, action, resourceType string, resourceID uint, resourceName string, changes ...auditChange) {
	meta, ok := r.Context().Value(auditMetaKey{}).(*auditMeta)
	if !ok || meta == nil {
		return
	}
	meta.described = true
	meta.action = action
	meta.resourceType = resourceType
	meta.resourceID = resourceID
	meta.resourceName = resourceName
	meta.changes = changes
}

// skipAudit 标记本次请求不落审计记录；未装配中间件时 no-op。
func skipAudit(r *http.Request) {
	if meta, ok := r.Context().Value(auditMetaKey{}).(*auditMeta); ok && meta != nil {
		meta.skip = true
	}
}

// withoutAudit 将只读 handler 包一层：请求进入时标记跳过审计。
func withoutAudit(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		skipAudit(r)
		next(w, r)
	}
}

// withAudit 是管理面审计中间件：捕获最终状态码，按 handler 描述或兜底规则落一条记录。
func withAudit(store *model.Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.UserFromContext(r.Context())
		if !ok || actor == nil {
			// 防御性分支：正常装配下不会发生（外层已有 RequireAdmin）。
			slog.Warn("admin audit middleware: missing authenticated actor",
				"method", r.Method, "path", r.URL.Path)
			next.ServeHTTP(w, r)
			return
		}

		meta := &auditMeta{}
		req := r.WithContext(context.WithValue(r.Context(), auditMetaKey{}, meta))
		sw := &auditStatusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, req)

		if meta.skip {
			return
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		if !meta.described && !(auditWriteMethod(req.Method) && status >= 200 && status < 300) {
			return
		}

		record := newAdminAuditLog(meta, req, status, actor)
		// 业务响应已写出：审计写库与请求取消解耦，短超时避免拖慢连接回收。
		ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 3*time.Second)
		defer cancel()
		if err := store.CreateAdminAuditLog(ctx, record); err != nil {
			slog.Error("admin audit log persistence failed", "error", err,
				"method", req.Method, "path", req.URL.Path, "actor_id", actor.ID)
		}
	})
}

// auditStatusWriter 捕获内层 handler 写出的最终状态码。
type auditStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *auditStatusWriter) WriteHeader(code int) {
	if w.status != 0 {
		return
	}
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *auditStatusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

// Flush 透传底层 http.Flusher，避免包装层屏蔽流式响应的刷新能力。
func (w *auditStatusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap 暴露底层 ResponseWriter，保持 http.ResponseController 等能力可用。
func (w *auditStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// auditWriteMethod 判断方法是否属于兜底记录的写方法集合。
func auditWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
		return true
	}
	return false
}

// newAdminAuditLog 组装一条审计行；无字段明细时 changes_json 为 []。
func newAdminAuditLog(meta *auditMeta, r *http.Request, status int, actor *model.User) *model.AdminAuditLog {
	changesJSON := "[]"
	if len(meta.changes) > 0 {
		if raw, err := json.Marshal(sanitizeAuditChanges(meta.changes)); err != nil {
			slog.Error("admin audit changes marshal failed", "error", err, "path", r.URL.Path)
		} else {
			changesJSON = string(raw)
		}
	}
	return &model.AdminAuditLog{
		ActorID:       actor.ID,
		ActorUsername: actor.Username,
		Action:        meta.action,
		ResourceID:    meta.resourceID,
		ResourceType:  meta.resourceType,
		ResourceName:  meta.resourceName,
		ChangesJSON:   changesJSON,
		Method:        r.Method,
		Path:          r.URL.Path,
		StatusCode:    status,
		ClientIP:      auditClientIP(r.RemoteAddr),
	}
}

// auditClientIP 取 RemoteAddr 的 host 部分（失败保留原串），不信任转发头。
func auditClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// sanitizeAuditChanges 返回脱敏后的副本：敏感键整体 "***"，URL 去 userinfo/query/fragment，
// 嵌套 map/slice 递归清洗，JSON 字符串形式的对象/数组先解析清洗后重编码，解析失败置 "***"。
func sanitizeAuditChanges(changes []auditChange) []auditChange {
	out := make([]auditChange, len(changes))
	for i, c := range changes {
		key := strings.ToLower(c.Field)
		c.Before = sanitizeAuditValue(key, c.Before)
		c.After = sanitizeAuditValue(key, c.After)
		out[i] = c
	}
	return out
}

// sanitizeAuditValue 按字段名规则清洗单个值。
func sanitizeAuditValue(key string, v any) any {
	if v == nil {
		return nil
	}
	if _, ok := auditSensitiveFields[key]; ok {
		return "***"
	}
	if key == "url" || strings.HasSuffix(key, "_url") {
		if s, ok := v.(string); ok {
			return stripAuditURL(s)
		}
	}
	return sanitizeAuditNested(v)
}

// stripAuditURL 保留 scheme/host/path，去掉 userinfo、query 与 fragment；解析失败置 "***"。
func stripAuditURL(raw string) any {
	u, err := url.Parse(raw)
	if err != nil {
		return "***"
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// sanitizeAuditNested 递归清洗嵌套结构。
func sanitizeAuditNested(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = sanitizeAuditValue(strings.ToLower(k), item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = sanitizeAuditNested(item)
		}
		return out
	case string:
		trimmed := strings.TrimSpace(val)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			return val
		}
		var decoded any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
			return "***"
		}
		cleaned, err := json.Marshal(sanitizeAuditNested(decoded))
		if err != nil {
			return "***"
		}
		return string(cleaned)
	default:
		return v
	}
}
