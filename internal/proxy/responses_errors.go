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

// 本文件集中实现 Responses 入口的本地错误响应写出（design §6.1 Error schema）：
//   - isResponsesIngressRoute：按 ServeMux 路由模式/路径判定请求是否属于 Responses 路由；
//   - writeResponsesError / writeResponsesErrorDetail：把本地错误体统一为
//     {"error":{"message","type","param","code"}}，param/code 为 string 或 null；
//   - writeResponsesGuardrailError：护栏错误体适配（保留 type 与护栏扩展字段）；
//   - 共享写出函数（鉴权/路由解析/配额/限流/护栏 sink）在 Responses 路由下分流到本文件。
// 不改动共享 httpx.WriteError 的行为，其他入口的信封保持原样。

import (
	"encoding/json"
	"net/http"
	"strings"

	"aigate/internal/quota"
)

// responsesIngressPath 是 Responses 创建入口的规范路径；生命周期端点均以它加 "/" 为前缀。
const responsesIngressPath = "/v1/responses"

// isResponsesIngressRoute 判断请求是否命中 Responses 路由（创建或三个生命周期端点）。
// 以 ServeMux 记录的路由模式为准（含方法前缀），回退到路径比较（直接调用 handler 的场景）。
func isResponsesIngressRoute(r *http.Request) bool {
	if r == nil {
		return false
	}
	path := r.URL.Path
	if r.Pattern != "" {
		path = r.Pattern
		if i := strings.IndexByte(path, ' '); i >= 0 {
			path = path[i+1:]
		}
	}
	return path == responsesIngressPath || strings.HasPrefix(path, responsesIngressPath+"/")
}

// writeResponsesError 写出 Responses 统一错误体（按状态码兜底错误类型）。
func writeResponsesError(w http.ResponseWriter, status int, message string) {
	writeResponsesErrorDetail(w, status, "", message, nil)
}

// writeResponsesErrorDetail 写出带显式类型与扩展字段的 Responses 错误体。
// 只保证官方 required 的 error.message/type/param/code 齐全且类型正确；extras 原样保留。
func writeResponsesErrorDetail(
	w http.ResponseWriter,
	status int,
	typ, message string,
	extras map[string]any,
) {
	if typ == "" {
		typ = responsesErrorType(status)
	}
	body := responsesErrorBody(typ, message, nil, nil, extras)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeResponsesGuardrailError 把护栏错误详情适配为 Responses 信封：
// 保留调用方传入的 type 与扩展字段（guardrail_name/kind/stage/categories 等），
// param/code 固定为 null（不输出数字 code）。
func writeResponsesGuardrailError(w http.ResponseWriter, status int, d guardrailErrorDetail) {
	extras := make(map[string]any, 6)
	if d.Unit != "" {
		extras["unit"] = d.Unit
	}
	if d.Currency != "" {
		extras["currency"] = d.Currency
	}
	if d.GuardrailName != "" {
		extras["guardrail_name"] = d.GuardrailName
	}
	if d.GuardrailKind != "" {
		extras["guardrail_kind"] = d.GuardrailKind
	}
	if d.Stage != "" {
		extras["stage"] = d.Stage
	}
	if len(d.Categories) > 0 {
		extras["categories"] = d.Categories
	}
	writeResponsesErrorDetail(w, status, d.Type, d.Message, extras)
}

// responsesQuotaExtras 构造配额超限错误体的计量扩展字段：unit 恒有（token 规则零值补齐为
// token），currency 仅在 cost 规则给出时输出（与既有 omitempty 行为一致）。
func responsesQuotaExtras(st quota.Status) map[string]any {
	unit := st.Unit
	if unit == "" {
		unit = quota.UnitToken
	}
	extras := map[string]any{"unit": unit}
	if st.Currency != "" {
		extras["currency"] = st.Currency
	}
	return extras
}
