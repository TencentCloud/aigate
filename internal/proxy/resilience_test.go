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

package proxy_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aigate/internal/model"
)

// 本文件覆盖高可用三层（L1 重试 / L2 熔断 / L3 fallback）以及它们必须遵守的三条硬约束：
//
//  1. 只在首字节写出之前换模型；
//  2. fallback 目标必须放得下同一份历史（按 context_window 过滤）；
//  3. 4xx 永不 fallback。
//
// 夹具说明：每个用例用两个独立的 mock 上游（primary / backup），靠 URL 区分，
// 这样「请求打到了谁」是可直接观测的事实，不需要靠日志推断。

// compatJSON 把兼容选项序列化成落库字符串。
func compatJSON(t *testing.T, o model.CompatOptions) string {
	t.Helper()
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatalf("marshal compat options: %v", err)
	}
	return string(raw)
}

// countingUpstream 是一个记录命中次数的 mock 上游；handler 决定每次怎么回。
type upstreamCounter struct {
	srv   *httptest.Server
	mu    sync.Mutex
	calls int
	// byModel 记录每个 model 名被命中的次数（用于断言「确实切到了备用模型」）。
	byModel map[string]int
}

func newCountingUpstream(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, n int)) *upstreamCounter {
	t.Helper()
	u := &upstreamCounter{byModel: map[string]int{}}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.calls++
		n := u.calls
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		name, _ := body["model"].(string)
		u.byModel[name]++
		u.mu.Unlock()
		handler(w, r, n)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *upstreamCounter) URL() string { return u.srv.URL }

func (u *upstreamCounter) Calls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

func (u *upstreamCounter) CallsFor(modelID string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.byModel[modelID]
}

// failThenSucceed 让前 fail 次请求回 status，之后回 200。
func failThenSucceed(fail int, status int) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, _ *http.Request, n int) {
		w.Header().Set("Content-Type", "application/json")
		if n <= fail {
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"upstream busy","type":"server_error"}}`)
			return
		}
		_, _ = fmt.Fprint(w, okChatBody)
	}
}

// newResilienceEnv 组装「primary + backup」两个上游的环境。
func newResilienceEnv(t *testing.T, primaryResp, backupResp func(http.ResponseWriter, *http.Request, int)) (*env, *upstreamCounter, *upstreamCounter) {
	t.Helper()
	primary := newCountingUpstream(t, primaryResp)
	backup := newCountingUpstream(t, backupResp)
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	return e, primary, backup
}

// withCompat 给模型配置写入兼容选项。
func withCompat(m *model.AIModel, compat string) *model.AIModel {
	m.CompatOptions = compat
	return m
}

// ---------------------------------------------------------------------------
// L1：首字节前重试
// ---------------------------------------------------------------------------

// TestResilience_L1_RetriesRetryableStatusThenSucceeds 断言 429 / 5xx 在首字节前重试，
// 且最终把成功的响应回给客户端（调用方看不到中间失败）。
func TestResilience_L1_RetriesRetryableStatusThenSucceeds(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, 529} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			e, upA, _ := newResilienceEnv(t, failThenSucceed(1, status), failThenSucceed(0, 0))
			m := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
				compatJSON(t, model.CompatOptions{MaxRetries: 2})))
			_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

			resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
			assertStatus(t, resp, http.StatusOK)
			if body := readBody(t, resp); !strings.Contains(body, "chatcmpl-1") {
				t.Fatalf("body = %s, want upstream success body", body)
			}
			if got := upA.Calls(); got != 2 {
				t.Fatalf("upstream calls = %d, want 2 (one failure + one retry)", got)
			}
		})
	}
}

// TestResilience_L1_DoesNotRetryClientErrors 断言 4xx 不重试：
// 请求本身有问题，重发只会把同一个错误再撞一次。
func TestResilience_L1_DoesNotRetryClientErrors(t *testing.T) {
	e, upA, _ := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":{"message":"bad request","type":"invalid_request_error"}}`)
		},
		failThenSucceed(0, 0))
	m := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{MaxRetries: 3})))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusBadRequest)
	_ = readBody(t, resp)
	if got := upA.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (4xx must not be retried)", got)
	}
}

