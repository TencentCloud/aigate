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
	"net/http"

	"aigate/internal/auth"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// meResponse 是当前身份的对外表示：绝不包含 token 哈希等敏感字段。
type meResponse struct {
	ID          uint   `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	GroupID     uint   `json:"group_id"`
	GroupName   string `json:"group_name"`
	// QuotaUnit 是全局预算计量单位（token/cost），存量空值按缺省 token 返回。
	QuotaUnit string `json:"quota_unit"`
	// CSRFToken 仅在 Cookie 会话认证时返回，Bearer 认证路径省略该字段。
	CSRFToken string `json:"csrf_token,omitempty"`
}

func handleMe(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := currentUser(w, r)
		if !ok {
			return
		}
		email := ""
		if u.Email != nil {
			email = *u.Email
		}
		resp := meResponse{
			ID:          u.ID,
			Username:    u.Username,
			DisplayName: u.DisplayName,
			Email:       email,
			Role:        u.Role,
			GroupID:     u.GroupID,
		}
		if session, ok := auth.SessionFromContext(r.Context()); ok {
			resp.CSRFToken = session.CSRF
		}
		if u.GroupID > 0 {
			g, err := store.GetGroup(r.Context(), u.GroupID)
			switch {
			case err == nil:
				resp.GroupName = g.Name
			case model.IsNotFound(err):
				// 分组已被删除（悬空 group_id）：分组名按空串返回。
			default:
				writeInternalError(w, err)
				return
			}
		}
		settings, err := store.GetSettings(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		resp.QuotaUnit = settings.QuotaUnit
		if resp.QuotaUnit == "" {
			resp.QuotaUnit = model.QuotaUnitToken
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	}
}
