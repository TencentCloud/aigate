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

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"aigate/internal/auth"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// userResponse 是用户的对外表示：绝不含 token 哈希、明文或前缀。
type userResponse struct {
	ID                  uint      `json:"id"`
	Username            string    `json:"username"`
	DisplayName         string    `json:"display_name"`
	Type                string    `json:"type"`
	Role                string    `json:"role"`
	GroupID             uint      `json:"group_id"`
	Email               string    `json:"email"`
	HasPassword         bool      `json:"has_password"`
	Enabled             bool      `json:"enabled"`
	TokenQuotaRules     string    `json:"token_quota_rules"`
	RPMLimit            int       `json:"rpm_limit"`
	TPMLimit            int       `json:"tpm_limit"`
	MaxParallelRequests int       `json:"max_parallel_requests"`
	AllowedModelIDs     []uint    `json:"allowed_model_ids"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type userCreateRequest struct {
	Username            string  `json:"username"`
	DisplayName         string  `json:"display_name"`
	Type                string  `json:"type"` // user（默认）；项目请走 /admin/projects
	Role                string  `json:"role"`
	GroupID             uint    `json:"group_id"`
	Enabled             *bool   `json:"enabled"`
	TokenQuotaRules     *string `json:"token_quota_rules"`
	RPMLimit            int     `json:"rpm_limit"`
	TPMLimit            int     `json:"tpm_limit"`
	MaxParallelRequests int     `json:"max_parallel_requests"`
	AllowedModelIDs     []uint  `json:"allowed_model_ids"`
	Email               *string `json:"email"`
	Password            *string `json:"password"`
}

// userUpdateRequest 是局部更新请求：指针字段用于区分「未传」与「零值」。
type userUpdateRequest struct {
	Username            *string `json:"username"`
	DisplayName         *string `json:"display_name"`
	Role                *string `json:"role"`
	GroupID             *uint   `json:"group_id"`
	Enabled             *bool   `json:"enabled"`
	TokenQuotaRules     *string `json:"token_quota_rules"`
	RPMLimit            *int    `json:"rpm_limit"`
	TPMLimit            *int    `json:"tpm_limit"`
	MaxParallelRequests *int    `json:"max_parallel_requests"`
	AllowedModelIDs     *[]uint `json:"allowed_model_ids"`
	Email               *string `json:"email"`
	Password            *string `json:"password"`
}

func handleCreateUser(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req userCreateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		role := req.Role
		if role == "" {
			role = model.RoleUser
		}
		if !validRole(role) {
			httpx.WriteError(w, http.StatusBadRequest, invalidRoleMessage)
			return
		}
		if req.Type != "" && req.Type != model.UserTypeUser {
			httpx.WriteError(w, http.StatusBadRequest, "type must be user")
			return
		}
		if req.RPMLimit < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "rpm_limit must not be negative")
			return
		}
		if req.TPMLimit < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "tpm_limit must not be negative")
			return
		}
		if req.MaxParallelRequests < 0 {
			httpx.WriteError(w, http.StatusBadRequest, "max_parallel_requests must not be negative")
			return
		}
		rules := ""
		if req.TokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeOptionalRules(*req.TokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			rules = normalized
		}
		allowedModelIDs, err := normalizeAllowedModelIDs(r.Context(), store, req.AllowedModelIDs)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		// 新建用户必须同时提供邮箱与密码，空串视为未提供。
		email := nonEmptyString(req.Email)
		password := nonEmptyString(req.Password)
		if email == "" || password == "" {
			httpx.WriteError(w, http.StatusBadRequest, "email and password must be provided together")
			return
		}
		username := strings.TrimSpace(req.Username)
		if username != "" {
			_, err := store.GetUserByUsername(r.Context(), username)
			if err != nil && !model.IsNotFound(err) {
				writeInternalError(w, err)
				return
			}
			if err == nil {
				httpx.WriteError(w, http.StatusConflict, "username already exists")
				return
			}
		}

		normalizedEmail, err := auth.NormalizeEmail(email)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid email")
			return
		}
		passwordHash, err := auth.HashPassword(password)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "password must be 8-128 bytes")
			return
		}

		u := &model.User{
			Username:            username,
			DisplayName:         strings.TrimSpace(req.DisplayName),
			Type:                model.UserTypeUser,
			Role:                role,
			GroupID:             req.GroupID,
			TokenQuotaRules:     rules,
			RPMLimit:            req.RPMLimit,
			TPMLimit:            req.TPMLimit,
			MaxParallelRequests: req.MaxParallelRequests,
			AllowedModelIDs:     allowedModelIDs,
			Email:               &normalizedEmail,
			PasswordHash:        passwordHash,
			Enabled:             true,
		}
		if req.Enabled != nil {
			u.Enabled = *req.Enabled
		}
		if err := store.CreateUser(r.Context(), u); err != nil {
			if model.IsDuplicated(err) {
				httpx.WriteError(w, http.StatusConflict, "email already exists")
				return
			}
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionCreate, auditResourceUser, u.ID, u.Username, userCreateAuditChanges(u)...)
		// enabled 带 default 标签，零值在 INSERT 时会被 GORM 跳过，显式 false 需补一次更新。
		if req.Enabled != nil && !*req.Enabled {
			updated, err := store.UpdateUser(r.Context(), u.ID, map[string]any{"enabled": false})
			if err != nil {
				writeInternalError(w, err)
				return
			}
			u = updated
			setAudit(r, auditActionCreate, auditResourceUser, u.ID, u.Username, userCreateAuditChanges(u)...)
		}
		httpx.WriteJSON(w, http.StatusCreated, toUserResponse(u))
	}
}

func handleListUsers(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		users, err := store.ListUsersByType(r.Context(), model.UserTypeUser)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		query := r.URL.Query()
		keyword := strings.ToLower(strings.TrimSpace(query.Get("q")))
		unassigned := query.Get("unassigned") == "1"
		out := make([]userResponse, 0, len(users))
		for i := range users {
			u := &users[i]
			if !scope.all {
				if u.Role != model.RoleUser {
					continue
				}
				if unassigned {
					if u.GroupID != 0 {
						continue
					}
				} else if !scope.allowsGroup(u.GroupID) {
					continue
				}
				if keyword != "" && !strings.Contains(strings.ToLower(u.Username), keyword) {
					continue
				}
			}
			out = append(out, toUserResponse(u))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"users": out})
	}
}

func handleUpdateUser(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := requestScope(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid user id")
			return
		}
		var req userUpdateRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.Role != nil && !validRole(*req.Role) {
			httpx.WriteError(w, http.StatusBadRequest, invalidRoleMessage)
			return
		}
		before, err := store.GetUserByID(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "user")
			return
		}
		if !scope.all {
			if before.Type != model.UserTypeUser || before.Role != model.RoleUser ||
				!scope.allowsGroup(before.GroupID) {
				httpx.WriteError(w, http.StatusForbidden, "insufficient permission")
				return
			}
			if req.Role != nil {
				httpx.WriteError(w, http.StatusForbidden, "group_admin cannot change role")
				return
			}
			if req.GroupID != nil && !scope.allowsGroup(*req.GroupID) {
				httpx.WriteError(w, http.StatusForbidden, "group must be within your scope")
				return
			}
		}
		if before.Type != model.UserTypeUser {
			httpx.WriteError(w, http.StatusNotFound, "user not found")
			return
		}
		// 保护「最后一个启用中的管理员」：降级 / 禁用会让自己永久失去管理面入口。
		removesAdmin := (req.Role != nil && *req.Role != model.RoleAdmin) ||
			(req.Enabled != nil && !*req.Enabled)
		if !guardLastEnabledAdmin(w, r, store, before, removesAdmin) {
			return
		}

		fields := make(map[string]any)
		if req.Username != nil {
			username := strings.TrimSpace(*req.Username)
			if username != "" {
				existing, err := store.GetUserByUsername(r.Context(), username)
				if err != nil && !model.IsNotFound(err) {
					writeInternalError(w, err)
					return
				}
				if err == nil && existing.ID != id {
					httpx.WriteError(w, http.StatusConflict, "username already exists")
					return
				}
			}
			fields["username"] = username
		}
		if req.DisplayName != nil {
			fields["display_name"] = strings.TrimSpace(*req.DisplayName)
		}
		if req.Role != nil {
			fields["role"] = *req.Role
		}
		if req.GroupID != nil {
			fields["group_id"] = *req.GroupID
		}
		if req.Enabled != nil {
			fields["enabled"] = *req.Enabled
		}
		if req.TokenQuotaRules != nil {
			unit, err := currentQuotaUnit(r.Context(), store)
			if err != nil {
				writeInternalError(w, err)
				return
			}
			normalized, err := normalizeOptionalRules(*req.TokenQuotaRules, unit)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["token_quota_rules"] = normalized
		}
		if req.RPMLimit != nil {
			if *req.RPMLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "rpm_limit must not be negative")
				return
			}
			fields["rpm_limit"] = *req.RPMLimit
		}
		if req.TPMLimit != nil {
			if *req.TPMLimit < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "tpm_limit must not be negative")
				return
			}
			fields["tpm_limit"] = *req.TPMLimit
		}
		if req.MaxParallelRequests != nil {
			if *req.MaxParallelRequests < 0 {
				httpx.WriteError(w, http.StatusBadRequest, "max_parallel_requests must not be negative")
				return
			}
			fields["max_parallel_requests"] = *req.MaxParallelRequests
		}
		if req.AllowedModelIDs != nil {
			ids, err := normalizeAllowedModelIDs(r.Context(), store, *req.AllowedModelIDs)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, err.Error())
				return
			}
			fields["allowed_model_ids"] = ids
		}
		email := nonEmptyString(req.Email)
		password := nonEmptyString(req.Password)
		clearSessions := password != ""
		if email != "" || password != "" {
			currentEmail := userEmail(before)
			finalEmail := currentEmail
			if email != "" {
				normalized, err := auth.NormalizeEmail(email)
				if err != nil {
					httpx.WriteError(w, http.StatusBadRequest, "invalid email")
					return
				}
				finalEmail = normalized
			}
			// 尚无密码的账号首次设置密码时必须同时提供邮箱与密码。
			if before.PasswordHash == "" && (email == "" || password == "") {
				httpx.WriteError(w, http.StatusBadRequest, "email and password must be provided together")
				return
			}
			if password != "" && finalEmail == "" {
				httpx.WriteError(w, http.StatusBadRequest, "email and password must be provided together")
				return
			}
			if email != "" && finalEmail != currentEmail {
				existing, err := store.GetUserByEmail(r.Context(), finalEmail)
				if err != nil && !model.IsNotFound(err) {
					writeInternalError(w, err)
					return
				}
				if err == nil && existing.ID != id {
					httpx.WriteError(w, http.StatusConflict, "email already exists")
					return
				}
			}
			if email != "" {
				fields["email"] = finalEmail
			}
			if password != "" {
				hash, err := auth.HashPassword(password)
				if err != nil {
					httpx.WriteError(w, http.StatusBadRequest, "password must be 8-128 bytes")
					return
				}
				fields["password_hash"] = hash
			}
		}
		if req.Enabled != nil && !*req.Enabled {
			clearSessions = true
		}
		u, err := store.UpdateUser(r.Context(), id, fields)
		if err != nil {
			if model.IsDuplicated(err) {
				httpx.WriteError(w, http.StatusConflict, "email already exists")
				return
			}
			writeLookupError(w, err, "user")
			return
		}
		if clearSessions {
			if err := store.DeleteUserSessionsByUserID(r.Context(), id); err != nil {
				writeInternalError(w, err)
				return
			}
		}
		setAudit(r, auditActionUpdate, auditResourceUser, u.ID, u.Username, userUpdateAuditChanges(before, u)...)
		httpx.WriteJSON(w, http.StatusOK, toUserResponse(u))
	}
}

func handleDeleteUser(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid user id")
			return
		}
		target, err := store.GetUserByID(r.Context(), id)
		if err != nil {
			writeLookupError(w, err, "user")
			return
		}
		if target.Type != model.UserTypeUser {
			httpx.WriteError(w, http.StatusNotFound, "user not found")
			return
		}
		// 保护「最后一个启用中的管理员」：删除后管理面将无可用入口（需重启进程重建）。
		if !guardLastEnabledAdmin(w, r, store, target, true) {
			return
		}
		if err := store.DeleteUser(r.Context(), id); err != nil {
			writeInternalError(w, err)
			return
		}
		setAudit(r, auditActionDelete, auditResourceUser, target.ID, target.Username)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// guardLastEnabledAdmin 防止「删除 / 降级 / 禁用」最后一个启用中的管理员（命中时 409）。
// removesAdmin 表示本次操作是否撤销目标的 admin 能力（删除、role 改为 user、enabled 置 false）。
// 说明：检查与写入之间存在极小的并发窗口（两个管理员同时互相降级），单管理面场景可接受。
func guardLastEnabledAdmin(
	w http.ResponseWriter,
	r *http.Request,
	store *model.Store,
	target *model.User,
	removesAdmin bool,
) bool {
	if !removesAdmin || target.Role != model.RoleAdmin || !target.Enabled {
		return true
	}
	n, err := store.CountEnabledUsersByRole(r.Context(), model.RoleAdmin)
	if err != nil {
		writeInternalError(w, err)
		return false
	}
	if n <= 1 {
		httpx.WriteError(w, http.StatusConflict, "cannot remove the last enabled admin")
		return false
	}
	return true
}

// toUserResponse 将用户实体转为对外表示（丢弃 token 哈希）。
func toUserResponse(u *model.User) userResponse {
	return userResponse{
		ID:                  u.ID,
		Username:            u.Username,
		DisplayName:         u.DisplayName,
		Type:                u.Type,
		Role:                u.Role,
		GroupID:             u.GroupID,
		Email:               userEmail(u),
		HasPassword:         u.PasswordHash != "",
		Enabled:             u.Enabled,
		TokenQuotaRules:     u.TokenQuotaRules,
		RPMLimit:            u.RPMLimit,
		TPMLimit:            u.TPMLimit,
		MaxParallelRequests: u.MaxParallelRequests,
		AllowedModelIDs:     allowedModelIDsResponse(u.AllowedModelIDs),
		CreatedAt:           u.CreatedAt,
		UpdatedAt:           u.UpdatedAt,
	}
}

// invalidRoleMessage 是角色取值校验失败的统一对外文案（新建、更新与导入共用）。
const invalidRoleMessage = "role must be admin, group_admin, project_admin or user"

// userEmail 返回用户邮箱，未设置时返回空串。
func userEmail(u *model.User) string {
	if u.Email == nil {
		return ""
	}
	return *u.Email
}

// nonEmptyString 返回指针字符串的非空值；nil 或空串均视为未提供。
func nonEmptyString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// validRole 校验用户角色取值。
func validRole(role string) bool {
	return role == model.RoleAdmin || role == model.RoleGroupAdmin ||
		role == model.RoleProjectAdmin || role == model.RoleUser
}

// userCreateAuditChanges 描述新建用户的初始可配置字段（Before 恒为 nil）。
func userCreateAuditChanges(u *model.User) []auditChange {
	changes := []auditChange{
		{Field: "username", Before: nil, After: u.Username},
		{Field: "type", Before: nil, After: u.Type},
		{Field: "role", Before: nil, After: u.Role},
		{Field: "group_id", Before: nil, After: u.GroupID},
		{Field: "enabled", Before: nil, After: u.Enabled},
		{Field: "token_quota_rules", Before: nil, After: u.TokenQuotaRules},
		{Field: "rpm_limit", Before: nil, After: u.RPMLimit},
		{Field: "tpm_limit", Before: nil, After: u.TPMLimit},
		{Field: "max_parallel_requests", Before: nil, After: u.MaxParallelRequests},
		{Field: "allowed_model_ids", Before: nil, After: allowedModelIDsResponse(u.AllowedModelIDs)},
	}
	if u.DisplayName != "" {
		changes = append(changes, auditChange{Field: "display_name", Before: nil, After: u.DisplayName})
	}
	if email := userEmail(u); email != "" {
		changes = append(changes, auditChange{Field: "email", Before: nil, After: email})
	}
	if u.PasswordHash != "" {
		changes = append(changes, auditChange{Field: "password_changed", Before: nil, After: true})
	}
	return changes
}

// userUpdateAuditChanges 只记录更新前后实际发生变化的字段。
func userUpdateAuditChanges(before, after *model.User) []auditChange {
	changes := make([]auditChange, 0, 8)
	if before.Username != after.Username {
		changes = append(changes, auditChange{Field: "username", Before: before.Username, After: after.Username})
	}
	if before.DisplayName != after.DisplayName {
		changes = append(changes, auditChange{Field: "display_name", Before: before.DisplayName, After: after.DisplayName})
	}
	if before.Role != after.Role {
		changes = append(changes, auditChange{Field: "role", Before: before.Role, After: after.Role})
	}
	if before.GroupID != after.GroupID {
		changes = append(changes, auditChange{Field: "group_id", Before: before.GroupID, After: after.GroupID})
	}
	if before.Enabled != after.Enabled {
		changes = append(changes, auditChange{Field: "enabled", Before: before.Enabled, After: after.Enabled})
	}
	if before.TokenQuotaRules != after.TokenQuotaRules {
		changes = append(changes, auditChange{Field: "token_quota_rules", Before: before.TokenQuotaRules, After: after.TokenQuotaRules})
	}
	if before.RPMLimit != after.RPMLimit {
		changes = append(changes, auditChange{Field: "rpm_limit", Before: before.RPMLimit, After: after.RPMLimit})
	}
	if before.TPMLimit != after.TPMLimit {
		changes = append(changes, auditChange{Field: "tpm_limit", Before: before.TPMLimit, After: after.TPMLimit})
	}
	if before.MaxParallelRequests != after.MaxParallelRequests {
		changes = append(changes, auditChange{Field: "max_parallel_requests", Before: before.MaxParallelRequests, After: after.MaxParallelRequests})
	}
	if !slices.Equal(before.AllowedModelIDs, after.AllowedModelIDs) {
		changes = append(changes, auditChange{
			Field:  "allowed_model_ids",
			Before: allowedModelIDsResponse(before.AllowedModelIDs),
			After:  allowedModelIDsResponse(after.AllowedModelIDs),
		})
	}
	if beforeEmail, afterEmail := userEmail(before), userEmail(after); beforeEmail != afterEmail {
		changes = append(changes, auditChange{Field: "email", Before: beforeEmail, After: afterEmail})
	}
	if before.PasswordHash != after.PasswordHash {
		changes = append(changes, auditChange{Field: "password_changed", Before: nil, After: true})
	}
	return changes
}
