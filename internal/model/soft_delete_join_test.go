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
	"errors"
	"testing"

	"aigate/internal/model"
)

// 手写 JOIN 的软删过滤：候选查询不得再返回已软删的上游（或已软删的边）。
func TestSoftDelete_MatchTargetsExcludesDeleted(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	up := mustCreateProviderModel(t, store, "soft-del-up")
	svc := mustCreateServiceModel(t, store, "soft-del-svc")
	if err := store.CreateAIModelTarget(ctx, &model.AIModelTarget{
		RouterID: svc.ID, UpstreamID: up.ID, Scope: model.RouterScopeGlobal,
		Priority: 1, Enabled: true, AutoCreated: true,
	}); err != nil {
		t.Fatalf("CreateAIModelTarget: %v", err)
	}
	if err := store.DeleteProviderModel(ctx, up.ID); err != nil {
		t.Fatalf("DeleteProviderModel: %v", err)
	}
	key, _ := mustCreateAPIKey(t, store, 1, svc.ID)
	// 候选不得再含已删上游（级联会把自动边一并软删）。
	cands, err := store.MatchTargets(ctx, svc.ID, key)
	if err == nil {
		for _, c := range cands {
			if c.ProviderModelID == up.ID {
				t.Fatalf("deleted upstream %d still in candidates: %+v", up.ID, cands)
			}
		}
	} else if !errors.Is(err, model.ErrNoUsableTarget) {
		t.Fatalf("MatchTargets: %v", err)
	}
}

// 手写 JOIN 的软删过滤：密钥绑定查询不得返回已软删的下游模型或其绑定行，
// 也不得返回已软删密钥的绑定。
func TestSoftDelete_KeyBindingsExcludeDeleted(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	svc := mustCreateServiceModel(t, store, "soft-del-binding-svc")
	key, _ := mustCreateAPIKey(t, store, 1, svc.ID)

	// 删下游模型后：列表不再含它，绑定视图为空。
	if err := store.DeleteServiceModel(ctx, svc.ID); err != nil {
		t.Fatalf("DeleteServiceModel: %v", err)
	}
	models, err := store.ListKeyServiceModels(ctx, key.ID, false)
	if err != nil {
		t.Fatalf("ListKeyServiceModels: %v", err)
	}
	if len(models) != 0 {
		t.Fatalf("ListKeyServiceModels after service model delete = %+v, want none", models)
	}
	infos, err := store.ListKeyServiceModelBindings(ctx, key.ID, false)
	if err != nil {
		t.Fatalf("ListKeyServiceModelBindings: %v", err)
	}
	if len(infos) != 0 {
		t.Fatalf("ListKeyServiceModelBindings after service model delete = %+v, want none", infos)
	}

	// 删密钥后：owner 视角的下游模型范围不含其绑定。
	svc2 := mustCreateServiceModel(t, store, "soft-del-binding-svc2")
	owner := mustCreateUser(t, store, "soft-del-owner")
	ownerKey, _ := mustCreateAPIKey(t, store, owner.ID, svc2.ID)
	if err := store.DeleteAPIKey(ctx, ownerKey.ID); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	ids, err := store.ListServiceModelIDsByOwner(ctx, owner.ID)
	if err != nil {
		t.Fatalf("ListServiceModelIDsByOwner: %v", err)
	}
	for _, id := range ids {
		if id == svc2.ID {
			t.Fatalf("deleted key binding %d still in owner scope: %v", svc2.ID, ids)
		}
	}
}
