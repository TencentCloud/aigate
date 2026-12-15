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

// 前缀加/解与三级过滤的白盒测试。
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/model"
)

// TestSplitToolNameLongestPrefix 断言已知前缀最长匹配（含历史数据里前缀自带分隔符的情形）。
func TestSplitToolNameLongestPrefix(t *testing.T) {
	historical := []string{"git", "git-hub"}
	prefix, bare, ok := splitToolName("git-hub-list", historical)
	if !ok || prefix != "git-hub" || bare != "list" {
		t.Errorf("splitToolName(git-hub-list) = (%q, %q, %v), want (git-hub, list, true)", prefix, bare, ok)
	}
	prefix, bare, ok = splitToolName("git-status", historical)
	if !ok || prefix != "git" || bare != "status" {
		t.Errorf("splitToolName(git-status) = (%q, %q, %v), want (git, status, true)", prefix, bare, ok)
	}
	if _, _, ok := splitToolName("hub-list", historical); ok {
		t.Error("splitToolName accepted a name without a known prefix")
	}
	if _, _, ok := splitToolName("git", historical); ok {
		t.Error("splitToolName accepted a name without the separator")
	}

	// 正则拒绝 '-' 之后，现存前缀不含分隔符；仍按长度而非首个 '-' 反解。
	current := []string{"github", "git"}
	prefix, bare, ok = splitToolName("github-list", current)
	if !ok || prefix != "github" || bare != "list" {
		t.Errorf("splitToolName(github-list) = (%q, %q, %v), want (github, list, true)", prefix, bare, ok)
	}
	if got := namespacedName(prefix, bare); got != "github-list" {
		t.Errorf("namespacedName = %q, want github-list", got)
	}
	if ToolPrefixSeparator != "-" {
		t.Errorf("ToolPrefixSeparator = %q, want -", ToolPrefixSeparator)
	}
}

// TestNamespaceAndFilter 断言服务器级白名单 → 黑名单 → 密钥级 AllowedTools 的优先级。
func TestNamespaceAndFilter(t *testing.T) {
	store := newUpstreamTestStore(t)
	g := NewGateway(store)
	srv := &Server{
		ID: 7, Name: "git", Prefix: "git",
		ToolAllowlist: []string{"alpha", "beta", "gamma", "delta"},
		ToolDenylist:  []string{"beta"},
	}
	scope := newCatalogScope(srv)
	entries := map[uint]catalogEntry{7: {tools: []*mcp.Tool{
		{Name: "alpha"}, {Name: "beta"}, {Name: "gamma"}, {Name: "delta"}, {Name: "epsilon"},
	}}}

	mustReplaceToolGrants(t, store, scope.KeyID, `["alpha","beta","gamma"]`)
	res, err := g.aggregateCatalog(context.Background(), scope, entries)
	if err != nil {
		t.Fatalf("aggregateCatalog: %v", err)
	}
	if got, want := catalogToolNames(res.Tools), []string{"git-alpha", "git-gamma"}; !slices.Equal(got, want) {
		t.Errorf("namespaced tools = %v, want %v", got, want)
	}
	if res.NextCursor != "" {
		t.Errorf("NextCursor = %q, want empty (下游不分页)", res.NextCursor)
	}
	for _, tool := range res.Tools {
		if tool.Meta[metaServerName] != "git" {
			t.Errorf("tool %q _meta = %v, want aigate/server_name=git", tool.Name, tool.Meta)
		}
	}
	// 过滤与加前缀每次现算，绝不改动缓存里的上游原始目录。
	if got := catalogToolNames(entries[7].tools); !slices.Equal(got, []string{"alpha", "beta", "gamma", "delta", "epsilon"}) {
		t.Errorf("cached catalog mutated: %v", got)
	}

	// 空 AllowedTools 不收窄，服务器级白/黑名单仍生效。
	mustReplaceToolGrants(t, store, scope.KeyID, "")
	res, err = g.aggregateCatalog(context.Background(), scope, entries)
	if err != nil {
		t.Fatalf("aggregateCatalog (empty grant): %v", err)
	}
	if got, want := catalogToolNames(res.Tools), []string{"git-alpha", "git-gamma", "git-delta"}; !slices.Equal(got, want) {
		t.Errorf("namespaced tools with empty grant = %v, want %v", got, want)
	}

	// 空串不是工具名：AllowedTools [""] 不得把整台服务器的工具全隐藏。
	mustReplaceToolGrants(t, store, scope.KeyID, `[""]`)
	res, err = g.aggregateCatalog(context.Background(), scope, entries)
	if err != nil {
		t.Fatalf("aggregateCatalog (empty-string grant): %v", err)
	}
	if got, want := catalogToolNames(res.Tools), []string{"git-alpha", "git-gamma", "git-delta"}; !slices.Equal(got, want) {
		t.Errorf("namespaced tools with [\"\"] grant = %v, want %v", got, want)
	}
}

