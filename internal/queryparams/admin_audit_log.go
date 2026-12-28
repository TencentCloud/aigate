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

package queryparams

import (
	"fmt"
	"net/http"
	"strings"

	"aigate/internal/model"
)

// ParseAdminAuditLogFilter 解析审计记录列表的查询参数。
// actor_id / resource_id 空串视为不过滤；start / end 沿用请求日志的半开时间口径
// （RFC3339 或 YYYY-MM-DD 业务时区日期，end 日期形式含当天），start > end 返回
// invalid time range；其余非法值返回 invalid <name> 风格的英文错误。
func ParseAdminAuditLogFilter(r *http.Request) (model.AdminAuditLogFilter, error) {
	page, pageSize, err := ParsePagination(r)
	if err != nil {
		return model.AdminAuditLogFilter{}, err
	}
	f, err := parseAdminAuditLogFilter(r)
	if err != nil {
		return f, err
	}
	f.Page, f.PageSize = page, pageSize
	return f, nil
}

// ParseAdminAuditLogExportFilter 解析审计记录导出的查询参数：仅包含筛选条件，
// 不读取也不校验 page / page_size；错误文案与 ParseAdminAuditLogFilter 一致。
func ParseAdminAuditLogExportFilter(r *http.Request) (model.AdminAuditLogFilter, error) {
	return parseAdminAuditLogFilter(r)
}

// parseAdminAuditLogFilter 解析列表与导出共用的筛选参数（start / end、actor_id / resource_id、
// action / resource_type），并校验 start > end 为 invalid time range。
func parseAdminAuditLogFilter(r *http.Request) (model.AdminAuditLogFilter, error) {
	q := r.URL.Query()
	var f model.AdminAuditLogFilter
	var err error
	if f.Start, err = parseTimeBound(q.Get("start"), "start", false); err != nil {
		return f, err
	}
	if f.End, err = parseTimeBound(q.Get("end"), "end", true); err != nil {
		return f, err
	}
	if f.ActorID, err = parseUintQuery(q.Get("actor_id"), "actor_id"); err != nil {
		return f, err
	}
	if f.ResourceID, err = parseUintQuery(q.Get("resource_id"), "resource_id"); err != nil {
		return f, err
	}
	f.Action = strings.TrimSpace(q.Get("action"))
	f.ResourceType = strings.TrimSpace(q.Get("resource_type"))

	if f.Start != nil && f.End != nil && f.Start.After(*f.End) {
		return f, fmt.Errorf("invalid time range")
	}
	return f, nil
}
