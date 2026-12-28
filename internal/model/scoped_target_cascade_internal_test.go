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

// 白盒单测：删除密钥 / 用户 / 分组不再清理 ai_model_targets 中既有候选边。
//
// 必须断内部实现而非黑盒断言的理由：三条删除路径（DeleteAPIKey / DeleteUser / DeleteGroup）
// 都曾有事务内的 scope 边清理，回归时黑盒难以覆盖每条路径。

import (
	"context"
	"testing"
)

// internalTestGroup 入库一个分组并返回其 ID。
func internalTestGroup(t *testing.T, store *Store, name string) uint {
	t.Helper()
	g := &Group{Name: name}
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group %q: %v", name, err)
	}
	return g.ID
}

// internalTestRouteTarget 入库一条关联边并返回其 ID。
func internalTestRouteTarget(
	t *testing.T,
	store *Store,
	svcID, upstreamID uint,
) uint {
	t.Helper()
	edge := &AIModelTarget{
		RouterID: svcID, UpstreamID: upstreamID, Enabled: true,
	}
	if err := store.CreateAIModelTarget(context.Background(), edge); err != nil {
		t.Fatalf("create route target (upstream %d): %v", upstreamID, err)
	}
	return edge.ID
}

// TestDeleteEntityKeepsRouteTargets 覆盖删除 key / user / group 后候选边保持不变。
func TestDeleteEntityKeepsRouteTargets(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()
	svcID := internalTestServiceModel(t, store, "entity-keeps-targets")
	keyUpstreamID := internalTestModel(t, store, "entity-keeps-upstream-key")
	userUpstreamID := internalTestModel(t, store, "entity-keeps-upstream-user")
	groupUpstreamID := internalTestModel(t, store, "entity-keeps-upstream-group")
	userID := internalTestUser(t, store, "cascade-user")
	keyID := internalTestKey(t, store, userID, "cascade-key")
	groupID := internalTestGroup(t, store, "cascade-group")

	keyEdge := internalTestRouteTarget(t, store, svcID, keyUpstreamID)
	userEdge := internalTestRouteTarget(t, store, svcID, userUpstreamID)
	groupEdge := internalTestRouteTarget(t, store, svcID, groupUpstreamID)

	assertKept := func(t *testing.T, step string) {
		t.Helper()
		rows, err := store.ListAIModelTargets(ctx, svcID)
		if err != nil {
			t.Fatalf("list targets after deleting %s: %v", step, err)
		}
		kept := make(map[uint]bool, len(rows))
		for _, row := range rows {
			kept[row.ID] = true
		}
		for _, edge := range []struct {
			name string
			id   uint
		}{{"key", keyEdge}, {"user", userEdge}, {"group", groupEdge}} {
			if !kept[edge.id] {
				t.Errorf("deleting %s removed %s route target %d", step, edge.name, edge.id)
			}
		}
	}

	if err := store.DeleteAPIKey(ctx, keyID); err != nil {
		t.Fatalf("delete api key: %v", err)
	}
	assertKept(t, "key")

	if err := store.DeleteUser(ctx, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	assertKept(t, "user")

	if err := store.DeleteGroup(ctx, groupID); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	assertKept(t, "group")
}

// TestDeleteUserKeepsRouteTargetsWithOwnedKeys 覆盖 DeleteUser 命中「用户仍有密钥」分支：
// 删用户连同裸 SQL 删密钥时，既有候选边都保持不变。
func TestDeleteUserKeepsRouteTargetsWithOwnedKeys(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()
	svcID := internalTestServiceModel(t, store, "owned-key-keeps-targets")
	userUpstreamID := internalTestModel(t, store, "owned-key-keeps-upstream-user")
	keyUpstreamID := internalTestModel(t, store, "owned-key-keeps-upstream-key")
	userID := internalTestUser(t, store, "owned-key-owner")
	keyID := internalTestKey(t, store, userID, "owned-key")

	userEdge := internalTestRouteTarget(t, store, svcID, userUpstreamID)
	keyEdge := internalTestRouteTarget(t, store, svcID, keyUpstreamID)

	if err := store.DeleteUser(ctx, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if _, err := store.GetAPIKeyByID(ctx, keyID); err == nil {
		t.Fatalf("key %d still exists after deleting its owner", keyID)
	}

	rows, err := store.ListAIModelTargets(ctx, svcID)
	if err != nil {
		t.Fatalf("list targets after deleting user: %v", err)
	}
	kept := make(map[uint]bool, len(rows))
	for _, row := range rows {
		kept[row.ID] = true
	}
	for _, edge := range []struct {
		name string
		id   uint
	}{{"user", userEdge}, {"key", keyEdge}} {
		if !kept[edge.id] {
			t.Errorf("deleting user with owned key removed %s route target %d", edge.name, edge.id)
		}
	}
}
