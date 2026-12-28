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
	"net/http"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// TestProxy_GroupQuotaExceededMessage 覆盖 Group 层共享预算击中时的对外文案：
// quota.CheckRequest 返回 kind="group" 时，OpenAI 风格与 Anthropic 风格入口
// 都必须返回 "Group token quota exceeded"，不能回退为 User 文案。
func TestProxy_GroupQuotaExceededMessage(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	chatModel := mustCreateProviderModel(t, e.store, newProviderModel("group-quota-chat", e.upstream.URL))
	anthropicModel := mustCreateProviderModel(t, e.store, newAnthropicProviderModel("group-quota-claude", e.upstream.URL))

	group := &model.Group{
		Name:                  "group-quota-limited",
		GlobalTokenQuotaRules: `[{"mode":"day","limit":5}]`,
	}
	if err := e.store.CreateGroup(ctx(), group); err != nil {
		t.Fatalf("create group: %v", err)
	}
	key, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, group.ID, 0,
		primary(chatModel.ID, 0), primary(anthropicModel.ID, 0))
	if err := e.store.InsertUsageLog(ctx(), &model.LLMUsageLog{
		APIKeyID:        key.ID,
		UserID:          e.user.ID,
		GroupID:         group.ID,
		Model:           "group-quota-chat",
		Provider:        "mock-provider",
		ProviderModelID: chatModel.ID,
		TotalTokens:     100,
		CreatedAt:       time.Now().UTC(),
	}); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}

	st, alerts := quota.CheckRequest(ctx(), e.store, key, nil, time.Now())
	if !st.Exceeded || st.Kind != "group" {
		t.Fatalf("CheckRequest status = %+v, want Exceeded with kind group", st)
	}
	if len(alerts) != 0 {
		t.Fatalf("soft alerts = %+v, want none when group limit exceeded", alerts)
	}

	t.Run("openai chat completions", func(t *testing.T) {
		resp := e.postChat(t, token, reqWithModel("group-quota-chat"), nil)
		assertErrorResponse(t, resp, http.StatusTooManyRequests, "Group token quota exceeded")
	})

	t.Run("anthropic messages", func(t *testing.T) {
		resp := e.postMessagesAPIKey(t, token, anthropicReq("group-quota-claude", 64))
		if msg := assertAnthropicError(
			t, resp, http.StatusTooManyRequests, "rate_limit_error",
		); msg != "Group token quota exceeded" {
			t.Fatalf("error.message = %q, want %q", msg, "Group token quota exceeded")
		}
	})

	if got := e.rec.Calls(); got != 0 {
		t.Fatalf("group-quota rejected requests must not reach upstream, got %d calls", got)
	}
}
