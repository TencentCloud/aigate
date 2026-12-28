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

package notify_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/notify"
	"aigate/internal/provider"
)

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

// newStore 建一个隔离的临时 SQLite 库并完成建表。
func newStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "notify-test.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

var seedSeq atomic.Int64

// seedUser 创建一个测试用户；email 为空串表示无邮箱，禁用需建后定向更新。
func seedUser(t *testing.T, store *model.Store, email, role string, enabled bool) uint {
	t.Helper()
	u := &model.User{
		Username: fmt.Sprintf("user-%d", seedSeq.Add(1)),
		Role:     role,
		Enabled:  true,
	}
	if email != "" {
		u.Email = &email
	}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user %q: %v", email, err)
	}
	if !enabled {
		// enabled 有 default 标签，false 无法直接 Create 落库，需定向更新。
		if _, err := store.UpdateUser(context.Background(), u.ID, map[string]any{"enabled": false}); err != nil {
			t.Fatalf("disable user %q: %v", email, err)
		}
	}
	return u.ID
}

// allowPrivateUpstreams 放行回环假 SMTP 服务器（SSRF 默认严格模式会拦截）。
func allowPrivateUpstreams(t *testing.T) {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
}

// configureSMTP 把测试 SMTP 配置写入设置表。
func configureSMTP(t *testing.T, store *model.Store, host string, port int, security string) {
	t.Helper()
	// 首次读取会创建默认设置行；先建行再更新，避免更新落在不存在的行上被丢弃。
	if _, err := store.GetSettings(context.Background()); err != nil {
		t.Fatalf("ensure settings row: %v", err)
	}
	if _, err := store.UpdateSettings(context.Background(), map[string]any{
		"smtp_host":     host,
		"smtp_port":     port,
		"smtp_from":     "AIGate <no-reply@example.com>",
		"smtp_security": security,
	}); err != nil {
		t.Fatalf("configure smtp: %v", err)
	}
}

func testSMTPConfig(fake *notify.FakeSMTP, security string) *model.SMTPSettings {
	return &model.SMTPSettings{
		Host:     fake.Host,
		Port:     fake.Port,
		From:     "AIGate <no-reply@example.com>",
		Security: security,
	}
}

func validItem() notify.Item {
	return notify.Item{Type: "alert.triggered", Title: "告警", Body: "正文"}
}

func countRows(t *testing.T, store *model.Store, userID uint) int {
	t.Helper()
	n, err := store.CountNotifications(context.Background(), userID, false)
	if err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	return int(n)
}

