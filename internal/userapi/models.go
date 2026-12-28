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

type userServiceModel struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type userServiceModelsResponse struct {
	ServiceModels []userServiceModel `json:"service_models"` // renamed:asserts-absence
}

// handleUserModels 实现 GET /api/user/models：返回当前用户可绑定的已启用下游模型候选，
// 即所在分组有效白名单 ∩ 成员 allowed_model_ids；未配置任何白名单时返回全部已启用下游模型。
// project_admin 带 project_id 时以项目（及其分组、白名单）为所有者。
func handleUserModels(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		target, err := resolveProjectTarget(r, store, user)
		if err != nil {
			if writeResolveError(w, err) {
				return
			}
			writeInternalError(w, err)
			return
		}
		if target == nil {
			target = user
		}
		allowed, restricted, err := store.EffectiveAllowedModelIDs(r.Context(), target.ID, target.GroupID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		rows, err := store.ListServiceModels(r.Context())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		models := make([]userServiceModel, 0, len(rows))
		for _, row := range rows {
			if !row.Enabled {
				continue
			}
			if restricted {
				if _, ok := allowed[row.ID]; !ok {
					continue
				}
			}
			models = append(models, userServiceModel{ID: row.ID, Name: row.Name})
		}
		httpx.WriteJSON(w, http.StatusOK, userServiceModelsResponse{ServiceModels: models})
	}
}
