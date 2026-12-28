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

package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"aigate/internal/auth"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// echoUser 是挂在中间件后的桩 handler：把 context 中的当前用户回显为 JSON。
func echoUser(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusInternalServerError, "user missing from context")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": u.ID, "role": u.Role})
}

// newAuthServer 用指定中间件包住桩 handler 起一个测试服务。
func newAuthServer(
	t *testing.T,
	store *model.Store,
	middleware func(*model.Store, http.Handler) http.Handler,
) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(middleware(store, http.HandlerFunc(echoUser)))
	t.Cleanup(srv.Close)
	return srv
}

// TestRequireAdmin_TokenAndRole 覆盖管理面鉴权：无/坏 token 401、非管理员 403、禁用 401、有效管理员放行。
func TestRequireAdmin_TokenAndRole(t *testing.T) {
	store := newTestStore(t)
	_, adminToken := seedAdmin(t, store)
	_, userToken := seedUser(t, store, "alice", model.RoleUser, true)
	_, disabledAdminToken := seedUser(t, store, "bob", model.RoleAdmin, false)
	srv := newAuthServer(t, store, auth.RequireAdmin)

	cases := []struct {
		name          string
		authorization string
		wantStatus    int
	}{
		{name: "missing Authorization", authorization: "", wantStatus: http.StatusUnauthorized},
		{
			name:          "Bearer but token not found",
			authorization: "Bearer no-such-token",
			wantStatus:    http.StatusUnauthorized,
		},
		{name: "invalid scheme", authorization: "Token " + adminToken, wantStatus: http.StatusUnauthorized},
		{name: "empty after Bearer", authorization: "Bearer ", wantStatus: http.StatusUnauthorized},
		{name: "regular user token", authorization: "Bearer " + userToken, wantStatus: http.StatusForbidden},
		{name: "disabled admin", authorization: "Bearer " + disabledAdminToken, wantStatus: http.StatusUnauthorized},
		{name: "valid admin", authorization: "Bearer " + adminToken, wantStatus: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/anything", tc.authorization, nil)
			assertStatus(t, status, tc.wantStatus, body)
			if tc.wantStatus != http.StatusOK {
				if eb := decodeError(t, body); eb.Error.Code != tc.wantStatus {
					t.Errorf("error body code: want %d, got %d, response: %s", tc.wantStatus, eb.Error.Code, body)
				}
			}
		})
	}
}

// TestRequireUser_AllowsAdminAndUser 覆盖用户面鉴权：user/admin 均可通过且 context 注入当前用户。
func TestRequireUser_AllowsAdminAndUser(t *testing.T) {
	store := newTestStore(t)
	_, adminToken := seedAdmin(t, store)
	userID, userToken := seedUser(t, store, "alice", model.RoleUser, true)
	_, disabledToken := seedUser(t, store, "bob", model.RoleUser, false)
	srv := newAuthServer(t, store, auth.RequireUser)

	t.Run("missing token 401", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("bad token 401", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer garbage", nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("disabled user 401", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+disabledToken, nil)
		assertStatus(t, status, http.StatusUnauthorized, body)
	})

	t.Run("regular user allowed and injected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+userToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[struct {
			ID   uint   `json:"id"`
			Role string `json:"role"`
		}](t, body)
		if got.ID != userID {
			t.Errorf("context user id: want %d, got %d", userID, got.ID)
		}
		if got.Role != model.RoleUser {
			t.Errorf("context role: want %q, got %q", model.RoleUser, got.Role)
		}
	})

	t.Run("admin also allowed", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
	})
}

