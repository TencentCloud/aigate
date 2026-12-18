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

// 白盒单测：「先软删旧行、再插入调用方传入的行」的整体替换路径。
// 入参可以是「从库里读出的旧行」（带旧主键与哨兵时间戳），新行必须仍然可见。

import (
	"context"
	"testing"
)

// TestSoftDelete_ReplaceBindingsWithLoadedRows 钉住整体替换护栏绑定时可传入「从库里读出的旧行」：
// 旧行带着旧主键与哨兵时间戳，替换不得让新行变得不可见。
func TestSoftDelete_ReplaceBindingsWithLoadedRows(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()
	guardrailID := internalTestGuardrail(t, store, "soft-del-bind")
	if err := store.ReplaceGuardrailBindings(ctx, guardrailID, []GuardrailBinding{
		{Scope: GuardrailScopeSite, Enabled: true},
	}); err != nil {
		t.Fatalf("ReplaceGuardrailBindings(seed): %v", err)
	}
	loaded, err := store.ListGuardrailBindings(ctx, guardrailID)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("ListGuardrailBindings = (%+v, %v), want 1 row", loaded, err)
	}
	loaded[0].Enabled = false
	if err := store.ReplaceGuardrailBindings(ctx, guardrailID, loaded); err != nil {
		t.Fatalf("ReplaceGuardrailBindings(loaded rows): %v", err)
	}
	after, err := store.ListGuardrailBindings(ctx, guardrailID)
	if err != nil || len(after) != 1 {
		t.Fatalf("ListGuardrailBindings after replace = (%+v, %v), want 1 visible row", after, err)
	}
	if after[0].Enabled {
		t.Errorf("binding enabled = %v, want false", after[0].Enabled)
	}
}

// TestSoftDelete_ReplaceMCPGrantsWithLoadedRows 钉住整体替换密钥 MCP 授权时可传入「从库里读出的旧行」。
func TestSoftDelete_ReplaceMCPGrantsWithLoadedRows(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()
	srv := &MCPServer{Name: "soft_del_mcp", Prefix: "softdelmcp", Transport: "http", URL: "http://x", Enabled: true}
	if err := store.CreateMCPServer(ctx, srv); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	ownerID := internalTestUser(t, store, "soft-del-mcp-owner")
	keyID := internalTestKey(t, store, ownerID, "soft-del-mcp-key")
	if err := store.ReplaceKeyMCPServers(ctx, keyID, []APIKeyMCPServer{{MCPServerID: srv.ID}}); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(seed): %v", err)
	}
	loaded, err := store.ListKeyMCPServers(ctx, keyID)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("ListKeyMCPServers = (%+v, %v), want 1 row", loaded, err)
	}
	if err := store.ReplaceKeyMCPServers(ctx, keyID, loaded); err != nil {
		t.Fatalf("ReplaceKeyMCPServers(loaded rows): %v", err)
	}
	after, err := store.ListKeyMCPServers(ctx, keyID)
	if err != nil || len(after) != 1 {
		t.Fatalf("ListKeyMCPServers after replace = (%+v, %v), want 1 visible row", after, err)
	}
}
