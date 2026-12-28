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

// Package metrics 负责进程内的指标采集、Prometheus 文本端点与内置阈值告警评估。
// 埋点只做内存原子操作，不访问数据库、Redis 与网络，也不 import internal/proxy、
// internal/admin 或 gorm；标签只保留低基数维度，禁止 key/user/请求 ID/上游 URL。
package metrics

import "time"

// 上游延迟的分类标签。
const (
	LatencyTTFT  = "ttft"
	LatencyTotal = "total"
)

// 标签序列上限与超限后的收敛序列名。
const (
	maxSeries = 1000
	overflow  = "overflow"
)

// 指标名。
const (
	metricRequestsTotal        = "aigate_requests_total"
	metricRequestDuration      = "aigate_request_duration_seconds"
	metricInflightRequests     = "aigate_inflight_requests"
	metricTokensTotal          = "aigate_tokens_total"
	metricCostNanosTotal       = "aigate_cost_nanos_total"
	metricUpstreamRequests     = "aigate_upstream_requests_total"
	metricUpstreamDuration     = "aigate_upstream_duration_seconds"
	metricAlertState           = "aigate_alert_state"
	metricAlertsTriggeredTotal = "aigate_alerts_triggered_total"
)

// latencyBucketBounds 是请求/上游延迟直方图的秒级上边界：
// 50ms、100ms、250ms、500ms、1s、2.5s、5s、10s、30s、60s。
var latencyBucketBounds = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// Observer 是数据面埋点的契约：四个方法都只做内存原子操作，不做任何 I/O。
type Observer interface {
	ObserveRequest(endpoint string, status int, d time.Duration)
	ObserveTokens(endpoint, model string, input, output int64)
	ObserveCost(endpoint, model string, nanos int64)
	ObserveUpstream(providerModel, outcome, latencyKind string, d time.Duration)
}

// WindowSnapshot 是滑动窗口的计数快照，供阈值评估器与跨实例聚合使用。
type WindowSnapshot struct {
	Requests, Errors, UpstreamAttempts, UpstreamFailures int64
	LatencyBuckets                                       []uint64
}
