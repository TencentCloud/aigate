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

// Package mcp_test 以黑盒方式测试 MCP 注册表（internal/mcp）的公开 API。
//
// 夹具说明：每个测试用独立的临时 SQLite 文件（t.TempDir），由 t.Cleanup 关闭连接。
package mcp_test

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"aigate/internal/mcp"
	"aigate/internal/model"
)

// newTestStore 创建一个隔离的 SQLite Store（已建表，测试结束自动关闭）。
func newTestStore(t *testing.T) (*model.Store, string) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "test.db")
	store, err := model.Open(model.DBTypeSQLite, dsn)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, dsn
}

// mustEnsureTestOwner 保证固定 ID 的测试密钥属主用户存在且启用。
func mustEnsureTestOwner(t *testing.T, store *model.Store, id uint) {
	t.Helper()
	if _, err := store.GetUserByID(context.Background(), id); err == nil {
		return
	} else if !model.IsNotFound(err) {
		t.Fatalf("GetUserByID(%d): %v", id, err)
	}
	u := &model.User{ID: id, Username: "owner-" + strconv.Itoa(int(id))}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser(%d): %v", id, err)
	}
}

// openReadDB 打开指向同一 SQLite 文件的第二条连接，用于构造历史数据。
func openReadDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open read db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("read db handle: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// newMCPServer 构造一台字段齐全的 MCP 服务器（未入库）。
func newMCPServer(name string) *model.MCPServer {
	return &model.MCPServer{
		Name:           name,
		Transport:      "http",
		URL:            "https://mcp.example.test/mcp",
		AuthMode:       "none",
		CustomHeaders:  "{}",
		ToolAllowlist:  "[]",
		ToolDenylist:   "[]",
		TimeoutSeconds: 60,
		Enabled:        true,
	}
}

// mustCreateMCPServer 入库一台 MCP 服务器并返回实体（含回填的 ID 与 Prefix）。
func mustCreateMCPServer(t *testing.T, store *model.Store, srv *model.MCPServer) *model.MCPServer {
	t.Helper()
	if err := store.CreateMCPServer(context.Background(), srv); err != nil {
		t.Fatalf("CreateMCPServer(%q): %v", srv.Name, err)
	}
	return srv
}

// TestRegistryLoadsAndIndexes 覆盖加载、三种索引、JSON 字段解码、版本递增与前缀排序。
func TestRegistryLoadsAndIndexes(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()

	github := newMCPServer("github")
	github.URL = "https://github.example.test/mcp"
	github.CustomHeaders = `{"X-Tenant":"acme"}`
	github.ToolAllowlist = `["read_issue"]`
	github.ToolDenylist = `["delete_issue"]`
	github.TimeoutSeconds = 42
	mustCreateMCPServer(t, store, github)

	jira := newMCPServer("jira")
	jira.Alias = "hub"
	mustCreateMCPServer(t, store, jira)

	alpha := newMCPServer("alpha")
	alpha.Alias = "abc"
	mustCreateMCPServer(t, store, alpha)
	zeta := newMCPServer("zeta")
	zeta.Alias = "xyz"
	mustCreateMCPServer(t, store, zeta)

	// 停用服务器不得进入注册表快照。
	disabled := mustCreateMCPServer(t, store, newMCPServer("disabled"))
	if _, err := store.UpdateMCPServer(ctx, disabled.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("UpdateMCPServer(enabled=false): %v", err)
	}

	r := mcp.NewRegistry()
	if got := r.Version(); got != 0 {
		t.Fatalf("Version() before Reload = %d, want 0", got)
	}
	if err := r.Reload(ctx, store); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := r.Version(); got != 1 {
		t.Fatalf("Version() after first Reload = %d, want 1", got)
	}
	if err := r.Reload(ctx, store); err != nil {
		t.Fatalf("Reload again: %v", err)
	}
	if got := r.Version(); got != 2 {
		t.Fatalf("Version() after second Reload = %d, want 2", got)
	}

	got := r.ByID(github.ID)
	if got == nil {
		t.Fatalf("ByID(%d) = nil", github.ID)
	}
	if got.ID != github.ID || got.Name != "github" || got.Alias != "" || got.Prefix != "github" ||
		got.Transport != "http" || got.URL != "https://github.example.test/mcp" || got.AuthMode != "none" ||
		got.CredentialID != 0 || got.TimeoutSeconds != 42 {
		t.Fatalf("ByID(%d) = %+v", github.ID, got)
	}
	if want := (map[string]string{"X-Tenant": "acme"}); !reflect.DeepEqual(got.CustomHeaders, want) {
		t.Errorf("CustomHeaders = %v, want %v", got.CustomHeaders, want)
	}
	if !slices.Equal(got.ToolAllowlist, []string{"read_issue"}) {
		t.Errorf("ToolAllowlist = %v, want [read_issue]", got.ToolAllowlist)
	}
	if !slices.Equal(got.ToolDenylist, []string{"delete_issue"}) {
		t.Errorf("ToolDenylist = %v, want [delete_issue]", got.ToolDenylist)
	}

	if r.ByName("github") != got {
		t.Errorf("ByName(github) = %+v, want ByID result", r.ByName("github"))
	}
	if r.ByPrefix("github") != got {
		t.Errorf("ByPrefix(github) = %+v, want ByID result", r.ByPrefix("github"))
	}
	jiraView := r.ByName("hub")
	if jiraView == nil || jiraView.ID != jira.ID || jiraView.Name != "jira" ||
		jiraView.Alias != "hub" || jiraView.Prefix != "hub" {
		t.Fatalf("ByName(hub) = %+v, want jira/hub view", jiraView)
	}
	if r.ByName("jira") != jiraView || r.ByPrefix("hub") != jiraView {
		t.Error("ByName(jira) and ByPrefix(hub) must hit the aliased server")
	}
	if r.ByPrefix("unknown") != nil || r.ByName("unknown") != nil || r.ByID(0) != nil {
		t.Error("unknown keys must return nil")
	}
	if r.ByID(disabled.ID) != nil || r.ByName("disabled") != nil || r.ByPrefix("disabled") != nil {
		t.Error("disabled server must not be loaded")
	}

	// 长度降序、同长度按字典序，供 §8.4 最长前缀匹配。
	wantPrefixes := []string{"github", "abc", "hub", "xyz"}
	if gotPrefixes := r.Prefixes(); !slices.Equal(gotPrefixes, wantPrefixes) {
		t.Fatalf("Prefixes() = %v, want %v", gotPrefixes, wantPrefixes)
	}
}

// TestRegistryPrefixCollision 覆盖历史数据前缀重复：后加载者跳过并记 ERROR 日志，不静默覆盖。
func TestRegistryPrefixCollision(t *testing.T) {
	store, dsn := newTestStore(t)
	db := openReadDB(t, dsn)
	// 模拟旧库：Prefix 唯一索引缺失，且 Prefix 与 Name/Alias 不一致。
	if err := db.Exec("DROP INDEX uk_mcp_servers_prefix").Error; err != nil {
		t.Fatalf("drop prefix unique index: %v", err)
	}
	first := &model.MCPServer{
		Name: "legacy_one", Prefix: "dup", Transport: "http",
		URL: "https://one.example.test/mcp", AuthMode: "none",
		CustomHeaders: "{}", ToolAllowlist: "[]", ToolDenylist: "[]",
		TimeoutSeconds: 60, Enabled: true,
	}
	if err := db.Create(first).Error; err != nil {
		t.Fatalf("insert first historical row: %v", err)
	}
	second := *first
	second.ID = 0
	second.Name = "legacy_two"
	// 复制品必须清掉 Create 回填的软删时间戳：原样绑进 INSERT 会把它写成
	// "1970-01-01 00:00:00+00:00"，与软删查询条件不相等，行会立刻不可见。
	second.DeletedAt = gorm.DeletedAt{}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("insert second historical row: %v", err)
	}

	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	r := mcp.NewRegistry()
	if err := r.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := r.ByPrefix("dup"); got == nil || got.ID != first.ID || got.Name != "legacy_one" {
		t.Fatalf("ByPrefix(dup) = %+v, want first loaded server", got)
	}
	if r.ByID(second.ID) != nil || r.ByName("legacy_two") != nil {
		t.Error("later server with duplicate prefix must be skipped entirely")
	}
	if got := r.Prefixes(); !slices.Equal(got, []string{"dup"}) {
		t.Errorf("Prefixes() = %v, want [dup]", got)
	}
	text := logs.String()
	if !strings.Contains(text, "level=ERROR") || !strings.Contains(text, "dup") ||
		!strings.Contains(text, "legacy_two") {
		t.Fatalf("collision must be logged at ERROR with prefix and skipped server, logs = %q", text)
	}
}