func waitForNotification(
	t *testing.T,
	store *model.Store,
	userID uint,
	want string,
	timeout time.Duration,
) *model.Notification {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *model.Notification
	for {
		rows, err := store.ListNotifications(context.Background(), userID, false, 1, 0)
		if err == nil && len(rows) == 1 {
			last = &rows[0]
			if rows[0].EmailStatus == want {
				return last
			}
		}
		if time.Now().After(deadline) {
			if last != nil {
				t.Fatalf("notification status = %q (error %q, attempts %d), want %q",
					last.EmailStatus, last.EmailError, last.EmailAttempts, want)
			}
			t.Fatalf("notification for user %d not found within %s", userID, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// 用例
// ---------------------------------------------------------------------------

// TestSendCreatesNotificationAndSkipsMissingEmail 校验站内行落库内容与跳过原因优先级：
// 无邮箱优先标 no recipient email，其次才因 SMTP 未配置标 smtp not configured。
func TestSendCreatesNotificationAndSkipsMissingEmail(t *testing.T) {
	store := newStore(t)
	allowPrivateUpstreams(t)
	adminID := seedUser(t, store, "admin@example.com", model.RoleAdmin, true)
	noMailID := seedUser(t, store, "", model.RoleAdmin, true)
	svc := notify.NewService(store, 0)
	svc.Start()
	t.Cleanup(func() { svc.Stop(context.Background()) })

	item := notify.Item{Type: "alert.triggered", Title: "告警", Body: "正文", Link: "/alerts/1"}
	if err := svc.Send(context.Background(), item, notify.Target{Roles: []string{model.RoleAdmin}}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	adminRows, err := store.ListNotifications(context.Background(), adminID, false, 10, 0)
	if err != nil {
		t.Fatalf("list admin notifications: %v", err)
	}
	if len(adminRows) != 1 {
		t.Fatalf("admin rows = %d, want 1", len(adminRows))
	}
	row := adminRows[0]
	if row.Type != item.Type || row.Title != item.Title || row.Body != item.Body || row.Link != item.Link {
		t.Fatalf("row content = %+v, want item %+v", row, item)
	}
	if row.EmailStatus != model.NotificationEmailSkipped || row.EmailError != "smtp not configured" {
		t.Fatalf("admin row email = (%q, %q), want (skipped, smtp not configured)", row.EmailStatus, row.EmailError)
	}
	if row.EmailAttempts != 0 {
		t.Fatalf("admin row attempts = %d, want 0", row.EmailAttempts)
	}
	if row.ReadAt != nil {
		t.Fatalf("admin row ReadAt = %v, want nil", row.ReadAt)
	}

	noMailRows, err := store.ListNotifications(context.Background(), noMailID, false, 10, 0)
	if err != nil {
		t.Fatalf("list no-mail notifications: %v", err)
	}
	if len(noMailRows) != 1 {
		t.Fatalf("no-mail rows = %d, want 1", len(noMailRows))
	}
	noMail := noMailRows[0]
	if noMail.EmailStatus != model.NotificationEmailSkipped || noMail.EmailError != "no recipient email" {
		t.Fatalf("no-mail row email = (%q, %q), want (skipped, no recipient email)", noMail.EmailStatus, noMail.EmailError)
	}
	if noMail.Title != item.Title || noMail.Body != item.Body || noMail.Type != item.Type {
		t.Fatalf("no-mail row content = %+v, want item %+v", noMail, item)
	}
}

// TestSendValidation 校验写入前的字段校验错误原文，且失败时不写库。
func TestSendValidation(t *testing.T) {
	store := newStore(t)
	userID := seedUser(t, store, "admin@example.com", model.RoleAdmin, true)
	svc := notify.NewService(store, 0)
	t.Cleanup(func() { svc.Stop(context.Background()) })

	cases := []struct {
		name    string
		item    notify.Item
		wantErr string
	}{
		{
			name:    "empty type",
			item:    notify.Item{Type: "  ", Title: "标题", Body: "正文"},
			wantErr: "notification type is required",
		},
		{
			name:    "type too long",
			item:    notify.Item{Type: strings.Repeat("a", 65), Title: "标题", Body: "正文"},
			wantErr: "notification type is too long",
		},
		{
			name:    "empty title",
			item:    notify.Item{Type: "t", Title: " \t ", Body: "正文"},
			wantErr: "notification title is required",
		},
		{
			name:    "title too long",
			item:    notify.Item{Type: "t", Title: strings.Repeat("标", 256), Body: "正文"},
			wantErr: "notification title is too long",
		},
		{
			name:    "empty body",
			item:    notify.Item{Type: "t", Title: "标题", Body: ""},
			wantErr: "notification body is required",
		},
		{
			name:    "body too long",
			item:    notify.Item{Type: "t", Title: "标题", Body: strings.Repeat("a", 32*1024+1)},
			wantErr: "notification body is too long",
		},
		{
			name:    "link protocol relative",
			item:    notify.Item{Type: "t", Title: "标题", Body: "正文", Link: "//evil"},
			wantErr: "notification link must be an internal path",
		},
		{
			name:    "link absolute url",
			item:    notify.Item{Type: "t", Title: "标题", Body: "正文", Link: "http://evil"},
			wantErr: "notification link must be an internal path",
		},
		{
			name:    "link without leading slash",
			item:    notify.Item{Type: "t", Title: "标题", Body: "正文", Link: "relative"},
			wantErr: "notification link must be an internal path",
		},
		{
			name:    "link too long",
			item:    notify.Item{Type: "t", Title: "标题", Body: "正文", Link: "/" + strings.Repeat("a", 512)},
			wantErr: "notification link must be an internal path",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := svc.Send(context.Background(), tc.item, notify.Target{Roles: []string{model.RoleAdmin}})
			if err == nil {
				t.Fatalf("Send error = nil, want %q", tc.wantErr)
			}
			if err.Error() != tc.wantErr {
				t.Fatalf("Send error = %q, want %q", err.Error(), tc.wantErr)
			}
			if got := countRows(t, store, userID); got != 0 {
				t.Fatalf("notifications written = %d, want 0", got)
			}
		})
	}

	t.Run("valid boundary placeholder passes", func(t *testing.T) {
		item := notify.Item{
			Type:  strings.Repeat("t", 64),
			Title: strings.Repeat("标", 255),
			Body:  strings.Repeat("a", 32*1024),
			Link:  "/" + strings.Repeat("l", 511),
		}
		if err := svc.Send(context.Background(), item, notify.Target{Roles: []string{model.RoleAdmin}}); err != nil {
			t.Fatalf("Send valid boundary item: %v", err)
		}
		if got := countRows(t, store, userID); got != 1 {
			t.Fatalf("notifications = %d, want 1", got)
		}
	})
}

// TestRecipientResolutionAndDedup 校验显式用户与角色并集、去重、排除、禁用过滤与非法角色。
func TestRecipientResolutionAndDedup(t *testing.T) {
	t.Run("dedups explicit and role union", func(t *testing.T) {
		store := newStore(t)
		adminA := seedUser(t, store, "a@example.com", model.RoleAdmin, true)
		adminB := seedUser(t, store, "b@example.com", model.RoleAdmin, true)
		disabledAdmin := seedUser(t, store, "d@example.com", model.RoleAdmin, false)
		normal := seedUser(t, store, "n@example.com", model.RoleUser, true)
		svc := notify.NewService(store, 0)
		t.Cleanup(func() { svc.Stop(context.Background()) })

		target := notify.Target{
			UserIDs: []uint{adminA, adminA},
			Roles:   []string{model.RoleAdmin},
		}
		if err := svc.Send(context.Background(), validItem(), target); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if got := countRows(t, store, adminA); got != 1 {
			t.Fatalf("adminA rows = %d, want 1", got)
		}
		if got := countRows(t, store, adminB); got != 1 {
			t.Fatalf("adminB rows = %d, want 1", got)
		}
		if got := countRows(t, store, disabledAdmin); got != 0 {
			t.Fatalf("disabled admin rows = %d, want 0", got)
		}
		if got := countRows(t, store, normal); got != 0 {
			t.Fatalf("normal user rows = %d, want 0", got)
		}
	})

	t.Run("excludes users", func(t *testing.T) {
		store := newStore(t)
		adminA := seedUser(t, store, "a@example.com", model.RoleAdmin, true)
		adminB := seedUser(t, store, "b@example.com", model.RoleAdmin, true)
		svc := notify.NewService(store, 0)
		t.Cleanup(func() { svc.Stop(context.Background()) })

		target := notify.Target{
			UserIDs:        []uint{adminA, adminB},
			ExcludeUserIDs: []uint{adminB},
		}
		if err := svc.Send(context.Background(), validItem(), target); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if got := countRows(t, store, adminA); got != 1 {
			t.Fatalf("adminA rows = %d, want 1", got)
		}
		if got := countRows(t, store, adminB); got != 0 {
			t.Fatalf("excluded adminB rows = %d, want 0", got)
		}
	})

	t.Run("disabled explicit user gets no row", func(t *testing.T) {
		store := newStore(t)
		disabled := seedUser(t, store, "d@example.com", model.RoleUser, false)
		svc := notify.NewService(store, 0)
		t.Cleanup(func() { svc.Stop(context.Background()) })

		if err := svc.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{disabled}}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if got := countRows(t, store, disabled); got != 0 {
			t.Fatalf("disabled user rows = %d, want 0", got)
		}
	})

	t.Run("explicit enabled non-admin user is notified", func(t *testing.T) {
		store := newStore(t)
		normal := seedUser(t, store, "n@example.com", model.RoleUser, true)
		svc := notify.NewService(store, 0)
		t.Cleanup(func() { svc.Stop(context.Background()) })

		if err := svc.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{normal}}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if got := countRows(t, store, normal); got != 1 {
			t.Fatalf("normal user rows = %d, want 1", got)
		}
	})

	t.Run("unsupported role", func(t *testing.T) {
		store := newStore(t)
		admin := seedUser(t, store, "a@example.com", model.RoleAdmin, true)
		svc := notify.NewService(store, 0)
		t.Cleanup(func() { svc.Stop(context.Background()) })

		for _, roles := range [][]string{
			{"viewer"},
			{model.RoleAdmin, "viewer"},
		} {
			err := svc.Send(context.Background(), validItem(), notify.Target{Roles: roles})
			if err == nil {
				t.Fatalf("Send roles %v error = nil, want unsupported role", roles)
			}
			if err.Error() != "unsupported notification role: viewer" {
				t.Fatalf("Send roles %v error = %q", roles, err.Error())
			}
		}
		if got := countRows(t, store, admin); got != 0 {
			t.Fatalf("rows after unsupported role = %d, want 0", got)
		}
	})
}

// TestSendEmailSuccessAndRetry 覆盖排队发送成功、首次 DATA 失败后重试成功、恒失败重试耗尽。
func TestSendEmailSuccessAndRetry(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		store := newStore(t)
		allowPrivateUpstreams(t)
		fake := notify.StartFakeSMTP(t, notify.FakeSMTPOptions{})
		configureSMTP(t, store, fake.Host, fake.Port, "none")
		userID := seedUser(t, store, "admin@example.com", model.RoleAdmin, true)
		svc := notify.NewService(store, 0)
		svc.Start()
		t.Cleanup(func() { svc.Stop(context.Background()) })

		if err := svc.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{userID}}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		n := waitForNotification(t, store, userID, model.NotificationEmailSent, 10*time.Second)
		if n.EmailAttempts != 1 {
			t.Fatalf("attempts = %d, want 1", n.EmailAttempts)
		}
		if n.EmailError != "" {
			t.Fatalf("email error = %q, want empty", n.EmailError)
		}
		if msgs := fake.Messages(); len(msgs) != 1 {
			t.Fatalf("received messages = %d, want 1", len(msgs))
		}
	})

	t.Run("retry after data failure", func(t *testing.T) {
		store := newStore(t)
		allowPrivateUpstreams(t)
		fake := notify.StartFakeSMTP(t, notify.FakeSMTPOptions{FailDataCount: 1})
		configureSMTP(t, store, fake.Host, fake.Port, "none")
		userID := seedUser(t, store, "admin@example.com", model.RoleAdmin, true)
		svc := notify.NewService(store, 0)
		svc.Start()
		t.Cleanup(func() { svc.Stop(context.Background()) })

		if err := svc.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{userID}}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		n := waitForNotification(t, store, userID, model.NotificationEmailSent, 20*time.Second)
		if n.EmailAttempts != 2 {
			t.Fatalf("attempts = %d, want 2", n.EmailAttempts)
		}
		if n.EmailError != "" {
			t.Fatalf("email error = %q, want empty", n.EmailError)
		}
		if msgs := fake.Messages(); len(msgs) != 1 {
			t.Fatalf("received messages = %d, want 1", len(msgs))
		}
	})

	t.Run("retry exhausted", func(t *testing.T) {
		store := newStore(t)
		allowPrivateUpstreams(t)
		fake := notify.StartFakeSMTP(t, notify.FakeSMTPOptions{AlwaysFailData: true})
		configureSMTP(t, store, fake.Host, fake.Port, "none")
		userID := seedUser(t, store, "admin@example.com", model.RoleAdmin, true)
		svc := notify.NewService(store, 0)
		svc.Start()
		t.Cleanup(func() { svc.Stop(context.Background()) })

		if err := svc.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{userID}}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		n := waitForNotification(t, store, userID, model.NotificationEmailFailed, 30*time.Second)
		if n.EmailAttempts != 3 {
			t.Fatalf("attempts = %d, want 3", n.EmailAttempts)
		}
		if n.EmailError == "" {
			t.Fatal("email error is empty, want last error summary")
		}
		if len([]rune(n.EmailError)) > 500 {
			t.Fatalf("email error runes = %d, want <= 500", len([]rune(n.EmailError)))
		}
		if msgs := fake.Messages(); len(msgs) != 0 {
			t.Fatalf("received messages = %d, want 0", len(msgs))
		}
	})
}

