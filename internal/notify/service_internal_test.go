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
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// TestQueueFullMarksEmailFailed 校验队列满时站内行保留、恰有一行标 failed 且原因为 email queue full，
// 未入队的行不被写入失败标记之外的状态；Send 仍返回 nil。
func TestQueueFullMarksEmailFailed(t *testing.T) {
	store := newNotifStore(t)
	configureNotifSMTPHost(t, store, "localhost", 2525, "none")
	userA := seedNotifUser(t, store, "a@example.com", model.RoleAdmin, true)
	userB := seedNotifUser(t, store, "b@example.com", model.RoleAdmin, true)

	svc := NewService(store, 0)
	svc.ch = make(chan uint, 1)
	t.Cleanup(func() { svc.Stop(context.Background()) })

	if err := svc.Send(context.Background(), Item{Type: "alert.triggered", Title: "告警", Body: "正文"}, Target{Roles: []string{model.RoleAdmin}}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	rowsA := listNotifRows(t, store, userA)
	rowsB := listNotifRows(t, store, userB)
	rows := append(rowsA, rowsB...)
	if len(rows) != 2 {
		t.Fatalf("notifications = %d, want 2", len(rows))
	}

	failed, pending := 0, 0
	var pendingID uint
	for _, row := range rows {
		switch row.EmailStatus {
		case model.NotificationEmailFailed:
			failed++
			if row.EmailError != "email queue full" {
				t.Fatalf("failed row email error = %q, want email queue full", row.EmailError)
			}
			if row.EmailAttempts != 0 {
				t.Fatalf("failed row attempts = %d, want 0", row.EmailAttempts)
			}
		case model.NotificationEmailPending:
			pending++
			if row.EmailError != "" {
				t.Fatalf("pending row email error = %q, want empty", row.EmailError)
			}
			pendingID = row.ID
		default:
			t.Fatalf("unexpected email status %q (reason %q)", row.EmailStatus, row.EmailError)
		}
	}
	if failed != 1 || pending != 1 {
		t.Fatalf("statuses failed=%d pending=%d, want 1 and 1", failed, pending)
	}
	if len(svc.ch) != 1 {
		t.Fatalf("queue length = %d, want 1", len(svc.ch))
	}
	if queued := <-svc.ch; queued != pendingID {
		t.Fatalf("queued notification id = %d, want pending row id %d", queued, pendingID)
	}
}

// TestDeliverSkipReasons 校验 worker 跳过时原样写入 recipientEmailAddress 返回的原因，
// 区分「无邮箱」与「非法邮箱」。
func TestDeliverSkipReasons(t *testing.T) {
	store := newNotifStore(t)
	noEmailUser := seedNotifUser(t, store, "", model.RoleAdmin, true)
	invalidUser := seedNotifUser(t, store, "not-an-address", model.RoleAdmin, true)
	now := time.Now()
	rows := []model.Notification{
		{UserID: noEmailUser, Type: "t", Title: "a", Body: "b", EmailStatus: model.NotificationEmailPending, CreatedAt: now, UpdatedAt: now},
		{UserID: invalidUser, Type: "t", Title: "a", Body: "b", EmailStatus: model.NotificationEmailPending, CreatedAt: now, UpdatedAt: now},
	}
	if err := store.CreateNotifications(context.Background(), rows); err != nil {
		t.Fatalf("CreateNotifications: %v", err)
	}
	svc := NewService(store, 0)
	svc.deliver(rows[0].ID)
	svc.deliver(rows[1].ID)

	gotNoEmail, err := store.GetNotificationByID(context.Background(), rows[0].ID)
	if err != nil {
		t.Fatalf("GetNotificationByID(no email): %v", err)
	}
	if gotNoEmail.EmailStatus != model.NotificationEmailSkipped || gotNoEmail.EmailError != skipNoRecipientEmail {
		t.Errorf("no-email row email = (%q, %q), want (skipped, %q)",
			gotNoEmail.EmailStatus, gotNoEmail.EmailError, skipNoRecipientEmail)
	}
	gotInvalid, err := store.GetNotificationByID(context.Background(), rows[1].ID)
	if err != nil {
		t.Fatalf("GetNotificationByID(invalid email): %v", err)
	}
	if gotInvalid.EmailStatus != model.NotificationEmailSkipped || gotInvalid.EmailError != skipInvalidRecipient {
		t.Errorf("invalid-email row email = (%q, %q), want (skipped, %q)",
			gotInvalid.EmailStatus, gotInvalid.EmailError, skipInvalidRecipient)
	}
}

// TestEnqueueQueueFullIgnoresCanceledContext 校验调用方 ctx 已取消时，队列满仍能把 pending 行标为 failed。
func TestEnqueueQueueFullIgnoresCanceledContext(t *testing.T) {
	store := newNotifStore(t)
	userID := seedNotifUser(t, store, "a@example.com", model.RoleAdmin, true)
	now := time.Now()
	rows := []model.Notification{
		{UserID: userID, Type: "t", Title: "a", Body: "b", EmailStatus: model.NotificationEmailPending, CreatedAt: now, UpdatedAt: now},
	}
	if err := store.CreateNotifications(context.Background(), rows); err != nil {
		t.Fatalf("CreateNotifications: %v", err)
	}
	svc := NewService(store, 0)
	svc.ch = make(chan uint, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.enqueue(ctx, rows[0].ID, userID)

	got, err := store.GetNotificationByID(context.Background(), rows[0].ID)
	if err != nil {
		t.Fatalf("GetNotificationByID: %v", err)
	}
	if got.EmailStatus != model.NotificationEmailFailed || got.EmailError != emailQueueFullReason {
		t.Errorf("row email = (%q, %q), want (failed, %q)",
			got.EmailStatus, got.EmailError, emailQueueFullReason)
	}
}

// TestPruneLoop 校验启动即清理一次、此后按 pruneInterval 周期清理、保留期内行不被删，
// 以及 retention <= 0 时不启动清理。
func TestPruneLoop(t *testing.T) {
	ctx := context.Background()

	t.Run("startup and periodic pruning", func(t *testing.T) {
		store := newNotifStore(t)
		oldTime := time.Now().Add(-2 * time.Hour)
		freshTime := time.Now()
		rows := []model.Notification{
			{UserID: 1, Type: "t", Title: "old", Body: "b", EmailStatus: model.NotificationEmailSkipped, CreatedAt: oldTime, UpdatedAt: oldTime},
			{UserID: 1, Type: "t", Title: "fresh", Body: "b", EmailStatus: model.NotificationEmailSkipped, CreatedAt: freshTime, UpdatedAt: freshTime},
		}
		if err := store.CreateNotifications(ctx, rows); err != nil {
			t.Fatalf("create notifications: %v", err)
		}
		oldID, freshID := rows[0].ID, rows[1].ID

		svc := NewService(store, time.Hour)
		svc.pruneInterval = 10 * time.Millisecond
		svc.Start()
		t.Cleanup(func() { svc.Stop(context.Background()) })

		waitForCondition(t, "old notification pruned on startup", 3*time.Second, func() bool {
			_, err := store.GetNotificationByID(ctx, oldID)
			return err != nil && model.IsNotFound(err)
		})
		if _, err := store.GetNotificationByID(ctx, freshID); err != nil {
			t.Fatalf("fresh notification removed: %v", err)
		}

		// 再插入一条旧行，验证周期 ticker 也会清理（不止启动时执行一次）。
		secondOld := time.Now().Add(-2 * time.Hour)
		more := []model.Notification{
			{UserID: 2, Type: "t", Title: "old2", Body: "b", EmailStatus: model.NotificationEmailSkipped, CreatedAt: secondOld, UpdatedAt: secondOld},
		}
		if err := store.CreateNotifications(ctx, more); err != nil {
			t.Fatalf("create second old notification: %v", err)
		}
		waitForCondition(t, "old notification pruned by ticker", 3*time.Second, func() bool {
			_, err := store.GetNotificationByID(ctx, more[0].ID)
			return err != nil && model.IsNotFound(err)
		})
		if _, err := store.GetNotificationByID(ctx, freshID); err != nil {
			t.Fatalf("fresh notification removed after periodic prune: %v", err)
		}
	})

	t.Run("retention zero disables pruning", func(t *testing.T) {
		store := newNotifStore(t)
		oldTime := time.Now().Add(-2 * time.Hour)
		rows := []model.Notification{
			{UserID: 1, Type: "t", Title: "old", Body: "b", EmailStatus: model.NotificationEmailSkipped, CreatedAt: oldTime, UpdatedAt: oldTime},
		}
		if err := store.CreateNotifications(ctx, rows); err != nil {
			t.Fatalf("create notifications: %v", err)
		}

		svc := NewService(store, 0)
		svc.pruneInterval = 5 * time.Millisecond
		svc.Start()
		t.Cleanup(func() { svc.Stop(context.Background()) })
		time.Sleep(80 * time.Millisecond)

		if _, err := store.GetNotificationByID(ctx, rows[0].ID); err != nil {
			t.Fatalf("old notification removed with retention 0: %v", err)
		}
	})
}

// TestSSRFStrictBlocksPrivateSMTP 校验严格模式下（不允许私网）向回环假 SMTP 发送会在拨号层被拒绝：
// 通知行标 failed 且错误含 SSRF 拒绝原因，假 SMTP 从未收到连接。
func TestSSRFStrictBlocksPrivateSMTP(t *testing.T) {
	provider.SetAllowPrivateUpstreams(false)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })

	store := newNotifStore(t)
	fake := StartFakeSMTP(t, FakeSMTPOptions{})
	configureNotifSMTPHost(t, store, "127.0.0.1", fake.Port, "none")
	userID := seedNotifUser(t, store, "admin@example.com", model.RoleAdmin, true)

	svc := NewService(store, 0)
	svc.maxAttempts = 1
	svc.backoffs = []time.Duration{time.Millisecond}
	svc.timeout = 2 * time.Second
	svc.Start()
	t.Cleanup(func() { svc.Stop(context.Background()) })

	if err := svc.Send(context.Background(), Item{Type: "alert.triggered", Title: "告警", Body: "正文"}, Target{UserIDs: []uint{userID}}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	n := waitNotifStatus(t, store, userID, model.NotificationEmailFailed, 5*time.Second)
	if n.EmailError == "" {
		t.Fatal("email error is empty, want SSRF rejection detail")
	}
	if !strings.Contains(n.EmailError, "target address not allowed") {
		t.Fatalf("email error = %q, want it to contain SSRF rejection", n.EmailError)
	}
	if n.EmailAttempts != 1 {
		t.Fatalf("attempts = %d, want 1", n.EmailAttempts)
	}
	if got := fake.Connections(); got != 0 {
		t.Fatalf("fake smtp accepted %d connections, want 0", got)
	}
	if msgs := fake.Messages(); len(msgs) != 0 {
		t.Fatalf("fake smtp received %d messages, want 0", len(msgs))
	}
}

// TestStartStopIdempotent 校验 Start/Stop 可重复调用且不阻塞。
func TestStartStopIdempotent(t *testing.T) {
	store := newNotifStore(t)
	svc := NewService(store, 0)
	svc.Start()
	svc.Start()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	svc.Stop(ctx)
	svc.Stop(ctx)
}
