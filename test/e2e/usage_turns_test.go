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

//go:build e2e

package e2e

// 用量轮次用例：真实网关 + mock 上游，验证按 X-Conversation-Request-ID 精确分组与
// 无轮次头/会话头请求的单条轮次回退，并断言管理面 GET /admin/usage/turns 的轮次视图。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
)

// usageTurnCallResponse 是测试侧解析的轮次调用视图；RequestID 用指针判定字段确实出现在响应中。
type usageTurnCallResponse struct {
	ID        uint    `json:"id"`
	RequestID *string `json:"request_id"`
}

// usageTurnResponse 是轮次聚合视图的最小字段。
type usageTurnResponse struct {
	Key       string                  `json:"key"`
	Source    string                  `json:"source"`
	TurnID    string                  `json:"turn_id"`
	APIKeyID  uint                    `json:"api_key_id"`
	CallCount int                     `json:"call_count"`
	Calls     []usageTurnCallResponse `json:"calls"`
}

// usageTurnsResponse 是 GET /admin/usage/turns 的响应体。
type usageTurnsResponse struct {
	Total int64               `json:"total"`
	Turns []usageTurnResponse `json:"turns"`
}

// postChatWithTurnHeader 以标准库 HTTP 发起一次带轮次头的非流式对话请求；
// 轮次分组需要 X-Conversation-Request-ID 头，而既有 postChatCompletion 不接受额外请求头。
func postChatWithTurnHeader(t *testing.T, baseURL, key, turnHeader string, payload map[string]any) (int, []byte) {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/completions",
		bytes.NewReader(mustJSON(t, payload)))
	if err != nil {
		t.Fatalf("failed to build the chat request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conversation-Request-ID", turnHeader)

	resp, err := e2eHTTPClient.Do(req)
	if err != nil {
		t.Fatalf("request %s failed: %v", req.URL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read the chat response: %v", err)
	}
	return resp.StatusCode, body
}

// fetchUsageTurns 拉取某密钥的轮次列表：按 api_key_id 过滤，避免受同库其他测试数据影响。
func fetchUsageTurns(t *testing.T, baseURL string, apiKeyID int64) (usageTurnsResponse, error) {
	t.Helper()

	status, body := doRequest(t, http.MethodGet,
		fmt.Sprintf("%s/admin/usage/turns?api_key_id=%d&page_size=50", baseURL, apiKeyID),
		adminToken, nil)
	if status != http.StatusOK {
		return usageTurnsResponse{}, fmt.Errorf("GET /admin/usage/turns returned %d: %s", status, body)
	}
	var resp usageTurnsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return usageTurnsResponse{}, fmt.Errorf("decode GET /admin/usage/turns response: %w (body=%s)", err, body)
	}
	return resp, nil
}

// TestE2E_Admin_UsageTurns 覆盖用量轮次的端到端链路：同密钥同轮次头的两次调用聚合成一个
// header 轮次（调用都携带 request_id 字段），无轮次头/会话头的调用回退为单条轮次。
func TestE2E_Admin_UsageTurns(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	mock := newUpstreamMock(kindOpenAI)
	t.Cleanup(mock.Close)

	gw := startGateway(t, bin, dsn)
	adminAuth := adminToken

	const turnRequestID = "e2e-turn-1"

	var (
		keyID      int64
		keyToken   string
		downstream string
	)

	t.Run("1. prepare: an upstream deployment, downstream name, user, group and key", func(t *testing.T) {
		_, serviceModelID, down := newDownstream(t, gw.baseURL, "e2e-usage-turns-model",
			mock.URL()+"/v1", "openai-completions", nil)
		groupID := m2CreateGroup(t, gw.baseURL, adminAuth, "e2e-usage-turns-group", `[]`)
		user := createUser(t, gw.baseURL, "e2e-usage-turns-user", groupID)
		keyID, keyToken = m2CreateKey(t, gw.baseURL, adminAuth, user.ID, groupID, serviceModelID)
		downstream = down
	})

	t.Run("2. two chat requests sharing X-Conversation-Request-ID are accepted", func(t *testing.T) {
		payload := map[string]any{
			"model":    downstream,
			"messages": []map[string]string{{"role": "user", "content": "e2e usage turn"}},
		}
		for i := 0; i < 2; i++ {
			status, body := postChatWithTurnHeader(t, gw.baseURL, keyToken, turnRequestID, payload)
			if status != http.StatusOK {
				t.Fatalf("header chat request %d expected 200, got %d, response: %s", i+1, status, body)
			}
		}
	})

	t.Run("3. the header turn aggregates both calls and every call carries request_id", func(t *testing.T) {
		var headerTurn usageTurnResponse
		waitFor(t, "the header turn is visible in GET /admin/usage/turns", usagePollTimeout, func() error {
			resp, err := fetchUsageTurns(t, gw.baseURL, keyID)
			if err != nil {
				return err
			}
			for _, turn := range resp.Turns {
				if turn.Source == "header" && turn.TurnID == turnRequestID && turn.CallCount >= 2 {
					headerTurn = turn
					return nil
				}
			}
			return fmt.Errorf("no header turn %q with call_count>=2 yet (turns=%d)", turnRequestID, len(resp.Turns))
		})
		if headerTurn.Key == "" {
			t.Error("the header turn key should be non-empty")
		}
		if headerTurn.APIKeyID != uint(keyID) {
			t.Errorf("the header turn should belong to key %d, got %d", keyID, headerTurn.APIKeyID)
		}
		if len(headerTurn.Calls) < 2 {
			t.Fatalf("the header turn should list at least 2 calls, got %d", len(headerTurn.Calls))
		}
		for i, call := range headerTurn.Calls {
			if call.RequestID == nil {
				t.Errorf("call[%d] is missing the request_id field: %+v", i, call)
			}
		}
	})

	t.Run("4. a request without turn or session headers forms a single turn", func(t *testing.T) {
		status, body := postChatCompletion(t, gw.baseURL, keyToken, map[string]any{
			"model":    downstream,
			"messages": []map[string]string{{"role": "user", "content": "e2e single turn"}},
		})
		if status != http.StatusOK {
			t.Fatalf("the plain chat request expected 200, got %d, response: %s", status, body)
		}

		var singleTurn usageTurnResponse
		waitFor(t, "the single turn is visible in GET /admin/usage/turns", usagePollTimeout, func() error {
			resp, err := fetchUsageTurns(t, gw.baseURL, keyID)
			if err != nil {
				return err
			}
			for _, turn := range resp.Turns {
				if turn.Source == "single" {
					singleTurn = turn
					return nil
				}
			}
			return fmt.Errorf("no single turn yet (turns=%d)", len(resp.Turns))
		})
		if singleTurn.TurnID != "" {
			t.Errorf("a single turn should have an empty turn_id, got %q", singleTurn.TurnID)
		}
		if singleTurn.Key == "" {
			t.Error("the single turn key should be non-empty")
		}
		if len(singleTurn.Calls) < 1 {
			t.Fatalf("the single turn should carry at least 1 call, got %d", len(singleTurn.Calls))
		}
	})
}
