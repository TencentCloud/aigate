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
	"net/http"
	"time"
)

// inferenceEndpoints 是需要观测的推理 POST 路径白名单；endpoint 直接取请求路径，
// 不依赖数据面私有 context key，也不引入 internal/proxy。
var inferenceEndpoints = map[string]struct{}{
	"/v1/chat/completions":   {},
	"/v1/messages":           {},
	"/v1/responses":          {},
	"/v1/embeddings":         {},
	"/v1/rerank":             {},
	"/v1/images/generations": {},
	"/v1/decisions":          {},
	"/v1/systemone":          {},
}

// Middleware 观测白名单推理请求的在途数、客户端可见状态码与墙钟耗时；
// 非 POST 或非白名单路径一律直通，不产生任何指标或钩子调用。
func Middleware(next http.Handler, c *Collector) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint := r.URL.Path
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := inferenceEndpoints[endpoint]; !ok {
			next.ServeHTTP(w, r)
			return
		}

		label := c.series.clamp(dimensionEndpoint, endpoint)
		inflight := c.inflight.WithLabelValues(label)
		inflight.Inc()
		cw := &captureWriter{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		defer func() {
			inflight.Dec()
			c.ObserveRequest(endpoint, cw.status, time.Since(start))
		}()
		next.ServeHTTP(cw, r)
	})
}

// captureWriter 记录客户端可见的首次状态码，并保留底层 writer 的 Flush/Unwrap 能力，
// 以免流式响应因包装而失去 http.ResponseController 的功能发现。
type captureWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (w *captureWriter) WriteHeader(status int) {
	if w.written {
		return
	}
	w.written = true
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *captureWriter) Write(p []byte) (int, error) {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

// Flush 在首次写出前提交 200（与客户端可见状态一致），再透传底层 Flush。
func (w *captureWriter) Flush() {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap 返回被包装的原始 writer，供 http.ResponseController 继续查找其它可选能力。
func (w *captureWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
