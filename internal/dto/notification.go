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

// 站内通知的对外结构：只暴露本人可见字段，不回显邮件状态与归属用户。

package dto

import (
	"time"

	"aigate/internal/model"
)

// NotificationResponse 是站内通知的对外表示。
// ReadAt 为空表示未读；邮件通道状态（email_status/email_error）与 user_id 不对外返回。
type NotificationResponse struct {
	ID        uint       `json:"id"`
	Type      string     `json:"type"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Link      string     `json:"link"`
	ReadAt    *time.Time `json:"read_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// NotificationListResponse 是通知列表响应：Total 按 status 过滤，UnreadCount 始终为本人未读总数。
type NotificationListResponse struct {
	Notifications []NotificationResponse `json:"notifications"`
	Total         int64                  `json:"total"`
	UnreadCount   int64                  `json:"unread_count"`
	Page          int                    `json:"page"`
	PageSize      int                    `json:"page_size"`
}

// ToNotificationResponse 把通知行组装成对外表示。
func ToNotificationResponse(n model.Notification) NotificationResponse {
	var readAt *time.Time
	if n.ReadAt != nil {
		t := n.ReadAt.UTC()
		readAt = &t
	}
	return NotificationResponse{
		ID:        n.ID,
		Type:      n.Type,
		Title:     n.Title,
		Body:      n.Body,
		Link:      n.Link,
		ReadAt:    readAt,
		CreatedAt: n.CreatedAt.UTC(),
	}
}