// TestStringSetSkipsEmptyValues 断言三层过滤的集合构造丢弃空串（final review Minor 5）。
func TestStringSetSkipsEmptyValues(t *testing.T) {
	set := stringSet([]string{"", "alpha", "", " "})
	if len(set) != 2 || !set["alpha"] || !set[" "] || set[""] {
		t.Errorf("stringSet = %v, want {alpha, \" \"} 且无空串", set)
	}
	if got := stringSet([]string{""}); len(got) != 0 {
		t.Errorf("stringSet([]string{\"\"}) = %v, want 空集合", got)
	}
	srv := &Server{ID: 7, Name: "git", Prefix: "git"}
	tools := []*mcp.Tool{{Name: "alpha"}}
	if got := filterTools(tools, srv, []string{""}); len(got) != 1 || got[0].Name != "alpha" {
		t.Errorf("filterTools with [\"\"] = %v, want [alpha]", catalogToolNames(got))
	}
}

// TestAggregateCatalogOutcomes 断言单台失败的原因会汇入结果级 _meta，其余服务器照常列举。
func TestAggregateCatalogOutcomes(t *testing.T) {
	store := newUpstreamTestStore(t)
	g := NewGateway(store)
	ok := &Server{ID: 7, Name: "git", Prefix: "git"}
	failed := &Server{ID: 8, Name: "slow", Prefix: "slow"}
	scope := newCatalogScope(ok, failed)
	entries := map[uint]catalogEntry{
		7: {tools: []*mcp.Tool{{Name: "alpha"}}, outcomes: map[string]string{}},
		8: {outcomes: map[string]string{"slow": "timeout"}},
	}

	res, err := g.aggregateCatalog(context.Background(), scope, entries)
	if err != nil {
		t.Fatalf("aggregateCatalog: %v", err)
	}
	if got, want := catalogToolNames(res.Tools), []string{"git-alpha"}; !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	got, okOutcome := res.Meta[metaServerOutcomes].(map[string]string)
	if !okOutcome || got["slow"] != "timeout" {
		t.Errorf("result _meta = %v, want aigate/server_outcomes[slow]=timeout", res.Meta)
	}
}

func mustReplaceToolGrants(t *testing.T, store *model.Store, keyID uint, allowedTools string) {
	t.Helper()
	grants := []model.APIKeyMCPServer{{MCPServerID: 7, AllowedTools: allowedTools}}
	if err := store.ReplaceKeyMCPServers(context.Background(), keyID, grants); err != nil {
		t.Fatalf("replace key mcp server grants: %v", err)
	}
}

// TestTruncateCatalog 断言超过 maxCatalogTools 截断并在结果级 _meta 标记。
func TestTruncateCatalog(t *testing.T) {
	store := newUpstreamTestStore(t)
	g := NewGateway(store)
	srv := &Server{ID: 7, Name: "git", Prefix: "git"}
	scope := newCatalogScope(srv)
	tools := make([]*mcp.Tool, 0, maxCatalogTools+5)
	for i := 0; i < maxCatalogTools+5; i++ {
		tools = append(tools, &mcp.Tool{Name: fmt.Sprintf("tool-%04d", i)})
	}
	entries := map[uint]catalogEntry{7: {tools: tools}}

	res, err := g.aggregateCatalog(context.Background(), scope, entries)
	if err != nil {
		t.Fatalf("aggregateCatalog: %v", err)
	}
	if len(res.Tools) != maxCatalogTools {
		t.Errorf("result tools = %d, want %d", len(res.Tools), maxCatalogTools)
	}
	if res.Tools[0].Name != "git-tool-0000" || res.Tools[len(res.Tools)-1].Name != fmt.Sprintf("git-tool-%04d", maxCatalogTools-1) {
		t.Error("truncation did not keep the first maxCatalogTools namespaced tools")
	}
	if res.NextCursor != "" {
		t.Errorf("NextCursor = %q, want empty", res.NextCursor)
	}
	if res.Meta[metaTruncated] != true {
		t.Errorf("result _meta = %v, want aigate/truncated", res.Meta)
	}
	var wire struct {
		Meta map[string]any `json:"_meta"`
	}
	if err := json.Unmarshal(mustMarshal(t, res), &wire); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if wire.Meta["aigate/truncated"] != true {
		t.Errorf("wire _meta = %v, want aigate/truncated=true", wire.Meta)
	}
}

// TestAggregateWarningIsStructured 断言本任务另一处 slog 输出也只用结构化字段，不带原始 err/工具名。
func TestAggregateWarningIsStructured(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	tools := make([]*mcp.Tool, 0, maxCatalogTools+1)
	for i := 0; i < maxCatalogTools+1; i++ {
		tools = append(tools, &mcp.Tool{Name: fmt.Sprintf("tool-%04d", i)})
	}
	res := buildListToolsResult(tools, nil)
	if len(res.Tools) != maxCatalogTools {
		t.Fatalf("result tools = %d, want %d", len(res.Tools), maxCatalogTools)
	}
	logged := buf.String()
	if !strings.Contains(logged, "limit=2000") || !strings.Contains(logged, "total=2001") {
		t.Errorf("truncation warning = %q, want structured limit/total fields", logged)
	}
	if strings.Contains(logged, "error=") || strings.Contains(logged, "tool-") {
		t.Errorf("truncation warning logged raw details: %s", logged)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}
