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

// 白盒单测：部门作用域解析（adminScope）、scopedHandler 的角色与上下文注入，
// 以及 registerScoped 的鉴权装配。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// newScopeTestStore 建一个临时 SQLite 文件库并完成建表。
func newScopeTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "scope.db"))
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

// seedScopeUser 写入一个用户并返回 ID 与明文 token。
func seedScopeUser(t *testing.T, store *model.Store, name, role string, enabled bool) (uint, string) {
	t.Helper()
	plain, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate user token: %v", err)
	}
	u := &model.User{Username: name, Role: role, APITokenHash: hash, Enabled: true}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if !enabled {
		if _, err := store.UpdateUser(context.Background(), u.ID, map[string]any{"enabled": false}); err != nil {
			t.Fatalf("disable user: %v", err)
		}
	}
	return u.ID, plain
}

// mustScopeGroup 入库一个分组并返回实体。
func mustScopeGroup(t *testing.T, store *model.Store, name string, parentID uint) *model.Group {
	t.Helper()
	g := &model.Group{Name: name, ParentGroupID: parentID}
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group %q: %v", name, err)
	}
	return g
}

// TestAdminScopeResolveRoles 覆盖角色维度：admin 全量、无绑定 group_admin 空作用域、
// 普通用户与缺失 actor 没有作用域。
func TestAdminScopeResolveRoles(t *testing.T) {
	store := newScopeTestStore(t)
	ctx := context.Background()
	parent := mustScopeGroup(t, store, "parent", 0)
	child := mustScopeGroup(t, store, "child", parent.ID)
	sibling := mustScopeGroup(t, store, "sibling", 0)

	adminID, _ := seedScopeUser(t, store, "root", model.RoleAdmin, true)
	scope, err := resolveAdminScope(ctx, store, &model.User{ID: adminID, Role: model.RoleAdmin})
	if err != nil {
		t.Fatalf("resolveAdminScope(admin): %v", err)
	}
	if !scope.all {
		t.Fatal("admin scope: want all=true")
	}
	for _, id := range []uint{parent.ID, child.ID, sibling.ID, 0, 999999} {
		if !scope.allowsGroup(id) {
			t.Errorf("admin scope allowsGroup(%d) = false, want true", id)
		}
	}

	groupAdminID, _ := seedScopeUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	scope, err = resolveAdminScope(ctx, store, &model.User{ID: groupAdminID, Role: model.RoleGroupAdmin})
	if err != nil {
		t.Fatalf("resolveAdminScope(group_admin): %v", err)
	}
	if scope.all {
		t.Fatal("unbound group_admin scope: want all=false")
	}
	for _, id := range []uint{parent.ID, child.ID, sibling.ID} {
		if scope.allowsGroup(id) {
			t.Errorf("unbound group_admin allowsGroup(%d) = true, want false", id)
		}
	}

	userID, _ := seedScopeUser(t, store, "alice", model.RoleUser, true)
	if _, err := resolveAdminScope(ctx, store, &model.User{ID: userID, Role: model.RoleUser}); err == nil {
		t.Fatal("resolveAdminScope(user): want error, got nil")
	}
	if _, err := resolveAdminScope(ctx, store, nil); err == nil {
		t.Fatal("resolveAdminScope(nil actor): want error, got nil")
	}
}

