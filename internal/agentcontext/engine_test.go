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

package agentcontext_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/agentcontext"
	"aigate/internal/model"
)

// newEngineTestStore 创建隔离的 SQLite Store；AutoMigrate 会建好策略表。
func newEngineTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// seedEnginePolicy 写入一条策略并返回实体（含回填 ID）。
func seedEnginePolicy(t *testing.T, store *model.Store, agent string, enabled bool, config string) *model.AgentContextPolicy {
	t.Helper()
	row := &model.AgentContextPolicy{Agent: agent, Enabled: enabled, Config: config}
	if err := store.CreateAgentContextPolicy(context.Background(), row); err != nil {
		t.Fatalf("create policy(agent=%q, enabled=%v): %v", agent, enabled, err)
	}
	return row
}

// engineChatBody 返回带开头 system 与最后一条 user 的 Chat 请求体。
func engineChatBody() map[string]any {
	return map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "base"},
		map[string]any{"role": "user", "content": "ask"},
	}}
}

// TestEngineAppliesGlobalPolicyWhenAgentUnknownOrMissing 覆盖：
// 只有启用的全局策略时，未知 Agent 也应用；UA 缺失传入空串时使用全局默认策略。
func TestEngineAppliesGlobalPolicyWhenAgentUnknownOrMissing(t *testing.T) {
	store := newEngineTestStore(t)
	seedEnginePolicy(t, store, "", true,
		`{"prompt":{"system":{"mode":"append","text":"global-rule"}}}`)

	engine := agentcontext.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	for _, agent := range []string{"unknown-client/1.0", ""} {
		body := engineChatBody()
		if !engine.Apply(agent, agentcontext.RouteChat, body) {
			t.Fatalf("Apply(agent=%q) = false, want true", agent)
		}
		if got := marshalBody(t, body); !strings.Contains(got, "global-rule") {
			t.Fatalf("Apply(agent=%q) body = %s, want global-rule injected", agent, got)
		}
	}
}

// TestEngineAgentPolicyOverridesGlobalAndDisabledBlocksFallback 覆盖：
// Agent 专属策略完整覆盖全局（全局追加文本与后缀都不能出现）；
// 专属行存在但 enabled=false 时不应用全局策略。
func TestEngineAgentPolicyOverridesGlobalAndDisabledBlocksFallback(t *testing.T) {
	store := newEngineTestStore(t)
	seedEnginePolicy(t, store, "", true,
		`{"prompt":{"system":{"mode":"append","text":"global-rule"},"user_message_suffix":"global-suffix"}}`)
	seedEnginePolicy(t, store, "codex", true,
		`{"prompt":{"system":{"mode":"append","text":"codex-rule"}}}`)
	seedEnginePolicy(t, store, "blocked", false,
		`{"prompt":{"system":{"mode":"append","text":"blocked-rule"}}}`)

	engine := agentcontext.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	// Agent 已由入口按配置规则解析为规范名，这里直接传规范名。
	codexBody := engineChatBody()
	if !engine.Apply("codex", agentcontext.RouteChat, codexBody) {
		t.Fatal("Apply(codex) = false, want true")
	}
	got := marshalBody(t, codexBody)
	if !strings.Contains(got, "codex-rule") {
		t.Fatalf("codex body = %s, want codex-rule injected", got)
	}
	if strings.Contains(got, "global-rule") || strings.Contains(got, "global-suffix") {
		t.Fatalf("codex body = %s, must fully override global policy", got)
	}

	blockedBody := engineChatBody()
	if engine.Apply("blocked", agentcontext.RouteChat, blockedBody) {
		t.Fatal("Apply(blocked) = true, want false (disabled policy blocks global fallback)")
	}
	if got := marshalBody(t, blockedBody); got != marshalBody(t, engineChatBody()) {
		t.Fatalf("blocked body = %s, want unchanged", got)
	}
}

