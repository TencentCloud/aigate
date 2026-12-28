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
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// ErrSMTPNotConfigured 表示 SMTP 未配置（或配置不完整），邮件通道关闭。
var ErrSMTPNotConfigured = errors.New("smtp is not configured")

// ValidateSMTPSettings 校验 SMTP 配置（按固定顺序返回第一条错误原文）。
// Host 为空表示未配置邮件通道，此时仅校验 security / password 长度 / public_base_url。
func ValidateSMTPSettings(cfg *model.SMTPSettings) error {
	if cfg == nil {
		cfg = &model.SMTPSettings{}
	}
	return validateSMTPSettings(cfg, cfg.Password != "")
}

// ValidateSMTPSettingsCandidate 校验管理端「已保存配置 + 本次提交字段」合并后的候选配置：
// cfg.Password 只放本次提交的新明文密码（空表示未提交），storedPasswordSet 表示已保存行是否已有密码。
// 已保存密码只按「是否存在」参与校验、不解密，避免主密钥不匹配或密文损坏阻断设置更新。
func ValidateSMTPSettingsCandidate(cfg *model.SMTPSettings, storedPasswordSet bool) error {
	if cfg == nil {
		cfg = &model.SMTPSettings{}
	}
	return validateSMTPSettings(cfg, storedPasswordSet || cfg.Password != "")
}

// validateSMTPSettings 是 SMTP 配置校验的共用实现；passwordSet 表示生效配置是否已有密码。
func validateSMTPSettings(cfg *model.SMTPSettings, passwordSet bool) error {
	switch cfg.Security {
	case "none", "starttls", "tls":
	default:
		return errors.New("smtp_security must be one of none, starttls, tls")
	}
	if len(cfg.Password) > maxSMTPPasswordBytes {
		return errors.New("smtp_password must be at most 256 bytes")
	}
	if cfg.PublicBaseURL != "" {
		u, err := url.Parse(cfg.PublicBaseURL)
		valid := err == nil
		if valid {
			scheme := strings.ToLower(u.Scheme)
			valid = (scheme == "http" || scheme == "https") &&
				u.Host != "" && u.RawQuery == "" && u.Fragment == ""
		}
		if !valid {
			return errors.New("public_base_url must be an absolute http(s) URL")
		}
	}
	if cfg.Host == "" {
		return nil
	}
	for _, r := range cfg.Host {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("smtp_host must not contain whitespace or control characters")
		}
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return errors.New("smtp_port must be between 1 and 65535")
	}
	from, err := parseAddressNoCRLF(cfg.From)
	if err != nil || from.Address == "" {
		return errors.New("smtp_from must be a valid email address")
	}
	if cfg.Username != "" && !passwordSet {
		return errors.New("smtp password is required when smtp_username is set")
	}
	return nil
}

// SMTPConfigured 报告配置是否完整到可发送邮件（Host 非空且校验通过）。
func SMTPConfigured(cfg *model.SMTPSettings) bool {
	return cfg != nil && cfg.Host != "" && ValidateSMTPSettings(cfg) == nil
}

// SendTestEmail 按真实发送路径同步发送一封测试邮件（不重试、不写通知表）。
// 校验失败返回校验错误；配置不完整返回 ErrSMTPNotConfigured；收件人非法返回 invalid email address。
func SendTestEmail(ctx context.Context, cfg *model.SMTPSettings, to string) error {
	if err := ValidateSMTPSettings(cfg); err != nil {
		return err
	}
	if !SMTPConfigured(cfg) {
		return ErrSMTPNotConfigured
	}
	addr, err := parseAddressNoCRLF(to)
	if err != nil {
		return errors.New("invalid email address")
	}
	const (
		testTitle = "测试邮件"
		testBody  = "这是一封来自 AIGate 的测试邮件，用于验证邮件通知配置。"
	)
	ctx, cancel := context.WithTimeout(ctx, defaultSendTimeout)
	defer cancel()
	if err := sendMailWithText(ctx, cfg, addr.Address, testTitle, testBody, nil, time.Now); err != nil {
		return errors.New(redactSecret(err.Error(), cfg.Password))
	}
	return nil
}

// parseAddressNoCRLF 解析邮箱地址并拒绝含 CR/LF 的输入（防邮件头注入）。
func parseAddressNoCRLF(raw string) (*mail.Address, error) {
	if strings.ContainsAny(raw, "\r\n") {
		return nil, errors.New("address must not contain CR or LF")
	}
	addr, err := mail.ParseAddress(raw)
	if err != nil {
		return nil, err
	}
	if addr.Address == "" {
		return nil, errors.New("empty email address")
	}
	return addr, nil
}

