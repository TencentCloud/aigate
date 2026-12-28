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
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"aigate/internal/model"
)

type notificationResp struct {
	ID        uint       `json:"id"`
	Type      string     `json:"type"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Link      string     `json:"link"`
	ReadAt    *time.Time `json:"read_at"`
	CreatedAt time.Time  `json:"created_at"`
}

type notificationListResp struct {
	Notifications []notificationResp `json:"notifications"`
	Total         int64              `json:"total"`
	UnreadCount   int64              `json:"unread_count"`
	Page          int                `json:"page"`
	PageSize      int                `json:"page_size"`
}

// errorMessage 解析统一错误体的 content message。
func notificationErrorMessage(t *testing.T, body []byte) string {
	t.Helper()
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("decode error body: %v, body: %s", err, body)
	}
	return e.Error.Message
}

// notificationResponseKeys 断言通知对象的 JSON 键集合固定，不泄露邮箱状态与归属用户。
func notificationResponseKeys(t *testing.T, body []byte) []string {
	t.Helper()
	var raw struct {
		Notifications []map[string]any `json:"notifications"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode raw response: %v, body: %s", err, body)
	}
	keysList := make([]string, 0, len(raw.Notifications))
	for _, row := range raw.Notifications {
		for k := range row {
			keysList = append(keysList, k)
		}
	}
	return keysList
}

