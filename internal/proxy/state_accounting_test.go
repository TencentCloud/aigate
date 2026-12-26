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

// 本文件钉住同步 response_states 的完成态落库顺序：
// only after usage accounting succeeds, and before the success terminal/response is released;
// accounting failure must not leave a completed row (streaming/non-streaming, messages route,
// guardrail sink path).

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"aigate/internal/model"
)

// TestSyncResponseStatesRequireAccounting 覆盖流式与非流式 sink 路径的 store:true：
// 记账失败不写 response_states（GET 404 且 DB 无行）；成功才写 completed 行。
func TestSyncResponseStatesRequireAccounting(t *testing.T) {
	const reqBody = `{"model":"%s","stream":true,"input":"hi","store":true}`

	t.Run("streaming", func(t *testing.T) {
		routes := []struct {
			name    string
			respond func(http.ResponseWriter, *http.Request)
			model   func(*env) *model.AIModel
			modelID string
		}{
			{
				name:    "responses_chat_conversion",
				respond: respondChatSSE(),
				model:   func(e *env) *model.AIModel { return newProviderModel("mock-a", e.upstream.URL) },
				modelID: "mock-a",
			},
			{
				name:    "responses_passthrough",
				respond: respondSSE([]string{responsesSSEStream}),
				model: func(e *env) *model.AIModel {
					return newResponsesProviderModel("mock-responses", e.upstream.URL)
				},
				modelID: "mock-responses",
			},
			{
				name:    "responses_messages_route",
				respond: respondSSE(claudeTextStream),
				model:   func(e *env) *model.AIModel { return newMessagesRouteModel("mock-msg", e.upstream.URL) },
				modelID: "mock-msg",
			},
		}

		requestBody := func(modelID string) string {
			return strings.Replace(reqBody, "%s", modelID, 1)
		}

		for _, route := range routes {
			route := route
			t.Run(route.name+"/failure", func(t *testing.T) {
				rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
				e := newEnvWithUsageRecorder(t, route.respond, rec)
				m := mustCreateProviderModel(t, e.store, route.model(e))
				token := mustCreateKeyForModel(t, e, m.ID)

				resp := e.postResponses(t, token, requestBody(route.modelID))
				assertStatus(t, resp, http.StatusOK)
				stream := readBody(t, resp)
				if strings.Contains(stream, "response.completed") {
					t.Fatalf("accounting failure must hide response.completed:\n%s", stream)
				}
				id := sseResponseID(t, stream, "response.created")
				if id == "" {
					t.Fatalf("stream missing response.created:\n%s", stream)
				}
				getResp := e.getResponse(t, token, id)
				if getResp.StatusCode != http.StatusNotFound {
					t.Fatalf("GET failed-accounting response status = %d, want 404", getResp.StatusCode)
				}
				_ = readBody(t, getResp)
				if n := countRows(t, openReadDB(t, e.dsn), &model.ResponseState{}); n != 0 {
					t.Fatalf("response_states rows = %d, want 0 after accounting failure", n)
				}
			})
			t.Run(route.name+"/success", func(t *testing.T) {
				e := newEnv(t, route.respond)
				m := mustCreateProviderModel(t, e.store, route.model(e))
				token := mustCreateKeyForModel(t, e, m.ID)

				resp := e.postResponses(t, token, requestBody(route.modelID))
				assertStatus(t, resp, http.StatusOK)
				stream := readBody(t, resp)
				if !strings.Contains(stream, "response.completed") {
					t.Fatalf("accounting success must emit response.completed:\n%s", stream)
				}
				rows := storedResponseRows(t, e)
				if len(rows) != 1 {
					t.Fatalf("response_states rows = %d, want 1", len(rows))
				}
				if rows[0].Status != model.ResponseStateStatusCompleted {
					t.Fatalf("stored status = %q, want completed", rows[0].Status)
				}
			})
		}
	})

	t.Run("non_stream_guardrail_sink", func(t *testing.T) {
		const responsesBody = `{"model":"%s","input":"hi","store":true}`
		t.Run("responses_chat_conversion/failure", func(t *testing.T) {
			rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
			e, _ := newGuardrailUsageEnv(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
			_, _, token := bindMockModel(t, e, "mock-a")
			resp := e.postResponses(t, token, strings.Replace(responsesBody, "%s", "mock-a", 1))
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, readBody(t, resp))
			}
			_ = readBody(t, resp)
			if n := countRows(t, openReadDB(t, e.dsn), &model.ResponseState{}); n != 0 {
				t.Fatalf("response_states rows = %d, want 0 after accounting failure", n)
			}
		})
		t.Run("responses_chat_conversion/success", func(t *testing.T) {
			e, _ := newGuardrailEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
			_, _, token := bindMockModel(t, e, "mock-a")
			resp := e.postResponses(t, token, strings.Replace(responsesBody, "%s", "mock-a", 1))
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)
			rows := storedResponseRows(t, e)
			if len(rows) != 1 || rows[0].Status != model.ResponseStateStatusCompleted {
				t.Fatalf("response_states rows = %+v, want one completed row", rows)
			}
		})
		t.Run("messages_route/failure", func(t *testing.T) {
			rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
			e, _ := newGuardrailUsageEnv(t, respondSSE(claudeTextStream), rec)
			m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("mock-msg", e.upstream.URL))
			token := mustCreateKeyForModel(t, e, m.ID)
			resp := e.postResponses(t, token, strings.Replace(responsesBody, "%s", "mock-msg", 1))
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, readBody(t, resp))
			}
			_ = readBody(t, resp)
			if n := countRows(t, openReadDB(t, e.dsn), &model.ResponseState{}); n != 0 {
				t.Fatalf("response_states rows = %d, want 0 after accounting failure", n)
			}
		})
		t.Run("messages_route/success", func(t *testing.T) {
			e, _ := newGuardrailEnv(t, respondSSE(claudeTextStream))
			m := mustCreateProviderModel(t, e.store, newMessagesRouteModel("mock-msg", e.upstream.URL))
			token := mustCreateKeyForModel(t, e, m.ID)
			resp := e.postResponses(t, token, strings.Replace(responsesBody, "%s", "mock-msg", 1))
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)
			rows := storedResponseRows(t, e)
			if len(rows) != 1 || rows[0].Status != model.ResponseStateStatusCompleted {
				t.Fatalf("response_states rows = %+v, want one completed row", rows)
			}
		})
	})

	t.Run("non_stream_immediate", func(t *testing.T) {
		const responsesBody = `{"model":"mock-a","input":"hi","store":true}`
		t.Run("failure", func(t *testing.T) {
			rec := &fakeUsageRecorder{err: errors.New("ledger unavailable")}
			e := newEnvWithUsageRecorder(t, respondConstantJSON(http.StatusOK, okChatBody), rec)
			m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
			token := mustCreateKeyForModel(t, e, m.ID)
			resp := e.postResponses(t, token, responsesBody)
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body=%s)", resp.StatusCode, readBody(t, resp))
			}
			_ = readBody(t, resp)
			if n := countRows(t, openReadDB(t, e.dsn), &model.ResponseState{}); n != 0 {
				t.Fatalf("response_states rows = %d, want 0 after accounting failure", n)
			}
		})
		t.Run("success", func(t *testing.T) {
			e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
			m := mustCreateProviderModel(t, e.store, newProviderModel("mock-a", e.upstream.URL))
			token := mustCreateKeyForModel(t, e, m.ID)
			resp := e.postResponses(t, token, responsesBody)
			assertStatus(t, resp, http.StatusOK)
			_ = readBody(t, resp)
			rows := storedResponseRows(t, e)
			if len(rows) != 1 || rows[0].Status != model.ResponseStateStatusCompleted {
				t.Fatalf("response_states rows = %+v, want one completed row", rows)
			}
		})
	})
}

// mustCreateKeyForModel 为已入库的模型创建一枚可用密钥并返回 token。
func mustCreateKeyForModel(t *testing.T, e *env, providerModelID uint) string {
	t.Helper()
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(providerModelID, 0))
	return token
}
