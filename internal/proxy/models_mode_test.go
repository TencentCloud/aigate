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

// 本文件钉住 GET /v1/models 的 data[].mode：由下游服务模型候选上游的协议族推导，
// 生图族 → "image"、嵌入族 → "embedding"、重排族 → "rerank"、
// 决策族（openai-decisions / systemone）→ "decisions"，其余（含没有候选边）→ "chat"；
// 混合池按写死优先级 image > embedding > rerank > decisions > chat。

import (
	"net/http"
	"testing"

	"aigate/internal/model"
)

// seedModeServiceModel 建一个下游服务模型并挂指定协议的上游候选，返回下游服务模型。
func seedModeServiceModel(t *testing.T, e *env, name, upstreamModelID, protocolType string) *model.AIModel {
	t.Helper()
	m := newProviderModel(upstreamModelID, e.upstream.URL+"/v1")
	m.Protocols = []string{protocolType}
	mustCreateProviderModel(t, e.store, m)
	svc := mustCreateServiceModel(t, e.store, name)
	mustAddTarget(t, e.store, svc.ID, m.ID, 0)
	return svc
}

// TestListModels_Mode 覆盖下游 mode 随候选上游协议族变化：
// 决策（含 systemone）→ decisions，嵌入 → embedding，chat 与无候选 → chat；
// 同一密钥列多个下游名时各自取值、互不串值。
func TestListModels_Mode(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	seedModeServiceModel(t, e, "svc-chat", "up-chat", model.ModelTypeOpenAI)
	seedModeServiceModel(t, e, "svc-decisions", "up-decisions", model.ModelTypeDecisions)
	seedModeServiceModel(t, e, "svc-systemone", "up-systemone", model.ModelTypeSystemOne)
	seedModeServiceModel(t, e, "svc-embedding", "up-embedding", model.ModelTypeEmbeddings)
	// 没有任何候选边的下游名：mode 回退 chat，不得为空串或缺省。
	mustCreateServiceModel(t, e.store, "svc-empty")
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, 0)

	entries := listModelEntries(t, e, token)
	want := map[string]string{
		"svc-chat":      "chat",
		"svc-decisions": "decisions",
		"svc-systemone": "decisions",
		"svc-embedding": "embedding",
		"svc-empty":     "chat",
	}
	if len(entries) != len(want) {
		t.Fatalf("data len = %d, want %d: %+v", len(entries), len(want), entries)
	}
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		got, ok := entry["mode"].(string)
		if !ok {
			t.Fatalf("entry %s mode = %v, want string", id, entry["mode"])
		}
		if got != want[id] {
			t.Fatalf("entry %s mode = %q, want %q", id, got, want[id])
		}
	}
}

// TestListModels_ModeExplicitBinding 覆盖非通配密钥：只列绑定的下游名，mode 同口径。
func TestListModels_ModeExplicitBinding(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	chatSvc := seedModeServiceModel(t, e, "svc-chat", "up-chat", model.ModelTypeOpenAI)
	decSvc := seedModeServiceModel(t, e, "svc-decisions", "up-decisions", model.ModelTypeDecisions)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, chatSvc.ID, decSvc.ID)

	entries := listModelEntries(t, e, token)
	got := map[string]any{}
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		got[id] = entry["mode"]
	}
	if got["svc-chat"] != "chat" || got["svc-decisions"] != "decisions" {
		t.Fatalf("modes = %+v, want svc-chat=chat svc-decisions=decisions", got)
	}
}

// TestModeForProtocols_Image 覆盖生图协议族：候选含 openai-images 的下游名在 /v1/models
// 里的 mode 为 "image"，不落到 chat。
func TestModeForProtocols_Image(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	seedModeServiceModel(t, e, "svc-image", "up-image", model.ModelTypeImages)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, 0)

	entries := listModelEntries(t, e, token)
	for _, entry := range entries {
		if id, _ := entry["id"].(string); id == "svc-image" {
			if got, _ := entry["mode"].(string); got != "image" {
				t.Fatalf("entry %s mode = %q, want %q", id, got, "image")
			}
			return
		}
	}
	t.Fatalf("entry svc-image not found in %+v", entries)
}

// TestModeForProtocols_PriorityStable 覆盖混合池的族优先级 image > embedding > rerank > decisions > chat：
// ServiceModelProtocols 的 Distinct 没有 ORDER BY，协议返回顺序不确定，所以两种排列都必须同值。
func TestModeForProtocols_PriorityStable(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	seedMultiProtocolServiceModel(t, e, "svc-image-embed", "up-image-embed",
		model.ModelTypeImages, model.ModelTypeEmbeddings)
	seedMultiProtocolServiceModel(t, e, "svc-embed-image", "up-embed-image",
		model.ModelTypeEmbeddings, model.ModelTypeImages)
	seedMultiProtocolServiceModel(t, e, "svc-decision-embed", "up-decision-embed",
		model.ModelTypeDecisions, model.ModelTypeEmbeddings)
	seedMultiProtocolServiceModel(t, e, "svc-embed-decision", "up-embed-decision",
		model.ModelTypeEmbeddings, model.ModelTypeDecisions)
	seedModeServiceModel(t, e, "svc-chat", "up-chat", model.ModelTypeOpenAI)
	mustCreateServiceModel(t, e.store, "svc-empty")
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, 0)

	entries := listModelEntries(t, e, token)
	want := map[string]string{
		"svc-image-embed":    "image",
		"svc-embed-image":    "image",
		"svc-decision-embed": "embedding",
		"svc-embed-decision": "embedding",
		"svc-chat":           "chat",
		"svc-empty":          "chat",
	}
	if len(entries) != len(want) {
		t.Fatalf("data len = %d, want %d: %+v", len(entries), len(want), entries)
	}
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		got, ok := entry["mode"].(string)
		if !ok {
			t.Fatalf("entry %s mode = %v, want string", id, entry["mode"])
		}
		if got != want[id] {
			t.Errorf("entry %s mode = %q, want %q", id, got, want[id])
		}
	}
}

// seedMultiProtocolServiceModel 建一个下游服务模型并按给定顺序挂多种协议的上游候选，返回下游服务模型。
func seedMultiProtocolServiceModel(
	t *testing.T, e *env, name, upstreamModelID string, protocolTypes ...string,
) *model.AIModel {
	t.Helper()
	svc := mustCreateServiceModel(t, e.store, name)
	for i, protocolType := range protocolTypes {
		m := newProviderModel(upstreamModelID+"-"+protocolType, e.upstream.URL+"/v1")
		m.Protocols = []string{protocolType}
		mustCreateProviderModel(t, e.store, m)
		mustAddTarget(t, e.store, svc.ID, m.ID, i)
	}
	return svc
}
