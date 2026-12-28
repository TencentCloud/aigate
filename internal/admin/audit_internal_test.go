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

package admin

// 白盒单测：管理面审计中间件的兜底记录、语义埋点（setAudit/skipAudit/withoutAudit）
// 与审计字段脱敏（敏感键、嵌套 JSON、URL 凭据）。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"aigate/internal/auth"
	"aigate/internal/model"
)

// newAuditTestStore 建一个临时 SQLite 文件库并完成建表。
func newAuditTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// seedAuditAdmin 写入一个启用的管理员用户，返回其 ID 与明文 token。
func seedAuditAdmin(t *testing.T, store *model.Store) (uint, string) {
	t.Helper()
	plain, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}
	u := &model.User{Username: "root", Role: model.RoleAdmin, APITokenHash: hash, Enabled: true}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create admin user: %v", err)
	}
	return u.ID, plain
}

// doAuditHTTP 发送请求；token 为空时不带 Authorization 头。
func doAuditHTTP(t *testing.T, srv *httptest.Server, method, path, token string) int {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// auditRows 读出当前全部审计记录（按 created_at DESC, id DESC）。
func auditRows(t *testing.T, store *model.Store) []model.AdminAuditLog {
	t.Helper()
	rows, total, err := store.ListAdminAuditLogs(context.Background(), model.AdminAuditLogFilter{Page: 1, PageSize: 100})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if int(total) != len(rows) {
		t.Fatalf("audit total = %d, rows = %d", total, len(rows))
	}
	return rows
}

// findAuditRow 按 path 取唯一一条审计记录。
func findAuditRow(t *testing.T, rows []model.AdminAuditLog, path string) model.AdminAuditLog {
	t.Helper()
	for _, row := range rows {
		if row.Path == path {
			return row
		}
	}
	t.Fatalf("no audit row for path %q in %+v", path, rows)
	return model.AdminAuditLog{}
}

func TestSanitizeAuditChanges(t *testing.T) {
	changes := []auditChange{
		{Field: "secret", Before: nil, After: "s3cr3t"},
		{Field: "Authorization", Before: "Bearer old", After: "Bearer new"},
		{Field: "custom_http_headers", Before: map[string]any{"X-Key": "raw"}, After: nil},
		{Field: "max_tokens", Before: 100, After: 200},
		{Field: "token_quota_rules", Before: nil, After: []any{map[string]any{"window": "day", "limit": 10}}},
		{Field: "config", Before: nil, After: `{"headers":{"X-Api-Key":"raw"},"base_url":"https://u:p@example.com/v1?token=abc#frag","max_tokens":10}`},
		{Field: "url", Before: "https://user:pass@example.com/v1/chat?api_key=secret#frag", After: "https://example.com/v1"},
		{Field: "base_url", Before: "http://u:p@example.com:8080/v1?x=1#y", After: "http://[::1"},
		{Field: "metadata", Before: map[string]any{"Authorization": "Bearer raw", "url": "https://u:p@example.com/v1?q=1#z", "safe": "keep"}, After: nil},
	}
	got := sanitizeAuditChanges(changes)
	if len(got) != len(changes) {
		t.Fatalf("len(got) = %d, want %d", len(got), len(changes))
	}
	// 敏感键：非 nil 值置 "***"，nil 保持 nil。
	if got[0].Before != nil || got[0].After != "***" {
		t.Fatalf("secret before/after = %#v/%#v, want nil/***", got[0].Before, got[0].After)
	}
	if got[1].Before != "***" || got[1].After != "***" {
		t.Fatalf("Authorization before/after = %#v/%#v, want ***/***", got[1].Before, got[1].After)
	}
	if got[2].Before != "***" || got[2].After != nil {
		t.Fatalf("custom_http_headers before/after = %#v/%#v, want ***/nil", got[2].Before, got[2].After)
	}
	// 不做子串匹配：max_tokens / token_quota_rules 原样保留。
	if got[3].Before != 100 || got[3].After != 200 {
		t.Fatalf("max_tokens before/after = %#v/%#v, want 100/200", got[3].Before, got[3].After)
	}
	if !reflect.DeepEqual(got[4].After, changes[4].After) {
		t.Fatalf("token_quota_rules after = %#v, want unchanged %#v", got[4].After, changes[4].After)
	}
	// 嵌套 JSON 字符串先解析再清洗后重编码。
	rawConfig, ok := got[5].After.(string)
	if !ok {
		t.Fatalf("config after type = %T, want string", got[5].After)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(rawConfig), &decoded); err != nil {
		t.Fatalf("config after is not valid JSON: %v (%q)", err, rawConfig)
	}
	if decoded["headers"] != "***" {
		t.Fatalf("config.headers = %#v, want ***", decoded["headers"])
	}
	if decoded["base_url"] != "https://example.com/v1" {
		t.Fatalf("config.base_url = %#v, want stripped URL", decoded["base_url"])
	}
	if decoded["max_tokens"] != float64(10) {
		t.Fatalf("config.max_tokens = %#v, want 10", decoded["max_tokens"])
	}
	// URL 字段剥掉 userinfo、query、fragment。
	if got[6].Before != "https://example.com/v1/chat" || got[6].After != "https://example.com/v1" {
		t.Fatalf("url before/after = %#v/%#v", got[6].Before, got[6].After)
	}
	if got[7].Before != "http://example.com:8080/v1" || got[7].After != "***" {
		t.Fatalf("base_url before/after = %#v/%#v, want stripped/***", got[7].Before, got[7].After)
	}
	// 嵌套 map 的 key 同样按敏感/URL 规则处理。
	nested, ok := got[8].Before.(map[string]any)
	if !ok {
		t.Fatalf("metadata before type = %T, want map[string]any", got[8].Before)
	}
	if nested["Authorization"] != "***" || nested["url"] != "https://example.com/v1" || nested["safe"] != "keep" {
		t.Fatalf("metadata = %#v", nested)
	}
	// 原切片不被改写。
	if changes[0].After != "s3cr3t" {
		t.Fatalf("input changes mutated: %#v", changes[0].After)
	}
}

func TestWithAuditMiddleware(t *testing.T) {
	store := newAuditTestStore(t)
	adminID, token := seedAuditAdmin(t, store)

	mux := http.NewServeMux()
	// 只读 POST：注册处用 withoutAudit 标记跳过。
	mux.HandleFunc("POST /admin/provider-models/discover", withoutAudit(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	// 未埋点的普通写 handler：靠请求级兜底记录。
	mux.HandleFunc("POST /admin/keys", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// 显式 setAudit：两次调用以验证后者覆盖前者。
	mux.HandleFunc("POST /admin/users", func(w http.ResponseWriter, r *http.Request) {
		setAudit(r, auditActionUpdate, auditResourceSettings, 1, "ignored")
		setAudit(r, auditActionCreate, auditResourceUser, 7, "alice",
			auditChange{Field: "role", Before: nil, After: "admin"})
		w.WriteHeader(http.StatusOK)
	})
	// handler 内 skipAudit。
	mux.HandleFunc("POST /admin/import", func(w http.ResponseWriter, r *http.Request) {
		skipAudit(r)
		w.WriteHeader(http.StatusOK)
	})
	// 读请求。
	mux.HandleFunc("GET /admin/settings", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// 已描述但返回非 2xx：仍要落库。
	mux.HandleFunc("POST /admin/guardrails/template", func(w http.ResponseWriter, r *http.Request) {
		setAudit(r, auditActionInstantiate, auditResourceGuardrailTemplate, 0, "template-x")
		w.WriteHeader(http.StatusBadRequest)
	})

	srv := httptest.NewServer(auth.RequireAdmin(store, withAudit(store, mux)))
	t.Cleanup(srv.Close)

	// 1) 只读 POST：不记录。
	if got := doAuditHTTP(t, srv, http.MethodPost, "/admin/provider-models/discover", token); got != http.StatusNoContent {
		t.Fatalf("discover status = %d, want 204", got)
	}
	if rows := auditRows(t, store); len(rows) != 0 {
		t.Fatalf("read-only POST wrote %d audit rows, want 0", len(rows))
	}

	// 2) 未埋点 POST：兜底记录，query 不进 path。
	if got := doAuditHTTP(t, srv, http.MethodPost, "/admin/keys?foo=bar", token); got != http.StatusOK {
		t.Fatalf("keys status = %d, want 200", got)
	}
	rows := auditRows(t, store)
	if len(rows) != 1 {
		t.Fatalf("fallback POST wrote %d audit rows, want 1", len(rows))
	}
	fallback := rows[0]
	if fallback.Path != "/admin/keys" || fallback.Method != http.MethodPost {
		t.Fatalf("fallback method/path = %q %q", fallback.Method, fallback.Path)
	}
	if fallback.Action != "" || fallback.ResourceType != "" || fallback.ResourceName != "" || fallback.ResourceID != 0 {
		t.Fatalf("fallback resource fields = %+v, want empty", fallback)
	}
	if fallback.ChangesJSON != "[]" {
		t.Fatalf("fallback changes_json = %q, want []", fallback.ChangesJSON)
	}
	if fallback.StatusCode != http.StatusOK {
		t.Fatalf("fallback status_code = %d, want 200", fallback.StatusCode)
	}
	if fallback.ActorID != adminID || fallback.ActorUsername != "root" {
		t.Fatalf("fallback actor = %d/%q, want %d/root", fallback.ActorID, fallback.ActorUsername, adminID)
	}
	if fallback.ClientIP != "127.0.0.1" {
		t.Fatalf("fallback client_ip = %q, want 127.0.0.1", fallback.ClientIP)
	}

	// 3) setAudit：记录描述信息，后者覆盖前者。
	if got := doAuditHTTP(t, srv, http.MethodPost, "/admin/users", token); got != http.StatusOK {
		t.Fatalf("users status = %d, want 200", got)
	}
	rows = auditRows(t, store)
	if len(rows) != 2 {
		t.Fatalf("described POST wrote %d audit rows total, want 2", len(rows))
	}
	described := findAuditRow(t, rows, "/admin/users")
	if described.Action != auditActionCreate || described.ResourceType != auditResourceUser ||
		described.ResourceID != 7 || described.ResourceName != "alice" || described.StatusCode != http.StatusOK {
		t.Fatalf("described row = %+v", described)
	}
	var changes []auditChange
	if err := json.Unmarshal([]byte(described.ChangesJSON), &changes); err != nil {
		t.Fatalf("unmarshal described changes: %v (%q)", err, described.ChangesJSON)
	}
	if len(changes) != 1 || changes[0].Field != "role" || changes[0].Before != nil || changes[0].After != "admin" {
		t.Fatalf("described changes = %+v", changes)
	}

	// 4) handler 内 skipAudit：不记录。
	if got := doAuditHTTP(t, srv, http.MethodPost, "/admin/import", token); got != http.StatusOK {
		t.Fatalf("import status = %d, want 200", got)
	}
	if rows := auditRows(t, store); len(rows) != 2 {
		t.Fatalf("skipAudit POST wrote %d audit rows total, want 2", len(rows))
	}

	// 5) GET：不记录。
	if got := doAuditHTTP(t, srv, http.MethodGet, "/admin/settings", token); got != http.StatusOK {
		t.Fatalf("settings status = %d, want 200", got)
	}
	if rows := auditRows(t, store); len(rows) != 2 {
		t.Fatalf("GET wrote %d audit rows total, want 2", len(rows))
	}

	// 6) 已描述但非 2xx：仍记录，状态码取实际值。
	if got := doAuditHTTP(t, srv, http.MethodPost, "/admin/guardrails/template", token); got != http.StatusBadRequest {
		t.Fatalf("template status = %d, want 400", got)
	}
	rows = auditRows(t, store)
	if len(rows) != 3 {
		t.Fatalf("described 400 POST wrote %d audit rows total, want 3", len(rows))
	}
	partial := findAuditRow(t, rows, "/admin/guardrails/template")
	if partial.Action != auditActionInstantiate || partial.ResourceType != auditResourceGuardrailTemplate ||
		partial.StatusCode != http.StatusBadRequest || partial.ChangesJSON != "[]" {
		t.Fatalf("partial-success row = %+v", partial)
	}

	// 7) 未装配鉴权（无 actor）时不注入 meta、不落库、不 panic。
	bare := httptest.NewServer(withAudit(store, mux))
	t.Cleanup(bare.Close)
	if got := doAuditHTTP(t, bare, http.MethodPost, "/admin/keys", ""); got != http.StatusOK {
		t.Fatalf("bare keys status = %d, want 200", got)
	}
	if rows := auditRows(t, store); len(rows) != 3 {
		t.Fatalf("actorless request wrote %d audit rows total, want 3", len(rows))
	}
}

// flushRecorder 记录底层是否收到 Flush 调用。
type flushRecorder struct {
	header  http.Header
	flushed bool
}

func (f *flushRecorder) Header() http.Header {
	if f.header == nil {
		f.header = make(http.Header)
	}
	return f.header
}

func (f *flushRecorder) Write(p []byte) (int, error) { return len(p), nil }
func (f *flushRecorder) WriteHeader(int)             {}
func (f *flushRecorder) Flush()                      { f.flushed = true }

// TestWithAuditMiddlewarePreservesFlusher 断言审计中间件包装后的 ResponseWriter
// 仍可断言 http.Flusher，且 Flush 会透到底层。
func TestWithAuditMiddlewarePreservesFlusher(t *testing.T) {
	store := newAuditTestStore(t)
	_, token := seedAuditAdmin(t, store)

	sawFlusher := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Errorf("wrapped ResponseWriter does not implement http.Flusher")
			return
		}
		sawFlusher = true
		flusher.Flush()
	})

	rec := &flushRecorder{}
	req := httptest.NewRequest(http.MethodGet, "/admin/usage/export?format=json", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	auth.RequireAdmin(store, withAudit(store, next)).ServeHTTP(rec, req)

	if !sawFlusher {
		t.Fatal("handler did not run with http.Flusher")
	}
	if !rec.flushed {
		t.Fatal("Flush did not reach underlying ResponseWriter")
	}
}
