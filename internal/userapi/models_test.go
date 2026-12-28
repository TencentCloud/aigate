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

package userapi_test

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"aigate/internal/model"
)

type task4ModelOption struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type task4ModelsResp struct {
	ServiceModels []task4ModelOption `json:"service_models"` // renamed:asserts-absence
}

func disableServiceModel(t *testing.T, store *model.Store, id uint) {
	t.Helper()
	if _, err := store.UpdateServiceModel(context.Background(), id, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable service model %d: %v", id, err)
	}
}

// TestUserModelsCandidateScope 校验 GET /api/user/models 的候选范围：
// 分组与成员都没有白名单时返回全部已启用的下游模型；存在白名单时只返回有效交集内的启用模型。
func TestUserModelsCandidateScope(t *testing.T) {
	t.Run("unrestricted returns all enabled models", func(t *testing.T) {
		srv, store := newTestServer(t)
		_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
		_, userToken := seedUser(t, store, "um-open", model.RoleUser, 0, true)

		a := seedServiceModelViaAPI(t, srv, adminToken, "um-open-a")
		b := seedServiceModelViaAPI(t, srv, adminToken, "um-open-b")
		disabled := seedServiceModelViaAPI(t, srv, adminToken, "um-open-disabled")
		disableServiceModel(t, store, disabled)

		status, body := doRequest(t, srv, http.MethodGet, "/api/user/models", userToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[task4ModelsResp](t, body)
		if len(got.ServiceModels) != 2 {
			t.Fatalf("service_models = %+v, want the two enabled models", got.ServiceModels) // renamed:asserts-absence
		}
		names := make(map[uint]string, len(got.ServiceModels))
		for _, m := range got.ServiceModels {
			names[m.ID] = m.Name
		}
		if names[a] != "um-open-a" || names[b] != "um-open-b" {
			t.Errorf("service_models = %+v, want a=%d and b=%d", got.ServiceModels, a, b) // renamed:asserts-absence
		}
		if _, ok := names[disabled]; ok {
			t.Errorf("disabled model %d must not be a candidate", disabled)
		}
	})

	t.Run("restricted returns only allowed enabled models", func(t *testing.T) {
		srv, store := newTestServer(t)
		_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
		allowed := seedServiceModelViaAPI(t, srv, adminToken, "um-allowed")
		disabledAllowed := seedServiceModelViaAPI(t, srv, adminToken, "um-allowed-disabled")
		disableServiceModel(t, store, disabledAllowed)
		outside := seedServiceModelViaAPI(t, srv, adminToken, "um-outside")
		groupID := seedGroupWithAllowedModels(t, store, "um-group", allowed, disabledAllowed)
		_, userToken := seedUser(t, store, "um-limited", model.RoleUser, groupID, true)

		status, body := doRequest(t, srv, http.MethodGet, "/api/user/models", userToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[task4ModelsResp](t, body)
		if len(got.ServiceModels) != 1 || got.ServiceModels[0].ID != allowed || got.ServiceModels[0].Name != "um-allowed" {
			t.Fatalf("service_models = %+v, want only allowed model %d", got.ServiceModels, allowed) // renamed:asserts-absence
		}
		for _, m := range got.ServiceModels {
			if m.ID == disabledAllowed || m.ID == outside {
				t.Errorf("unexpected model in candidates: %+v", m)
			}
		}
	})

	t.Run("group and member scope both exclude models", func(t *testing.T) {
		srv, store := newTestServer(t)
		_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
		both := seedServiceModelViaAPI(t, srv, adminToken, "um-both")
		groupOnly := seedServiceModelViaAPI(t, srv, adminToken, "um-group-only")
		userOnly := seedServiceModelViaAPI(t, srv, adminToken, "um-user-only")
		groupID := seedGroupWithAllowedModels(t, store, "um-group-narrow", both, groupOnly)
		uid, userToken := seedUser(t, store, "um-narrowed", model.RoleUser, groupID, true)
		setUserAllowedModels(t, store, uid, both, userOnly)

		status, body := doRequest(t, srv, http.MethodGet, "/api/user/models", userToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[task4ModelsResp](t, body)
		if len(got.ServiceModels) != 1 || got.ServiceModels[0].ID != both {
			t.Fatalf("service_models = %+v, want only intersection model %d", got.ServiceModels, both) // renamed:asserts-absence
		}
	})

	t.Run("empty intersection returns empty array", func(t *testing.T) {
		srv, store := newTestServer(t)
		_, adminToken := seedUser(t, store, "root", model.RoleAdmin, 0, true)
		groupModel := seedServiceModelViaAPI(t, srv, adminToken, "um-disjoint-group")
		userModel := seedServiceModelViaAPI(t, srv, adminToken, "um-disjoint-user")
		groupID := seedGroupWithAllowedModels(t, store, "um-disjoint-group-scope", groupModel)
		uid, userToken := seedUser(t, store, "um-disjoint", model.RoleUser, groupID, true)
		setUserAllowedModels(t, store, uid, userModel)

		status, body := doRequest(t, srv, http.MethodGet, "/api/user/models", userToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[task4ModelsResp](t, body)
		if got.ServiceModels == nil || len(got.ServiceModels) != 0 {
			t.Errorf("disjoint service_models = %+v, want empty array", got.ServiceModels) // renamed:asserts-absence
		}
		if !bytes.Contains(body, []byte(`"service_models":[]`)) { // renamed:asserts-absence
			t.Errorf("disjoint response should contain empty array, got %s", body)
		}
	})

	// 未认证返回 401。
	srv, _ := newTestServer(t)
	status, body := doRequest(t, srv, http.MethodGet, "/api/user/models", "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)
}