// TestResilience_L1_RetryBudgetExhausted 断言重试次数用尽后把上游错误原样回写。
func TestResilience_L1_RetryBudgetExhausted(t *testing.T) {
	e, upA, _ := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"still down"}}`)
		},
		failThenSucceed(0, 0))
	m := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{MaxRetries: 2})))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusServiceUnavailable)
	_ = readBody(t, resp)
	// max_retries=2 → 1 次首试 + 2 次重试 = 3 次。
	if got := upA.Calls(); got != 3 {
		t.Fatalf("upstream calls = %d, want 3", got)
	}
}

// TestResilience_L1_DisabledByDefault 断言未配置 max_retries 时行为与旧版本一致（只发一次）。
func TestResilience_L1_DisabledByDefault(t *testing.T) {
	e, upA, _ := newResilienceEnv(t, failThenSucceed(1, http.StatusInternalServerError), failThenSucceed(0, 0))
	m := mustCreateAIModel(t, e.store, newAIModel("mock-a", upA.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusInternalServerError)
	_ = readBody(t, resp)
	if got := upA.Calls(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (retry must be opt-in)", got)
	}
}

// ---------------------------------------------------------------------------
// L3：fallback 换模型
// ---------------------------------------------------------------------------

// TestResilience_L3_FallsBackToBackupModel 断言 primary 不可用时切到绑定的 fallback 模型，
// 且响应头告知实际使用的模型。
func TestResilience_L3_FallsBackToBackupModel(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusOK)
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want mock-b", got)
	}
	_ = readBody(t, resp)
	if upA.CallsFor("mock-a") != 1 {
		t.Fatalf("primary calls = %d, want 1", upA.CallsFor("mock-a"))
	}
	if upB.CallsFor("mock-b") != 1 {
		t.Fatalf("backup calls = %d, want 1", upB.CallsFor("mock-b"))
	}
}

// TestResilience_L3_NeverFallsBackOnClientError 断言 4xx 永不换模型：
// 请求本身有问题时换模型只会掩盖缺陷。
func TestResilience_L3_NeverFallsBackOnClientError(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":{"message":"400001 rejected","type":"invalid_request_error"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusBadRequest)
	_ = readBody(t, resp)
	if upB.Calls() != 0 {
		t.Fatalf("backup calls = %d, want 0 (4xx must never fall back)", upB.Calls())
	}
}

// TestResilience_L3_RespectsContextWindow 断言 fallback 目标放不下同一份历史时被跳过：
// 切到小窗口模型只会立刻再失败一次。
func TestResilience_L3_RespectsContextWindow(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	backupModel := newAIModel("mock-b", upB.URL())
	backupModel.ContextWindow = 8 // 远小于本次输入估算，必然放不下
	bm := mustCreateAIModel(t, e.store, backupModel)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	// 输入足够长，保证估算 token 数远超 8。
	long := strings.Repeat("hello world ", 400)
	body := `{"model":"mock-a","messages":[{"role":"user","content":"` + long + `"}]}`
	resp := e.postChat(t, token, body, nil)
	// 链用尽：回写最后一次失败。
	assertStatus(t, resp, http.StatusBadGateway)
	_ = readBody(t, resp)
	if upB.Calls() != 0 {
		t.Fatalf("backup calls = %d, want 0 (context window too small)", upB.Calls())
	}
}

// TestResilience_L3_DisabledByDefault 断言未开启 fallback 时不换模型。
func TestResilience_L3_DisabledByDefault(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, newAIModel("mock-a", upA.URL()))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusServiceUnavailable)
	_ = readBody(t, resp)
	if upB.Calls() != 0 {
		t.Fatalf("backup calls = %d, want 0 (fallback must be opt-in)", upB.Calls())
	}
}

// TestResilience_L3_StreamFallsBackBeforeFirstByte 断言流式请求在首字节之前失败时可以换模型，
// 且换模型后客户端只收到**一个**起始事件序列（协议不被破坏）。
func TestResilience_L3_StreamFallsBackBeforeFirstByte(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\","+
				"\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\","+
				"\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],"+
				"\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		})
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	body := `{"model":"mock-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	resp := e.postChat(t, token, body, nil)
	assertStatus(t, resp, http.StatusOK)
	stream := readBody(t, resp)
	if !strings.Contains(stream, `"content":"hi"`) {
		t.Fatalf("stream = %s, want backup model content", stream)
	}
	if upB.CallsFor("mock-b") != 1 {
		t.Fatalf("backup calls = %d, want 1", upB.CallsFor("mock-b"))
	}
}

