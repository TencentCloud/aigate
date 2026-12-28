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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime"
	"net/mail"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// TestValidateSMTPSettings 表驱动断言语义化错误原文、校验顺序与 Host 为空时的宽松规则。
func TestValidateSMTPSettings(t *testing.T) {
	valid := func() *model.SMTPSettings {
		return &model.SMTPSettings{
			Host:          "smtp.example.com",
			Port:          587,
			Username:      "notify",
			Password:      "secret",
			From:          "AIGate <no-reply@example.com>",
			Security:      "starttls",
			PublicBaseURL: "https://aigate.example.com/ui",
		}
	}
	badPublicBase := "public_base_url must be an absolute http(s) URL"
	badHost := "smtp_host must not contain whitespace or control characters"
	badPort := "smtp_port must be between 1 and 65535"
	badFrom := "smtp_from must be a valid email address"

	cases := []struct {
		name    string
		mutate  func(*model.SMTPSettings)
		wantErr string
	}{
		{
			name:    "valid config",
			mutate:  func(*model.SMTPSettings) {},
			wantErr: "",
		},
		{
			name:    "bad security",
			mutate:  func(c *model.SMTPSettings) { c.Security = "ssl" },
			wantErr: "smtp_security must be one of none, starttls, tls",
		},
		{
			name:    "password too long",
			mutate:  func(c *model.SMTPSettings) { c.Password = strings.Repeat("p", 257) },
			wantErr: "smtp_password must be at most 256 bytes",
		},
		{
			name:    "password at 256 bytes",
			mutate:  func(c *model.SMTPSettings) { c.Password = strings.Repeat("p", 256) },
			wantErr: "",
		},
		{
			name:    "public base relative",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "aigate.example.com/ui" },
			wantErr: badPublicBase,
		},
		{
			name:    "public base no host",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "https:///ui" },
			wantErr: badPublicBase,
		},
		{
			name:    "public base with query",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "https://aigate.example.com/ui?x=1" },
			wantErr: badPublicBase,
		},
		{
			name:    "public base with fragment",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "https://aigate.example.com/ui#frag" },
			wantErr: badPublicBase,
		},
		{
			name:    "public base ftp scheme",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "ftp://aigate.example.com/ui" },
			wantErr: badPublicBase,
		},
		{
			name:    "public base empty allowed",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "" },
			wantErr: "",
		},
		{
			name:    "public base http allowed",
			mutate:  func(c *model.SMTPSettings) { c.PublicBaseURL = "http://aigate.example.com" },
			wantErr: "",
		},
		{
			name:    "host whitespace",
			mutate:  func(c *model.SMTPSettings) { c.Host = "smtp example.com" },
			wantErr: badHost,
		},
		{
			name:    "host tab",
			mutate:  func(c *model.SMTPSettings) { c.Host = "smtp\t.example.com" },
			wantErr: badHost,
		},
		{
			name:    "host control char",
			mutate:  func(c *model.SMTPSettings) { c.Host = "smtp.example.com\r" },
			wantErr: badHost,
		},
		{
			name:    "port zero",
			mutate:  func(c *model.SMTPSettings) { c.Port = 0 },
			wantErr: badPort,
		},
		{
			name:    "port too large",
			mutate:  func(c *model.SMTPSettings) { c.Port = 65536 },
			wantErr: badPort,
		},
		{
			name:    "port negative",
			mutate:  func(c *model.SMTPSettings) { c.Port = -1 },
			wantErr: badPort,
		},
		{
			name:    "port max allowed",
			mutate:  func(c *model.SMTPSettings) { c.Port = 65535 },
			wantErr: "",
		},
		{
			name:    "from invalid",
			mutate:  func(c *model.SMTPSettings) { c.From = "not-an-email" },
			wantErr: badFrom,
		},
		{
			name:    "from empty",
			mutate:  func(c *model.SMTPSettings) { c.From = "" },
			wantErr: badFrom,
		},
		{
			name:    "from empty address",
			mutate:  func(c *model.SMTPSettings) { c.From = "AIGate <>" },
			wantErr: badFrom,
		},
		{
			name:    "from display name only",
			mutate:  func(c *model.SMTPSettings) { c.From = "AIGate" },
			wantErr: badFrom,
		},
		{
			name: "username without password",
			mutate: func(c *model.SMTPSettings) {
				c.Username = "notify"
				c.Password = ""
			},
			wantErr: "smtp password is required when smtp_username is set",
		},
		{
			name: "empty username without password",
			mutate: func(c *model.SMTPSettings) {
				c.Username = ""
				c.Password = ""
			},
			wantErr: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid()
			tc.mutate(cfg)
			err := ValidateSMTPSettings(cfg)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateSMTPSettings error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateSMTPSettings error = nil, want %q", tc.wantErr)
			}
			if err.Error() != tc.wantErr {
				t.Fatalf("ValidateSMTPSettings error = %q, want %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("host empty skips host-specific checks", func(t *testing.T) {
		cfg := &model.SMTPSettings{
			Host:     "",
			Port:     0,
			From:     "",
			Username: "notify",
			Password: "",
			Security: "none",
		}
		if err := ValidateSMTPSettings(cfg); err != nil {
			t.Fatalf("ValidateSMTPSettings(host empty) error = %v, want nil", err)
		}
	})

	t.Run("host empty still validates security", func(t *testing.T) {
		cfg := &model.SMTPSettings{Host: "", Security: "bogus"}
		err := ValidateSMTPSettings(cfg)
		if err == nil || err.Error() != "smtp_security must be one of none, starttls, tls" {
			t.Fatalf("ValidateSMTPSettings(host empty, bad security) error = %v", err)
		}
	})

	t.Run("host empty still validates public base url", func(t *testing.T) {
		cfg := &model.SMTPSettings{Host: "", Security: "none", PublicBaseURL: "not-a-url"}
		err := ValidateSMTPSettings(cfg)
		if err == nil || err.Error() != badPublicBase {
			t.Fatalf("ValidateSMTPSettings(host empty, bad public base) error = %v", err)
		}
	})

	t.Run("nil config fails security check", func(t *testing.T) {
		err := ValidateSMTPSettings(nil)
		if err == nil || err.Error() != "smtp_security must be one of none, starttls, tls" {
			t.Fatalf("ValidateSMTPSettings(nil) error = %v", err)
		}
	})
}

