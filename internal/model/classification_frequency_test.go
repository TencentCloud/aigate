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

package model_test

import (
	"testing"

	"aigate/internal/model"
)

// TestAIModelClassificationFrequencyDefault 断言分类频率列省略写入时按 every_request 落库。
func TestAIModelClassificationFrequencyDefault(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	m := &model.AIModel{Provider: "p", ModelID: "m", URL: "https://up/v1", Enabled: true}
	if err := store.CreateProviderModelWithAutoServiceModel(ctx, m, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	svc, err := store.GetServiceModelByNameKey(ctx, "p-m")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if svc.ClassificationFrequency != model.ClassificationFrequencyEveryRequest {
		t.Fatalf("default frequency = %q, want every_request", svc.ClassificationFrequency)
	}
}
