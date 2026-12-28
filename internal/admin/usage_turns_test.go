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

package admin_test

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// usageTurnCallResp 是测试侧解析的轮次调用视图；endpoint/request_id 用指针判定字段确实出现。
type usageTurnCallResp struct {
	ID                uint    `json:"id"`
	Endpoint          *string `json:"endpoint"`
	RequestID         *string `json:"request_id"`
	CountTowardQuota  *bool   `json:"count_toward_quota"`
	CostPlatformNanos string  `json:"cost_platform_nanos"`
}

type usageTurnResp struct {
	Key               string              `json:"key"`
	Source            string              `json:"source"`
	TurnID            string              `json:"turn_id"`
	StartedAt         time.Time           `json:"started_at"`
	EndedAt           time.Time           `json:"ended_at"`
	DurationMS        int                 `json:"duration_ms"`
	APIKeyID          uint                `json:"api_key_id"`
	UserID            uint                `json:"user_id"`
	GroupID           uint                `json:"group_id"`
	CallCount         int                 `json:"call_count"`
	SuccessCount      int                 `json:"success_count"`
	FailureCount      int                 `json:"failure_count"`
	CostPlatformNanos string              `json:"cost_platform_nanos"`
	Calls             []usageTurnCallResp `json:"calls"`
}

