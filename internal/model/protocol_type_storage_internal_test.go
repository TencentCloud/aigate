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

package model

// 白盒单测：protocol_type 列以 JSON 数组存协议集合的读写契约。
// up 行落库为 JSON 数组、默认值为 ["openai-completions"]；down 行恒为空串。

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestProtocolTypeStorageRoundTrip(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	up := &AIModel{
		Provider: "p", ModelID: "m-multi", ModelName: "m-multi", URL: "http://u/v1",
		Protocols: ProtocolList{ModelTypeResponses, ModelTypeOpenAI},
		Enabled:   true, QuotaDay: -1,
	}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("create upstream: %v", err)
	}
	got, err := store.GetProviderModel(ctx, up.ID)
	if err != nil {
		t.Fatalf("get upstream: %v", err)
	}
	want := ProtocolList{ModelTypeResponses, ModelTypeOpenAI}
	if !reflect.DeepEqual(got.Protocols, want) {
		t.Errorf("Protocols = %v, want %v", got.Protocols, want)
	}
	var raw string
	if err := store.db.Model(&AIModel{}).Select("protocol_type").Where("id = ?", up.ID).Scan(&raw).Error; err != nil {
		t.Fatalf("read raw protocol_type: %v", err)
	}
	if raw != `["openai-responses","openai-completions"]` {
		t.Errorf("raw protocol_type = %q, want JSON array", raw)
	}
}

func TestProtocolTypeStorageDefaultsToOpenAICompletions(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	up := &AIModel{
		Provider: "p", ModelID: "m-default", ModelName: "m-default", URL: "http://u/v1",
		Enabled: true, QuotaDay: -1,
	}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("create upstream: %v", err)
	}
	got, err := store.GetProviderModel(ctx, up.ID)
	if err != nil {
		t.Fatalf("get upstream: %v", err)
	}
	want := ProtocolList{ModelTypeOpenAI}
	if !reflect.DeepEqual(got.Protocols, want) {
		t.Fatalf("Protocols = %v, want %v", got.Protocols, want)
	}
}

func TestProtocolTypeStorageDownRowStaysEmpty(t *testing.T) {
	store := newInternalTestStore(t)

	down := AIModel{
		ModelType: AIModelKindDown, Name: "svc", NameKey: "svc", Enabled: true,
		RoutingStrategy: "simple-shuffle", RoutingStrategyArgs: "{}",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := store.db.Create(&down).Error; err != nil {
		t.Fatalf("create down row: %v", err)
	}
	var raw string
	if err := store.db.Raw("SELECT protocol_type FROM ai_model WHERE id = ?", down.ID).Scan(&raw).Error; err != nil {
		t.Fatalf("read down protocol_type: %v", err)
	}
	if raw != "" {
		t.Errorf("down row protocol_type = %q, want empty string", raw)
	}
}