// TestEngineReloadPicksUpChangesAndSkipsInvalidRows 覆盖：
// 更新策略后需再次 Reload 才生效；非法 JSON 行被跳过且不影响其他策略。
func TestEngineReloadPicksUpChangesAndSkipsInvalidRows(t *testing.T) {
	store := newEngineTestStore(t)
	global := seedEnginePolicy(t, store, "", true,
		`{"prompt":{"system":{"mode":"append","text":"first"}}}`)

	engine := agentcontext.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	body := engineChatBody()
	if !engine.Apply("", agentcontext.RouteChat, body) {
		t.Fatal("Apply before reload = false, want true")
	}
	if got := marshalBody(t, body); !strings.Contains(got, "first") {
		t.Fatalf("body before reload = %s, want first", got)
	}

	if _, err := store.UpdateAgentContextPolicy(context.Background(), global.ID, map[string]any{
		"config": `{"prompt":{"system":{"mode":"append","text":"second"}}}`,
	}); err != nil {
		t.Fatalf("update global policy: %v", err)
	}

	body = engineChatBody()
	if !engine.Apply("", agentcontext.RouteChat, body) || !strings.Contains(marshalBody(t, body), "first") {
		t.Fatalf("Apply before Reload should keep old snapshot, body = %s", marshalBody(t, body))
	}

	seedEnginePolicy(t, store, "broken", true, `{invalid`)
	seedEnginePolicy(t, store, "codex", true,
		`{"prompt":{"system":{"mode":"append","text":"codex-rule"}}}`)
	if err := engine.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	body = engineChatBody()
	if !engine.Apply("", agentcontext.RouteChat, body) || !strings.Contains(marshalBody(t, body), "second") {
		t.Fatalf("Apply after Reload body = %s, want second", marshalBody(t, body))
	}
	body = engineChatBody()
	if !engine.Apply("codex", agentcontext.RouteChat, body) || !strings.Contains(marshalBody(t, body), "codex-rule") {
		t.Fatalf("Apply(codex) after Reload body = %s, want codex-rule", marshalBody(t, body))
	}
	// 非法 JSON 行被跳过，等同于不存在该专属策略：回落全局。
	body = engineChatBody()
	if !engine.Apply("broken", agentcontext.RouteChat, body) || !strings.Contains(marshalBody(t, body), "second") {
		t.Fatalf("Apply(broken) after Reload body = %s, want global second", marshalBody(t, body))
	}
}

// TestEngineNilApplyAndIdempotentStop 覆盖：nil 引擎安全返回 false；
// Stop 可重复调用且不阻塞。
func TestEngineNilApplyAndIdempotentStop(t *testing.T) {
	var nilEngine *agentcontext.Engine
	body := engineChatBody()
	before := marshalBody(t, body)
	if nilEngine.Apply("codex", agentcontext.RouteChat, body) {
		t.Fatal("nil Apply = true, want false")
	}
	if got := marshalBody(t, body); got != before {
		t.Fatalf("nil Apply modified body = %s, want %s", got, before)
	}

	store := newEngineTestStore(t)
	engine := agentcontext.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	done := make(chan struct{})
	go func() {
		engine.Stop()
		engine.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop blocked or second Stop did not return")
	}
}

// TestEngineApplyFiltersDisabledToolsAndSkills 覆盖：命中策略时 Engine.Apply
// 会裁剪工具定义并清理 skill 内容，而不只是执行提示词改写。
func TestEngineApplyFiltersDisabledToolsAndSkills(t *testing.T) {
	store := newEngineTestStore(t)
	seedEnginePolicy(t, store, "", true,
		`{"tools":{"disabled":["exec"]},"skills":{"disabled":["alpha"]}}`)

	engine := agentcontext.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	body := map[string]any{
		"tools": []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "exec"}},
			map[string]any{"type": "function", "function": map[string]any{"name": "keep"}},
		},
		"messages": []any{
			map[string]any{"role": "user", "content": "hello\n<available_skills>\n- `alpha`: desc\n- `beta`: desc\n</available_skills>"},
		},
	}
	if !engine.Apply("codex/1.0", agentcontext.RouteChat, body) {
		t.Fatal("Apply = false, want true")
	}
	got := marshalBody(t, body)
	if strings.Contains(got, `"name":"exec"`) {
		t.Fatalf("body = %s, disabled tool exec should be removed", got)
	}
	if !strings.Contains(got, `"name":"keep"`) {
		t.Fatalf("body = %s, enabled tool keep should remain", got)
	}
	if strings.Contains(got, "- `alpha`") {
		t.Fatalf("body = %s, disabled skill alpha should be removed", got)
	}
	if !strings.Contains(got, "- `beta`") {
		t.Fatalf("body = %s, enabled skill beta should remain", got)
	}
}

// TestEngineDisabledAgentPolicyBlocksToolFiltering 覆盖：专属策略 enabled=false
// 时阻断全局策略，工具过滤不生效且 body 保持不变。
func TestEngineDisabledAgentPolicyBlocksToolFiltering(t *testing.T) {
	store := newEngineTestStore(t)
	seedEnginePolicy(t, store, "", true, `{"tools":{"disabled":["exec"]}}`)
	seedEnginePolicy(t, store, "blocked", false, `{"tools":{"disabled":["keep"]}}`)

	engine := agentcontext.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	body := map[string]any{
		"tools": []any{
			map[string]any{"type": "function", "function": map[string]any{"name": "exec"}},
		},
		"messages": engineChatBody()["messages"],
	}
	before := marshalBody(t, body)
	if engine.Apply("blocked", agentcontext.RouteChat, body) {
		t.Fatal("Apply(blocked) = true, want false")
	}
	if got := marshalBody(t, body); got != before {
		t.Fatalf("body = %s, want unchanged %s", got, before)
	}
}
