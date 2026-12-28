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

package userapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// 项目工作区目标解析的错误约定。
var (
	// errInvalidProjectID 表示请求传入的 `?project_id=` 非法（非正整数）。
	errInvalidProjectID = errors.New("invalid project_id")
	// errProjectForbidden 表示当前角色不具备项目工作区权限。
	errProjectForbidden = errors.New("insufficient role")
	// errProjectNotFound 表示项目不存在、已被删除或当前用户未绑定该项目。
	errProjectNotFound = errors.New("project not found")
)

// resolveProjectTarget 解析 `?project_id=` 指向的项目目标：
//   - project_id 为空：返回 (nil, nil)，调用方沿用个人工作区口径；
//   - 非正整数：errInvalidProjectID；
//   - 调用方不是 project_admin：errProjectForbidden；
//   - 未绑定该项目，或项目不存在/已删除/不是项目行：errProjectNotFound。
//
// 命中时返回项目行，调用方以项目作为目标所有者（密钥归属、配额、用量与模型白名单）。
func resolveProjectTarget(r *http.Request, store *model.Store, self *model.User) (*model.User, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if raw == "" {
		return nil, nil
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		return nil, errInvalidProjectID
	}
	if self.Role != model.RoleProjectAdmin {
		return nil, errProjectForbidden
	}
	ids, err := store.ListAdminProjectIDs(r.Context(), self.ID)
	if err != nil {
		return nil, fmt.Errorf("list admin projects: %w", err)
	}
	bound := false
	for _, projectID := range ids {
		if projectID == uint(id) {
			bound = true
			break
		}
	}
	if !bound {
		return nil, errProjectNotFound
	}
	project, err := store.GetUserByID(r.Context(), uint(id))
	if err != nil {
		if model.IsNotFound(err) {
			return nil, errProjectNotFound
		}
		return nil, fmt.Errorf("get project %d: %w", id, err)
	}
	if project.Type != model.UserTypeProject {
		return nil, errProjectNotFound
	}
	return project, nil
}

// writeResolveError 把目标解析错误映射为响应；未识别的错误返回 false 交由调用方处理。
func writeResolveError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, errInvalidUserID), errors.Is(err, errInvalidProjectID):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errProjectForbidden):
		httpx.WriteError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, errProjectNotFound):
		httpx.WriteError(w, http.StatusNotFound, err.Error())
	default:
		return false
	}
	return true
}

// userProjectResponse 是项目工作区列表的对外表示：只暴露项目自身字段，不含 token/角色/类型。
type userProjectResponse struct {
	ID                  uint      `json:"id"`
	Name                string    `json:"name"`
	GroupID             uint      `json:"group_id"`
	GroupName           string    `json:"group_name"`
	Enabled             bool      `json:"enabled"`
	TokenQuotaRules     string    `json:"token_quota_rules"`
	RPMLimit            int       `json:"rpm_limit"`
	TPMLimit            int       `json:"tpm_limit"`
	MaxParallelRequests int       `json:"max_parallel_requests"`
	AllowedModelIDs     []uint    `json:"allowed_model_ids"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// handleUserProjects 实现 GET /api/user/projects：列出当前用户绑定的项目（按 id 升序）。
// 非 project_admin 角色返回空数组；已删除或非项目行即使有绑定也会被跳过。
func handleUserProjects(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		out := make([]userProjectResponse, 0)
		if user.Role == model.RoleProjectAdmin {
			ids, err := store.ListAdminProjectIDs(r.Context(), user.ID)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			for _, id := range ids {
				project, err := store.GetUserByID(r.Context(), id)
				if err != nil {
					if model.IsNotFound(err) {
						continue
					}
					writeInternalError(w, err)
					return
				}
				if project.Type != model.UserTypeProject {
					continue
				}
				groupName := ""
				if project.GroupID > 0 {
					g, err := store.GetGroup(r.Context(), project.GroupID)
					switch {
					case err == nil:
						groupName = g.Name
					case model.IsNotFound(err):
						// 分组已删除（悬空 group_id）：分组名按空串返回。
					default:
						writeInternalError(w, err)
						return
					}
				}
				allowed := make([]uint, 0, len(project.AllowedModelIDs))
				allowed = append(allowed, project.AllowedModelIDs...)
				out = append(out, userProjectResponse{
					ID:                  project.ID,
					Name:                project.Username,
					GroupID:             project.GroupID,
					GroupName:           groupName,
					Enabled:             project.Enabled,
					TokenQuotaRules:     project.TokenQuotaRules,
					RPMLimit:            project.RPMLimit,
					TPMLimit:            project.TPMLimit,
					MaxParallelRequests: project.MaxParallelRequests,
					AllowedModelIDs:     allowed,
					CreatedAt:           project.CreatedAt,
					UpdatedAt:           project.UpdatedAt,
				})
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"projects": out})
	}
}