// TestResilience_L3_StreamNeverFallsBackAfterFirstByte 断言流式写出内容后断流绝不换模型：
// 换模型会产生第二个起始事件，客户端的 SSE 状态机会坏掉。
func TestResilience_L3_StreamNeverFallsBackAfterFirstByte(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\","+
				"\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"partial\"}}]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			// 写出内容后强行断开：模拟上游中途崩溃。
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	body := `{"model":"mock-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	resp := e.postChat(t, token, body, nil)
	stream := readBody(t, resp)
	if !strings.Contains(stream, "partial") {
		t.Fatalf("stream = %s, want the partial content already written", stream)
	}
	if upB.Calls() != 0 {
		t.Fatalf("backup calls = %d, want 0 (must not fall back after first byte)", upB.Calls())
	}
}

// TestResilience_L3_ChainExhausted 断言所有候选都失败时回写最后一次错误，而不是静默成功。
func TestResilience_L3_ChainExhausted(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"a down"}}`)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, `{"error":{"message":"b down"}}`)
		})
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusBadGateway)
	if body := readBody(t, resp); !strings.Contains(body, "b down") {
		t.Fatalf("body = %s, want the last failure", body)
	}
	if upA.Calls() != 1 || upB.Calls() != 1 {
		t.Fatalf("calls = primary %d / backup %d, want 1 / 1", upA.Calls(), upB.Calls())
	}
}

// TestResilience_L3_FallbackSkipsDecisionModels 断言决策协议模型不会被选作 fallback 目标。
func TestResilience_L3_FallbackSkipsDecisionModels(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	decision := newAIModel("mock-decision", upB.URL())
	decision.ModelType = model.ModelTypeDecisions
	dm := mustCreateAIModel(t, e.store, decision)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(dm.ID, 1))

	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusServiceUnavailable)
	_ = readBody(t, resp)
	if upB.Calls() != 0 {
		t.Fatalf("backup calls = %d, want 0 (decision model must be skipped)", upB.Calls())
	}
}

// ---------------------------------------------------------------------------
// L2：熔断
// ---------------------------------------------------------------------------

// TestResilience_L2_BreakerSkipsOpenModel 断言连续失败打开熔断后，该模型不再被尝试，
// 请求直接落到下一个候选（避免把请求打进一个已经挂掉的上游）。
func TestResilience_L2_BreakerSkipsOpenModel(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{
			Fallback:         model.FallbackOn,
			BreakerThreshold: 2,
		})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	// 第一次：primary 失败一次 → 切 backup 成功（熔断计数 1）。
	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	// 第二次：primary 再失败一次 → 熔断打开（阈值 2）→ 切 backup 成功。
	resp = e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	// 第三次：熔断已开 → primary 不再被打，直接走 backup。
	before := upA.Calls()
	resp = e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if upA.Calls() != before {
		t.Fatalf("primary calls grew from %d to %d, want no call while breaker is open",
			before, upA.Calls())
	}
	if upB.CallsFor("mock-b") != 3 {
		t.Fatalf("backup calls = %d, want 3", upB.CallsFor("mock-b"))
	}
	// 第三次的主模型一次都没被打：这次请求实际跑的是兜底模型，响应头必须如实写出它。
	// 判据是「是不是主模型」而不是循环次数——熔断跳过主模型时循环次数仍为 0，
	// 按次数判会把这次切换记成「没换过模型」，调用方与排障都看不到换过。
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want mock-b (a model skipped by an open breaker is still a switch)", got)
	}
}

