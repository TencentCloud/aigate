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

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// tokenStatusResponse 是访问 Token 状态响应：只反映是否已生成，不返回明文或前缀。
type tokenStatusResponse struct {
	HasToken bool `json:"has_token"`
}

// tokenRotateResponse 是生成/轮换访问 Token 的响应，明文仅在此返回一次。
type tokenRotateResponse struct {
	Token string `json:"token"`
}

// handleTokenStatus 实现 `GET /api/user/token`：返回当前用户的访问 Token 是否已生成。
func handleTokenStatus() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := currentUser(w, r)
		if !ok {
			return
		}
		httpx.WriteJSON(w, http.StatusOK, tokenStatusResponse{HasToken: u.APITokenHash != ""})
	}
}

// handleRotateToken 实现 `POST /api/user/token`：为当前用户生成新的访问 Token 并返回明文，
// 旧 Token 立即失效；重复调用即轮换。
func handleRotateToken(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := currentUser(w, r)
		if !ok {
			return
		}
		plain, err := store.RotateUserToken(r.Context(), u.ID)
		if err != nil {
			writeLookupError(w, err, "user")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, tokenRotateResponse{Token: plain})
	}
}
