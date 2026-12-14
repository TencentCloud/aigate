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

// 白盒单测：首字节前重试（sendWithRetry）与延迟上游错误（upstreamStreamStatusError）。
//
// 刻意用「假的 do 函数」而不是 httptest：这里要验证的是重试的**判定与资源语义**
// （重放 body、关闭被放弃的响应体、ctx 取消后不再重试），与真实网络无关，
// 用假 do 可以把「上游第几次回什么」精确到每一次调用。

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// newRetryableRequest 构造一个可重放的 POST 请求（与 newUpstreamRequest 同形态）。
func newRetryableRequest(t *testing.T, ctx context.Context, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid/v1/x", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	return req
}

// trackingBody 记录响应体是否被读空并关闭。
type trackingBody struct {
	reader  *strings.Reader
	closed  bool
	drained bool
}

func (b *trackingBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	if err == io.EOF {
		b.drained = true
	}
	return n, err
}

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

// TestSendWithRetry_RetriesRetryableStatus 断言可用性状态码会重试，且被放弃的响应体被关闭。
func TestSendWithRetry_RetriesRetryableStatus(t *testing.T) {
	ctx := WithRetryBudget(context.Background(), 2)
	req := newRetryableRequest(t, ctx, []byte(`{"a":1}`))

	var bodies []string
	var abandoned []*trackingBody
	do := func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if len(bodies) == 1 {
			body := &trackingBody{reader: strings.NewReader(`{"error":"busy"}`)}
			abandoned = append(abandoned, body)
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: body}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}

	resp, err := sendWithRetry(req, do)
	if err != nil {
		t.Fatalf("sendWithRetry: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if len(bodies) != 2 {
		t.Fatalf("attempts = %d, want 2", len(bodies))
	}
	// 重试必须重放同一份 body：空 body 会让上游收到一个残缺请求。
	for i, got := range bodies {
		if got != `{"a":1}` {
			t.Fatalf("attempt %d body = %q, want the original body replayed", i+1, got)
		}
	}
	for _, body := range abandoned {
		if !body.closed {
			t.Fatal("abandoned response body was not closed (connection leak)")
		}
		if !body.drained {
			t.Fatal("abandoned response body was not drained (connection cannot be reused)")
		}
	}
}

// TestSendWithRetry_DoesNotRetryClientError 断言 4xx 不重试。
func TestSendWithRetry_DoesNotRetryClientError(t *testing.T) {
	ctx := WithRetryBudget(context.Background(), 3)
	req := newRetryableRequest(t, ctx, []byte(`{}`))
	calls := 0
	do := func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("bad"))}, nil
	}
	resp, err := sendWithRetry(req, do)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("resp/err = %v/%v, want 400/nil", resp, err)
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1 (4xx must not be retried)", calls)
	}
}

// TestSendWithRetry_RetriesTransportError 断言连接失败会重试。
func TestSendWithRetry_RetriesTransportError(t *testing.T) {
	ctx := WithRetryBudget(context.Background(), 1)
	req := newRetryableRequest(t, ctx, []byte(`{}`))
	calls := 0
	boom := errors.New("dial tcp: connection refused")
	do := func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, boom
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}
	resp, err := sendWithRetry(req, do)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("resp/err = %v/%v, want 200/nil", resp, err)
	}
	if calls != 2 {
		t.Fatalf("attempts = %d, want 2", calls)
	}
}

// TestSendWithRetry_NoBudgetMeansSingleAttempt 断言未配置预算时只发一次（行为与旧版本一致）。
func TestSendWithRetry_NoBudgetMeansSingleAttempt(t *testing.T) {
	req := newRetryableRequest(t, context.Background(), []byte(`{}`))
	calls := 0
	do := func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("x"))}, nil
	}
	if _, err := sendWithRetry(req, do); err != nil {
		t.Fatalf("sendWithRetry: %v", err)
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1", calls)
	}
}

// TestSendWithRetry_StopsWhenContextCancelled 断言 ctx 取消后不再重试。
func TestSendWithRetry_StopsWhenContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(WithRetryBudget(context.Background(), 5))
	req := newRetryableRequest(t, ctx, []byte(`{}`))
	calls := 0
	do := func(*http.Request) (*http.Response, error) {
		calls++
		cancel()
		return nil, errors.New("cancelled")
	}
	if _, err := sendWithRetry(req, do); err == nil {
		t.Fatal("sendWithRetry = nil error, want context error")
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1 (must stop after cancel)", calls)
	}
}