// buildEmail 组装通知邮件（主题 [AIGate] <Title>，正文 <Title>\n\n<Body> 与可选链接行），
// 返回邮件字节与信封收发件人纯地址。
func buildEmail(
	cfg *model.SMTPSettings,
	to, title, body, link string,
	now time.Time,
) (data []byte, fromAddr, toAddr string, err error) {
	text := title + "\n\n" + body
	if link != "" && cfg.PublicBaseURL != "" {
		text += "\n\n" + cfg.PublicBaseURL + link
	}
	return buildEmailWithText(cfg, to, title, text, now)
}

// buildEmailWithText 按给定主题标题与完整正文文本组装纯文本邮件（头部 + base64 折行正文）。
func buildEmailWithText(
	cfg *model.SMTPSettings,
	to, subjectTitle, text string,
	now time.Time,
) (data []byte, fromAddr, toAddr string, err error) {
	from, err := parseAddressNoCRLF(cfg.From)
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid from address: %w", err)
	}
	toParsed, err := parseAddressNoCRLF(to)
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid recipient address: %w", err)
	}

	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, "", "", fmt.Errorf("generate message id: %w", err)
	}
	headers := []struct{ name, value string }{
		{"From", from.String()},
		{"To", toParsed.Address},
		{"Subject", mime.QEncoding.Encode("UTF-8", "[AIGate] "+subjectTitle)},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(idBytes[:]) + "@" + cfg.Host + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=UTF-8"},
		{"Content-Transfer-Encoding", "base64"},
	}
	var b strings.Builder
	for _, h := range headers {
		b.WriteString(h.name)
		b.WriteString(": ")
		b.WriteString(h.value)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	writeBase64Body(&b, text)
	return []byte(b.String()), from.Address, toParsed.Address, nil
}

// writeBase64Body 把正文 base64 编码并折成 76 列行。
func writeBase64Body(b *strings.Builder, text string) {
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	for len(encoded) > 76 {
		b.WriteString(encoded[:76])
		b.WriteString("\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded)
	b.WriteString("\r\n")
}

// sendMail 组装并发送通知邮件（主题与正文文本规则见 buildEmail）。
func sendMail(
	ctx context.Context,
	cfg *model.SMTPSettings,
	to, title, body, link string,
	rootCAs *x509.CertPool,
	now func() time.Time,
) error {
	if now == nil {
		now = time.Now
	}
	data, fromAddr, toAddr, err := buildEmail(cfg, to, title, body, link, now())
	if err != nil {
		return err
	}
	return deliverMail(ctx, cfg, data, fromAddr, toAddr, rootCAs)
}

// sendMailWithText 按给定主题标题与完整正文文本组装并发送单封邮件（测试邮件使用）。
func sendMailWithText(
	ctx context.Context,
	cfg *model.SMTPSettings,
	to, subjectTitle, text string,
	rootCAs *x509.CertPool,
	now func() time.Time,
) error {
	if now == nil {
		now = time.Now
	}
	data, fromAddr, toAddr, err := buildEmailWithText(cfg, to, subjectTitle, text, now())
	if err != nil {
		return err
	}
	return deliverMail(ctx, cfg, data, fromAddr, toAddr, rootCAs)
}

// deliverMail 用一次新建连接完成单封邮件发送：
// 经 provider.SSRFSafeDialContext 建连（SSRF 防护），按 security 包 TLS / STARTTLS，
// 需要时 AUTH PLAIN，最后 MAIL/RCPT/DATA/QUIT。rootCAs 仅用于测试注入（nil = 系统根）。
func deliverMail(
	ctx context.Context,
	cfg *model.SMTPSettings,
	data []byte,
	fromAddr, toAddr string,
	rootCAs *x509.CertPool,
) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	conn, err := provider.SSRFSafeDialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	tlsConfig := &tls.Config{
		ServerName: cfg.Host,
		MinVersion: tls.VersionTLS12,
		RootCAs:    rootCAs,
	}
	var smtpConn net.Conn = conn
	if cfg.Security == "tls" {
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return err
		}
		smtpConn = tlsConn
	}
	c, err := smtp.NewClient(smtpConn, cfg.Host)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	if cfg.Security == "starttls" {
		if err := c.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(fromAddr); err != nil {
		return err
	}
	if err := c.Rcpt(toAddr); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	// 成功路径尽量 QUIT 收尾；QUIT 失败不影响“已发送成功”的判定。
	_ = c.Quit()
	return nil
}