// TestAdminScopeGroupAdminSubtree 覆盖绑定分组后的子树展开：父→子→孙放行、兄弟拒绝，
// 已删除分组与未知分组绑定被忽略。
func TestAdminScopeGroupAdminSubtree(t *testing.T) {
	store := newScopeTestStore(t)
	ctx := context.Background()
	parent := mustScopeGroup(t, store, "parent", 0)
	child := mustScopeGroup(t, store, "child", parent.ID)
	grandchild := mustScopeGroup(t, store, "grandchild", child.ID)
	sibling := mustScopeGroup(t, store, "sibling", 0)

	parentAdminID, _ := seedScopeUser(t, store, "parent-admin", model.RoleGroupAdmin, true)
	if err := store.ReplaceGroupAdmins(ctx, parent.ID, []uint{parentAdminID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(parent): %v", err)
	}
	deleted := mustScopeGroup(t, store, "deleted", 0)
	if err := store.ReplaceGroupAdmins(ctx, deleted.ID, []uint{parentAdminID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(deleted): %v", err)
	}
	if err := store.DeleteGroup(ctx, deleted.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	// 删除分组会清理绑定；再写回以模拟历史脏数据，解析时应忽略。
	if err := store.ReplaceGroupAdmins(ctx, deleted.ID, []uint{parentAdminID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(stale deleted): %v", err)
	}
	if err := store.ReplaceGroupAdmins(ctx, 999999, []uint{parentAdminID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(unknown): %v", err)
	}

	scope, err := resolveAdminScope(ctx, store, &model.User{ID: parentAdminID, Role: model.RoleGroupAdmin})
	if err != nil {
		t.Fatalf("resolveAdminScope(parent admin): %v", err)
	}
	if scope.all {
		t.Fatal("group_admin scope: want all=false")
	}
	for _, id := range []uint{parent.ID, child.ID, grandchild.ID} {
		if !scope.allowsGroup(id) {
			t.Errorf("group_admin allowsGroup(%d) = false, want true", id)
		}
	}
	for _, id := range []uint{sibling.ID, deleted.ID, 999999, 0} {
		if scope.allowsGroup(id) {
			t.Errorf("group_admin allowsGroup(%d) = true, want false", id)
		}
	}

	childAdminID, _ := seedScopeUser(t, store, "child-admin", model.RoleGroupAdmin, true)
	if err := store.ReplaceGroupAdmins(ctx, child.ID, []uint{childAdminID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins(child): %v", err)
	}
	scope, err = resolveAdminScope(ctx, store, &model.User{ID: childAdminID, Role: model.RoleGroupAdmin})
	if err != nil {
		t.Fatalf("resolveAdminScope(child admin): %v", err)
	}
	if !scope.allowsGroup(child.ID) || !scope.allowsGroup(grandchild.ID) {
		t.Error("child admin scope: want child and grandchild allowed")
	}
	if scope.allowsGroup(parent.ID) || scope.allowsGroup(sibling.ID) {
		t.Error("child admin scope: want parent and sibling rejected")
	}
}

// scopeStubHandler 把请求作用域回显为 JSON，供 registerScoped 测试断言。
func scopeStubHandler(parentID, childID, siblingID uint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := scopeFromRequest(r)
		if !ok {
			httpx.WriteError(w, http.StatusInternalServerError, "scope missing from context")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{
			"all":     scope.all,
			"parent":  scope.allowsGroup(parentID),
			"child":   scope.allowsGroup(childID),
			"sibling": scope.allowsGroup(siblingID),
			"unknown": scope.allowsGroup(999999),
			"zero":    scope.allowsGroup(0),
		})
	}
}

// doScopeRequest 以 Bearer token 请求作用域桩端点并返回状态码与响应体。
func doScopeRequest(t *testing.T, srv *httptest.Server, token string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/admin/scope-stub", nil)
	if err != nil {
		t.Fatalf("build scope request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("send scope request: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read scope response: %v", err)
	}
	return resp.StatusCode, raw
}

// TestAdminScopeScopedHandler 覆盖 registerScoped 装配：group_admin 拿到子树作用域，
// admin 拿到全量作用域，无绑定 group_admin 拿到空作用域，普通用户 403、禁用管理员 401。
func TestAdminScopeScopedHandler(t *testing.T) {
	store := newScopeTestStore(t)
	parent := mustScopeGroup(t, store, "parent", 0)
	child := mustScopeGroup(t, store, "child", parent.ID)
	sibling := mustScopeGroup(t, store, "sibling", 0)

	_, adminToken := seedScopeUser(t, store, "root", model.RoleAdmin, true)
	groupAdminID, groupAdminToken := seedScopeUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	_, unboundToken := seedScopeUser(t, store, "unbound-admin", model.RoleGroupAdmin, true)
	_, userToken := seedScopeUser(t, store, "alice", model.RoleUser, true)
	_, disabledAdminToken := seedScopeUser(t, store, "disabled-admin", model.RoleAdmin, false)
	if err := store.ReplaceGroupAdmins(context.Background(), parent.ID, []uint{groupAdminID}); err != nil {
		t.Fatalf("ReplaceGroupAdmins: %v", err)
	}

	mux := http.NewServeMux()
	registerScoped(mux, store, "GET /admin/scope-stub", scopeStubHandler(parent.ID, child.ID, sibling.ID))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Run("group_admin receives subtree scope", func(t *testing.T) {
		status, body := doScopeRequest(t, srv, groupAdminToken)
		if status != http.StatusOK {
			t.Fatalf("status: want 200, got %d, body: %s", status, body)
		}
		var got map[string]bool
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode scope response: %v, body: %s", err, body)
		}
		want := map[string]bool{
			"all": false, "parent": true, "child": true,
			"sibling": false, "unknown": false, "zero": false,
		}
		for k, w := range want {
			if got[k] != w {
				t.Errorf("scope[%q] = %v, want %v", k, got[k], w)
			}
		}
	})

	t.Run("admin receives full scope", func(t *testing.T) {
		status, body := doScopeRequest(t, srv, adminToken)
		if status != http.StatusOK {
			t.Fatalf("status: want 200, got %d, body: %s", status, body)
		}
		var got map[string]bool
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode scope response: %v, body: %s", err, body)
		}
		for k, v := range got {
			if !v {
				t.Errorf("admin scope[%q] = false, want true", k)
			}
		}
	})

	t.Run("unbound group_admin receives empty scope", func(t *testing.T) {
		status, body := doScopeRequest(t, srv, unboundToken)
		if status != http.StatusOK {
			t.Fatalf("status: want 200, got %d, body: %s", status, body)
		}
		var got map[string]bool
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode scope response: %v, body: %s", err, body)
		}
		for k, v := range got {
			if v {
				t.Errorf("unbound scope[%q] = true, want false", k)
			}
		}
	})

	t.Run("ordinary user forbidden", func(t *testing.T) {
		status, body := doScopeRequest(t, srv, userToken)
		if status != http.StatusForbidden {
			t.Fatalf("status: want 403, got %d, body: %s", status, body)
		}
	})

	t.Run("disabled admin unauthorized", func(t *testing.T) {
		status, body := doScopeRequest(t, srv, disabledAdminToken)
		if status != http.StatusUnauthorized {
			t.Fatalf("status: want 401, got %d, body: %s", status, body)
		}
	})

	t.Run("missing actor forbidden", func(t *testing.T) {
		called := false
		h := scopedHandler(store, func(w http.ResponseWriter, r *http.Request) { called = true })
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/admin/scope-stub", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status: want 403, got %d, body: %s", rec.Code, rec.Body.String())
		}
		if called {
			t.Fatal("stub handler must not be called without actor")
		}
		if _, ok := scopeFromRequest(httptest.NewRequest(http.MethodGet, "/admin/scope-stub", nil)); ok {
			t.Fatal("scopeFromRequest: want absent scope")
		}
	})
}

// TestAdminScopeValidRole 覆盖角色取值校验：group_admin 纳入合法集合。
func TestAdminScopeValidRole(t *testing.T) {
	for _, role := range []string{model.RoleAdmin, model.RoleGroupAdmin, model.RoleUser} {
		if !validRole(role) {
			t.Errorf("validRole(%q) = false, want true", role)
		}
	}
	for _, role := range []string{"", "root", "GROUP_ADMIN"} {
		if validRole(role) {
			t.Errorf("validRole(%q) = true, want false", role)
		}
	}
}
