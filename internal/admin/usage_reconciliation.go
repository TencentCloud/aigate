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
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// usageOutboxRetryRequest 是 `POST /admin/usage/outbox/retry` 的请求体：
// usage_ids 缺省、为空数组或省略时重驱动全部死信，否则只匹配指定 usage_id。
type usageOutboxRetryRequest struct {
	UsageIDs []string `json:"usage_ids"`
}

// usageOutboxRetryResponse 是死信重驱动的响应体：retried 为本次置回 pending 的行数。
type usageOutboxRetryResponse struct {
	Retried int64 `json:"retried"`
}

// handleUsageReconciliation 实现 `GET /admin/usage/reconciliation`：按可选 start/end
// 时间范围汇总账本、预占、outbox 死信与一致性异常。时间范围解析复用 queryparams.ParseTimeRange
// （半开 UTC，复用现有 usage 接口的 400 文案）；账本按 created_at 过滤，预占与 outbox
// 反映查询时刻的当前状态。
func handleUsageReconciliation(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start, end, err := queryparams.ParseTimeRange(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		report, err := store.UsageReconciliation(r.Context(), model.UsageReconciliationFilter{Start: start, End: end})
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, report)
	}
}

// readUsageOutboxRetryIDs 读取重驱动请求体：空 body（或全空白）等价于空 usage_ids
// （重驱动全部死信）；其余按 JSON 解析，非法 JSON 返回以 invalid json body 开头的错误。
func readUsageOutboxRetryIDs(r *http.Request) ([]string, error) {
	body, err := httpx.ReadBody(r)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}
	var req usageOutboxRetryRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("invalid json body: %w", err)
	}
	return req.UsageIDs, nil
}

// handleUsageOutboxRetry 实现 `POST /admin/usage/outbox/retry`：把 dead outbox 行置回
// pending 并清零 attempts，返回重驱动数量；管理员鉴权沿用注册的默认中间件。
func handleUsageOutboxRetry(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		usageIDs, err := readUsageOutboxRetryIDs(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		retried, err := store.RedriveDeadUsageOutbox(r.Context(), usageIDs)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, usageOutboxRetryResponse{Retried: retried})
	}
}
