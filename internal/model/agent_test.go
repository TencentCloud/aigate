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
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// mustCreateAgent 入库一个字段齐全的 Agent 并返回实体（含回填的 ID）。
func mustCreateAgent(t *testing.T, store *model.Store, name string) *model.Agent {
	t.Helper()
	a := &model.Agent{
		Name:            name,
		Description:     "test agent",
		CardURL:         "https://agent.example.test",
		CardJSON:        "{}",
		CardFetchedAt:   time.Now().UTC().Truncate(time.Millisecond),
		JSONRPCURL:      "https://agent.example.test/rpc",
		ProtocolVersion: "0.3.0",
		AuthMode:        model.AgentAuthModeNone,
		TimeoutSeconds:  60,
		Enabled:         true,
	}
	if err := store.CreateAgent(testCtx(), a); err != nil {
		t.Fatalf("CreateAgent(%q): %v", name, err)
	}
	return a
}

// TestAgentValidateAndCRUD 覆盖名称校验与 Agent 的增查改列表。
func TestAgentValidateAndCRUD(t *testing.T) {
	if err := model.ValidateAgentName("weather-v2"); err != nil {
		t.Fatalf("ValidateAgentName(weather-v2) = %v, want nil", err)
	}
	for _, name := range []string{"", "-a", "A", strings.Repeat("a", 65)} {
		if err := model.ValidateAgentName(name); err == nil {
			t.Errorf("ValidateAgentName(%q) = nil, want error", name)
		}
	}

	store := newTestStore(t)
	ctx := testCtx()

	// 非法名称不能落库。
	bad := &model.Agent{Name: "-a", AuthMode: model.AgentAuthModeNone, TimeoutSeconds: 60, Enabled: true}
	if err := store.CreateAgent(ctx, bad); !model.IsValidationError(err) {
		t.Fatalf("CreateAgent(-a) = %v, want validation error", err)
	}

	created := mustCreateAgent(t, store, "weather-v2")
	if created.ID == 0 {
		t.Fatal("CreateAgent: ID 未被回填")
	}

	got, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if got.Name != "weather-v2" || got.Description != "test agent" || got.CardURL != "https://agent.example.test" ||
		got.JSONRPCURL != "https://agent.example.test/rpc" || got.ProtocolVersion != "0.3.0" ||
		got.AuthMode != model.AgentAuthModeNone || got.TimeoutSeconds != 60 || !got.Enabled {
		t.Fatalf("GetAgent = %+v", got)
	}

	byName, err := store.GetAgentByName(ctx, "weather-v2")
	if err != nil {
		t.Fatalf("GetAgentByName: %v", err)
	}
	if byName.ID != created.ID {
		t.Fatalf("GetAgentByName ID = %d, want %d", byName.ID, created.ID)
	}

	updated, err := store.UpdateAgent(ctx, created.ID, map[string]any{
		"description": "updated agent",
		"enabled":     false,
	})
	if err != nil {
		t.Fatalf("UpdateAgent: %v", err)
	}
	if updated.Description != "updated agent" || updated.Enabled {
		t.Fatalf("UpdateAgent = %+v", updated)
	}

	// 第二个启用的 Agent，用于验证 enabledOnly 只返回未停用的行。
	enabled := mustCreateAgent(t, store, "other-enabled")

	all, err := store.ListAgents(ctx, false)
	if err != nil {
		t.Fatalf("ListAgents(false): %v", err)
	}
	if len(all) != 2 || all[0].ID != created.ID || all[1].ID != enabled.ID {
		t.Fatalf("ListAgents(false) = %+v", all)
	}
	enabledOnly, err := store.ListAgents(ctx, true)
	if err != nil {
		t.Fatalf("ListAgents(true): %v", err)
	}
	if len(enabledOnly) != 1 || enabledOnly[0].ID != enabled.ID {
		t.Fatalf("ListAgents(true) = %+v", enabledOnly)
	}
}

