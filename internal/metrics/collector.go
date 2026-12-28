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

package metrics

import (
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// 标签维度名，用于按维度维护基数上限。
const (
	dimensionEndpoint      = "endpoint"
	dimensionModel         = "model"
	dimensionProviderModel = "provider_model"
)

// token 计数的分类标签。
const (
	tokenKindInput  = "input"
	tokenKindOutput = "output"
)

// 上游失败结果的 outcome 标签值（与 internal/proxy 的三分类口径一致）。
const outcomeFailure = "failure"

type requestHook func(endpoint string, status int, d time.Duration)

// Collector 持有独立 Registry 与全部指标向量，实现 Observer。
type Collector struct {
	registry *prometheus.Registry
	handler  http.Handler

	requests         *prometheus.CounterVec
	requestDuration  *prometheus.HistogramVec
	inflight         *prometheus.GaugeVec
	tokens           *prometheus.CounterVec
	cost             *prometheus.CounterVec
	upstreamRequests *prometheus.CounterVec
	upstreamDuration *prometheus.HistogramVec
	alertState       *prometheus.GaugeVec
	alertsTriggered  *prometheus.CounterVec

	series seriesLimiter
	hook   atomic.Pointer[requestHook]
	window *Window
}

var _ Observer = (*Collector)(nil)

// NewCollector 创建注册了全部指标与 Go/process collector 的采集器。
func NewCollector() *Collector {
	reg := prometheus.NewRegistry()
	c := &Collector{
		registry: reg,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricRequestsTotal,
			Help: "按客户端可见状态码统计的推理入口请求数。",
		}, []string{dimensionEndpoint, "status_code"}),
		requestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    metricRequestDuration,
			Help:    "推理入口请求墙钟耗时（秒）。",
			Buckets: latencyBucketBounds,
		}, []string{dimensionEndpoint}),
		inflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricInflightRequests,
			Help: "推理入口当前在途请求数。",
		}, []string{dimensionEndpoint}),
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricTokensTotal,
			Help: "按输入/输出分类的 token 计数。",
		}, []string{dimensionEndpoint, dimensionModel, "kind"}),
		cost: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricCostNanosTotal,
			Help: "站点结算币种的纳元金额累计。",
		}, []string{dimensionEndpoint, dimensionModel}),
		upstreamRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricUpstreamRequests,
			Help: "按结果分类的上游尝试数。",
		}, []string{dimensionProviderModel, "outcome"}),
		upstreamDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    metricUpstreamDuration,
			Help:    "上游尝试延迟（秒），按 TTFT 与总耗时分类。",
			Buckets: latencyBucketBounds,
		}, []string{dimensionProviderModel, "kind"}),
		alertState: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricAlertState,
			Help: "内置阈值规则状态（0/1）。",
		}, []string{"rule"}),
		alertsTriggered: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricAlertsTriggeredTotal,
			Help: "内置阈值规则触发次数累计。",
		}, []string{"rule"}),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		c.requests, c.requestDuration, c.inflight, c.tokens, c.cost,
		c.upstreamRequests, c.upstreamDuration, c.alertState, c.alertsTriggered,
	)
	c.seedZeroSeries()
	c.window = NewWindow()
	c.handler = promhttp.HandlerFor(reg, promhttp.HandlerOpts{})
	return c
}

// seedZeroSeries 让每个指标族在冷启动时就有零值样本：文本编码器不输出无样本的
// 指标族，而 /metrics 契约要求九个指标的帮助行与类型行始终可见。
func (c *Collector) seedZeroSeries() {
	c.requests.WithLabelValues("", "")
	c.requestDuration.WithLabelValues("")
	c.inflight.WithLabelValues("")
	c.tokens.WithLabelValues("", "", tokenKindInput)
	c.cost.WithLabelValues("", "")
	c.upstreamRequests.WithLabelValues("", "success")
	c.upstreamDuration.WithLabelValues("", LatencyTotal)
	c.alertState.WithLabelValues("")
	c.alertsTriggered.WithLabelValues("")
}

// Handler 返回 Prometheus 文本格式端点；鉴权由路由装配层负责。
func (c *Collector) Handler() http.Handler { return c.handler }

// SetRequestHook 保存请求观测钩子；钩子须只做内存操作，不得做 I/O。
func (c *Collector) SetRequestHook(fn func(endpoint string, status int, d time.Duration)) {
	if fn == nil {
		c.hook.Store(nil)
		return
	}
	h := requestHook(fn)
	c.hook.Store(&h)
}