// TestSendTestEmail 覆盖测试邮件的未配置、配置校验、非法收件人与固定主题正文。
func TestSendTestEmail(t *testing.T) {
	ctx := context.Background()

	t.Run("not configured", func(t *testing.T) {
		cfg := &model.SMTPSettings{Security: "none"}
		err := notify.SendTestEmail(ctx, cfg, "user@example.com")
		if !errors.Is(err, notify.ErrSMTPNotConfigured) {
			t.Fatalf("SendTestEmail error = %v, want ErrSMTPNotConfigured", err)
		}
	})

	t.Run("invalid config", func(t *testing.T) {
		cfg := &model.SMTPSettings{
			Host:     "smtp.example.com",
			Port:     587,
			From:     "AIGate <no-reply@example.com>",
			Security: "invalid",
		}
		err := notify.SendTestEmail(ctx, cfg, "user@example.com")
		if err == nil || err.Error() != "smtp_security must be one of none, starttls, tls" {
			t.Fatalf("SendTestEmail error = %v, want smtp_security validation error", err)
		}
	})

	t.Run("invalid recipient", func(t *testing.T) {
		allowPrivateUpstreams(t)
		fake := notify.StartFakeSMTP(t, notify.FakeSMTPOptions{})
		cfg := testSMTPConfig(fake, "none")
		for _, to := range []string{
			"not-an-email",
			"user@example.com\r\nBcc: evil@example.com",
			"user@example.com\nBcc: evil@example.com",
		} {
			err := notify.SendTestEmail(ctx, cfg, to)
			if err == nil || err.Error() != "invalid email address" {
				t.Fatalf("SendTestEmail(to=%q) error = %v, want invalid email address", to, err)
			}
		}
		if msgs := fake.Messages(); len(msgs) != 0 {
			t.Fatalf("received messages = %d, want 0", len(msgs))
		}
	})

	t.Run("sends fixed test message", func(t *testing.T) {
		allowPrivateUpstreams(t)
		fake := notify.StartFakeSMTP(t, notify.FakeSMTPOptions{})
		cfg := testSMTPConfig(fake, "none")
		if err := notify.SendTestEmail(ctx, cfg, "user@example.com"); err != nil {
			t.Fatalf("SendTestEmail: %v", err)
		}
		msgs := fake.Messages()
		if len(msgs) != 1 {
			t.Fatalf("received messages = %d, want 1", len(msgs))
		}
		msg := msgs[0]
		if msg.Subject != "[AIGate] 测试邮件" {
			t.Fatalf("subject = %q, want %q", msg.Subject, "[AIGate] 测试邮件")
		}
		const wantBody = "这是一封来自 AIGate 的测试邮件，用于验证邮件通知配置。"
		if msg.Body != wantBody {
			t.Fatalf("body = %q, want %q", msg.Body, wantBody)
		}
		if got := msg.Header.Get("To"); got != "user@example.com" {
			t.Fatalf("To header = %q, want user@example.com", got)
		}
	})
}

// TestDefaultSend 校验包级默认实例未设置时 no-op 返回 nil，设置后按默认实例发送。
func TestDefaultSend(t *testing.T) {
	notify.SetDefault(nil)
	t.Cleanup(func() { notify.SetDefault(nil) })
	store := newStore(t)
	userID := seedUser(t, store, "admin@example.com", model.RoleAdmin, true)

	if err := notify.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{userID}}); err != nil {
		t.Fatalf("Send with no default instance: %v", err)
	}
	if got := countRows(t, store, userID); got != 0 {
		t.Fatalf("rows with no default instance = %d, want 0", got)
	}

	svc := notify.NewService(store, 0)
	svc.Start()
	t.Cleanup(func() { svc.Stop(context.Background()) })
	notify.SetDefault(svc)
	if err := notify.Send(context.Background(), validItem(), notify.Target{UserIDs: []uint{userID}}); err != nil {
		t.Fatalf("Send with default instance: %v", err)
	}
	if got := countRows(t, store, userID); got != 1 {
		t.Fatalf("rows with default instance = %d, want 1", got)
	}
}
