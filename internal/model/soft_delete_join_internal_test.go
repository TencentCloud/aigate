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

// 白盒单测：手写 JOIN 的软删过滤。直接软删父行（上游/下游/密钥）而保留边与绑定行
// （不经过 DeleteServiceModel/DeleteAPIKey 的级联），单独隔离 JOIN 过滤本身。

import (
	"context"
	"errors"
	"testing"
)

// softDeleteByID 软删指定表的单行（不级联）。
func softDeleteByID(t *testing.T, store *Store, dest any, id uint) {
	t.Helper()
	if err := store.db.Delete(dest, id).Error; err != nil {
		t.Fatalf("soft delete %T %d: %v", dest, id, err)
	}
}

// 候选查询不得返回已软删的上游；边仍存活（未走级联），只有 JOIN 过滤能拦住。
func TestSoftDeleteJoin_MatchTargetsExcludesDeletedUpstream(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	up := &AIModel{Provider: "p", ModelID: "soft-del-join-up", URL: "https://u/v1",
		ProtocolType: ModelTypeOpenAI, Enabled: true, QuotaDay: -1}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("CreateProviderModel: %v", err)
	}
	svc := &AIModel{Name: "soft-del-join-svc", Enabled: true, RoutingStrategy: "decision", RoutingStrategyArgs: "{}"}
	if err := store.CreateServiceModel(ctx, svc); err != nil {
		t.Fatalf("CreateServiceModel: %v", err)
	}
	edge := &AIModelTarget{RouterID: svc.ID, UpstreamID: up.ID, Scope: RouterScopeGlobal,
		Priority: 1, Enabled: true, AutoCreated: true}
	if err := store.CreateAIModelTarget(ctx, edge); err != nil {
		t.Fatalf("CreateAIModelTarget: %v", err)
	}
	// 只软删上游行，边保持存活（绕过级联），隔离 JOIN 过滤。
	softDeleteByID(t, store, &AIModel{}, up.ID)

	cands, err := store.MatchTargets(ctx, svc.ID, nil)
	if !errors.Is(err, ErrNoUsableTarget) {
		t.Fatalf("MatchTargets = (%+v, %v), want ErrNoUsableTarget", cands, err)
	}
}

// 协议族统计不得计入已软删上游（边仍存活）。
func TestSoftDeleteJoin_ServiceModelProtocolsExcludesDeletedUpstream(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	up := &AIModel{Provider: "p", ModelID: "soft-del-join-proto-up", URL: "https://u/v1",
		ProtocolType: ModelTypeDecisions, Enabled: true, QuotaDay: -1}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("CreateProviderModel: %v", err)
	}
	svc := &AIModel{Name: "soft-del-join-proto-svc", Enabled: true, RoutingStrategy: "decision", RoutingStrategyArgs: "{}"}
	if err := store.CreateServiceModel(ctx, svc); err != nil {
		t.Fatalf("CreateServiceModel: %v", err)
	}
	if err := store.CreateAIModelTarget(ctx, &AIModelTarget{RouterID: svc.ID, UpstreamID: up.ID,
		Scope: RouterScopeGlobal, Enabled: true}); err != nil {
		t.Fatalf("CreateAIModelTarget: %v", err)
	}
	softDeleteByID(t, store, &AIModel{}, up.ID)

	got, err := store.ServiceModelProtocols(ctx, []uint{svc.ID})
	if err != nil {
		t.Fatalf("ServiceModelProtocols: %v", err)
	}
	if len(got[svc.ID]) != 0 {
		t.Fatalf("protocols = %v, want none for deleted upstream", got[svc.ID])
	}
}

// 密钥绑定查询不得返回已软删的下游模型或其绑定行；绑定行仍存活、下游行被软删。
func TestSoftDeleteJoin_KeyBindingsExcludeDeletedRows(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	owner := &User{Username: "soft-del-join-owner", APITokenHash: "h-soft-del-join",
		APITokenPrefix: "p"}
	if err := store.CreateUser(ctx, owner); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	svc := &AIModel{Name: "soft-del-join-binding", Enabled: true,
		RoutingStrategy: "decision", RoutingStrategyArgs: "{}"}
	if err := store.CreateServiceModel(ctx, svc); err != nil {
		t.Fatalf("CreateServiceModel: %v", err)
	}
	key := &APIKey{Name: "k", UserID: owner.ID, ProxyTokenHash: "kh-soft-del-join",
		ProxyTokenPrefix: "kp"}
	if err := store.CreateAPIKeyWithServiceModels(ctx, key, []uint{svc.ID}); err != nil {
		t.Fatalf("CreateAPIKeyWithServiceModels: %v", err)
	}

	// 1) 下游行被软删（绑定行仍存活）：两个列表查询都不得返回它。
	softDeleteByID(t, store, &AIModel{}, svc.ID)
	if rows, err := store.ListKeyServiceModels(ctx, key.ID, false); err != nil {
		t.Fatalf("ListKeyServiceModels: %v", err)
	} else if len(rows) != 0 {
		t.Fatalf("ListKeyServiceModels = %+v, want none for deleted downstream", rows)
	}
	if infos, err := store.ListKeyServiceModelBindings(ctx, key.ID, false); err != nil {
		t.Fatalf("ListKeyServiceModelBindings: %v", err)
	} else if len(infos) != 0 {
		t.Fatalf("ListKeyServiceModelBindings = %+v, want none for deleted downstream", infos)
	}
	if grouped, err := store.ListKeyServiceModelBindingsByKeyIDs(ctx, []uint{key.ID}, false); err != nil {
		t.Fatalf("ListKeyServiceModelBindingsByKeyIDs: %v", err)
	} else if len(grouped[key.ID]) != 0 {
		t.Fatalf("ListKeyServiceModelBindingsByKeyIDs = %+v, want none for deleted downstream", grouped)
	}

	// 2) 另一个下游 + 密钥：只软删密钥行（绑定行仍存活），owner 视角不得含其绑定。
	svc2 := &AIModel{Name: "soft-del-join-binding2", Enabled: true,
		RoutingStrategy: "decision", RoutingStrategyArgs: "{}"}
	if err := store.CreateServiceModel(ctx, svc2); err != nil {
		t.Fatalf("CreateServiceModel: %v", err)
	}
	key2 := &APIKey{Name: "k2", UserID: owner.ID, ProxyTokenHash: "kh2-soft-del-join",
		ProxyTokenPrefix: "kp2"}
	if err := store.CreateAPIKeyWithServiceModels(ctx, key2, []uint{svc2.ID}); err != nil {
		t.Fatalf("CreateAPIKeyWithServiceModels: %v", err)
	}
	softDeleteByID(t, store, &APIKey{}, key2.ID)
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
