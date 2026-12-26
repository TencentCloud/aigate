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
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"aigate/internal/finops"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// showbackProjectRowResponse 是项目维度 showback 行的 JSON 视图。
type showbackProjectRowResponse struct {
	ProjectID   uint   `json:"project_id"`
	ProjectName string `json:"project_name"`
	Cost        string `json:"cost"`
}

// showbackGroupRowResponse 是分组维度 showback 行的 JSON 视图。
type showbackGroupRowResponse struct {
	GroupID       uint   `json:"group_id"`
	GroupName     string `json:"group_name"`
	ParentGroupID uint   `json:"parent_group_id"`
	DirectCost    string `json:"direct_cost"`
	SubtreeCost   string `json:"subtree_cost"`
}

// showbackResponse 是 showback JSON 响应的顶层结构；Rows 按 scope 装入对应行切片。
type showbackResponse struct {
	Scope       string `json:"scope"`
	Period      string `json:"period"`
	PeriodStart string `json:"period_start"`
	PeriodEnd   string `json:"period_end"`
	GeneratedAt string `json:"generated_at"`
	Currency    string `json:"currency"`
	Rows        any    `json:"rows"`
}

// handleFinOpsShowback 实现 `GET /admin/finops/showback`：按月导出项目或分组 showback。
// 校验顺序为 scope → period → format，非法参数在写出任何响应头前返回 JSON 400；
// 账期解析与报告生成时间共用同一个 now。format 缺省 json，也支持 csv。
func handleFinOpsShowback(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		scope := query.Get("scope")
		if scope != "project" && scope != "group" {
			httpx.WriteError(w, http.StatusBadRequest, "scope must be project or group")
			return
		}
		now := time.Now()
		period, err := finops.ParseShowbackPeriod(query.Get("period"), now)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		format := query.Get("format")
		if format == "" {
			format = "json"
		}
		if format != "json" && format != "csv" {
			httpx.WriteError(w, http.StatusBadRequest, "format must be json or csv")
			return
		}
		report, err := finops.BuildShowback(r.Context(), store, scope, period, now)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if format == "csv" {
			writeShowbackCSV(w, report)
			return
		}
		writeShowbackJSON(w, report)
	}
}

// writeShowbackJSON 写出 showback JSON 响应；时间统一为 UTC RFC3339，金额为固定 9 位小数。
func writeShowbackJSON(w http.ResponseWriter, report *finops.ShowbackReport) {
	resp := showbackResponse{
		Scope:       report.Scope,
		Period:      report.Period,
		PeriodStart: showbackTimeString(report.PeriodStart),
		PeriodEnd:   showbackTimeString(report.PeriodEnd),
		GeneratedAt: showbackTimeString(report.GeneratedAt),
		Currency:    report.Currency,
	}
	switch report.Scope {
	case "project":
		rows := make([]showbackProjectRowResponse, 0, len(report.Projects))
		for _, row := range report.Projects {
			rows = append(rows, showbackProjectRowResponse{
				ProjectID:   row.ProjectID,
				ProjectName: row.ProjectName,
				Cost:        formatNanosDecimal(row.CostNanos),
			})
		}
		resp.Rows = rows
	default:
		rows := make([]showbackGroupRowResponse, 0, len(report.Groups))
		for _, row := range report.Groups {
			rows = append(rows, showbackGroupRowResponse{
				GroupID:       row.GroupID,
				GroupName:     row.GroupName,
				ParentGroupID: row.ParentGroupID,
				DirectCost:    formatNanosDecimal(row.DirectCostNanos),
				SubtreeCost:   formatNanosDecimal(row.SubtreeCostNanos),
			})
		}
		resp.Rows = rows
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// writeShowbackCSV 写出 showback CSV 下载响应；每行重复账期、生成时间与结算币种。
func writeShowbackCSV(w http.ResponseWriter, report *finops.ShowbackReport) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	filename := "showback-" + report.Scope + "s-" + report.Period + ".csv"
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	periodStart := showbackTimeString(report.PeriodStart)
	periodEnd := showbackTimeString(report.PeriodEnd)
	generatedAt := showbackTimeString(report.GeneratedAt)
	records := make([][]string, 0)
	switch report.Scope {
	case "project":
		records = append(records, []string{
			"period", "period_start", "period_end", "generated_at",
			"project_id", "project_name", "currency", "cost",
		})
		for _, row := range report.Projects {
			records = append(records, []string{
				report.Period, periodStart, periodEnd, generatedAt,
				strconv.FormatUint(uint64(row.ProjectID), 10), row.ProjectName,
				report.Currency, formatNanosDecimal(row.CostNanos),
			})
		}
	default:
		records = append(records, []string{
			"period", "period_start", "period_end", "generated_at",
			"group_id", "group_name", "parent_group_id", "currency", "direct_cost", "subtree_cost",
		})
		for _, row := range report.Groups {
			records = append(records, []string{
				report.Period, periodStart, periodEnd, generatedAt,
				strconv.FormatUint(uint64(row.GroupID), 10), row.GroupName,
				strconv.FormatUint(uint64(row.ParentGroupID), 10), report.Currency,
				formatNanosDecimal(row.DirectCostNanos), formatNanosDecimal(row.SubtreeCostNanos),
			})
		}
	}
	cw := csv.NewWriter(w)
	for _, record := range records {
		if err := cw.Write(record); err != nil {
			slog.Error("finops showback: write csv failed", "error", err)
			return
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		slog.Error("finops showback: flush csv failed", "error", err)
	}
}

// showbackTimeString 把时间格式化为 UTC RFC3339 字符串。
func showbackTimeString(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// formatNanosDecimal 把纳元金额格式化为固定 9 位小数的十进制字符串。
func formatNanosDecimal(n int64) string {
	sign := ""
	var abs uint64
	if n < 0 {
		sign = "-"
		abs = uint64(-(n + 1)) + 1
	} else {
		abs = uint64(n)
	}
	return fmt.Sprintf("%s%d.%09d", sign, abs/1_000_000_000, abs%1_000_000_000)
}