// TestRequireAdminOrGroupAdmin_GroupAdminAllowed 覆盖 scoped 管理入口的角色校验：
// admin 与 group_admin 放行并注入当前用户，普通 user 403，禁用账号与缺失 token 401。
func TestRequireAdminOrGroupAdmin_GroupAdminAllowed(t *testing.T) {
	store := newTestStore(t)
	_, adminToken := seedAdmin(t, store)
	groupAdminID, groupAdminToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	_, userToken := seedUser(t, store, "alice", model.RoleUser, true)
	_, disabledAdminToken := seedUser(t, store, "bob", model.RoleAdmin, false)
	_, disabledGroupAdminToken := seedUser(t, store, "carol", model.RoleGroupAdmin, false)
	srv := newAuthServer(t, store, auth.RequireAdminOrGroupAdmin)

	cases := []struct {
		name          string
		authorization string
		wantStatus    int
		wantRole      string
		wantID        uint
	}{
		{name: "missing Authorization", authorization: "", wantStatus: http.StatusUnauthorized},
		{name: "valid admin", authorization: "Bearer " + adminToken, wantStatus: http.StatusOK, wantRole: model.RoleAdmin},
		{
			name:          "valid group_admin",
			authorization: "Bearer " + groupAdminToken,
			wantStatus:    http.StatusOK,
			wantRole:      model.RoleGroupAdmin,
			wantID:        groupAdminID,
		},
		{name: "regular user", authorization: "Bearer " + userToken, wantStatus: http.StatusForbidden},
		{name: "disabled admin", authorization: "Bearer " + disabledAdminToken, wantStatus: http.StatusUnauthorized},
		{name: "disabled group_admin", authorization: "Bearer " + disabledGroupAdminToken, wantStatus: http.StatusUnauthorized},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet, "/admin/anything", tc.authorization, nil)
			assertStatus(t, status, tc.wantStatus, body)
			if tc.wantStatus != http.StatusOK {
				return
			}
			got := mustDecode[struct {
				ID   uint   `json:"id"`
				Role string `json:"role"`
			}](t, body)
			if got.Role != tc.wantRole {
				t.Errorf("context role: want %q, got %q", tc.wantRole, got.Role)
			}
			if tc.wantID != 0 && got.ID != tc.wantID {
				t.Errorf("context user id: want %d, got %d", tc.wantID, got.ID)
			}
		})
	}
}

// TestRequireUser_AllowsGroupAdmin 覆盖 group_admin 访问本人用户面：角色放行并注入上下文。
func TestRequireUser_AllowsGroupAdmin(t *testing.T) {
	store := newTestStore(t)
	groupAdminID, groupAdminToken := seedUser(t, store, "dept-admin", model.RoleGroupAdmin, true)
	srv := newAuthServer(t, store, auth.RequireUser)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+groupAdminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[struct {
		ID   uint   `json:"id"`
		Role string `json:"role"`
	}](t, body)
	if got.ID != groupAdminID || got.Role != model.RoleGroupAdmin {
		t.Errorf("context user = {id:%d role:%q}, want {id:%d role:%q}", got.ID, got.Role, groupAdminID, model.RoleGroupAdmin)
	}
}

// TestRequireUser_AllowsProjectAdmin 覆盖 project_admin 访问本人用户面：角色放行并注入上下文；
// 管理面（RequireAdmin）与部门管理入口（RequireAdminOrGroupAdmin）仍对 project_admin 返回 403。
func TestRequireUser_AllowsProjectAdmin(t *testing.T) {
	store := newTestStore(t)
	projectAdminID, projectAdminToken := seedUser(t, store, "project-admin", model.RoleProjectAdmin, true)
	srv := newAuthServer(t, store, auth.RequireUser)

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/me", "Bearer "+projectAdminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[struct {
		ID   uint   `json:"id"`
		Role string `json:"role"`
	}](t, body)
	if got.ID != projectAdminID || got.Role != model.RoleProjectAdmin {
		t.Errorf("context user = {id:%d role:%q}, want {id:%d role:%q}", got.ID, got.Role, projectAdminID, model.RoleProjectAdmin)
	}

	for _, tc := range []struct {
		name       string
		middleware func(*model.Store, http.Handler) http.Handler
	}{
		{name: "RequireAdmin", middleware: auth.RequireAdmin},
		{name: "RequireAdminOrGroupAdmin", middleware: auth.RequireAdminOrGroupAdmin},
	} {
		t.Run(tc.name+" denies project_admin", func(t *testing.T) {
			denied := newAuthServer(t, store, tc.middleware)
			status, body := doRequest(t, denied, http.MethodGet, "/admin/anything", "Bearer "+projectAdminToken, nil)
			assertStatus(t, status, http.StatusForbidden, body)
		})
	}
}
