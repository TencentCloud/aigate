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

// Package notify 提供通知收件人解析、站内通知落库与 SMTP 邮件异步投递。
// 只依赖 model、provider（SSRF 安全拨号）、标准库与 slog；不依赖 HTTP 层与数据面，
// 供告警、审批等业务以 best-effort 方式产生通知。
package notify

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"aigate/internal/model"
)

const (
	// queueCapacity 是待发邮件 ID 的有界队列容量。
	queueCapacity = 256
	// maxTypeBytes 是通知类型字节上限。
	maxTypeBytes = 64
	// maxTitleRunes 是标题字符上限。
	maxTitleRunes = 255
	// maxBodyBytes 是正文字节上限（32 KiB）。
	maxBodyBytes = 32 * 1024
	// maxLinkBytes 是站内跳转路径字节上限。
	maxLinkBytes = 512

	// defaultSendTimeout 是单次 SMTP 发送超时。
	defaultSendTimeout = 10 * time.Second
	// defaultMaxAttempts 是单封邮件最多尝试次数。
	defaultMaxAttempts = 3
	// defaultPruneInterval 是通知保留期清理周期。
	defaultPruneInterval = time.Hour
	// maxSMTPPasswordBytes 是 SMTP 密码明文长度上限。
	maxSMTPPasswordBytes = 256
	// maxEmailErrorRunes 是 email_error 摘要的字符上限。
	maxEmailErrorRunes = 500
)

// defaultBackoffs 是默认退避表：第 n 次尝试失败后等待 defaultBackoffs[n-1] 再重试。
var defaultBackoffs = []time.Duration{time.Second, 5 * time.Second}

// 邮件跳过 / 失败原因（写入 email_error）。
const (
	skipNoRecipientEmail     = "no recipient email"
	skipInvalidRecipient     = "invalid recipient email"
	skipSMTPNotConfigured    = "smtp not configured"
	skipRecipientUnavailable = "recipient unavailable"
	emailQueueFullReason     = "email queue full"
)

// Item 是通知内容，由产生方生成。
type Item struct {
	Type  string
	Title string
	Body  string
	Link  string
}

// Target 是收件人选择：显式用户、角色集合与排除用户。
type Target struct {
	UserIDs        []uint
	Roles          []string // 首版仅支持 "admin"
	ExcludeUserIDs []uint
}

// Service 负责通知落库、邮件异步投递与保留期清理。
// 字段均不导出；发送参数由 NewService 初始化，同包测试可覆盖以注入退避、超时与根证书。
type Service struct {
	store     *model.Store
	retention time.Duration
	ch        chan uint

	// 以下字段允许测试注入（生产使用包级默认值）。
	now           func() time.Time
	backoffs      []time.Duration
	maxAttempts   int
	timeout       time.Duration
	pruneInterval time.Duration
	rootCAs       *x509.CertPool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	startOnce sync.Once
	stopOnce  sync.Once
}

// NewService 创建通知服务（retention <= 0 表示不清理历史通知）。
func NewService(store *model.Store, retention time.Duration) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		store:         store,
		retention:     retention,
		ch:            make(chan uint, queueCapacity),
		now:           time.Now,
		backoffs:      defaultBackoffs,
		maxAttempts:   defaultMaxAttempts,
		timeout:       defaultSendTimeout,
		pruneInterval: defaultPruneInterval,
		ctx:           ctx,
		cancel:        cancel,
	}
}