type usageTurnsResp struct {
	Turns    []usageTurnResp `json:"turns"`
	Total    int64           `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
	Currency string          `json:"currency"`
}

// usageTurnsFixture 造三轮数据（轮 B 最新、轮 A 居中、旧行最早），返回旧行 id 与 A/B 的 turn_key。
func usageTurnsFixture(t *testing.T, store *model.Store) (legacyID uint, keyA, keyB string) {
	t.Helper()
	base := time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC)
	keyA = strings.Repeat("a", 64)
	keyB = strings.Repeat("b", 64)

	c1 := &model.LLMUsageLog{
		APIKeyID: 11, UserID: 5, GroupID: 7,
		ProviderModelID: 31, ServiceModelID: 41,
		Model: "model-a", Provider: "mock", Agent: "dsh",
		Endpoint: "/v1/chat/completions", RequestID: "req-c1",
		TurnKey: keyA, TurnSource: "header", TurnID: "t-1",
		PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15,
		StatusCode: http.StatusOK, Latency: 100,
		CostPlatformNanos: 101, CreatedAt: base.Add(-2 * time.Minute),
	}
	c2 := &model.LLMUsageLog{
		APIKeyID: 11, UserID: 5, GroupID: 7,
		ProviderModelID: 31, ServiceModelID: 41,
		Model: "model-a", Provider: "mock", Agent: "dsh",
		Endpoint: "/v1/messages", RequestID: "req-c2",
		TurnKey: keyA, TurnSource: "header", TurnID: "t-1",
		PromptTokens: 20, CompletionTokens: 10, TotalTokens: 30,
		StatusCode: http.StatusInternalServerError, Latency: 200,
		CostPlatformNanos: 202, CreatedAt: base.Add(-time.Minute),
	}
	// 内部路由调用：归属字段为 0、不计配额、无端点，且模型与轮内其他调用不同。
	c3 := &model.LLMUsageLog{
		ProviderModelID: 32,
		Model:           "model-internal", Provider: "mock",
		RequestID: "req-c3",
		TurnKey:   keyA, TurnSource: "header", TurnID: "t-1",
		PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2,
		StatusCode: http.StatusOK, Latency: 50,
		CostPlatformNanos: 303, CreatedAt: base,
	}
	c3.SetCountTowardQuota(false)
	turnB := &model.LLMUsageLog{
		APIKeyID: 12, UserID: 6, GroupID: 8,
		ProviderModelID: 33, ServiceModelID: 42,
		Model: "model-b", Provider: "mock",
		Endpoint: "/v1/responses", RequestID: "req-b",
		TurnKey: keyB, TurnSource: "inferred",
		StatusCode: http.StatusOK, Latency: 30,
		CostPlatformNanos: 50, CreatedAt: base.Add(5 * time.Minute),
	}
	legacy := &model.LLMUsageLog{
		ProviderModelID: 34,
		Model:           "model-legacy", Provider: "mock",
		Endpoint: "/v1/chat/completions", RequestID: "req-legacy",
		StatusCode: http.StatusOK, Latency: 10,
		CostPlatformNanos: 7, CreatedAt: base.Add(-10 * time.Minute),
	}
	for _, entry := range []*model.LLMUsageLog{c1, c2, c3, turnB, legacy} {
		if err := store.InsertUsageLog(context.Background(), entry); err != nil {
			t.Fatalf("insert usage log: %v", err)
		}
	}
	return legacy.ID, keyA, keyB
}

// TestUsageTurns_GroupingAggregateAndResponseShape 覆盖轮次分组、汇总与响应结构。
func TestUsageTurns_GroupingAggregateAndResponseShape(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	legacyID, keyA, keyB := usageTurnsFixture(t, store)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/turns?page_size=20", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageTurnsResp](t, body)
	if got.Total != 3 || got.Page != 1 || got.PageSize != 20 {
		t.Fatalf("pagination want total=3 page=1 page_size=20, got %+v", got)
	}
	if got.Currency != "CNY" {
		t.Errorf("currency want CNY, got %q", got.Currency)
	}
	if len(got.Turns) != 3 {
		t.Fatalf("turns len want 3, got %d, body: %s", len(got.Turns), body)
	}
	if got.Turns[0].Key != keyB || got.Turns[1].Key != keyA || got.Turns[2].Key != fmt.Sprintf("r:%d", legacyID) {
		t.Fatalf("turn order want [B,A,legacy], got keys [%q,%q,%q]", got.Turns[0].Key, got.Turns[1].Key, got.Turns[2].Key)
	}

	t.Run("turn B inferred", func(t *testing.T) {
		turn := got.Turns[0]
		if turn.Source != "inferred" || turn.TurnID != "" || turn.CallCount != 1 || len(turn.Calls) != 1 {
			t.Errorf("turn B mismatch: %+v", turn)
		}
	})

	t.Run("turn A header aggregate", func(t *testing.T) {
		turn := got.Turns[1]
		if turn.Source != "header" || turn.TurnID != "t-1" {
			t.Errorf("source/turn_id want header/t-1, got %q/%q", turn.Source, turn.TurnID)
		}
		if len(turn.Key) != 64 || turn.Key != keyA {
			t.Errorf("key want 64-char turn key, got %q", turn.Key)
		}
		if turn.CallCount != 3 || turn.SuccessCount != 2 || turn.FailureCount != 1 {
			t.Errorf("counts want 3/2/1, got %d/%d/%d", turn.CallCount, turn.SuccessCount, turn.FailureCount)
		}
		if turn.APIKeyID != 11 || turn.UserID != 5 || turn.GroupID != 7 {
			t.Errorf("owner want 11/5/7, got %d/%d/%d", turn.APIKeyID, turn.UserID, turn.GroupID)
		}
		if turn.CostPlatformNanos != strconv.FormatInt(101+202+303, 10) {
			t.Errorf("cost_platform_nanos want 606, got %q", turn.CostPlatformNanos)
		}
		if len(turn.Calls) != 3 {
			t.Fatalf("calls len want 3, got %d", len(turn.Calls))
		}
		for i, c := range turn.Calls {
			if c.Endpoint == nil || c.RequestID == nil {
				t.Fatalf("call %d missing endpoint/request_id: %+v", i, c)
			}
			if i > 0 && c.ID <= turn.Calls[i-1].ID {
				t.Errorf("calls not ascending by id: %d then %d", turn.Calls[i-1].ID, c.ID)
			}
		}
		if turn.Calls[0].ID >= turn.Calls[1].ID || turn.Calls[1].ID >= turn.Calls[2].ID {
			t.Errorf("calls not ascending: %+v", turn.Calls)
		}
		if *turn.Calls[0].Endpoint != "/v1/chat/completions" || *turn.Calls[1].Endpoint != "/v1/messages" {
			t.Errorf("endpoint mismatch: %q/%q", *turn.Calls[0].Endpoint, *turn.Calls[1].Endpoint)
		}
		if *turn.Calls[0].RequestID != "req-c1" || *turn.Calls[1].RequestID != "req-c2" || *turn.Calls[2].RequestID != "req-c3" {
			t.Errorf("request_id mismatch: %q/%q/%q", *turn.Calls[0].RequestID, *turn.Calls[1].RequestID, *turn.Calls[2].RequestID)
		}
		internal := turn.Calls[2]
		if internal.CountTowardQuota == nil || *internal.CountTowardQuota {
			t.Errorf("internal call count_toward_quota want false, got %v", internal.CountTowardQuota)
		}
		if *internal.Endpoint != "" {
			t.Errorf("internal call endpoint want empty, got %q", *internal.Endpoint)
		}
	})

	t.Run("legacy row single", func(t *testing.T) {
		turn := got.Turns[2]
		if turn.Source != "single" || turn.TurnID != "" {
			t.Errorf("legacy want source=single turn_id empty, got %q/%q", turn.Source, turn.TurnID)
		}
		if turn.Key != fmt.Sprintf("r:%d", legacyID) {
			t.Errorf("legacy key want r:%d, got %q", legacyID, turn.Key)
		}
	})
}

// TestUsageTurns_FiltersAndPagination 覆盖 key/模型筛选语义与分页。
func TestUsageTurns_FiltersAndPagination(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	_, keyA, _ := usageTurnsFixture(t, store)

	t.Run("api_key filter keeps internal calls of matched turn", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/turns?api_key_id=11&page_size=20", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageTurnsResp](t, body)
		if got.Total != 1 || len(got.Turns) != 1 {
			t.Fatalf("want one turn for api_key 11, got total=%d turns=%d", got.Total, len(got.Turns))
		}
		turn := got.Turns[0]
		if turn.Key != keyA || len(turn.Calls) != 3 {
			t.Errorf("want turn A with 3 calls (incl internal), got key=%q calls=%d", turn.Key, len(turn.Calls))
		}
	})

	t.Run("provider model filter drops internal calls", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/turns?provider_model_id=31&page_size=20", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageTurnsResp](t, body)
		if got.Total != 1 || len(got.Turns) != 1 {
			t.Fatalf("want one turn for provider_model_id 31, got total=%d turns=%d", got.Total, len(got.Turns))
		}
		turn := got.Turns[0]
		if turn.Key != keyA || len(turn.Calls) != 2 {
			t.Errorf("want turn A with 2 non-internal calls, got key=%q calls=%d", turn.Key, len(turn.Calls))
		}
		if turn.CallCount != 2 {
			t.Errorf("call_count want 2, got %d", turn.CallCount)
		}
	})

	t.Run("page 2 page size 1", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/turns?page=2&page_size=1", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageTurnsResp](t, body)
		if got.Total != 3 || got.Page != 2 || got.PageSize != 1 {
			t.Fatalf("pagination mismatch: %+v", got)
		}
		if len(got.Turns) != 1 || got.Turns[0].Key != keyA {
			t.Errorf("page 2 want turn A, got %+v", got.Turns)
		}
	})

	t.Run("invalid page returns 400", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/turns?page=0", adminToken, nil)
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, "invalid page") {
			t.Errorf("error message want invalid page, got %q", msg)
		}
	})
}
