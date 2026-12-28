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
	"log/slog"
	"strings"
	"time"

	"aigate/internal/model"
)

// Start 启动邮件 worker（幂等）；retention > 0 时同时启动保留期清理循环。
func (s *Service) Start() {
	s.startOnce.Do(func() {
		s.wg.Add(1)
		go s.loop()
		if s.retention > 0 {
			s.wg.Add(1)
			go s.pruneLoop()
		}
	})
}

// Stop 取消 worker 与清理循环并等待退出（幂等）；等待受传入 ctx 超时约束。
func (s *Service) Stop(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.stopOnce.Do(func() {
		s.cancel()
		done := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
		}
	})
}

// loop 是唯一邮件 consumer：串行消费通知 ID；服务取消时退出（未发完的行保持 pending）。
func (s *Service) loop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case id := <-s.ch:
			if s.ctx.Err() != nil {
				return
			}
			s.deliver(id)
		}
	}
}

// pruneLoop 启动先清理一次，此后每 pruneInterval 清理一次；服务取消时退出。
func (s *Service) pruneLoop() {
	defer s.wg.Done()
	if s.ctx.Err() != nil {
		return
	}
	s.pruneOnce()
	ticker := time.NewTicker(s.pruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.pruneOnce()
		}
	}
}

// pruneOnce 删除创建时间早于「现在 − 保留期」的通知；失败只记 warn。
func (s *Service) pruneOnce() {
	if s.retention <= 0 {
		return
	}
	before := s.now().Add(-s.retention)
	n, err := s.store.DeleteNotificationsBefore(context.Background(), before)
	if err != nil {
		slog.Warn("prune notifications failed", "error", err)
		return
	}
	if n > 0 {
		slog.Info("pruned notifications", "rows", n, "retention", s.retention.String())
	}
}

// deliver 处理单条待发通知：重读收件人与 SMTP 配置，按退避最多发送 maxAttempts 次，
// 并把最终状态 / 错误摘要 / 尝试次数写回通知行。
func (s *Service) deliver(notificationID uint) {
	ctx := context.Background()
	n, err := s.store.GetNotificationByID(ctx, notificationID)
	if err != nil {
		slog.Warn("load notification for email failed, skipping",
			"notification_id", notificationID, "error", err)
		return
	}
	u, err := s.store.GetUserByID(ctx, n.UserID)
	if err != nil || !u.Enabled {
		if err != nil {
			slog.Warn("load notification recipient failed",
				"notification_id", n.ID, "user_id", n.UserID, "error", err)
		}
		s.markSkipped(n.ID, skipRecipientUnavailable)
		return
	}
	toAddr, reason := recipientEmailAddress(*u)
	if reason != "" {
		s.markSkipped(n.ID, reason)
		return
	}
	cfg, err := s.store.GetSMTPSettings(ctx)
	if err != nil || !SMTPConfigured(cfg) {
		if err != nil {
			slog.Warn("load smtp settings for notification failed",
				"notification_id", n.ID, "error", err)
		}
		s.markSkipped(n.ID, skipSMTPNotConfigured)
		return
	}

	maxAttempts := s.maxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	attempts := 0
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if s.ctx.Err() != nil {
			return
		}
		attempts = attempt
		attemptCtx, cancel := context.WithTimeout(s.ctx, s.timeout)
		sendErr := sendMail(attemptCtx, cfg, toAddr, n.Title, n.Body, n.Link, s.rootCAs, s.now)
		cancel()
		if sendErr == nil {
			if err := s.store.UpdateNotificationEmail(ctx, n.ID, model.NotificationEmailSent, "", attempts); err != nil {
				slog.Warn("update notification email status failed",
					"notification_id", n.ID, "status", model.NotificationEmailSent, "error", err)
			}
			return
		}
		lastErr = sendErr
		if s.ctx.Err() != nil {
			// 服务停止导致本次发送中断：保持 pending，不记为失败（进程退出未发完的行不补发）。
			return
		}
		if attempt < maxAttempts {
			wait := s.backoffFor(attempt)
			slog.Warn("notification email send failed, retrying",
				"notification_id", n.ID, "user_id", n.UserID, "attempt", attempt, "backoff", wait.String())
			timer := time.NewTimer(wait)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
	if s.ctx.Err() != nil {
		return
	}
	errText := ""
	if lastErr != nil {
		errText = truncateRunes(redactSecret(lastErr.Error(), cfg.Password), maxEmailErrorRunes)
	}
	if err := s.store.UpdateNotificationEmail(ctx, n.ID, model.NotificationEmailFailed, errText, attempts); err != nil {
		slog.Warn("update notification email status failed",
			"notification_id", n.ID, "status", model.NotificationEmailFailed, "error", err)
	}
	if lastErr != nil {
		slog.Warn("notification email exhausted retries",
			"notification_id", n.ID, "user_id", n.UserID, "attempts", attempts, "error", errText)
	}
}

// markSkipped 把通知行标为 skipped 并写入跳过原因。
func (s *Service) markSkipped(notificationID uint, reason string) {
	if err := s.store.UpdateNotificationEmail(context.Background(), notificationID, model.NotificationEmailSkipped, reason, 0); err != nil {
		slog.Warn("update notification email status failed",
			"notification_id", notificationID, "status", model.NotificationEmailSkipped, "error", err)
	}
}

// backoffFor 返回第 attempt 次尝试失败后的等待时长（越界时回退最后一个值）。
func (s *Service) backoffFor(attempt int) time.Duration {
	if len(s.backoffs) == 0 {
		return 0
	}
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(s.backoffs) {
		attempt = len(s.backoffs)
	}
	return s.backoffs[attempt-1]
}

// redactSecret 从错误摘要中抹去密码明文（防御性处理，正常错误不含密码）。
func redactSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "***")
}

// truncateRunes 按字符截断字符串到 limit。
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}