// Window 返回当前 5m 滑动窗口的快照；只读内存互斥累加的数据，不做任何 I/O。
func (c *Collector) Window() WindowSnapshot { return c.window.Snapshot() }

// ObserveRequest 记录一次客户端可见的请求结果，同步写窗口并在末尾调用请求钩子。
func (c *Collector) ObserveRequest(endpoint string, status int, d time.Duration) {
	label := c.series.clamp(dimensionEndpoint, endpoint)
	c.requests.WithLabelValues(label, strconv.Itoa(status)).Inc()
	c.requestDuration.WithLabelValues(label).Observe(d.Seconds())
	c.window.Observe(WindowSnapshot{
		Requests: 1,
		Errors:   errorCount(status),
		// 窗口延迟只取中间件墙钟耗时；上游 TTFT / total 直方图不混入请求延迟。
		LatencyBuckets: latencyDelta(d.Seconds()),
	})
	if h := c.hook.Load(); h != nil {
		(*h)(endpoint, status, d)
	}
}

// errorCount 把客户端可见的非 2xx 计为一次失败。
func errorCount(status int) int64 {
	if status < 200 || status >= 300 {
		return 1
	}
	return 0
}

// ObserveTokens 记录一次用量记账的输入/输出 token 数。
func (c *Collector) ObserveTokens(endpoint, model string, input, output int64) {
	ep := c.series.clamp(dimensionEndpoint, endpoint)
	m := c.series.clamp(dimensionModel, model)
	c.tokens.WithLabelValues(ep, m, tokenKindInput).Add(float64(input))
	c.tokens.WithLabelValues(ep, m, tokenKindOutput).Add(float64(output))
}

// ObserveCost 记录一次用量记账的纳元金额。
func (c *Collector) ObserveCost(endpoint, model string, nanos int64) {
	ep := c.series.clamp(dimensionEndpoint, endpoint)
	m := c.series.clamp(dimensionModel, model)
	c.cost.WithLabelValues(ep, m).Add(float64(nanos))
}

// ObserveUpstream 记录一次上游尝试的结果与延迟，同步写窗口。
func (c *Collector) ObserveUpstream(providerModel, outcome, latencyKind string, d time.Duration) {
	pm := c.series.clamp(dimensionProviderModel, providerModel)
	c.upstreamRequests.WithLabelValues(pm, outcome).Inc()
	c.upstreamDuration.WithLabelValues(pm, latencyKind).Observe(d.Seconds())
	delta := WindowSnapshot{UpstreamAttempts: 1}
	if outcome == outcomeFailure {
		delta.UpstreamFailures = 1
	}
	c.window.Observe(delta)
}

// dimensionLimiter 为单类标签维护已接受的取值集合，超限时收敛到 overflow。
type dimensionLimiter struct {
	seen sync.Map
	n    atomic.Int64
}

func (l *dimensionLimiter) clamp(value string) (string, bool) {
	if value == overflow {
		return overflow, false
	}
	if _, ok := l.seen.Load(value); ok {
		return value, false
	}
	for {
		n := l.n.Load()
		if n >= maxSeries {
			return overflow, true
		}
		if l.n.CompareAndSwap(n, n+1) {
			break
		}
	}
	if _, loaded := l.seen.LoadOrStore(value, struct{}{}); loaded {
		// 并发重复值：归还刚占住的槽位。
		l.n.Add(-1)
	}
	return value, false
}

// seriesLimiter 按标签维度分别计数，保证每类高基数标签的序列数不超上限。
// status_code、outcome、kind、rule 是调用方给定的有限枚举，不参与基数限制；
// endpoint、model、provider_model 才是可能无限增长的维度。
type seriesLimiter struct {
	byDimension sync.Map
	warn        sync.Once
}

func (s *seriesLimiter) limiter(dimension string) *dimensionLimiter {
	v, _ := s.byDimension.LoadOrStore(dimension, &dimensionLimiter{})
	return v.(*dimensionLimiter)
}

func (s *seriesLimiter) clamp(dimension, value string) string {
	clamped, limited := s.limiter(dimension).clamp(value)
	if limited {
		s.warn.Do(func() {
			slog.Warn("metrics label series limit reached; using overflow series", "limit", maxSeries, "label", dimension)
		})
	}
	return clamped
}