// TestSendWithRetry_ExhaustsBudget 断言预算用尽后把最后一次结果交回调用方。
func TestSendWithRetry_ExhaustsBudget(t *testing.T) {
	ctx := WithRetryBudget(context.Background(), 2)
	req := newRetryableRequest(t, ctx, []byte(`{}`))
	calls := 0
	do := func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("x"))}, nil
	}
	resp, err := sendWithRetry(req, do)
	if err != nil {
		t.Fatalf("sendWithRetry: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
	if calls != 3 {
		t.Fatalf("attempts = %d, want 3 (1 + max_retries 2)", calls)
	}
}

// TestSendWithRetry_NonReplayableBodyAborts 断言请求体不可重放时放弃重试，
// 而不是静默重发一个空 body。
func TestSendWithRetry_NonReplayableBodyAborts(t *testing.T) {
	ctx := WithRetryBudget(context.Background(), 3)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid/v1/x", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.GetBody = nil // 模拟不可重放的 body
	calls := 0
	do := func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("x"))}, nil
	}
	if _, err := sendWithRetry(req, do); err != nil {
		t.Fatalf("sendWithRetry: %v", err)
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1 (non-replayable body must not be retried)", calls)
	}
}

// TestIsRetryableStatus 锁定「哪些状态码算可用性问题」这条口径。
func TestIsRetryableStatus(t *testing.T) {
	retryable := []int{429, 500, 502, 503, 504, 529}
	for _, status := range retryable {
		if !IsRetryableStatus(status) {
			t.Fatalf("IsRetryableStatus(%d) = false, want true", status)
		}
	}
	// 4xx 一律不算：请求本身有问题，重试或换模型都救不了。
	notRetryable := []int{200, 400, 401, 403, 404, 413, 422}
	for _, status := range notRetryable {
		if IsRetryableStatus(status) {
			t.Fatalf("IsRetryableStatus(%d) = true, want false", status)
		}
	}
}

// TestRetryBackoff 断言退避表越界时取最后一个值（不会 panic 或返回 0）。
func TestRetryBackoff(t *testing.T) {
	if got := RetryBackoff(0); got != time.Second {
		t.Fatalf("RetryBackoff(0) = %s, want 1s", got)
	}
	if got := RetryBackoff(1); got != 3*time.Second {
		t.Fatalf("RetryBackoff(1) = %s, want 3s", got)
	}
	if got := RetryBackoff(9); got != 3*time.Second {
		t.Fatalf("RetryBackoff(9) = %s, want 3s (clamped)", got)
	}
}

// TestUpstreamStreamStatusError_Deferred 断言标记后不写客户端、改为返回可判定的错误。
func TestUpstreamStreamStatusError_Deferred(t *testing.T) {
	ctx := WithDeferredUpstreamError(context.Background())
	rec := &statusRecorder{}
	resp := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"down"}}`)),
	}
	err := upstreamStreamStatusError(ctx, rec, resp)
	var statusErr *UpstreamStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("err = %v, want *UpstreamStatusError", err)
	}
	if statusErr.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", statusErr.StatusCode)
	}
	if !strings.Contains(string(statusErr.Body), "down") {
		t.Fatalf("body = %s, want the upstream error body", statusErr.Body)
	}
	if rec.wroteHeader || len(rec.body) > 0 {
		t.Fatal("deferred error must not write anything to the client")
	}
}

// TestUpstreamStreamStatusError_DefaultPassthrough 断言未标记时行为与旧版本一致（原样透传）。
func TestUpstreamStreamStatusError_DefaultPassthrough(t *testing.T) {
	rec := &statusRecorder{}
	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"slow down"}}`)),
	}
	if err := upstreamStreamStatusError(context.Background(), rec, resp); err != nil {
		t.Fatalf("err = %v, want nil (passthrough)", err)
	}
	if rec.status != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.status)
	}
	if !strings.Contains(rec.body, "slow down") {
		t.Fatalf("body = %s, want the upstream error body", rec.body)
	}
}

// statusRecorder 是一个只记录写入的 ResponseWriter。
type statusRecorder struct {
	status      int
	wroteHeader bool
	body        string
}

func (r *statusRecorder) Header() http.Header { return http.Header{} }

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.wroteHeader = true
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	r.body += string(p)
	return len(p), nil
}
