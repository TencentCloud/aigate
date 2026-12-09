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

package provider

// 本文件是上游调用的韧性原语，供所有 provider 与数据面转发路径共用。
//
// 两件事，都经 context 传递，因此**不需要改动 Provider 接口**（四个 provider 实现保持原样）：
//
//   - L1 首字节前重试：按 ctx 里的重试预算，对连接失败 / 429 / 5xx / 529 重发。
//     重试发生在「拿到响应头」阶段，此时还没有向客户端写出任何字节，所以对流式同样安全。
//     预算为 0（未配置 compat_options.max_retries）时行为与旧版本逐字一致。
//   - 延迟上游错误：流式上游回非 2xx 时，历史行为是原样透传给客户端。标记后改为把状态码与
//     错误体包成 *UpstreamStatusError 返回，让调用方在首字节之前有机会换模型（fallback）。
//
// 为什么不直接引入 failsafe-go / gobreaker：这两件事都只有十几行且必须贴着本仓库的
// 「首字节前」语义写（重试窗口、body 关闭、ctx 取消），外部库的 Executor 模型反而要把
// 这些约束再表达一遍；熔断与 fallback 则在数据面实现（见 internal/proxy/resilience.go），
// 因为它们需要模型解析与绑定信息，不属于上游协议适配层。

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

type retryBudgetKey struct{}

type deferUpstreamErrorKey struct{}

// upstreamRetryBackoff 是首字节前重试的等待时长（越界取最后一个）。
//
// 与数据面 messages 路线的退避表保持同一组取值：网关对外承诺的退避节奏只有这一套，
// 两条路径不允许各自演进（否则同一份 compat_options.max_retries 在不同路线下体感不同）。
var upstreamRetryBackoff = []time.Duration{time.Second, 3 * time.Second}

// WithRetryBudget 把「首字节前重试次数」写进 ctx；n <= 0 时原样返回 ctx（不启用重试）。
func WithRetryBudget(ctx context.Context, maxRetries int) context.Context {
	if maxRetries <= 0 {
		return ctx
	}
	return context.WithValue(ctx, retryBudgetKey{}, maxRetries)
}

// retryBudgetFrom 读取 ctx 里的重试预算（未设置时为 0）。
func retryBudgetFrom(ctx context.Context) int {
	if v, ok := ctx.Value(retryBudgetKey{}).(int); ok {
		return v
	}
	return 0
}

// WithDeferredUpstreamError 标记「上游非 2xx 时不要直接写客户端」，改为返回 *UpstreamStatusError。
func WithDeferredUpstreamError(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferUpstreamErrorKey{}, true)
}

// deferredUpstreamErrorFrom 读取延迟上游错误标记。
func deferredUpstreamErrorFrom(ctx context.Context) bool {
	v, _ := ctx.Value(deferUpstreamErrorKey{}).(bool)
	return v
}

// UpstreamStatusError 是上游在首字节之前给出的非 2xx 响应。
//
// 只在 ctx 标记了 WithDeferredUpstreamError 时产生；调用方据此决定「原样回写给客户端」
// 还是「换下一个候选模型」。
type UpstreamStatusError struct {
	StatusCode int
	Body       []byte
}

// Error 实现 error。
func (e *UpstreamStatusError) Error() string {
	return fmt.Sprintf("upstream returned status %d", e.StatusCode)
}

// IsRetryableStatus 报告上游状态码是否属于「可用性」问题（值得重试或换模型）。
//
// 刻意**不**包含 4xx：400001 / context_length_exceeded / invalid_request_error 这类错误说明
// 请求本身有问题，换模型救不了，反而会掩盖缺陷（小窗口模型只会立刻再失败一次）。
func IsRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

// RetryBackoff 返回第 attempt 次重试前应等待的时长（越界取最后一个）。
func RetryBackoff(attempt int) time.Duration {
	if attempt >= len(upstreamRetryBackoff) {
		return upstreamRetryBackoff[len(upstreamRetryBackoff)-1]
	}
	return upstreamRetryBackoff[attempt]
}

// sleepCtx 等待 d；ctx 先结束时返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// cloneRequestForRetry 为重试重建一个可重放的请求。
//
// 同一个 *http.Request 在 Do 之后 body 已被消费，必须经 GetBody 重新取一份。
// newUpstreamRequest 一律用 bytes.NewReader 构造，GetBody 恒为非 nil；
// 拿不到 GetBody 时返回 ok=false，调用方放弃重试（不静默重发一个空 body）。
func cloneRequestForRetry(req *http.Request) (*http.Request, bool) {
	if req.GetBody == nil {
		return nil, false
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	clone := req.Clone(req.Context())
	clone.Body = body
	clone.ContentLength = req.ContentLength
	clone.GetBody = req.GetBody
	return clone, true
}

// sendWithRetry 发送上游请求，并按 ctx 的重试预算在首字节前重试。
//
// 重试判据：传输层失败（连接 / DNS / TLS / 超时）或上游状态码属于可用性问题。
// 每次放弃的响应体都会被读空并关闭，避免连接泄漏。
func sendWithRetry(
	req *http.Request,
	do func(*http.Request) (*http.Response, error),
) (*http.Response, error) {
	ctx := req.Context()
	maxRetries := retryBudgetFrom(ctx)
	if maxRetries <= 0 {
		return do(req)
	}
	// prev 持有「上一次尝试的结果」：只有确认要重试时才丢弃它，
	// 确认不重试时必须原样交回调用方（调用方负责关闭 resp.Body）。
	var prevResp *http.Response
	var prevErr error
	for attempt := 0; ; attempt++ {
		attemptReq := req
		if attempt > 0 {
			cloned, ok := cloneRequestForRetry(req)
			if !ok {
				// 请求体不可重放：不能再发一次（req 的 body 已被上一次 Do 消费，
				// 重发等于把一个空 body 交给上游）。把上一次的结果交回调用方。
				slog.WarnContext(ctx, "upstream request body is not replayable, retry aborted",
					"attempt", attempt)
				return prevResp, prevErr
			}
			attemptReq = cloned
		}
		resp, err := do(attemptReq)
		if attempt >= maxRetries || ctx.Err() != nil {
			return resp, err
		}
		if err == nil && (resp == nil || !IsRetryableStatus(resp.StatusCode)) {
			return resp, err
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxUpstreamErrorBodyBytes))
			_ = resp.Body.Close()
		}
		prevResp, prevErr = resp, err
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		if !sleepCtx(ctx, RetryBackoff(attempt)) {
			return nil, ctx.Err()
		}
		slog.WarnContext(ctx, "upstream attempt failed, retrying",
			"attempt", attempt+1, "max_retries", maxRetries, "status", status, "error", err)
	}
}

// upstreamStreamStatusError 处理流式上游的非 2xx 响应。
//
// 默认原样透传给客户端（历史行为）；ctx 标记了延迟上游错误时不写客户端，把状态码与错误体
// 包成 *UpstreamStatusError 返回，让调用方决定是否换模型。
func upstreamStreamStatusError(ctx context.Context, w http.ResponseWriter, resp *http.Response) error {
	if !deferredUpstreamErrorFrom(ctx) {
		forwardUpstreamError(w, resp)
		return nil
	}
	body := readUpstreamErrorBody(resp.Body)
	_ = resp.Body.Close()
	return &UpstreamStatusError{StatusCode: resp.StatusCode, Body: body}
}
