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

// 分组管理员绑定管理（仅系统管理员可用）：查询与全量替换某分组的 group_admin 列表。

import (
	"context"
	"fmt"
	"net/http"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// groupAdminUser 是分组管理员绑定视图的对外元素。
type groupAdminUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

// groupAdminsResponse 是分组管理员列表响应。
type groupAdminsResponse struct {
	Admins []groupAdminUser `json:"admins"`
}

// groupAdminsUpdateRequest 是全量替换分组管理员绑定的请求体。
type groupAdminsUpdateRequest struct {
	UserIDs *[]uint `json:"user_ids"`
}

// listGroupAdminUsers 读取分组绑定的管理员并回显基础信息（已绑定用户不存在的脏数据跳过）。
func listGroupAdminUsers(ctx context.Context, store *model.Store, groupID uint) ([]groupAdminUser, error) {
	ids, err := store.ListGroupAdminUserIDs(ctx, groupID)
	if err != nil {
		return nil, err
	}
	admins := make([]groupAdminUser, 0, len(ids))
	for _, id := range ids {
		u, err := store.GetUserByID(ctx, id)
		if err != nil {
			if model.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		admins = append(admins, groupAdminUser{ID: u.ID, Username: u.Username, Role: u.Role})
	}
	return admins, nil
}

// handleListGroupAdmins 实现 GET /admin/user-groups/{id}/admins。
func handleListGroupAdmins(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		groupID, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid group id")
			return
		}
		if _, err := store.GetGroup(r.Context(), groupID); err != nil {
			writeLookupError(w, err, "group")
			return
		}
		admins, err := listGroupAdminUsers(r.Context(), store, groupID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, groupAdminsResponse{Admins: admins})
	}
}

// handleReplaceGroupAdmins 实现 PUT /admin/user-groups/{id}/admins：
// 全量替换绑定，要求用户存在且角色为 group_admin（不允许绑定 admin）。
func handleReplaceGroupAdmins(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		groupID, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid group id")
			return
		}
		group, err := store.GetGroup(r.Context(), groupID)
		if err != nil {
			writeLookupError(w, err, "group")
			return
		}
		var req groupAdminsUpdateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.UserIDs == nil {
			httpx.WriteError(w, http.StatusBadRequest, "user_ids is required")
			return
		}
		for _, id := range *req.UserIDs {
			u, err := store.GetUserByID(r.Context(), id)
			if err != nil {
				if model.IsNotFound(err) {
					httpx.WriteError(w, http.StatusBadRequest, fmt.Sprintf("user %d not found", id))
					return
				}
				writeInternalError(w, err)
				return
			}
			if u.Role != model.RoleGroupAdmin {
				httpx.WriteError(w, http.StatusBadRequest,
					fmt.Sprintf("user %d must have role group_admin", id))
				return
			}
		}
		before, err := store.ListGroupAdminUserIDs(r.Context(), groupID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if err := store.ReplaceGroupAdmins(r.Context(), groupID, *req.UserIDs); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceUserGroup, groupID, group.Name,
			auditChange{Field: "admins", Before: before, After: *req.UserIDs})
		admins, err := listGroupAdminUsers(r.Context(), store, groupID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, groupAdminsResponse{Admins: admins})
	}
}