// TestGatewayReloadRegistry 覆盖 Gateway 骨架的同步重载装配与错误回传。
func TestGatewayReloadRegistry(t *testing.T) {
	store, _ := newTestStore(t)
	mustCreateMCPServer(t, store, newMCPServer("github"))
	gw := mcp.NewGateway(store)
	if err := gw.ReloadRegistry(context.Background()); err != nil {
		t.Fatalf("ReloadRegistry: %v", err)
	}
	// 关库后重载必须回传错误，证明同步读库而不是空实现。
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := gw.ReloadRegistry(context.Background()); err == nil {
		t.Fatal("ReloadRegistry on closed store = nil, want error")
	}
}

// TestRegistrySkipsInvalidRows 覆盖历史坏数据：JSON 解码失败与空前缀不得进入快照。
func TestRegistrySkipsInvalidRows(t *testing.T) {
	store, dsn := newTestStore(t)
	db := openReadDB(t, dsn)
	rows := []*model.MCPServer{
		{Name: "bad_headers", Prefix: "bad_headers", CustomHeaders: "{not json}", ToolAllowlist: "[]", ToolDenylist: "[]"},
		{Name: "bad_denylist", Prefix: "bad_denylist", CustomHeaders: "{}", ToolAllowlist: "[]", ToolDenylist: `["ok", 3]`},
		{Name: "no_prefix", Prefix: "", CustomHeaders: "{}", ToolAllowlist: "[]", ToolDenylist: "[]"},
		{Name: "good", Prefix: "good", CustomHeaders: "{}", ToolAllowlist: "[]", ToolDenylist: "[]"},
	}
	for i := range rows {
		rows[i].Transport = "http"
		rows[i].URL = "https://mcp.example.test/mcp"
		rows[i].AuthMode = "none"
		rows[i].TimeoutSeconds = 60
		rows[i].Enabled = true
		if err := db.Create(rows[i]).Error; err != nil {
			t.Fatalf("insert %q: %v", rows[i].Name, err)
		}
	}

	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	r := mcp.NewRegistry()
	if err := r.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if r.ByName("good") == nil || r.ByPrefix("good") == nil {
		t.Error("valid row must be loaded")
	}
	for _, name := range []string{"bad_headers", "bad_denylist", "no_prefix"} {
		if r.ByName(name) != nil {
			t.Errorf("ByName(%q) must be nil", name)
		}
		if !strings.Contains(logs.String(), name) {
			t.Errorf("skipping %q must be logged, logs = %q", name, logs.String())
		}
	}
	if !slices.Equal(r.Prefixes(), []string{"good"}) {
		t.Errorf("Prefixes() = %v, want [good]", r.Prefixes())
	}
}

