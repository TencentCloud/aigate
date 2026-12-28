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

package dto

import (
	"testing"
	"time"

	"aigate/internal/model"
)

// TestToNotificationResponseNormalizesUTC 校验 created_at 与 read_at 统一按 UTC 输出。
func TestToNotificationResponseNormalizesUTC(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	created := time.Date(2026, 12, 25, 10, 0, 0, 0, loc)
	read := time.Date(2026, 12, 25, 11, 0, 0, 0, loc)

	got := ToNotificationResponse(model.Notification{
		ID: 7, Type: "alert.triggered", Title: "标题", Body: "正文", Link: "/a",
		CreatedAt: created, ReadAt: &read,
	})
	if got.CreatedAt.Location() != time.UTC || !got.CreatedAt.Equal(created) {
		t.Errorf("created_at = %v (loc %v), want UTC instant %v", got.CreatedAt, got.CreatedAt.Location(), created)
	}
	if got.ReadAt == nil || got.ReadAt.Location() != time.UTC || !got.ReadAt.Equal(read) {
		t.Errorf("read_at = %v, want UTC instant %v", got.ReadAt, read)
	}

	unread := ToNotificationResponse(model.Notification{CreatedAt: created})
	if unread.ReadAt != nil {
		t.Errorf("unread read_at = %v, want nil", unread.ReadAt)
	}
	if unread.CreatedAt.Location() != time.UTC {
		t.Errorf("unread created_at loc = %v, want UTC", unread.CreatedAt.Location())
	}
}