// TestResilience_L2_BreakerSkippedModelReportsFallbackOnEveryIngress 断言主模型被熔断跳过时，
// 三条入口都如实回写 X-AIGate-Fallback-Model：chat / responses / messages 各发一次，
// 主模型一次都不被打，兜底模型接手。
func TestResilience_L2_BreakerSkippedModelReportsFallbackOnEveryIngress(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn, BreakerThreshold: 1})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	// 第一次：主模型失败一次即打开熔断（阈值 1），随后切到兜底模型成功。
	resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)

	// 之后主模型不再被打；三条入口的第一次尝试都是兜底模型，头必须写出来。
	before := upA.Calls()
	for name, call := range map[string]func() *http.Response{
		"chat":      func() *http.Response { return e.postChat(t, token, reqWithModel("mock-a"), nil) },
		"responses": func() *http.Response { return e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`) },
		"messages":  func() *http.Response { return e.postMessagesBearer(t, token, anthropicReq("mock-a", 64)) },
	} {
		resp := call()
		assertStatus(t, resp, http.StatusOK)
		if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
			t.Fatalf("%s ingress: X-AIGate-Fallback-Model = %q, want mock-b (a skipped primary is still a switch)", name, got)
		}
		_ = readBody(t, resp)
	}
	if upA.Calls() != before {
		t.Fatalf("primary calls grew from %d to %d, want no call while the breaker is open", before, upA.Calls())
	}
}

// TestResilience_L2_SuccessResetsBreaker 断言一次成功会清空失败计数
// （偶发抖动不会累积成熔断）。
func TestResilience_L2_SuccessResetsBreaker(t *testing.T) {
	e, upA, _ := newResilienceEnv(t, failThenSucceed(0, 0), failThenSucceed(0, 0))
	m := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{BreakerThreshold: 2})))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	for i := 0; i < 5; i++ {
		resp := e.postChat(t, token, reqWithModel("mock-a"), nil)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)
	}
	if upA.Calls() != 5 {
		t.Fatalf("primary calls = %d, want 5 (breaker must stay closed)", upA.Calls())
	}
}

// ---------------------------------------------------------------------------
// compat_options 校验
// ---------------------------------------------------------------------------

// TestResilience_CompatOptionsValidation 断言新字段的取值范围在管理面就被拒绝。
func TestResilience_CompatOptionsValidation(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"unknown fallback", `{"fallback":"maybe"}`},
		{"negative threshold", `{"breaker_threshold":-1}`},
		{"threshold too large", `{"breaker_threshold":1000}`},
		{"cooldown without threshold", `{"breaker_cooldown_seconds":30}`},
		{"cooldown too large", `{"breaker_threshold":3,"breaker_cooldown_seconds":100000}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := model.ParseCompatOptions([]byte(tc.raw)); err == nil {
				t.Fatalf("ParseCompatOptions(%s) = nil error, want rejection", tc.raw)
			}
		})
	}
	valid := []string{
		`{"fallback":"on"}`,
		`{"fallback":"off"}`,
		`{"breaker_threshold":3}`,
		`{"breaker_threshold":3,"breaker_cooldown_seconds":60}`,
	}
	for _, raw := range valid {
		if _, err := model.ParseCompatOptions([]byte(raw)); err != nil {
			t.Fatalf("ParseCompatOptions(%s) = %v, want nil", raw, err)
		}
	}
}

// ---------------------------------------------------------------------------
// X-AIGate-Fallback-Model 响应头必须覆盖每一个入口与每一条路线
// ---------------------------------------------------------------------------

// TestResilience_FallbackHeaderOnStreamingChat 断言流式 chat 换模型后也回写响应头。
//
// 响应头只能在首字节写出之前设置，因此实现必须在**尝试之前**就写，而不是等成功收尾时补——
// 流式路线一旦开始写 SSE 就没有机会再改 header 了。
func TestResilience_FallbackHeaderOnStreamingChat(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\","+
				"\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		})
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	body := `{"model":"mock-a","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	resp := e.postChat(t, token, body, nil)
	assertStatus(t, resp, http.StatusOK)
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want mock-b (streaming fallback must report the model used)", got)
	}
	_ = readBody(t, resp)
}

// TestResilience_FallbackHeaderOnResponsesIngress 断言 /v1/responses 入口换模型后也回写响应头。
func TestResilience_FallbackHeaderOnResponsesIngress(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	resp := e.postResponses(t, token, `{"model":"mock-a","input":"hi"}`)
	assertStatus(t, resp, http.StatusOK)
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want mock-b (responses ingress fallback must report the model used)", got)
	}
	_ = readBody(t, resp)
	if upB.CallsFor("mock-b") != 1 {
		t.Fatalf("backup calls = %d, want 1", upB.CallsFor("mock-b"))
	}
}

// TestResilience_FallbackHeaderOnAnthropicIngress 断言 /v1/messages 入口换模型后也回写响应头。
func TestResilience_FallbackHeaderOnAnthropicIngress(t *testing.T) {
	e, upA, upB := newResilienceEnv(t,
		func(w http.ResponseWriter, _ *http.Request, _ int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"primary down"}}`)
		},
		failThenSucceed(0, 0))
	pm := mustCreateAIModel(t, e.store, withCompat(newAIModel("mock-a", upA.URL()),
		compatJSON(t, model.CompatOptions{Fallback: model.FallbackOn})))
	bm := mustCreateAIModel(t, e.store, newAIModel("mock-b", upB.URL()))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(pm.ID, 0), fallback(bm.ID, 1))

	resp := e.postMessagesBearer(t, token, anthropicReq("mock-a", 64))
	assertStatus(t, resp, http.StatusOK)
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "mock-b" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want mock-b (anthropic ingress fallback must report the model used)", got)
	}
	_ = readBody(t, resp)
	if upB.CallsFor("mock-b") != 1 {
		t.Fatalf("backup calls = %d, want 1", upB.CallsFor("mock-b"))
	}
}