// Send 校验内容与目标，解析收件人并批量写库，再把需要发邮件的行 ID 投递到邮件队列。
// 校验失败或写库失败返回错误且不写库；无收件人时 no-op 返回 nil；队列满不阻塞调用方，
// 未入队的行标 failed（原因 email queue full），站内通知保留。
func (s *Service) Send(ctx context.Context, item Item, target Target) error {
	if err := validateItem(item); err != nil {
		return err
	}
	if err := validateTargetRoles(target); err != nil {
		return err
	}
	recipients, err := s.resolveRecipients(ctx, target)
	if err != nil {
		return err
	}
	if len(recipients) == 0 {
		return nil
	}

	cfg, cfgErr := s.store.GetSMTPSettings(ctx)
	smtpReady := cfgErr == nil && SMTPConfigured(cfg)
	now := s.now()
	rows := make([]model.Notification, 0, len(recipients))
	for i := range recipients {
		u := recipients[i]
		row := model.Notification{
			UserID:      u.ID,
			Type:        item.Type,
			Title:       item.Title,
			Body:        item.Body,
			Link:        item.Link,
			EmailStatus: model.NotificationEmailPending,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if _, reason := recipientEmailAddress(u); reason != "" {
			row.EmailStatus = model.NotificationEmailSkipped
			row.EmailError = reason
		} else if !smtpReady {
			row.EmailStatus = model.NotificationEmailSkipped
			row.EmailError = skipSMTPNotConfigured
		}
		rows = append(rows, row)
	}
	if err := s.store.CreateNotifications(ctx, rows); err != nil {
		return err
	}
	for i := range rows {
		if rows[i].EmailStatus != model.NotificationEmailPending {
			continue
		}
		s.enqueue(ctx, rows[i].ID, rows[i].UserID)
	}
	return nil
}

// enqueue 非阻塞投递通知 ID；队列满时把该行标 failed 并记 warn。
func (s *Service) enqueue(ctx context.Context, notificationID, userID uint) {
	select {
	case s.ch <- notificationID:
	default:
		// 队列满时的状态回写不能因调用方取消而丢失，否则该行会停在 pending 且不在队列中。
		if err := s.store.UpdateNotificationEmail(context.WithoutCancel(ctx), notificationID, model.NotificationEmailFailed, emailQueueFullReason, 0); err != nil {
			slog.Warn("mark notification email failed after queue full failed",
				"notification_id", notificationID, "user_id", userID, "error", err)
		}
		slog.Warn("notification email queue full", "user_id", userID)
	}
}

// resolveRecipients 计算收件人：显式启用用户 ∪ 角色对应的启用用户，排除指定用户后按 ID 去重并排序。
func (s *Service) resolveRecipients(ctx context.Context, target Target) ([]model.User, error) {
	byID := make(map[uint]model.User)
	if len(target.UserIDs) > 0 {
		users, err := s.store.ListEnabledUsersByIDs(ctx, target.UserIDs)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			byID[u.ID] = u
		}
	}
	for _, role := range target.Roles {
		users, err := s.store.ListEnabledUsersByRole(ctx, role)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			byID[u.ID] = u
		}
	}
	for _, id := range target.ExcludeUserIDs {
		delete(byID, id)
	}
	recipients := make([]model.User, 0, len(byID))
	for _, u := range byID {
		recipients = append(recipients, u)
	}
	sort.Slice(recipients, func(i, j int) bool { return recipients[i].ID < recipients[j].ID })
	return recipients, nil
}

// validateItem 校验通知内容字段，错误文案直接返回给产生方。
func validateItem(item Item) error {
	if strings.TrimSpace(item.Type) == "" {
		return errors.New("notification type is required")
	}
	if len(item.Type) > maxTypeBytes {
		return errors.New("notification type is too long")
	}
	if strings.TrimSpace(item.Title) == "" {
		return errors.New("notification title is required")
	}
	if utf8.RuneCountInString(item.Title) > maxTitleRunes {
		return errors.New("notification title is too long")
	}
	if item.Body == "" {
		return errors.New("notification body is required")
	}
	if len(item.Body) > maxBodyBytes {
		return errors.New("notification body is too long")
	}
	if item.Link != "" {
		if !strings.HasPrefix(item.Link, "/") || strings.HasPrefix(item.Link, "//") || len(item.Link) > maxLinkBytes {
			return errors.New("notification link must be an internal path")
		}
	}
	return nil
}

// validateTargetRoles 校验目标角色（首版仅支持 admin）。
func validateTargetRoles(target Target) error {
	for _, role := range target.Roles {
		if role != model.RoleAdmin {
			return fmt.Errorf("unsupported notification role: %s", role)
		}
	}
	return nil
}

// recipientEmailAddress 取收件人纯邮箱地址并返回跳过原因；原因非空表示邮箱不可用。
func recipientEmailAddress(u model.User) (string, string) {
	if u.Email == nil || strings.TrimSpace(*u.Email) == "" {
		return "", skipNoRecipientEmail
	}
	addr, err := parseAddressNoCRLF(*u.Email)
	if err != nil || addr.Address == "" {
		return "", skipInvalidRecipient
	}
	return addr.Address, ""
}

// defaultService 是包级默认实例；未装配时包级 Send 为 no-op。
var defaultService atomic.Pointer[Service]

// SetDefault 设置包级默认实例；传 nil 清除（此后包级 Send 为 no-op）。
func SetDefault(s *Service) {
	defaultService.Store(s)
}

// Send 使用包级默认实例发送通知；未设置默认实例时 no-op 返回 nil。
func Send(ctx context.Context, item Item, target Target) error {
	s := defaultService.Load()
	if s == nil {
		return nil
	}
	return s.Send(ctx, item, target)
}