// decodeMailBody 解析整封邮件并 base64 解码正文。
func decodeMailBody(t *testing.T, data []byte) string {
	t.Helper()
	msg, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("parse message: %v", err)
	}
	raw, err := io.ReadAll(msg.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return string(decoded)
}

// TestMailHeadersAndBody 校验邮件头（RFC2047 主题、Date、Message-ID、MIME 头）、
// base64 正文折行、链接行拼接条件与 CRLF 注入拒绝。
func TestMailHeadersAndBody(t *testing.T) {
	cfg := &model.SMTPSettings{
		Host:          "smtp.example.com",
		Port:          587,
		From:          "AIGate <no-reply@example.com>",
		Security:      "starttls",
		PublicBaseURL: "https://aigate.example.com/ui",
	}
	now := time.Date(2026, 12, 25, 10, 20, 30, 0, time.UTC)

	data, fromAddr, toAddr, err := buildEmail(cfg, "user@example.com", "告警标题", "正文第一行\n第二行", "/alerts/1", now)
	if err != nil {
		t.Fatalf("buildEmail: %v", err)
	}
	if fromAddr != "no-reply@example.com" {
		t.Fatalf("envelope from = %q, want no-reply@example.com", fromAddr)
	}
	if toAddr != "user@example.com" {
		t.Fatalf("envelope to = %q, want user@example.com", toAddr)
	}

	msg, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("parse message: %v", err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("decode subject: %v", err)
	}
	if subject != "[AIGate] 告警标题" {
		t.Fatalf("subject = %q, want [AIGate] 告警标题", subject)
	}
	if !strings.Contains(string(data), "Subject: =?UTF-8?") {
		t.Fatalf("raw message does not RFC2047-encode Subject:\n%s", data)
	}
	wantFrom := (&mail.Address{Name: "AIGate", Address: "no-reply@example.com"}).String()
	if got := msg.Header.Get("From"); got != wantFrom {
		t.Fatalf("From header = %q, want %q", got, wantFrom)
	}
	if got := msg.Header.Get("To"); got != "user@example.com" {
		t.Fatalf("To header = %q, want user@example.com", got)
	}
	if strings.ContainsAny(msg.Header.Get("To"), "\r\n") {
		t.Fatalf("To header contains CRLF: %q", msg.Header.Get("To"))
	}
	if got := msg.Header.Get("Date"); got != now.Format(time.RFC1123Z) {
		t.Fatalf("Date header = %q, want %q", got, now.Format(time.RFC1123Z))
	}
	if got := msg.Header.Get("MIME-Version"); got != "1.0" {
		t.Fatalf("MIME-Version header = %q, want 1.0", got)
	}
	if got := msg.Header.Get("Content-Type"); got != "text/plain; charset=UTF-8" {
		t.Fatalf("Content-Type header = %q", got)
	}
	if got := msg.Header.Get("Content-Transfer-Encoding"); got != "base64" {
		t.Fatalf("Content-Transfer-Encoding header = %q, want base64", got)
	}
	msgID := msg.Header.Get("Message-ID")
	if !strings.HasPrefix(msgID, "<") || !strings.HasSuffix(msgID, "@"+cfg.Host+">") {
		t.Fatalf("Message-ID = %q, want <16-byte-hex@%s>", msgID, cfg.Host)
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(msgID, "<"), "@"+cfg.Host+">")
	if len(inner) != 32 {
		t.Fatalf("Message-ID random part = %q (len %d), want 32 hex chars", inner, len(inner))
	}
	if _, err := hex.DecodeString(inner); err != nil {
		t.Fatalf("Message-ID random part %q is not hex: %v", inner, err)
	}

	rawBody, err := io.ReadAll(msg.Body)
	if err != nil {
		t.Fatalf("read raw body: %v", err)
	}
	for _, line := range strings.Split(strings.TrimRight(string(rawBody), "\r\n"), "\r\n") {
		if len(line) > 76 {
			t.Fatalf("base64 body line length = %d, want <= 76", len(line))
		}
	}
	wantText := "告警标题\n\n正文第一行\n第二行\n\nhttps://aigate.example.com/ui/alerts/1"
	if got := decodeMailBody(t, data); got != wantText {
		t.Fatalf("decoded body = %q, want %q", got, wantText)
	}

	// 未配置 PublicBaseURL：不写链接行。
	noBase := *cfg
	noBase.PublicBaseURL = ""
	data, _, _, err = buildEmail(&noBase, "user@example.com", "标题", "正文", "/alerts/1", now)
	if err != nil {
		t.Fatalf("buildEmail(no base): %v", err)
	}
	if got := decodeMailBody(t, data); got != "标题\n\n正文" {
		t.Fatalf("decoded body without base = %q, want %q", got, "标题\n\n正文")
	}

	// 无 Link：即便配置了 BaseURL 也不追加链接行。
	data, _, _, err = buildEmail(cfg, "user@example.com", "标题", "正文", "", now)
	if err != nil {
		t.Fatalf("buildEmail(no link): %v", err)
	}
	if got := decodeMailBody(t, data); got != "标题\n\n正文" {
		t.Fatalf("decoded body without link = %q, want %q", got, "标题\n\n正文")
	}

	// 收发件地址含 CR/LF 一律拒绝（防头注入）。
	if _, _, _, err := buildEmail(cfg, "user@example.com\r\nBcc: evil@example.com", "标题", "正文", "", now); err == nil {
		t.Fatal("buildEmail accepted recipient with CRLF")
	}
	badFrom := *cfg
	badFrom.From = "AIGate <no-reply@example.com>\r\nBcc: evil@example.com"
	if _, _, _, err := buildEmail(&badFrom, "user@example.com", "标题", "正文", "", now); err == nil {
		t.Fatal("buildEmail accepted from address with CRLF")
	}
}

