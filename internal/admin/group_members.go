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

// 分组成员管理：把普通用户加入范围分组或从分组移除。
// 仅 group_admin（受限作用域）与 admin 可调用；目标必须是 role=user 的用户。

import (
	"net/http"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// groupMemberRequest 是加入分组的请求体。
type groupMemberRequest struct {
	UserID uint `json:"user_id"`
}

// handleAddGroupMember 处理 POST /admin/user-groups/{id}/members：
// 校验分组在作用域内、目标是普通用户且当前未归属其他不受控分组，然后把目标 group_id 设为该分组。
func handleAddGroupMember(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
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
		if !scope.allowsGroup(group.ID) {
			httpx.WriteError(w, http.StatusNotFound, "group not found")
			return
		}
		var req groupMemberRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.UserID == 0 {
			httpx.WriteError(w, http.StatusBadRequest, "user_id is required")
			return
		}
		target, err := store.GetUserByID(r.Context(), req.UserID)
		if err != nil {
			writeLookupError(w, err, "user")
			return
		}
		if target.Type != model.UserTypeUser || target.Role != model.RoleUser {
			httpx.WriteError(w, http.StatusBadRequest, "only regular users can be added to a group")
			return
		}
		// 目标已归属其他分组时，只允许在原分组同样位于操作者作用域内的情形下迁移。
		if target.GroupID != 0 && !scope.allowsGroup(target.GroupID) {
			httpx.WriteError(w, http.StatusForbidden, "user belongs to a group outside your scope")
			return
		}
		updated, err := store.UpdateUser(r.Context(), target.ID, map[string]any{"group_id": group.ID})
		if err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceUser, updated.ID, updated.Username,
			auditChange{Field: "group_id", Before: target.GroupID, After: group.ID})
		httpx.WriteJSON(w, http.StatusOK, toUserResponse(updated))
	}
}

// handleRemoveGroupMember 处理 DELETE /admin/user-groups/{id}/members/{user_id}：
// 目标当前必须属于该分组且为普通用户，移除后 group_id 置 0。
func handleRemoveGroupMember(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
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
		if !scope.allowsGroup(group.ID) {
			httpx.WriteError(w, http.StatusNotFound, "group not found")
			return
		}
		userID, ok := httpx.ParseUintID(r, "user_id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid user id")
			return
		}
		target, err := store.GetUserByID(r.Context(), userID)
		if err != nil {
			writeLookupError(w, err, "user")
			return
		}
		if target.Type != model.UserTypeUser || target.Role != model.RoleUser {
			httpx.WriteError(w, http.StatusBadRequest, "only regular users can be removed from a group")
			return
		}
		if target.GroupID != group.ID {
			httpx.WriteError(w, http.StatusBadRequest, "user is not a member of this group")
			return
		}
		updated, err := store.UpdateUser(r.Context(), target.ID, map[string]any{"group_id": 0})
		if err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceUser, updated.ID, updated.Username,
			auditChange{Field: "group_id", Before: group.ID, After: uint(0)})
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}
