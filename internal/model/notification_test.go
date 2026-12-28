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

package model_test

import (
	"strings"
	"testing"
	"time"

	"aigate/internal/crypto"
	"aigate/internal/model"
)

// TestNotificationStoreCRUD 覆盖通知行的批量创建、分页/未读过滤、已读标记幂等、
// 全部已读、邮件状态更新（错误按 rune 截断）与按保留期物理删除。
func TestNotificationStoreCRUD(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().Add(-time.Hour)
	rows := []model.Notification{
		{UserID: 1, Type: "alert.triggered", Title: "t1", Body: "b1", Link: "/a", EmailStatus: model.NotificationEmailPending, CreatedAt: now},
		{UserID: 1, Type: "alert.triggered", Title: "t2", Body: "b2", EmailStatus: model.NotificationEmailPending, CreatedAt: now.Add(time.Second)},
		{UserID: 2, Type: "alert.triggered", Title: "t3", Body: "b3", EmailStatus: model.NotificationEmailPending, CreatedAt: now.Add(2 * time.Second)},
	}
	if err := store.CreateNotifications(ctx, rows); err != nil {
		t.Fatalf("CreateNotifications: %v", err)
	}
	for i := range rows {
		if rows[i].ID == 0 {
			t.Fatalf("row %d ID not backfilled after CreateNotifications", i)
		}
	}

	// 1) 列表按 created_at DESC, id DESC 排序、按用户与未读过滤、分页。
	page1, err := store.ListNotifications(ctx, 1, false, 1, 0)
	if err != nil {
		t.Fatalf("ListNotifications(page1): %v", err)
	}
	if len(page1) != 1 || page1[0].ID != rows[1].ID {
		t.Fatalf("ListNotifications(1,false,1,0) = %+v, want only latest user-1 row t2", page1)
	}
	page2, err := store.ListNotifications(ctx, 1, false, 1, 1)
	if err != nil {
		t.Fatalf("ListNotifications(page2): %v", err)
	}
	if len(page2) != 1 || page2[0].ID != rows[0].ID {
		t.Fatalf("ListNotifications(1,false,1,1) = %+v, want older user-1 row t1", page2)
	}
	unread, err := store.ListNotifications(ctx, 1, true, 10, 0)
	if err != nil {
		t.Fatalf("ListNotifications(unread): %v", err)
	}
	if len(unread) != 2 || unread[0].ID != rows[1].ID || unread[1].ID != rows[0].ID {
		t.Fatalf("ListNotifications(1,true,10,0) = %+v, want 2 rows ordered t2,t1", unread)
	}
	if n, err := store.CountNotifications(ctx, 1, false); err != nil || n != 2 {
		t.Fatalf("CountNotifications(1,false) = (%d,%v), want (2,nil)", n, err)
	}
	if n, err := store.CountNotifications(ctx, 1, true); err != nil || n != 2 {
		t.Fatalf("CountNotifications(1,true) = (%d,%v), want (2,nil)", n, err)
	}
	if n, err := store.CountUnreadNotifications(ctx, 1); err != nil || n != 2 {
		t.Fatalf("CountUnreadNotifications(1) = (%d,%v), want (2,nil)", n, err)
	}
	if n, err := store.CountNotifications(ctx, 2, false); err != nil || n != 1 {
		t.Fatalf("CountNotifications(2,false) = (%d,%v), want (1,nil)", n, err)
	}

	// 2) 标记单条已读：首次写入 ReadAt，重复调用保持原 ReadAt；越权与不存在均 IsNotFound。
	readAt := now.Add(time.Minute)
	marked, err := store.MarkNotificationRead(ctx, 1, rows[0].ID, readAt)
	if err != nil {
		t.Fatalf("MarkNotificationRead: %v", err)
	}
	if marked.ReadAt == nil || !marked.ReadAt.Equal(readAt) {
		t.Fatalf("MarkNotificationRead ReadAt = %v, want %v", marked.ReadAt, readAt)
	}
	again, err := store.MarkNotificationRead(ctx, 1, rows[0].ID, readAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("MarkNotificationRead(again): %v", err)
	}
	if again.ReadAt == nil || !again.ReadAt.Equal(readAt) {
		t.Fatalf("MarkNotificationRead(again) ReadAt = %v, want unchanged %v", again.ReadAt, readAt)
	}
	if _, err := store.MarkNotificationRead(ctx, 2, rows[0].ID, readAt); !model.IsNotFound(err) {
		t.Fatalf("MarkNotificationRead(other user) err = %v, want not found", err)
	}
	if _, err := store.MarkNotificationRead(ctx, 1, 999999, readAt); !model.IsNotFound(err) {
		t.Fatalf("MarkNotificationRead(missing) err = %v, want not found", err)
	}
	if n, err := store.CountUnreadNotifications(ctx, 2); err != nil || n != 1 {
		t.Fatalf("user 2 unread after cross-user mark = (%d,%v), want (1,nil)", n, err)
	}

	// 3) 全部已读只更新该用户未读行；重复调用返回 0。
	affected, err := store.MarkAllNotificationsRead(ctx, 1, readAt)
	if err != nil {
		t.Fatalf("MarkAllNotificationsRead: %v", err)
	}
	if affected != 1 {
		t.Fatalf("MarkAllNotificationsRead affected = %d, want 1", affected)
	}
	if n, err := store.CountUnreadNotifications(ctx, 2); err != nil || n != 1 {
		t.Fatalf("user 2 unread after MarkAllNotificationsRead(1) = (%d,%v), want (1,nil)", n, err)
	}
	if affected, err := store.MarkAllNotificationsRead(ctx, 1, readAt); err != nil || affected != 0 {
		t.Fatalf("MarkAllNotificationsRead(second) = (%d,%v), want (0,nil)", affected, err)
	}

	// 4) 邮件状态更新：EmailError 按 rune 截断到 500，Attempts 与 Status 落库；空 errMsg 可清空。
	if err := store.UpdateNotificationEmail(ctx, rows[0].ID, model.NotificationEmailFailed, strings.Repeat("x", 600), 3); err != nil {
		t.Fatalf("UpdateNotificationEmail: %v", err)
	}
	got, err := store.GetNotificationByID(ctx, rows[0].ID)
	if err != nil {
		t.Fatalf("GetNotificationByID: %v", err)
	}
	if len([]rune(got.EmailError)) != 500 {
		t.Fatalf("EmailError rune length = %d, want 500", len([]rune(got.EmailError)))
	}
	if got.EmailStatus != model.NotificationEmailFailed || got.EmailAttempts != 3 {
		t.Fatalf("email state = (%q,%d), want (failed,3)", got.EmailStatus, got.EmailAttempts)
	}
	if err := store.UpdateNotificationEmail(ctx, rows[0].ID, model.NotificationEmailFailed, strings.Repeat("错", 501), 4); err != nil {
		t.Fatalf("UpdateNotificationEmail(multibyte): %v", err)
	}
	got, err = store.GetNotificationByID(ctx, rows[0].ID)
	if err != nil {
		t.Fatalf("GetNotificationByID(multibyte): %v", err)
	}
	if len([]rune(got.EmailError)) != 500 || len(got.EmailError) != 1500 {
		t.Fatalf("multibyte EmailError runes=%d bytes=%d, want 500 runes / 1500 bytes", len([]rune(got.EmailError)), len(got.EmailError))
	}
	if err := store.UpdateNotificationEmail(ctx, rows[0].ID, model.NotificationEmailSent, "", 1); err != nil {
		t.Fatalf("UpdateNotificationEmail(clear): %v", err)
	}
	got, err = store.GetNotificationByID(ctx, rows[0].ID)
	if err != nil {
		t.Fatalf("GetNotificationByID(clear): %v", err)
	}
	if got.EmailError != "" || got.EmailStatus != model.NotificationEmailSent || got.EmailAttempts != 1 {
		t.Fatalf("cleared email state = (%q,%q,%d), want (sent,\"\",1)", got.EmailStatus, got.EmailError, got.EmailAttempts)
	}

	// 5) 保留期清理：物理删除 created_at < cutoff 的行（t1 恰好早于 cutoff，t2 等于 cutoff 保留）。
	deleted, err := store.DeleteNotificationsBefore(ctx, now.Add(time.Second))
	if err != nil {
		t.Fatalf("DeleteNotificationsBefore: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("DeleteNotificationsBefore deleted = %d, want 1", deleted)
	}
	if _, err := store.GetNotificationByID(ctx, rows[0].ID); !model.IsNotFound(err) {
		t.Fatalf("deleted row still readable: %v", err)
	}
	remainingUser1, err := store.ListNotifications(ctx, 1, false, 10, 0)
	if err != nil {
		t.Fatalf("ListNotifications(after delete): %v", err)
	}
	if len(remainingUser1) != 1 || remainingUser1[0].ID != rows[1].ID {
		t.Fatalf("user 1 rows after delete = %+v, want only t2", remainingUser1)
	}
	remainingUser2, err := store.ListNotifications(ctx, 2, false, 10, 0)
	if err != nil {
		t.Fatalf("ListNotifications(user2 after delete): %v", err)
	}
	if len(remainingUser2) != 1 || remainingUser2[0].ID != rows[2].ID {
		t.Fatalf("user 2 rows after delete = %+v, want only t3", remainingUser2)
	}
}

// TestNotificationRecipientHelpers 覆盖按角色/按 ID 查询启用用户（禁用、软删与非目标角色被过滤）。
func TestNotificationRecipientHelpers(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	adminOn := &model.User{Username: "admin-on", Role: model.RoleAdmin}
	groupAdminOn := &model.User{Username: "group-admin-on", Role: model.RoleGroupAdmin}
	plainOn := &model.User{Username: "plain-on"}
	adminOff := &model.User{Username: "admin-off", Role: model.RoleAdmin}
	adminGone := &model.User{Username: "admin-gone", Role: model.RoleAdmin}
	for _, u := range []*model.User{adminOn, groupAdminOn, plainOn, adminOff, adminGone} {
		if err := store.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}
	if _, err := store.UpdateUser(ctx, adminOff.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable admin-off: %v", err)
	}
	if err := store.DeleteUser(ctx, adminGone.ID); err != nil {
		t.Fatalf("DeleteUser(admin-gone): %v", err)
	}

	admins, err := store.ListEnabledUsersByRole(ctx, model.RoleAdmin)
	if err != nil {
		t.Fatalf("ListEnabledUsersByRole: %v", err)
	}
	if len(admins) != 1 || admins[0].ID != adminOn.ID {
		t.Fatalf("ListEnabledUsersByRole(admin) = %+v, want only enabled admin %d", admins, adminOn.ID)
	}

	byIDs, err := store.ListEnabledUsersByIDs(ctx, []uint{
		adminOn.ID, adminOff.ID, adminGone.ID, plainOn.ID, 999999,
	})
	if err != nil {
		t.Fatalf("ListEnabledUsersByIDs: %v", err)
	}
	if len(byIDs) != 2 {
		t.Fatalf("ListEnabledUsersByIDs = %+v, want 2 enabled users", byIDs)
	}
	gotIDs := map[uint]bool{}
	for _, u := range byIDs {
		gotIDs[u.ID] = true
	}
	if !gotIDs[adminOn.ID] || !gotIDs[plainOn.ID] {
		t.Fatalf("ListEnabledUsersByIDs ids = %v, want %d and %d", gotIDs, adminOn.ID, plainOn.ID)
	}

	empty, err := store.ListEnabledUsersByIDs(ctx, nil)
	if err != nil {
		t.Fatalf("ListEnabledUsersByIDs(nil): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("ListEnabledUsersByIDs(nil) = %+v, want empty", empty)
	}
}

// TestSMTPSettingsAndReencrypt 覆盖设置行的 SMTP 默认值、读写解密、
// ReencryptSecrets 对 settings.smtp_password 的明文→密文迁移与幂等，以及解密失败包装。
func TestSMTPSettingsAndReencrypt(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	ctx := testCtx()

	// 首次读取默认行：smtp_security 默认 starttls，其余 SMTP 字段为空/0。
	st, err := store.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if st.SMTPSecurity != "starttls" || st.SMTPHost != "" || st.SMTPPort != 0 ||
		st.SMTPUsername != "" || st.SMTPPassword != "" || st.SMTPFrom != "" || st.PublicBaseURL != "" {
		t.Fatalf("default settings SMTP fields = %+v, want security=starttls and other fields zero", st)
	}
	smtp, err := store.GetSMTPSettings(ctx)
	if err != nil {
		t.Fatalf("GetSMTPSettings(default): %v", err)
	}
	if smtp.Security != "starttls" || smtp.Host != "" || smtp.Port != 0 ||
		smtp.Username != "" || smtp.Password != "" || smtp.From != "" || smtp.PublicBaseURL != "" {
		t.Fatalf("default SMTPSettings = %+v, want security=starttls and other fields zero", smtp)
	}

	// 未配置主密钥时写入：密码以明文落库，读取返回明文。
	if _, err := store.UpdateSettings(ctx, map[string]any{
		"smtp_host":       "smtp.example.com",
		"smtp_port":       587,
		"smtp_username":   "notify@example.com",
		"smtp_password":   "secret",
		"smtp_from":       "AIGate <notify@example.com>",
		"smtp_security":   "tls",
		"public_base_url": "https://aigate.example.com",
	}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	smtp, err = store.GetSMTPSettings(ctx)
	if err != nil {
		t.Fatalf("GetSMTPSettings: %v", err)
	}
	if smtp.Host != "smtp.example.com" || smtp.Port != 587 || smtp.Username != "notify@example.com" ||
		smtp.Password != "secret" || smtp.From != "AIGate <notify@example.com>" ||
		smtp.Security != "tls" || smtp.PublicBaseURL != "https://aigate.example.com" {
		t.Fatalf("SMTPSettings = %+v, want configured values with plaintext password", smtp)
	}
	db := openReadDB(t, dsn)
	var raw model.Setting
	if err := db.First(&raw, 1).Error; err != nil {
		t.Fatalf("read raw settings row: %v", err)
	}
	if raw.SMTPPassword != "secret" {
		t.Fatalf("raw smtp_password = %q, want plaintext before master key configured", raw.SMTPPassword)
	}

	// 配置主密钥后重加密：settings.smtp_password 由明文迁移为密文，读侧仍得明文。
	withMasterKey(t, testMasterKey)
	migrated, skipped, failed, err := model.ReencryptSecrets(ctx, store)
	if err != nil {
		t.Fatalf("ReencryptSecrets: %v", err)
	}
	if migrated != 1 || skipped != 0 || failed != 0 {
		t.Fatalf("first run stats = (migrated=%d skipped=%d failed=%d), want (1,0,0)", migrated, skipped, failed)
	}
	if err := db.First(&raw, 1).Error; err != nil {
		t.Fatalf("re-read raw settings row: %v", err)
	}
	if !strings.HasPrefix(raw.SMTPPassword, crypto.CiphertextPrefixV2) {
		t.Fatalf("smtp_password not encrypted after migration: %q", raw.SMTPPassword)
	}
	smtp, err = store.GetSMTPSettings(ctx)
	if err != nil {
		t.Fatalf("GetSMTPSettings(after migrate): %v", err)
	}
	if smtp.Password != "secret" {
		t.Fatalf("SMTPSettings.Password after migrate = %q, want secret", smtp.Password)
	}

	// 重跑幂等：该行计入 skipped。
	migrated, skipped, failed, err = model.ReencryptSecrets(ctx, store)
	if err != nil {
		t.Fatalf("ReencryptSecrets(second): %v", err)
	}
	if migrated != 0 || skipped != 1 || failed != 0 {
		t.Fatalf("second run stats = (migrated=%d skipped=%d failed=%d), want (0,1,0)", migrated, skipped, failed)
	}

	// 解密失败时包装错误（主密钥不可用时无法读取密文密码）。
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("disable master key: %v", err)
	}
	if _, err := store.GetSMTPSettings(ctx); err == nil || !strings.Contains(err.Error(), "open smtp password") {
		t.Fatalf("GetSMTPSettings without master key err = %v, want wrapped open smtp password error", err)
	}
}
