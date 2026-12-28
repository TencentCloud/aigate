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

// 注册表周期刷新与变更检测的白盒测试：直接调用未导出的 refreshRegistry。
package agentgw

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/model"
)

// newRefreshTestStore 创建隔离的临时 SQLite 库（已建表），测试结束关闭。
func newRefreshTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "agent-refresh.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// mustCreateRefreshTestAgent 入库一个启用的 Agent 并返回实体。
func mustCreateRefreshTestAgent(t *testing.T, store *model.Store, name string) *model.Agent {
	t.Helper()
	agent := &model.Agent{
		Name:            name,
		Description:     "refresh test",
		CardURL:         "https://upstream.example.test",
		CardJSON:        `{"name":"` + name + `"}`,
		CardFetchedAt:   time.Now().UTC().Truncate(time.Millisecond),
		JSONRPCURL:      "https://upstream.example.test/rpc",
		ProtocolVersion: "1.0",
		AuthMode:        model.AgentAuthModeNone,
		TimeoutSeconds:  60,
		Enabled:         true,
	}
	if err := store.CreateAgent(context.Background(), agent); err != nil {
		t.Fatalf("CreateAgent(%q): %v", name, err)
	}
	return agent
}

// TestGatewayRefreshRegistryDetectsChanges 断言无变化不替换快照，改 URL/删除/停用后收敛。
func TestGatewayRefreshRegistryDetectsChanges(t *testing.T) {
	store := newRefreshTestStore(t)
	ctx := context.Background()
	gw := NewGateway(store)
	if err := gw.ReloadRegistry(ctx); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}

	weather := mustCreateRefreshTestAgent(t, store, "weather")
	changed, err := gw.refreshRegistry(ctx)
	if err != nil {
		t.Fatalf("refreshRegistry(create): %v", err)
	}
	if !changed {
		t.Fatal("create refresh reported unchanged")
	}
	snapshot := gw.registry.ByName("weather")
	if snapshot == nil || snapshot.ID != weather.ID {
		t.Fatalf("weather snapshot = %+v, want id %d", snapshot, weather.ID)
	}

	changed, err = gw.refreshRegistry(ctx)
	if err != nil {
		t.Fatalf("refreshRegistry(unchanged): %v", err)
	}
	if changed {
		t.Fatal("unchanged refresh reported changed")
	}
	if gw.registry.ByName("weather") != snapshot {
		t.Error("unchanged refresh must not replace snapshot")
	}

	const newURL = "https://upstream-v2.example.test/rpc"
	if _, err := store.UpdateAgent(ctx, weather.ID, map[string]any{"jsonrpc_url": newURL}); err != nil {
		t.Fatalf("UpdateAgent(jsonrpc_url): %v", err)
	}
	changed, err = gw.refreshRegistry(ctx)
	if err != nil {
		t.Fatalf("refreshRegistry(url): %v", err)
	}
	if !changed {
		t.Fatal("URL change refresh reported unchanged")
	}
	if got := gw.registry.ByName("weather"); got == nil || got.JSONRPCURL != newURL {
		t.Fatalf("weather after URL update = %+v, want jsonrpc_url %q", got, newURL)
	}

	search := mustCreateRefreshTestAgent(t, store, "search")
	changed, err = gw.refreshRegistry(ctx)
	if err != nil || !changed {
		t.Fatalf("refreshRegistry(second create) = (%v, %v), want (true, nil)", changed, err)
	}
	if err := store.DeleteAgent(ctx, search.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	changed, err = gw.refreshRegistry(ctx)
	if err != nil || !changed {
		t.Fatalf("refreshRegistry(delete) = (%v, %v), want (true, nil)", changed, err)
	}
	if gw.registry.ByName("search") != nil {
		t.Fatal("deleted search still loaded")
	}

	if _, err := store.UpdateAgent(ctx, weather.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("UpdateAgent(enabled): %v", err)
	}
	changed, err = gw.refreshRegistry(ctx)
	if err != nil || !changed {
		t.Fatalf("refreshRegistry(disable) = (%v, %v), want (true, nil)", changed, err)
	}
	if gw.registry.ByName("weather") != nil {
		t.Fatal("disabled weather still loaded")
	}
}

// TestGatewayPeriodicRegistryRefresh 断言周期循环会收敛到数据库变更并在 Stop 时退出。
func TestGatewayPeriodicRegistryRefresh(t *testing.T) {
	store := newRefreshTestStore(t)
	gw := NewGateway(store)
	gw.refreshInterval = time.Millisecond
	gw.Start(0)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := gw.Stop(ctx); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})

	mustCreateRefreshTestAgent(t, store, "weather")
	deadline := time.Now().Add(5 * time.Second)
	for gw.registry.ByName("weather") == nil {
		if time.Now().After(deadline) {
			t.Fatal("periodic refresh did not load new agent")
		}
		time.Sleep(time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := gw.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-gw.refreshDone:
	default:
		t.Fatal("refresh goroutine still running after Stop")
	}
}