// TestDeleteAgentClearsGrants 覆盖删除 Agent 时同一事务清理其密钥授权。
func TestDeleteAgentClearsGrants(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	owner := mustCreateUser(t, store, "agent-owner")
	key, _ := mustCreateAPIKey(t, store, owner.ID)
	agent := mustCreateAgent(t, store, "weather-v2")
	other := mustCreateAgent(t, store, "other-agent")
	if err := store.ReplaceKeyAgents(ctx, key.ID, []model.APIKeyAgent{
		{AgentID: agent.ID},
		{AgentID: other.ID},
	}); err != nil {
		t.Fatalf("ReplaceKeyAgents: %v", err)
	}
	if ok, err := store.HasKeyAgent(ctx, key.ID, agent.ID); err != nil || !ok {
		t.Fatalf("HasKeyAgent before delete = (%v, %v), want (true, nil)", ok, err)
	}

	if err := store.DeleteAgent(ctx, agent.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	if ok, err := store.HasKeyAgent(ctx, key.ID, agent.ID); err != nil || ok {
		t.Fatalf("HasKeyAgent after delete = (%v, %v), want (false, nil)", ok, err)
	}
	rows, err := store.ListKeyAgents(ctx, key.ID)
	if err != nil {
		t.Fatalf("ListKeyAgents: %v", err)
	}
	if len(rows) != 1 || rows[0].AgentID != other.ID {
		t.Fatalf("ListKeyAgents after delete = %+v, want only the other grant", rows)
	}
	if _, err := store.GetAgent(ctx, agent.ID); err == nil {
		t.Fatal("GetAgent after delete should fail")
	}
}

// TestReplaceKeyAgentsRejectsDuplicateAndZero 覆盖密钥 Agent 授权整批替换的非法输入与替换语义。
func TestReplaceKeyAgentsRejectsDuplicateAndZero(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	owner := mustCreateUser(t, store, "grant-owner")
	key, _ := mustCreateAPIKey(t, store, owner.ID)
	a := mustCreateAgent(t, store, "agent-a")
	b := mustCreateAgent(t, store, "agent-b")

	if err := store.ReplaceKeyAgents(ctx, key.ID, []model.APIKeyAgent{
		{AgentID: a.ID}, {AgentID: a.ID},
	}); !model.IsValidationError(err) {
		t.Fatalf("ReplaceKeyAgents(duplicate) = %v, want validation error", err)
	}
	if err := store.ReplaceKeyAgents(ctx, key.ID, []model.APIKeyAgent{{AgentID: 0}}); !model.IsValidationError(err) {
		t.Fatalf("ReplaceKeyAgents(zero) = %v, want validation error", err)
	}

	if err := store.ReplaceKeyAgents(ctx, key.ID, []model.APIKeyAgent{
		{AgentID: a.ID}, {AgentID: b.ID},
	}); err != nil {
		t.Fatalf("ReplaceKeyAgents: %v", err)
	}
	if ok, err := store.HasKeyAgent(ctx, key.ID, b.ID); err != nil || !ok {
		t.Fatalf("HasKeyAgent(b) = (%v, %v), want (true, nil)", ok, err)
	}

	// 再次替换为仅 b：旧授权 a 必须被清理。
	if err := store.ReplaceKeyAgents(ctx, key.ID, []model.APIKeyAgent{{AgentID: b.ID}}); err != nil {
		t.Fatalf("ReplaceKeyAgents(replace): %v", err)
	}
	if ok, err := store.HasKeyAgent(ctx, key.ID, a.ID); err != nil || ok {
		t.Fatalf("HasKeyAgent(a) after replace = (%v, %v), want (false, nil)", ok, err)
	}
	rows, err := store.ListKeyAgents(ctx, key.ID)
	if err != nil {
		t.Fatalf("ListKeyAgents: %v", err)
	}
	if len(rows) != 1 || rows[0].AgentID != b.ID {
		t.Fatalf("ListKeyAgents after replace = %+v, want only b", rows)
	}
}

// TestAgentCallsInsertListAndDeleteBefore 覆盖调用审计行写入、读取与按时间清理。
func TestAgentCallsInsertListAndDeleteBefore(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	now := time.Now().UTC().Truncate(time.Millisecond)
	old := &model.AgentCall{
		RequestID: "req-old", APIKeyID: 1, UserID: 2, GroupID: 3, AgentID: 4, AgentName: "weather-v2",
		Method: "message/send", IsError: false, StatusCode: 200, ErrorKind: "", LatencyMS: 12,
		CreatedAt: now.Add(-2 * time.Hour),
	}
	recent := &model.AgentCall{
		RequestID: "req-new", APIKeyID: 1, UserID: 2, GroupID: 3, AgentID: 4, AgentName: "weather-v2",
		Method: "message/stream", IsError: true, StatusCode: 502, ErrorKind: "upstream_unreachable", LatencyMS: 30,
		CreatedAt: now,
	}
	for _, call := range []*model.AgentCall{old, recent} {
		if err := store.InsertAgentCall(ctx, call); err != nil {
			t.Fatalf("InsertAgentCall: %v", err)
		}
	}

	list := func() []model.AgentCall {
		t.Helper()
		var rows []model.AgentCall
		if err := store.UnscopedDB().Order("id ASC").Find(&rows).Error; err != nil {
			t.Fatalf("list agent calls: %v", err)
		}
		return rows
	}
	if rows := list(); len(rows) != 2 || rows[0].RequestID != "req-old" || rows[1].RequestID != "req-new" {
		t.Fatalf("agent calls = %+v", rows)
	}

	deleted, err := store.DeleteAgentCallsBefore(ctx, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("DeleteAgentCallsBefore: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("DeleteAgentCallsBefore deleted %d rows, want 1", deleted)
	}
	rows := list()
	if len(rows) != 1 || rows[0].RequestID != "req-new" {
		t.Fatalf("agent calls after delete = %+v", rows)
	}
}

// TestAgentCredentialRefCounts 覆盖 Agent 引用凭据后的引用计数。
func TestAgentCredentialRefCounts(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	cred := mustCreateCredential(t, store, "agent-cred", "sk-x")

	agent := &model.Agent{
		Name:           "cred-agent",
		AuthMode:       model.AgentAuthModeCredential,
		CredentialID:   cred.ID,
		TimeoutSeconds: 60,
		Enabled:        true,
	}
	if err := store.CreateAgent(ctx, agent); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}

	if n, err := store.CountAgentCredentialRefs(ctx, cred.ID); err != nil || n != 1 {
		t.Fatalf("CountAgentCredentialRefs = (%d, %v), want (1, nil)", n, err)
	}
	if n, err := store.CountCredentialRefs(ctx, cred.ID); err != nil || n != 1 {
		t.Fatalf("CountCredentialRefs = (%d, %v), want (1, nil)", n, err)
	}
	counts, err := store.AgentCredentialRefCounts(ctx)
	if err != nil {
		t.Fatalf("AgentCredentialRefCounts: %v", err)
	}
	if counts[cred.ID] != 1 {
		t.Fatalf("AgentCredentialRefCounts = %v, want %d:1", counts, cred.ID)
	}

	// 软删后计数归零（引用保护不应被已删 Agent 阻塞）。
	if err := store.DeleteAgent(ctx, agent.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	if n, err := store.CountAgentCredentialRefs(ctx, cred.ID); err != nil || n != 0 {
		t.Fatalf("CountAgentCredentialRefs after delete = (%d, %v), want (0, nil)", n, err)
	}
}

// TestAgentProbeHealthCache 覆盖探测健康缓存随创建落库、连接字段变化清空与非连接字段保留。
func TestAgentProbeHealthCache(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	status := model.AgentProbeStatus{ProbedAt: at, OK: true, LatencyMS: 120, SkillCount: 2}

	// 创建时健康列与配置同一次 INSERT 落库。
	created := &model.Agent{
		Name:                "probe-cached",
		Description:         "test agent",
		CardURL:             "https://agent.example.test",
		CardJSON:            "{}",
		CardFetchedAt:       time.Now().UTC().Truncate(time.Millisecond),
		JSONRPCURL:          "https://agent.example.test/rpc",
		ProtocolVersion:     "0.3.0",
		AuthMode:            model.AgentAuthModeNone,
		TimeoutSeconds:      60,
		Enabled:             true,
		LastProbeAt:         &at,
		LastProbeOK:         true,
		LastProbeLatencyMS:  120,
		LastProbeSkillCount: 2,
	}
	if err := store.CreateAgent(ctx, created); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	got, err := store.GetAgent(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if got.LastProbeAt == nil || !got.LastProbeAt.Equal(at) || !got.LastProbeOK ||
		got.LastProbeLatencyMS != 120 || got.LastProbeSkillCount != 2 || got.LastProbeErrorKind != "" {
		t.Fatalf("created probe cache = %+v", got)
	}

	// 连接字段实际变化：同一次更新把缓存清回未探测。
	changed := mustCreateAgent(t, store, "probe-timeout")
	changedSnap, err := store.GetAgent(ctx, changed.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if written, err := store.UpdateAgentProbe(ctx, changed.ID, changedSnap, status); err != nil || !written {
		t.Fatalf("prime probe cache = (%v, %v), want (true, nil)", written, err)
	}
	if _, err := store.UpdateAgent(ctx, changed.ID, map[string]any{"timeout_seconds": 30}); err != nil {
		t.Fatalf("UpdateAgent(timeout_seconds): %v", err)
	}
	updated, err := store.GetAgent(ctx, changed.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if updated.LastProbeAt != nil || updated.LastProbeOK || updated.LastProbeLatencyMS != 0 ||
		updated.LastProbeSkillCount != 0 || updated.LastProbeErrorKind != "" {
		t.Fatalf("connection change did not clear probe cache: %+v", updated)
	}

	// 非连接字段变化或与现值相同的连接字段更新：保留原缓存。
	cases := []struct {
		name   string
		fields map[string]any
	}{
		{"description", map[string]any{"description": "x"}},
		{"enabled", map[string]any{"enabled": false}},
		{"same-timeout", map[string]any{"timeout_seconds": 45}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := mustCreateAgent(t, store, "retain-"+tc.name)
			if tc.name == "same-timeout" {
				var err error
				a, err = store.UpdateAgent(ctx, a.ID, map[string]any{"timeout_seconds": 45})
				if err != nil {
					t.Fatalf("UpdateAgent(seed timeout_seconds): %v", err)
				}
			}
			snap, err := store.GetAgent(ctx, a.ID)
			if err != nil {
				t.Fatalf("GetAgent: %v", err)
			}
			if written, err := store.UpdateAgentProbe(ctx, a.ID, snap, status); err != nil || !written {
				t.Fatalf("prime probe cache = (%v, %v), want (true, nil)", written, err)
			}
			if _, err := store.UpdateAgent(ctx, a.ID, tc.fields); err != nil {
				t.Fatalf("UpdateAgent(%v): %v", tc.fields, err)
			}
			updated, err := store.GetAgent(ctx, a.ID)
			if err != nil {
				t.Fatalf("GetAgent: %v", err)
			}
			if updated.LastProbeAt == nil || !updated.LastProbeAt.Equal(at) || !updated.LastProbeOK ||
				updated.LastProbeLatencyMS != 120 || updated.LastProbeSkillCount != 2 || updated.LastProbeErrorKind != "" {
				t.Fatalf("non-connection update cleared probe cache: %+v", updated)
			}
		})
	}
}

// TestUpdateAgentProbe 覆盖探测结果的条件写回：连接字段快照不符、已删除或空快照都丢弃，
// 不改变 updated_at，连接字段更新清空后只能用更新后的实体写回。
func TestUpdateAgentProbe(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	status := model.AgentProbeStatus{ProbedAt: at, OK: true, LatencyMS: 120, SkillCount: 2}

	agent := mustCreateAgent(t, store, "probe-target")
	before, err := store.GetAgent(ctx, agent.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	snap := *before
	if written, err := store.UpdateAgentProbe(ctx, agent.ID, &snap, status); err != nil || !written {
		t.Fatalf("UpdateAgentProbe = (%v, %v), want (true, nil)", written, err)
	}
	got, err := store.GetAgent(ctx, agent.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if got.LastProbeAt == nil || !got.LastProbeAt.Equal(at) || !got.LastProbeOK ||
		got.LastProbeLatencyMS != 120 || got.LastProbeSkillCount != 2 || got.LastProbeErrorKind != "" {
		t.Fatalf("probe cache = %+v", got)
	}
	if !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("UpdatedAt changed by probe cache: %v vs %v", got.UpdatedAt, before.UpdatedAt)
	}

	cred1 := mustCreateCredential(t, store, "probe-cred-1", "probe-value-1")
	cred2 := mustCreateCredential(t, store, "probe-cred-2", "probe-value-2")
	credentialAgent := func(t *testing.T, name string) *model.Agent {
		t.Helper()
		a := &model.Agent{
			Name:           name,
			CardURL:        "https://agent.example.test",
			CardJSON:       "{}",
			CardFetchedAt:  time.Now().UTC().Truncate(time.Millisecond),
			JSONRPCURL:     "https://agent.example.test/rpc",
			AuthMode:       model.AgentAuthModeCredential,
			CredentialID:   cred1.ID,
			TimeoutSeconds: 60,
			Enabled:        true,
		}
		if err := store.CreateAgent(ctx, a); err != nil {
			t.Fatalf("CreateAgent(%q): %v", name, err)
		}
		return a
	}

	// 四个连接字段被改后，旧快照的条件写回被拒绝且缓存保持当前值。
	fieldCases := []struct {
		name   string
		create func(t *testing.T) *model.Agent
		fields map[string]any
	}{
		{
			"timeout_seconds",
			func(t *testing.T) *model.Agent { return mustCreateAgent(t, store, "probe-field-timeout") },
			map[string]any{"timeout_seconds": 30},
		},
		{
			"card_url",
			func(t *testing.T) *model.Agent { return mustCreateAgent(t, store, "probe-field-url") },
			map[string]any{"card_url": "https://changed.example.test"},
		},
		{
			"auth_mode",
			func(t *testing.T) *model.Agent { return credentialAgent(t, "probe-field-auth-mode") },
			map[string]any{"auth_mode": model.AgentAuthModeNone, "credential_id": 0},
		},
		{
			"credential_id",
			func(t *testing.T) *model.Agent { return credentialAgent(t, "probe-field-credential") },
			map[string]any{"credential_id": cred2.ID},
		},
	}
	for _, tc := range fieldCases {
		t.Run(tc.name, func(t *testing.T) {
			a := tc.create(t)
			aSnap, err := store.GetAgent(ctx, a.ID)
			if err != nil {
				t.Fatalf("GetAgent: %v", err)
			}
			if written, err := store.UpdateAgentProbe(ctx, a.ID, aSnap, status); err != nil || !written {
				t.Fatalf("prime probe cache = (%v, %v), want (true, nil)", written, err)
			}
			updated, err := store.UpdateAgent(ctx, a.ID, tc.fields)
			if err != nil {
				t.Fatalf("UpdateAgent(%v): %v", tc.fields, err)
			}
			if updated.LastProbeAt != nil || updated.LastProbeOK || updated.LastProbeLatencyMS != 0 ||
				updated.LastProbeSkillCount != 0 || updated.LastProbeErrorKind != "" {
				t.Fatalf("connection change did not clear probe cache: %+v", updated)
			}
			if written, err := store.UpdateAgentProbe(ctx, a.ID, aSnap, status); err != nil || written {
				t.Fatalf("stale snapshot probe write = (%v, %v), want (false, nil)", written, err)
			}
			after, err := store.GetAgent(ctx, a.ID)
			if err != nil {
				t.Fatalf("GetAgent: %v", err)
			}
			if after.LastProbeAt != nil || after.LastProbeOK || after.LastProbeLatencyMS != 0 ||
				after.LastProbeSkillCount != 0 || after.LastProbeErrorKind != "" {
				t.Fatalf("rejected stale write changed probe cache: %+v", after)
			}
		})
	}

	// 已删除的 Agent 拒绝写回。
	deleted := mustCreateAgent(t, store, "probe-deleted")
	deletedSnap, err := store.GetAgent(ctx, deleted.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if err := store.DeleteAgent(ctx, deleted.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	if written, err := store.UpdateAgentProbe(ctx, deleted.ID, deletedSnap, status); err != nil || written {
		t.Fatalf("probe after delete = (%v, %v), want (false, nil)", written, err)
	}

	// nil 快照直接丢弃。
	if written, err := store.UpdateAgentProbe(ctx, agent.ID, nil, status); err != nil || written {
		t.Fatalf("nil snapshot probe write = (%v, %v), want (false, nil)", written, err)
	}

	// 旧快照拒绝与更新清空组合：改连接字段清空后用旧快照写回失败，换更新后的实体成功。
	combo := mustCreateAgent(t, store, "probe-combo")
	oldSnap, err := store.GetAgent(ctx, combo.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if written, err := store.UpdateAgentProbe(ctx, combo.ID, oldSnap, status); err != nil || !written {
		t.Fatalf("prime probe cache = (%v, %v), want (true, nil)", written, err)
	}
	changed, err := store.UpdateAgent(ctx, combo.ID, map[string]any{"timeout_seconds": 30})
	if err != nil {
		t.Fatalf("UpdateAgent(timeout_seconds): %v", err)
	}
	if changed.LastProbeAt != nil {
		t.Fatalf("connection change did not clear probe cache: %+v", changed)
	}
	if written, err := store.UpdateAgentProbe(ctx, combo.ID, oldSnap, status); err != nil || written {
		t.Fatalf("stale snapshot after clear = (%v, %v), want (false, nil)", written, err)
	}
	stillCleared, err := store.GetAgent(ctx, combo.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if stillCleared.LastProbeAt != nil {
		t.Fatalf("stale write populated probe cache: %+v", stillCleared)
	}
	fresh := *changed
	if written, err := store.UpdateAgentProbe(ctx, combo.ID, &fresh, status); err != nil || !written {
		t.Fatalf("fresh snapshot probe write = (%v, %v), want (true, nil)", written, err)
	}
	final, err := store.GetAgent(ctx, combo.ID)
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if final.LastProbeAt == nil || !final.LastProbeAt.Equal(at) || !final.LastProbeOK ||
		final.LastProbeLatencyMS != 120 || final.LastProbeSkillCount != 2 || final.LastProbeErrorKind != "" {
		t.Fatalf("probe cache after fresh write = %+v", final)
	}
}
