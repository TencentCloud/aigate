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

package agentua_test

import (
	"context"
	"path/filepath"
	"testing"

	"aigate/internal/agentua"
	"aigate/internal/model"
)

// newEngineStore 创建隔离的 SQLite Store；AutoMigrate 会建好设置表。
func newEngineStore(t *testing.T) *model.Store {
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

// setEngineRules 把 agent_ua_rules 设置写成指定原始文本。
func setEngineRules(t *testing.T, store *model.Store, raw string) {
	t.Helper()
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"agent_ua_rules": raw}); err != nil {
		t.Fatalf("update agent_ua_rules: %v", err)
	}
}

// TestEngineSeedsDefaultRulesOnStart 覆盖：首次启动把默认规则写入设置，
// 并据此规范化 User-Agent。
func TestEngineSeedsDefaultRulesOnStart(t *testing.T) {
	store := newEngineStore(t)
	engine := agentua.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	st, err := store.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if st.AgentUARules != string(agentua.DefaultRulesJSON()) {
		t.Fatalf("AgentUARules = %q, want default rules", st.AgentUARules)
	}
	if got := engine.Parse("codex_cli_rs/1.0"); got != "codex" {
		t.Fatalf("Parse(codex_cli_rs/1.0) = %q, want codex", got)
	}
	if got := engine.Parse("curl/8.5"); got != "curl" {
		t.Fatalf("Parse(curl/8.5) = %q, want curl", got)
	}
	if got := engine.Parse(""); got != "" {
		t.Fatalf("Parse(\"\") = %q, want empty", got)
	}
}

// TestEngineExplicitEmptyRulesAreNotReseeded 覆盖：管理员显式写入 "[]" 后
// 再次启动不会回填默认规则，解析恒为空。
func TestEngineExplicitEmptyRulesAreNotReseeded(t *testing.T) {
	store := newEngineStore(t)
	if _, err := store.GetSettings(context.Background()); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	setEngineRules(t, store, "[]")

	engine := agentua.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	if got := engine.Parse("codex"); got != "" {
		t.Fatalf("Parse(codex) = %q, want empty for explicit \"[]\"", got)
	}
	st, err := store.GetSettings(context.Background())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if st.AgentUARules != "[]" {
		t.Fatalf("AgentUARules = %q, want \"[]\"", st.AgentUARules)
	}
}

// TestEngineReloadPicksUpSettings 覆盖：Reload 加载新规则；非法 JSON 时
// 保留旧快照并返回错误；再写入 "[]" 后 Reload 生效为空。
func TestEngineReloadPicksUpSettings(t *testing.T) {
	store := newEngineStore(t)
	engine := agentua.NewEngine(store)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	setEngineRules(t, store, `[{"pattern":"^MyTool/","name":"my-tool"}]`)
	if err := engine.Reload(context.Background()); err != nil {
		t.Fatalf("Reload(valid): %v", err)
	}
	if got := engine.Parse("MyTool/1.0"); got != "my-tool" {
		t.Fatalf("Parse(MyTool/1.0) = %q, want my-tool", got)
	}

	setEngineRules(t, store, "{")
	if err := engine.Reload(context.Background()); err == nil {
		t.Fatal("Reload(invalid) = nil, want error")
	}
	if got := engine.Parse("MyTool/1.0"); got != "my-tool" {
		t.Fatalf("Parse(MyTool/1.0) after invalid Reload = %q, want old snapshot my-tool", got)
	}

	setEngineRules(t, store, "[]")
	if err := engine.Reload(context.Background()); err != nil {
		t.Fatalf("Reload(empty): %v", err)
	}
	if got := engine.Parse("MyTool/1.0"); got != "" {
		t.Fatalf("Parse(MyTool/1.0) after empty Reload = %q, want empty", got)
	}
}

// TestEngineStartFailsOnInvalidStoredRules 覆盖：已存规则非法时启动直接报错。
func TestEngineStartFailsOnInvalidStoredRules(t *testing.T) {
	store := newEngineStore(t)
	if _, err := store.GetSettings(context.Background()); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	setEngineRules(t, store, "{")

	engine := agentua.NewEngine(store)
	err := engine.Start(context.Background())
	if err == nil {
		engine.Stop()
		t.Fatal("Start = nil, want error for invalid stored rules")
	}
}

// TestEngineReloadOnUninitializedFails 覆盖：未初始化（设置值为空串）时
// Reload 报错且快照保持为空。
func TestEngineReloadOnUninitializedFails(t *testing.T) {
	store := newEngineStore(t)
	if _, err := store.GetSettings(context.Background()); err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	engine := agentua.NewEngine(store)
	if err := engine.Reload(context.Background()); err == nil {
		t.Fatal("Reload = nil, want error on uninitialized rules")
	}
	if got := engine.Parse("codex"); got != "" {
		t.Fatalf("Parse(codex) = %q, want empty", got)
	}
}

// TestEngineNilAndBeforeStartParseEmpty 覆盖：nil 引擎与未启动引擎解析恒为空。
func TestEngineNilAndBeforeStartParseEmpty(t *testing.T) {
	var nilEngine *agentua.Engine
	if got := nilEngine.Parse("codex"); got != "" {
		t.Fatalf("nil Parse(codex) = %q, want empty", got)
	}
	if err := nilEngine.Start(context.Background()); err != nil {
		t.Fatalf("nil Start: %v", err)
	}
	if err := nilEngine.Reload(context.Background()); err != nil {
		t.Fatalf("nil Reload: %v", err)
	}
	nilEngine.Stop()

	store := newEngineStore(t)
	engine := agentua.NewEngine(store)
	if got := engine.Parse("codex"); got != "" {
		t.Fatalf("Parse before Start = %q, want empty", got)
	}
}

// TestEngineClassify 覆盖：分类结果带命中规则信息，第二个返回值为快照规则条数。
func TestEngineClassify(t *testing.T) {
	var nilEngine *agentua.Engine
	wantMiss := agentua.MatchResult{RuleIndex: -1}
	if got, n := nilEngine.Classify("codex"); got != wantMiss || n != 0 {
		t.Fatalf("nil Classify(codex) = %+v, %d, want %+v, 0", got, n, wantMiss)
	}

	store := newEngineStore(t)
	engine := agentua.NewEngine(store)
	if got, n := engine.Classify("codex"); got != wantMiss || n != 0 {
		t.Fatalf("Classify before Start = %+v, %d, want %+v, 0", got, n, wantMiss)
	}
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer engine.Stop()

	got, n := engine.Classify("codex_cli_rs/0.55.0")
	want := agentua.MatchResult{Name: "codex", RuleIndex: 0, Pattern: "(?i)^(codex)(?:[-_]|[/;(\\s]|$)"}
	if got != want || n != 9 {
		t.Fatalf("Classify(codex_cli_rs/0.55.0) = %+v, %d, want %+v, 9", got, n, want)
	}
	if got, n = engine.Classify(""); got != wantMiss || n != 9 {
		t.Fatalf("Classify(\"\") = %+v, %d, want %+v, 9", got, n, wantMiss)
	}
}
