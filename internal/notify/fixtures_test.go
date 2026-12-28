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

package notify

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// newNotifStore 建一个隔离的临时 SQLite 库并完成建表。
func newNotifStore(t *testing.T) *model.Store {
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

// seedNotifUser 创建一个测试用户（email 为空串时 Email 置 nil；禁用需建后定向更新）。
func seedNotifUser(t *testing.T, store *model.Store, email, role string, enabled bool) uint {
	t.Helper()
	u := &model.User{Username: "u-" + email, Role: role, Enabled: true}
	if email != "" {
		u.Email = &email
	}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user %q: %v", email, err)
	}
	if !enabled {
		// enabled 带 default 标签，false 无法直接经 Create 落库，需定向更新。
		if _, err := store.UpdateUser(context.Background(), u.ID, map[string]any{"enabled": false}); err != nil {
			t.Fatalf("disable user %q: %v", email, err)
		}
	}
	return u.ID
}

// allowPrivateSMTP 放行回环假 SMTP 服务器（SSRF 默认严格模式会拦截）。
func allowPrivateSMTP(t *testing.T) {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
}

// configureNotifSMTPHost 把测试 SMTP 配置写入设置表。
func configureNotifSMTPHost(t *testing.T, store *model.Store, host string, port int, security string) {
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

// configureNotifSMTP 以假 SMTP 服务器的当地地址写入可发送配置。
func configureNotifSMTP(t *testing.T, store *model.Store, fake *FakeSMTP, security string) {
	t.Helper()
	configureNotifSMTPHost(t, store, fake.Host, fake.Port, security)
}

// listNotifRows 列出某用户的全部通知（按创建时间倒序）。
func listNotifRows(t *testing.T, store *model.Store, userID uint) []model.Notification {
	t.Helper()
	rows, err := store.ListNotifications(context.Background(), userID, false, 100, 0)
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	return rows
}

// waitForCondition 轮询 cond 直到为真或超时。
func waitForCondition(t *testing.T, desc string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: condition not met within %s", desc, timeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitNotifStatus 轮询某用户最新一条通知，直到邮件状态等于 want。
func waitNotifStatus(t *testing.T, store *model.Store, userID uint, want string, timeout time.Duration) model.Notification {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last model.Notification
	found := false
	for {
		rows := listNotifRows(t, store, userID)
		if len(rows) > 0 {
			last = rows[0]
			found = true
			if last.EmailStatus == want {
				return last
			}
		}
		if time.Now().After(deadline) {
			if found {
				t.Fatalf("notification status = %q (error %q, attempts %d), want %q",
					last.EmailStatus, last.EmailError, last.EmailAttempts, want)
			}
			t.Fatalf("notification for user %d not found within %s", userID, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