// TestRegistryNameCollision 覆盖 Name 与 Alias 撞名：后加载者跳过，不静默覆盖。
func TestRegistryNameCollision(t *testing.T) {
	store, dsn := newTestStore(t)
	db := openReadDB(t, dsn)
	first := &model.MCPServer{
		Name: "one", Alias: "two", Prefix: "p_one", Transport: "http",
		URL: "https://one.example.test/mcp", AuthMode: "none",
		CustomHeaders: "{}", ToolAllowlist: "[]", ToolDenylist: "[]",
		TimeoutSeconds: 60, Enabled: true,
	}
	if err := db.Create(first).Error; err != nil {
		t.Fatalf("insert first row: %v", err)
	}
	second := *first
	second.ID = 0
	second.Name = "two"
	second.Alias = ""
	second.Prefix = "p_two"
	// 同上：复制品不得继承 Create 回填的软删时间戳。
	second.DeletedAt = gorm.DeletedAt{}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("insert second row: %v", err)
	}

	r := mcp.NewRegistry()
	if err := r.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := r.ByName("two"); got == nil || got.ID != first.ID {
		t.Fatalf("ByName(two) = %+v, want first loaded server", got)
	}
	if r.ByID(second.ID) != nil || r.ByPrefix("p_two") != nil {
		t.Error("later server with conflicting name must be skipped entirely")
	}
	if !slices.Equal(r.Prefixes(), []string{"p_one"}) {
		t.Errorf("Prefixes() = %v, want [p_one]", r.Prefixes())
	}
}
