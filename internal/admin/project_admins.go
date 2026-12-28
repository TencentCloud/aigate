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

// 项目管理员绑定管理（仅系统管理员可用）：查询与全量替换某项目的 project_admin 列表。

import (
	"context"
	"fmt"
	"net/http"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// projectAdminUser 是项目管理员绑定视图的对外元素。
type projectAdminUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

// projectAdminsResponse 是项目管理员列表响应。
type projectAdminsResponse struct {
	Admins []projectAdminUser `json:"admins"`
}

// projectAdminsUpdateRequest 是全量替换项目管理员绑定的请求体。
type projectAdminsUpdateRequest struct {
	UserIDs *[]uint `json:"user_ids"`
}

// listProjectAdminUsers 读取项目绑定的管理员并回显基础信息（已绑定用户不存在的脏数据跳过）。
func listProjectAdminUsers(ctx context.Context, store *model.Store, projectID uint) ([]projectAdminUser, error) {
	ids, err := store.ListProjectAdminUserIDs(ctx, projectID)
	if err != nil {
		return nil, err
	}
	admins := make([]projectAdminUser, 0, len(ids))
	for _, id := range ids {
		u, err := store.GetUserByID(ctx, id)
		if err != nil {
			if model.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		admins = append(admins, projectAdminUser{ID: u.ID, Username: u.Username, Role: u.Role})
	}
	return admins, nil
}

// loadProject 读取并校验目标项目：行不存在按 404 处理，非项目行同样按 404 处理。
func loadProject(w http.ResponseWriter, r *http.Request, store *model.Store, projectID uint) (*model.User, bool) {
	project, err := store.GetUserByID(r.Context(), projectID)
	if err != nil {
		writeLookupError(w, err, "project")
		return nil, false
	}
	if project.Type != model.UserTypeProject {
		httpx.WriteError(w, http.StatusNotFound, "project not found")
		return nil, false
	}
	return project, true
}

// handleListProjectAdmins 实现 GET /admin/projects/{id}/admins。
func handleListProjectAdmins(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		projectID, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid project id")
			return
		}
		if _, ok := loadProject(w, r, store, projectID); !ok {
			return
		}
		admins, err := listProjectAdminUsers(r.Context(), store, projectID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, projectAdminsResponse{Admins: admins})
	}
}

// handleReplaceProjectAdmins 实现 PUT /admin/projects/{id}/admins：
// 全量替换绑定，要求目标用户存在、type=user 且 role=project_admin。
func handleReplaceProjectAdmins(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		projectID, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid project id")
			return
		}
		project, ok := loadProject(w, r, store, projectID)
		if !ok {
			return
		}
		var req projectAdminsUpdateRequest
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
			if u.Type != model.UserTypeUser || u.Role != model.RoleProjectAdmin {
				httpx.WriteError(w, http.StatusBadRequest,
					fmt.Sprintf("user %d must have role project_admin", id))
				return
			}
		}
		before, err := store.ListProjectAdminUserIDs(r.Context(), projectID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		if err := store.ReplaceProjectAdmins(r.Context(), projectID, *req.UserIDs); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionUpdate, auditResourceProject, projectID, project.Username,
			auditChange{Field: "admins", Before: before, After: *req.UserIDs})
		admins, err := listProjectAdminUsers(r.Context(), store, projectID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, projectAdminsResponse{Admins: admins})
	}
}