func TestNotificationsListIsolationAndPagination(t *testing.T) {
	srv, store := newTestServer(t)
	alice, aliceTok := seedUser(t, store, "alice", model.RoleUser, 0, true)
	bob, bobTok := seedUser(t, store, "bob", model.RoleUser, 0, true)
	_, carolTok := seedUser(t, store, "carol", model.RoleUser, 0, true)

	base := time.Now().UTC()
	rows := []model.Notification{
		{UserID: alice, Type: "alert.triggered", Title: "alice-1", Body: "b1", EmailStatus: model.NotificationEmailPending, CreatedAt: base},
		{UserID: alice, Type: "alert.triggered", Title: "alice-2", Body: "b2", EmailStatus: model.NotificationEmailPending, CreatedAt: base.Add(time.Second)},
		{UserID: alice, Type: "alert.triggered", Title: "alice-3", Body: "b3", EmailStatus: model.NotificationEmailPending, CreatedAt: base.Add(2 * time.Second)},
		{UserID: bob, Type: "alert.triggered", Title: "bob-1", Body: "b4", EmailStatus: model.NotificationEmailPending, CreatedAt: base.Add(3 * time.Second)},
	}
	if err := store.CreateNotifications(context.Background(), rows); err != nil {
		t.Fatalf("create notifications: %v", err)
	}
	if _, err := store.MarkNotificationRead(context.Background(), alice, rows[1].ID, time.Now().UTC()); err != nil {
		t.Fatalf("mark alice row read: %v", err)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/api/user/notifications?page_size=2", aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[notificationListResp](t, body)
	if list.Total != 3 || list.UnreadCount != 2 || list.Page != 1 || list.PageSize != 2 {
		t.Fatalf("list meta = total=%d unread=%d page=%d page_size=%d, want 3/2/1/2",
			list.Total, list.UnreadCount, list.Page, list.PageSize)
	}
	if len(list.Notifications) != 2 || list.Notifications[0].Title != "alice-3" || list.Notifications[1].Title != "alice-2" {
		t.Fatalf("notifications = %+v, want newest two alice rows", list.Notifications)
	}
	if list.Notifications[0].ReadAt != nil || list.Notifications[1].ReadAt == nil {
		t.Fatalf("read_at = (%v, %v), want (nil, non-nil)", list.Notifications[0].ReadAt, list.Notifications[1].ReadAt)
	}
	for _, k := range notificationResponseKeys(t, body) {
		switch k {
		case "id", "type", "title", "body", "link", "read_at", "created_at":
		default:
			t.Fatalf("unexpected notification key %q", k)
		}
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/notifications?status=unread", aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	unread := mustDecode[notificationListResp](t, body)
	if unread.Total != 2 || unread.UnreadCount != 2 || len(unread.Notifications) != 2 {
		t.Fatalf("unread list = %+v, want 2 rows", unread)
	}
	for _, n := range unread.Notifications {
		if n.ReadAt != nil {
			t.Fatalf("unread row %+v has read_at", n)
		}
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/notifications?page=2&page_size=2", aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	paged := mustDecode[notificationListResp](t, body)
	if paged.Total != 3 || paged.UnreadCount != 2 || paged.Page != 2 || len(paged.Notifications) != 1 || paged.Notifications[0].Title != "alice-1" {
		t.Fatalf("page 2 = %+v, want remaining 1 row alice-1", paged)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/notifications?status=bogus", aliceTok, nil)
	assertStatus(t, status, http.StatusBadRequest, body)
	if msg := notificationErrorMessage(t, body); msg != "invalid status" {
		t.Fatalf("invalid status message = %q, want invalid status", msg)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/notifications?page=0", aliceTok, nil)
	assertStatus(t, status, http.StatusBadRequest, body)
	if msg := notificationErrorMessage(t, body); msg != "invalid page" {
		t.Fatalf("invalid page message = %q, want invalid page", msg)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/api/user/notifications", bobTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	bobList := mustDecode[notificationListResp](t, body)
	if bobList.Total != 1 || len(bobList.Notifications) != 1 || bobList.Notifications[0].Title != "bob-1" {
		t.Fatalf("bob list = %+v, want only bob-1", bobList)
	}
	if bobList.Notifications[0].ID == rows[0].ID || bobList.Notifications[0].ID == rows[1].ID || bobList.Notifications[0].ID == rows[2].ID {
		t.Fatalf("bob list leaked alice row: %+v", bobList.Notifications[0])
	}

	// 空列表必须输出 [] 而非 null。
	status, body = doRequest(t, srv, http.MethodGet, "/api/user/notifications", carolTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	var rawEmpty struct {
		Notifications json.RawMessage `json:"notifications"`
	}
	if err := json.Unmarshal(body, &rawEmpty); err != nil {
		t.Fatalf("decode empty list: %v, body: %s", err, body)
	}
	if string(rawEmpty.Notifications) != "[]" {
		t.Fatalf("empty notifications = %s, want []", rawEmpty.Notifications)
	}
}

func TestNotificationsMarkReadOwnershipAndIdempotency(t *testing.T) {
	srv, store := newTestServer(t)
	alice, aliceTok := seedUser(t, store, "alice", model.RoleUser, 0, true)
	bob, bobTok := seedUser(t, store, "bob", model.RoleUser, 0, true)

	base := time.Now().UTC()
	rows := []model.Notification{
		{UserID: alice, Type: "alert.triggered", Title: "alice-1", Body: "b", EmailStatus: model.NotificationEmailPending, CreatedAt: base},
		{UserID: bob, Type: "alert.triggered", Title: "bob-1", Body: "b", EmailStatus: model.NotificationEmailPending, CreatedAt: base.Add(time.Second)},
	}
	if err := store.CreateNotifications(context.Background(), rows); err != nil {
		t.Fatalf("create notifications: %v", err)
	}

	path := "/api/user/notifications/" + itoa(rows[0].ID) + "/read"
	status, body := doRequest(t, srv, http.MethodPost, path, aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	first := mustDecode[notificationResp](t, body)
	if first.ReadAt == nil {
		t.Fatalf("read_at = nil, want non-nil")
	}
	status, body = doRequest(t, srv, http.MethodPost, path, aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	second := mustDecode[notificationResp](t, body)
	if second.ReadAt == nil || !second.ReadAt.Equal(*first.ReadAt) {
		t.Fatalf("read_at after second call = %v, want %v", second.ReadAt, first.ReadAt)
	}

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/notifications/"+itoa(rows[1].ID)+"/read", aliceTok, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := notificationErrorMessage(t, body); msg != "notification not found" {
		t.Fatalf("other user's notification message = %q, want notification not found", msg)
	}

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/notifications/99999/read", aliceTok, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	if msg := notificationErrorMessage(t, body); msg != "notification not found" {
		t.Fatalf("missing notification message = %q, want notification not found", msg)
	}

	status, body = doRequest(t, srv, http.MethodPost, "/api/user/notifications/abc/read", aliceTok, nil)
	assertStatus(t, status, http.StatusBadRequest, body)
	if msg := notificationErrorMessage(t, body); msg != "invalid notification id" {
		t.Fatalf("invalid id message = %q, want invalid notification id", msg)
	}

	status, body = doRequest(t, srv, http.MethodPost, path, "", nil)
	assertStatus(t, status, http.StatusUnauthorized, body)

	// 再写一条未读，验证 read-all 只更新本人的未读行。
	extra := []model.Notification{
		{UserID: alice, Type: "alert.triggered", Title: "alice-2", Body: "b", EmailStatus: model.NotificationEmailPending, CreatedAt: base.Add(2 * time.Second)},
	}
	if err := store.CreateNotifications(context.Background(), extra); err != nil {
		t.Fatalf("create extra notification: %v", err)
	}
	status, body = doRequest(t, srv, http.MethodPost, "/api/user/notifications/read-all", aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[map[string]int64](t, body); got["updated"] != 1 {
		t.Fatalf("read-all updated = %d, want 1", got["updated"])
	}
	status, body = doRequest(t, srv, http.MethodPost, "/api/user/notifications/read-all", aliceTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[map[string]int64](t, body); got["updated"] != 0 {
		t.Fatalf("second read-all updated = %d, want 0", got["updated"])
	}
	if n, err := store.CountUnreadNotifications(context.Background(), bob); err != nil || n != 1 {
		t.Fatalf("bob unread after alice read-all = (%d,%v), want (1,nil)", n, err)
	}
	status, body = doRequest(t, srv, http.MethodPost, "/api/user/notifications/read-all", bobTok, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[map[string]int64](t, body); got["updated"] != 1 {
		t.Fatalf("bob read-all updated = %d, want 1", got["updated"])
	}
}
