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
	"strings"
	"time"

	"aigate/internal/dto"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/queryparams"
)

// handleListNotifications 列出本人通知：status 只允许 all/unread（缺省 all），
// total 按 status 过滤，unread_count 始终为本人未读总数；忽略请求中的 user_id。
func handleListNotifications(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := currentUser(w, r)
		if !ok {
			return
		}
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		if status == "" {
			status = "all"
		}
		var unreadOnly bool
		switch status {
		case "all":
			unreadOnly = false
		case "unread":
			unreadOnly = true
		default:
			httpx.WriteError(w, http.StatusBadRequest, "invalid status")
			return
		}
		page, pageSize, err := queryparams.ParsePagination(r)
		if err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		rows, err := store.ListNotifications(r.Context(), self.ID, unreadOnly, pageSize, (page-1)*pageSize)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		total, err := store.CountNotifications(r.Context(), self.ID, unreadOnly)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		unread, err := store.CountUnreadNotifications(r.Context(), self.ID)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		notifications := make([]dto.NotificationResponse, 0, len(rows))
		for i := range rows {
			notifications = append(notifications, dto.ToNotificationResponse(rows[i]))
		}
		httpx.WriteJSON(w, http.StatusOK, dto.NotificationListResponse{
			Notifications: notifications,
			Total:         total,
			UnreadCount:   unread,
			Page:          page,
			PageSize:      pageSize,
		})
	}
}

// handleMarkNotificationRead 把本人的一条通知标记为已读；重复调用幂等，非本人或不存在均 404。
func handleMarkNotificationRead(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := currentUser(w, r)
		if !ok {
			return
		}
		id, ok := httpx.ParseUintID(r, "id")
		if !ok {
			httpx.WriteError(w, http.StatusBadRequest, "invalid notification id")
			return
		}
		n, err := store.MarkNotificationRead(r.Context(), self.ID, id, time.Now().UTC())
		if err != nil {
			if model.IsNotFound(err) {
				httpx.WriteError(w, http.StatusNotFound, "notification not found")
				return
			}
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, dto.ToNotificationResponse(*n))
	}
}

// handleMarkAllNotificationsRead 把本人的全部未读通知标记为已读，返回受影响行数。
func handleMarkAllNotificationsRead(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := currentUser(w, r)
		if !ok {
			return
		}
		updated, err := store.MarkAllNotificationsRead(r.Context(), self.ID, time.Now().UTC())
		if err != nil {
			writeInternalError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]int64{"updated": updated})
	}
}
