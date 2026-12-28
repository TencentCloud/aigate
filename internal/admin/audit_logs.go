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
	"encoding/csv"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// adminAuditLogRow 是审计记录列表行的对外表示（显式 snake_case 字段名）。
type adminAuditLogRow struct {
	ID            uint          `json:"id"`
	CreatedAt     time.Time     `json:"created_at"`
	ActorID       uint          `json:"actor_id"`
	ActorUsername string        `json:"actor_username"`
	Action        string        `json:"action"`
	ResourceType  string        `json:"resource_type"`
	ResourceID    uint          `json:"resource_id"`
	ResourceName  string        `json:"resource_name"`
	Changes       []auditChange `json:"changes"`
	Method        string        `json:"method"`
	Path          string        `json:"path"`
	StatusCode    int           `json:"status_code"`
	ClientIP      string        `json:"client_ip"`
}

// adminAuditLogListResponse 是列表接口的响应体；Logs 恒为非 nil 切片，空结果序列化为 []。
type adminAuditLogListResponse struct {
	Logs     []adminAuditLogRow `json:"logs"`
	Total    int64              `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
}

// auditExportBatch 是导出流式查询每批读取的行数。
const auditExportBatch = 1000

// auditExportCSVColumns 是导出 CSV 的表头，顺序与数据列一致。
var auditExportCSVColumns = []string{
	"id", "created_at", "actor_id", "actor_username", "action", "resource_type",
	"resource_id", "resource_name", "changes", "method", "path", "status_code", "client_ip",
}

// decodeAuditChanges 解析 changes_json；去掉空白后为空、解码失败或解码为 null 均返回非 nil 空切片。
func decodeAuditChanges(raw string) []auditChange {
	changes := make([]auditChange, 0)
	s := strings.TrimSpace(raw)
	if s == "" {
		return changes
	}
	var decoded []auditChange
	if err := json.Unmarshal([]byte(s), &decoded); err != nil || decoded == nil {
		return changes
	}
	return decoded
}

// toAdminAuditLogRow 把审计实体映射为对外 DTO；changes_json 解码失败或为 null 时按空数组处理。
func toAdminAuditLogRow(log *model.AdminAuditLog) adminAuditLogRow {
	return adminAuditLogRow{
		ID:            log.ID,
		CreatedAt:     log.CreatedAt,
		ActorID:       log.ActorID,
		ActorUsername: log.ActorUsername,
		Action:        log.Action,
		ResourceType:  log.ResourceType,
		ResourceID:    log.ResourceID,
		ResourceName:  log.ResourceName,
		Changes:       decodeAuditChanges(log.ChangesJSON),
		Method:        log.Method,
		Path:          log.Path,
		StatusCode:    log.StatusCode,
		ClientIP:      log.ClientIP,
	}
}

// handleListAuditLogs 实现 `GET /admin/audit-logs`：解析筛选 → 查询 → 组装分页响应。
func handleListAuditLogs(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := queryparams.ParseAdminAuditLogFilter(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		rows, total, err := store.ListAdminAuditLogs(r.Context(), f)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		logs := make([]adminAuditLogRow, 0, len(rows))
		for i := range rows {
			logs = append(logs, toAdminAuditLogRow(&rows[i]))
		}
		httpx.WriteJSON(w, http.StatusOK, adminAuditLogListResponse{
			Logs:     logs,
			Total:    total,
			Page:     f.Page,
			PageSize: f.PageSize,
		})
	}
}

// handleExportAuditLogs 实现 `GET /admin/audit-logs/export`：先解析筛选（非法参数在写任何
// CSV 头之前返回 JSON 400），再按 id ASC 分批流式写出全部匹配行（无行数上限）。
func handleExportAuditLogs(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := queryparams.ParseAdminAuditLogExportFilter(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-logs.csv"`)
		cw := csv.NewWriter(w)
		if err := cw.Write(auditExportCSVColumns); err != nil {
			slog.Error("audit export: write csv header failed", "error", err)
			return
		}
		err = store.ExportAdminAuditLogs(r.Context(), f, auditExportBatch, func(rows []model.AdminAuditLog) error {
			for i := range rows {
				row := &rows[i]
				changes, err := json.Marshal(decodeAuditChanges(row.ChangesJSON))
				if err != nil {
					return err
				}
				record := []string{
					strconv.FormatUint(uint64(row.ID), 10),
					row.CreatedAt.UTC().Format(time.RFC3339),
					strconv.FormatUint(uint64(row.ActorID), 10),
					row.ActorUsername,
					row.Action,
					row.ResourceType,
					strconv.FormatUint(uint64(row.ResourceID), 10),
					row.ResourceName,
					string(changes),
					row.Method,
					row.Path,
					strconv.Itoa(row.StatusCode),
					row.ClientIP,
				}
				if err := cw.Write(record); err != nil {
					return err
				}
			}
			cw.Flush()
			return cw.Error()
		})
		if err != nil {
			slog.Error("audit export: csv stream aborted", "error", err)
			return
		}
		cw.Flush()
	}
}