// TestMailFromHeaderRFC2047EncodesDisplayName 校验非 ASCII 显示名的 From 头按 RFC 2047 编码，
// 解码后还原为配置的发件人地址。
func TestMailFromHeaderRFC2047EncodesDisplayName(t *testing.T) {
	cfg := &model.SMTPSettings{
		Host:     "smtp.example.com",
		Port:     587,
		From:     "告警机器人 <no-reply@example.com>",
		Security: "starttls",
	}
	now := time.Date(2026, 12, 25, 10, 20, 30, 0, time.UTC)
	data, fromAddr, _, err := buildEmail(cfg, "user@example.com", "标题", "正文", "", now)
	if err != nil {
		t.Fatalf("buildEmail: %v", err)
	}
	if fromAddr != "no-reply@example.com" {
		t.Fatalf("envelope from = %q, want no-reply@example.com", fromAddr)
	}
	if !strings.Contains(strings.ToLower(string(data)), "from: =?utf-8?") {
		t.Fatalf("raw message does not RFC2047-encode non-ASCII From display name:\n%s", data)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("From"))
	if err != nil {
		t.Fatalf("decode From header: %v", err)
	}
	if decoded != cfg.From {
		t.Fatalf("decoded From header = %q, want %q", decoded, cfg.From)
	}
}

