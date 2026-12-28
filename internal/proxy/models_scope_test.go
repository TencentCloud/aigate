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

// 本文件钉住 /v1/models 的数据面模型授权：返回列表 = 密钥可见模型 ∩ Key 所在分组的有效白名单。

import (
	"net/http"
	"testing"

	"aigate/internal/model"
)

// TestModelsScope_FiltersByAllowedModels 覆盖受限分组下 /v1/models 只返回允许的模型，
// 且通配绑定（service_model_id=0）同样被白名单收窄。
func TestModelsScope_FiltersByAllowedModels(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	a := mustCreateServiceModel(t, e.store, "scope-a")
	b := mustCreateServiceModel(t, e.store, "scope-b")
	group := &model.Group{Name: "scope-group", AllowedModelIDs: model.ModelIDList{a.ID}}
	if err := e.store.CreateGroup(ctx(), group); err != nil {
		t.Fatalf("create group: %v", err)
	}

	idSet := func(entries []map[string]any) map[string]bool {
		out := make(map[string]bool, len(entries))
		for _, entry := range entries {
			id, _ := entry["id"].(string)
			out[id] = true
		}
		return out
	}

	t.Run("bound key filtered by group scope", func(t *testing.T) {
		key, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, group.ID, 0)
		mustBindServiceModels(t, e.store, key.ID, a.ID, b.ID)
		ids := idSet(listModelEntries(t, e, token))
		if !ids["scope-a"] || ids["scope-b"] || len(ids) != 1 {
			t.Fatalf("ids = %v, want only scope-a", ids)
		}
	})

	t.Run("wildcard key filtered by group scope", func(t *testing.T) {
		key, token := mustCreateKeyWithGroup(t, e.store, e.user.ID, group.ID, 0)
		mustBindServiceModels(t, e.store, key.ID, 0)
		ids := idSet(listModelEntries(t, e, token))
		if !ids["scope-a"] || ids["scope-b"] || len(ids) != 1 {
			t.Fatalf("ids = %v, want only scope-a", ids)
		}
	})
}
