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

package agentgw_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/requestlog"
)

func TestAgentCallsAudited(t *testing.T) {
	const (
		failMethod = "message/fail"
		sseMethod  = "message/stream"
		sseFirst   = "data: first\n\n"
	)
	longMethod := "message/" + strings.Repeat("e", 80)
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(body), failMethod):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"error":{"code":-32603,"message":"upstream failure"}}`)
		case strings.Contains(string(body), sseMethod):
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, sseFirst)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		}
	})
	gw, store, agent, key, mux := newProxyTestEnv(t, upstream)

	// 成功调用：超长 method 在审计行中截断到 64 字节。
	successBody := `{"jsonrpc":"2.0","id":1,"method":"` + longMethod + `"}`
	successRec := serveProxyRPC(mux, successBody, nil)
	if successRec.Code != http.StatusOK {
		t.Fatalf("成功调用 status = %d, want 200 (body=%s)", successRec.Code, successRec.Body.String())
	}
	successRID := successRec.Header().Get(requestlog.RequestIDHeader)
	if successRID == "" {
		t.Fatal("成功调用响应缺少请求 ID")
	}

	// 失败调用：上游非 2xx 记为 upstream_error。
	failRec := serveProxyRPC(mux, `{"jsonrpc":"2.0","id":2,"method":"`+failMethod+`"}`, nil)
	if failRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("失败调用 status = %d, want 503 (body=%s)", failRec.Code, failRec.Body.String())
	}

	// 卡片 GET 不产生审计行。
	cardReq := httptest.NewRequest(http.MethodGet,
		"http://gateway.example.test/a2a/weather/.well-known/agent-card.json", nil)
	cardReq.Header.Set("x-api-key", proxyTestToken)
	cardRec := httptest.NewRecorder()
	mux.ServeHTTP(cardRec, cardReq)
	if cardRec.Code != http.StatusOK {
		t.Fatalf("卡片 status = %d, want 200", cardRec.Code)
	}

	// SSE 调用在客户端断开后落一条 client_canceled。
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq := proxyRPCRequest(`{"jsonrpc":"2.0","id":3,"method":"`+sseMethod+`"}`, nil).WithContext(sseCtx)
	rec := runSSEAndCancel(t, mux, sseReq, cancelSSE)
	if rec.statusCode() != http.StatusOK {
		t.Errorf("SSE status = %d, want 200", rec.statusCode())
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gw.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	var rows []model.AgentCall
	if err := store.UnscopedDB().Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query agent_calls: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("审计行数 = %d, want 3", len(rows))
	}

	success := rows[0]
	if success.RequestID != successRID || success.APIKeyID != key.ID || success.UserID != 7 || success.GroupID != 3 {
		t.Errorf("成功行身份字段不符: %+v", success)
	}
	if success.AgentID != agent.ID || success.AgentName != agent.Name {
		t.Errorf("成功行 Agent 字段不符: %+v", success)
	}
	if success.Method != longMethod[:64] {
		t.Errorf("成功行 method = %q, want 截断到 64", success.Method)
	}
	if success.IsError || success.StatusCode != http.StatusOK || success.ErrorKind != "" {
		t.Errorf("成功行结果字段不符: %+v", success)
	}
	if success.CreatedAt.IsZero() {
		t.Error("成功行缺少 CreatedAt")
	}

	fail := rows[1]
	if fail.Method != failMethod || !fail.IsError || fail.StatusCode != http.StatusServiceUnavailable || fail.ErrorKind != "upstream_error" {
		t.Errorf("失败行字段不符: %+v", fail)
	}

	canceled := rows[2]
	if canceled.Method != sseMethod || !canceled.IsError || canceled.StatusCode != 0 || canceled.ErrorKind != "client_canceled" {
		t.Errorf("SSE 断开行字段不符: %+v", canceled)
	}
}

// runSSEAndCancel 发起 SSE 请求，等首条事件 Flush 后取消客户端 context，并等待 handler 返回。
func runSSEAndCancel(t *testing.T, mux http.Handler, req *http.Request, cancel context.CancelFunc) *flushRecorder {
	t.Helper()
	rec := newFlushRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, req)
	}()
	select {
	case <-rec.flushed:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("SSE 首条事件未 Flush")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE 请求未结束")
	}
	return rec
}
