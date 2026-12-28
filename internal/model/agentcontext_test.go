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

// 黑盒单测：Agent 系统提示词策略表（agent_context_policies）的 Store 方法。

import (
	"testing"

	"aigate/internal/model"
)

// mustCreateAgentContextPolicy 入库一条策略并返回实体（含回填的 ID）。
func mustCreateAgentContextPolicy(t *testing.T, store *model.Store, agent string, enabled bool, config string) *model.AgentContextPolicy {
	t.Helper()
	row := &model.AgentContextPolicy{Agent: agent, Enabled: enabled, Config: config}
	if err := store.CreateAgentContextPolicy(testCtx(), row); err != nil {
		t.Fatalf("CreateAgentContextPolicy(agent=%q): %v", agent, err)
	}
	return row
}

// TestAgentContextPolicyCRUD 覆盖创建回填 ID、字段往返（含 enabled=false 与空 agent 全局默认）、
// 列表按 ID 升序与按 ID 查询缺失。
func TestAgentContextPolicyCRUD(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	global := mustCreateAgentContextPolicy(t, store, "", true,
		`{"prompt":{"system":{"mode":"append","text":"global"}}}`)
	if global.ID == 0 {
		t.Fatal("CreateAgentContextPolicy: ID 未回填")
	}
	codex := mustCreateAgentContextPolicy(t, store, "codex", false,
		`{"prompt":{"user_message_suffix":"suffix"}}`)
	if codex.ID == 0 || codex.ID == global.ID {
		t.Fatalf("CreateAgentContextPolicy: codex ID = %d, want non-zero and distinct from %d", codex.ID, global.ID)
	}

	// 空字符串 agent 是全局默认策略，必须能落库并原样读回。
	gotGlobal, err := store.GetAgentContextPolicy(ctx, global.ID)
	if err != nil {
		t.Fatalf("GetAgentContextPolicy(global): %v", err)
	}
	if gotGlobal.Agent != "" || !gotGlobal.Enabled {
		t.Fatalf("global policy = %+v, want agent=\"\" enabled=true", gotGlobal)
	}

	// enabled=false 必须持久化，而不是被列默认值改回 true。
	gotCodex, err := store.GetAgentContextPolicy(ctx, codex.ID)
	if err != nil {
		t.Fatalf("GetAgentContextPolicy(codex): %v", err)
	}
	if gotCodex.Agent != "codex" || gotCodex.Enabled {
		t.Fatalf("codex policy = %+v, want agent=codex enabled=false", gotCodex)
	}
	if gotCodex.Config != `{"prompt":{"user_message_suffix":"suffix"}}` {
		t.Fatalf("codex Config = %q, want JSON 原样往返", gotCodex.Config)
	}

	// 缺失 ID 必须返回 IsNotFound。
	if _, err := store.GetAgentContextPolicy(ctx, 999999); !model.IsNotFound(err) {
		t.Fatalf("GetAgentContextPolicy(999999) = %v, want IsNotFound", err)
	}

	// 局部更新：enabled false 也能写入，config 可单独更新。
	updated, err := store.UpdateAgentContextPolicy(ctx, global.ID, map[string]any{"enabled": false})
	if err != nil {
		t.Fatalf("UpdateAgentContextPolicy(global): %v", err)
	}
	if updated.Enabled {
		t.Fatalf("UpdateAgentContextPolicy(global) = %+v, want enabled=false", updated)
	}
	third := mustCreateAgentContextPolicy(t, store, "claude", true, `{"a":1}`)
	updated, err = store.UpdateAgentContextPolicy(ctx, third.ID, map[string]any{"config": `{"a":2}`})
	if err != nil {
		t.Fatalf("UpdateAgentContextPolicy(claude): %v", err)
	}
	if updated.Config != `{"a":2}` || !updated.Enabled || updated.Agent != "claude" {
		t.Fatalf("UpdateAgentContextPolicy(claude) = %+v, want config={\"a\":2} enabled=true agent=claude", updated)
	}

	// 列表必须按 ID 升序返回。
	rows, err := store.ListAgentContextPolicies(ctx)
	if err != nil {
		t.Fatalf("ListAgentContextPolicies: %v", err)
	}
	if len(rows) != 3 || rows[0].ID != global.ID || rows[1].ID != codex.ID || rows[2].ID != third.ID {
		t.Fatalf("ListAgentContextPolicies = %+v, want IDs [%d %d %d]", rows, global.ID, codex.ID, third.ID)
	}
}

// TestAgentContextPolicyDuplicateAndSoftDelete 覆盖同一 Agent 活动行唯一（含空串全局行），
// 以及软删除后可重新创建同一 Agent。
func TestAgentContextPolicyDuplicateAndSoftDelete(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	first := mustCreateAgentContextPolicy(t, store, "codex", true, `{}`)
	dup := &model.AgentContextPolicy{Agent: "codex", Enabled: true, Config: `{}`}
	if err := store.CreateAgentContextPolicy(ctx, dup); !model.IsDuplicated(err) {
		t.Fatalf("重复 Agent 应返回 IsDuplicated，实得 %v", err)
	}

	// 空字符串 agent 同样受唯一键约束。
	mustCreateAgentContextPolicy(t, store, "", true, `{}`)
	dupGlobal := &model.AgentContextPolicy{Agent: "", Enabled: true, Config: `{}`}
	if err := store.CreateAgentContextPolicy(ctx, dupGlobal); !model.IsDuplicated(err) {
		t.Fatalf("重复空 agent 应返回 IsDuplicated，实得 %v", err)
	}

	// 软删除后：按 ID 查不到、列表不包含、同 Agent 可重新创建。
	if err := store.DeleteAgentContextPolicy(ctx, first.ID); err != nil {
		t.Fatalf("DeleteAgentContextPolicy: %v", err)
	}
	if _, err := store.GetAgentContextPolicy(ctx, first.ID); !model.IsNotFound(err) {
		t.Fatalf("软删除后 GetAgentContextPolicy = %v, want IsNotFound", err)
	}
	rows, err := store.ListAgentContextPolicies(ctx)
	if err != nil {
		t.Fatalf("ListAgentContextPolicies after delete: %v", err)
	}
	if len(rows) != 1 || rows[0].Agent != "" {
		t.Fatalf("ListAgentContextPolicies after delete = %+v, want only the global policy", rows)
	}
	recreated := mustCreateAgentContextPolicy(t, store, "codex", false, `{}`)
	if recreated.ID == first.ID {
		t.Fatalf("重建后 ID = %d, want new ID distinct from deleted %d", recreated.ID, first.ID)
	}
	got, err := store.GetAgentContextPolicy(ctx, recreated.ID)
	if err != nil {
		t.Fatalf("GetAgentContextPolicy(recreated): %v", err)
	}
	if got.Agent != "codex" || got.Enabled {
		t.Fatalf("recreated policy = %+v, want agent=codex enabled=false", got)
	}
}