// TestTLSConfigVerification 校验自签名假 SMTP 在系统根证书下失败（无 InsecureSkipVerify），
// 注入测试根证书后 starttls 与隐式 tls 均可发送成功。
func TestTLSConfigVerification(t *testing.T) {
	allowPrivateSMTP(t)

	t.Run("starttls", func(t *testing.T) {
		serverTLS, pool := NewFakeTLS(t)
		fake := StartFakeSMTP(t, FakeSMTPOptions{TLSConfig: serverTLS})
		cfg := &model.SMTPSettings{
			Host:     "localhost",
			Port:     fake.Port,
			From:     "AIGate <no-reply@example.com>",
			Security: "starttls",
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := sendMail(ctx, cfg, "user@example.com", "标题", "正文", "", nil, time.Now); err == nil {
			t.Fatal("sendMail with system roots succeeded against self-signed server, want verification failure")
		}
		if got := len(fake.Messages()); got != 0 {
			t.Fatalf("messages after failed verification = %d, want 0", got)
		}
		if err := sendMail(ctx, cfg, "user@example.com", "标题", "正文", "", pool, time.Now); err != nil {
			t.Fatalf("sendMail with injected root: %v", err)
		}
		msgs := fake.Messages()
		if len(msgs) != 1 {
			t.Fatalf("messages with injected root = %d, want 1", len(msgs))
		}
		if msgs[0].Subject != "[AIGate] 标题" {
			t.Fatalf("subject = %q, want [AIGate] 标题", msgs[0].Subject)
		}
	})

	t.Run("implicit tls", func(t *testing.T) {
		serverTLS, pool := NewFakeTLS(t)
		fake := StartFakeSMTP(t, FakeSMTPOptions{TLSConfig: serverTLS, ImplicitTLS: true})
		cfg := &model.SMTPSettings{
			Host:     "localhost",
			Port:     fake.Port,
			From:     "AIGate <no-reply@example.com>",
			Security: "tls",
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := sendMail(ctx, cfg, "user@example.com", "标题", "正文", "", nil, time.Now); err == nil {
			t.Fatal("sendMail(tls) with system roots succeeded against self-signed server, want verification failure")
		}
		if got := len(fake.Messages()); got != 0 {
			t.Fatalf("messages after failed verification = %d, want 0", got)
		}
		if err := sendMail(ctx, cfg, "user@example.com", "标题", "正文", "", pool, time.Now); err != nil {
			t.Fatalf("sendMail(tls) with injected root: %v", err)
		}
		if msgs := fake.Messages(); len(msgs) != 1 {
			t.Fatalf("messages with injected root = %d, want 1", len(msgs))
		}
	})
}

// TestServiceSendsWithInjectedRootCAs 校验 worker 发送路径使用 Service.rootCAs 注入的根证书。
func TestServiceSendsWithInjectedRootCAs(t *testing.T) {
	allowPrivateSMTP(t)
	store := newNotifStore(t)
	serverTLS, pool := NewFakeTLS(t)
	fake := StartFakeSMTP(t, FakeSMTPOptions{TLSConfig: serverTLS})
	configureNotifSMTP(t, store, fake, "starttls")
	userID := seedNotifUser(t, store, "admin@example.com", model.RoleAdmin, true)

	svc := NewService(store, 0)
	svc.rootCAs = pool
	svc.Start()
	t.Cleanup(func() { svc.Stop(context.Background()) })

	if err := svc.Send(context.Background(), Item{Type: "alert.triggered", Title: "标题", Body: "正文"}, Target{UserIDs: []uint{userID}}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	n := waitNotifStatus(t, store, userID, model.NotificationEmailSent, 5*time.Second)
	if n.EmailAttempts != 1 {
		t.Fatalf("attempts = %d, want 1", n.EmailAttempts)
	}
	if msgs := fake.Messages(); len(msgs) != 1 {
		t.Fatalf("received messages = %d, want 1", len(msgs))
	}
}
