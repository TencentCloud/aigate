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

package admin_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// providerSetAllowPrivateUpstreams 放开回环上游并确保用例结束后恢复严格模式。
func providerSetAllowPrivateUpstreams(t *testing.T) {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
}

// fakeSMTPServer 是测试内的最小 SMTP 服务：仅支持 EHLO/HELO/MAIL/RCPT/DATA/QUIT，
// 监听 127.0.0.1 随机端口并记录收到的 DATA 内容（用于断言测试邮件真的发出）。
type fakeSMTPServer struct {
	addr string
	mu   sync.Mutex
	msgs []string
}

func startFakeSMTP(t *testing.T) *fakeSMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake smtp listen: %v", err)
	}
	f := &fakeSMTPServer{addr: ln.Addr().String()}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serveConn(conn)
		}
	}()
	return f
}

func (f *fakeSMTPServer) port(t *testing.T) int {
	t.Helper()
	_, p, err := net.SplitHostPort(f.addr)
	if err != nil {
		t.Fatalf("split fake smtp addr %q: %v", f.addr, err)
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		t.Fatalf("parse fake smtp port %q: %v", p, err)
	}
	return port
}

func (f *fakeSMTPServer) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.msgs))
	copy(out, f.msgs)
	return out
}

func (f *fakeSMTPServer) serveConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	write := func(s string) bool {
		_, err := conn.Write([]byte(s))
		return err == nil
	}
	if !write("220 localhost fake ESMTP\r\n") {
		return
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimRight(line, "\r\n"))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			if !write("250 localhost\r\n") {
				return
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"), strings.HasPrefix(cmd, "RCPT TO:"):
			if !write("250 OK\r\n") {
				return
			}
		case cmd == "DATA":
			if !write("354 End data with <CR><LF>.<CR><LF>\r\n") {
				return
			}
			var b strings.Builder
			for {
				dataLine, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if dataLine == ".\r\n" || dataLine == ".\n" {
					break
				}
				b.WriteString(dataLine)
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, b.String())
			f.mu.Unlock()
			if !write("250 queued\r\n") {
				return
			}
		case cmd == "QUIT":
			_ = write("250 bye\r\n")
			return
		default:
			if !write("502 command not implemented\r\n") {
				return
			}
		}
	}
}

// smtpSettingsResp 在 settingsResp 之外校验响应 JSON 中不存在 smtp_password 键。
func assertNoSMTPPasswordKey(t *testing.T, body []byte) {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode response map: %v, body: %s", err, body)
	}
	if _, ok := raw["smtp_password"]; ok {
		t.Fatalf("response must not contain smtp_password key, body: %s", body)
	}
}

// TestSettingsSMTPDefaultsAndUpdate 覆盖 SMTP 设置默认值、更新回读、密码加密存储与
// 省略/空密码保持原值。
func TestSettingsSMTPDefaultsAndUpdate(t *testing.T) {
	withTestMasterKey(t, testMasterKey)
	srv, store, token := newAdminServer(t)
	ctx := context.Background()

	status, body := doRequest(t, srv, http.MethodGet, "/admin/settings", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[settingsResp](t, body)
	if got.SMTPSecurity != "starttls" {
		t.Errorf("smtp_security default want starttls, got %q", got.SMTPSecurity)
	}
	if got.SMTPPasswordSet {
		t.Errorf("smtp_password_set default want false, got true")
	}
	if got.SMTPHost != "" || got.SMTPPort != 0 || got.SMTPUsername != "" ||
		got.SMTPFrom != "" || got.PublicBaseURL != "" {
		t.Errorf("smtp defaults want empty/0, got host=%q port=%d username=%q from=%q public_base_url=%q",
			got.SMTPHost, got.SMTPPort, got.SMTPUsername, got.SMTPFrom, got.PublicBaseURL)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"smtp_host":       "localhost",
		"smtp_port":       2525,
		"smtp_username":   "u",
		"smtp_password":   "p",
		"smtp_from":       "a@example.com",
		"smtp_security":   "none",
		"public_base_url": "http://127.0.0.1:8080/ui/",
	})
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[settingsResp](t, body)
	if got.PublicBaseURL != "http://127.0.0.1:8080/ui" {
		t.Errorf("public_base_url want trailing slash stripped, got %q", got.PublicBaseURL)
	}
	if !got.SMTPPasswordSet {
		t.Errorf("smtp_password_set want true after setting password")
	}
	assertNoSMTPPasswordKey(t, body)

	st, err := store.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !strings.HasPrefix(st.SMTPPassword, "enc:v2:") {
		t.Errorf("stored smtp_password want enc:v2: ciphertext, got %q", st.SMTPPassword)
	}
	cfg, err := store.GetSMTPSettings(ctx)
	if err != nil {
		t.Fatalf("GetSMTPSettings: %v", err)
	}
	if cfg.Password != "p" {
		t.Errorf("GetSMTPSettings password want p, got %q", cfg.Password)
	}

	// 只改 host：密码保持原值，密码相关字段不被清空。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"smtp_host": "localhost",
	})
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[settingsResp](t, body)
	if !got.SMTPPasswordSet {
		t.Errorf("smtp_password_set want true after host-only update")
	}
	cfg, err = store.GetSMTPSettings(ctx)
	if err != nil {
		t.Fatalf("GetSMTPSettings after host-only update: %v", err)
	}
	if cfg.Password != "p" {
		t.Errorf("password want unchanged p after host-only update, got %q", cfg.Password)
	}
}

// TestSettingsSMTPValidationRejectsInvalid 覆盖 SMTP 配置校验的 400 原文与不落库。
func TestSettingsSMTPValidationRejectsInvalid(t *testing.T) {
	cases := []struct {
		name    string
		body    map[string]any
		wantErr string
	}{
		{
			name:    "invalid security",
			body:    map[string]any{"smtp_security": "bad"},
			wantErr: "smtp_security must be one of none, starttls, tls",
		},
		{
			name:    "port out of range",
			body:    map[string]any{"smtp_host": "localhost", "smtp_port": 0},
			wantErr: "smtp_port must be between 1 and 65535",
		},
		{
			name: "invalid smtp_from",
			body: map[string]any{
				"smtp_host": "localhost", "smtp_port": 25, "smtp_from": "not-an-address",
			},
			wantErr: "smtp_from must be a valid email address",
		},
		{
			name: "username without password",
			body: map[string]any{
				"smtp_host": "localhost", "smtp_port": 25,
				"smtp_from": "a@example.com", "smtp_username": "u",
			},
			wantErr: "smtp password is required when smtp_username is set",
		},
		{
			name:    "password too long",
			body:    map[string]any{"smtp_password": strings.Repeat("x", 257)},
			wantErr: "smtp_password must be at most 256 bytes",
		},
		{
			name:    "invalid public_base_url",
			body:    map[string]any{"public_base_url": "ftp://x"},
			wantErr: "public_base_url must be an absolute http(s) URL",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, token := newAdminServer(t)
			status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, tc.body)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != tc.wantErr {
				t.Errorf("error = %q, want %q", msg, tc.wantErr)
			}

			status, body = doRequest(t, srv, http.MethodGet, "/admin/settings", token, nil)
			assertStatus(t, status, http.StatusOK, body)
			got := mustDecode[settingsResp](t, body)
			if got.SMTPHost != "" || got.SMTPPort != 0 || got.SMTPUsername != "" ||
				got.SMTPPasswordSet || got.SMTPFrom != "" || got.PublicBaseURL != "" ||
				got.SMTPSecurity != "starttls" {
				t.Errorf("invalid update must not persist, got %+v", got)
			}
		})
	}
}

// TestSettingsSMTPAuditMasksPassword 断言密码变更在审计中只记 ***，且不含明文或密文。
func TestSettingsSMTPAuditMasksPassword(t *testing.T) {
	withTestMasterKey(t, testMasterKey)
	srv, _, token := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"smtp_host":     "localhost",
		"smtp_port":     25,
		"smtp_from":     "a@example.com",
		"smtp_security": "none",
	})
	assertStatus(t, status, http.StatusOK, body)

	const plainPassword = "super-secret-smtp-password"
	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"smtp_password": plainPassword,
	})
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv,
		http.MethodGet, "/admin/audit-logs?action=update&resource_type=settings", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	logs := mustDecode[auditLogListResp](t, body).Logs
	if len(logs) == 0 {
		t.Fatalf("no settings audit logs found")
	}
	found := false
	for _, row := range logs {
		for _, change := range row.Changes {
			if change["field"] != "smtp_password" {
				continue
			}
			found = true
			if change["before"] != "***" || change["after"] != "***" {
				t.Errorf("smtp_password audit change want ***/***, got %v/%v",
					change["before"], change["after"])
			}
		}
	}
	if !found {
		t.Fatalf("no smtp_password audit change found, logs: %+v", logs)
	}
	if strings.Contains(string(body), plainPassword) {
		t.Errorf("audit response must not contain plaintext password, body: %s", body)
	}
	if strings.Contains(string(body), "enc:v1:") || strings.Contains(string(body), "enc:v2:") {
		t.Errorf("audit response must not contain ciphertext password, body: %s", body)
	}
}

// TestTestEmailEndpoint 覆盖测试邮件接口的未配置、非法收件人、成功发送、
// 不写通知表、发送失败 502 与非 admin 403。
func TestTestEmailEndpoint(t *testing.T) {
	t.Run("not configured", func(t *testing.T) {
		srv, _, token := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPost, "/admin/settings/test-email", token,
			map[string]any{"to": "x@example.com"})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "smtp is not configured" {
			t.Errorf("error = %q, want smtp is not configured", msg)
		}
	})

	t.Run("invalid recipient", func(t *testing.T) {
		srv, _, token := newAdminServer(t)
		for _, to := range []string{"", "not-an-address", "x@example.com\r\nBcc: evil@example.com"} {
			status, body := doRequest(t, srv, http.MethodPost, "/admin/settings/test-email", token,
				map[string]any{"to": to})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != "invalid email address" {
				t.Errorf("to=%q error = %q, want invalid email address", to, msg)
			}
		}
	})

	t.Run("sends email without writing notification", func(t *testing.T) {
		providerSetAllowPrivateUpstreams(t)
		fake := startFakeSMTP(t)
		srv, store, token := newAdminServer(t)
		ctx := context.Background()

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"smtp_host":     "localhost",
			"smtp_port":     fake.port(t),
			"smtp_from":     "a@example.com",
			"smtp_security": "none",
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPost, "/admin/settings/test-email", token,
			map[string]any{"to": "x@example.com"})
		assertStatus(t, status, http.StatusOK, body)
		resp := mustDecode[map[string]bool](t, body)
		if !resp["ok"] {
			t.Errorf("response want {\"ok\":true}, got %s", body)
		}
		if msgs := fake.messages(); len(msgs) != 1 {
			t.Fatalf("fake smtp received %d messages, want 1", len(msgs))
		}

		admins, err := store.ListEnabledUsersByRole(ctx, model.RoleAdmin)
		if err != nil {
			t.Fatalf("ListEnabledUsersByRole: %v", err)
		}
		if len(admins) == 0 {
			t.Fatalf("no enabled admin user")
		}
		for _, u := range admins {
			rows, err := store.ListNotifications(ctx, u.ID, false, 10, 0)
			if err != nil {
				t.Fatalf("ListNotifications: %v", err)
			}
			if len(rows) != 0 {
				t.Errorf("test email must not write notifications, admin %d has %d rows", u.ID, len(rows))
			}
		}
	})

	t.Run("failed send returns 502", func(t *testing.T) {
		providerSetAllowPrivateUpstreams(t)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen closed port: %v", err)
		}
		closedPort := ln.Addr().(*net.TCPAddr).Port
		if err := ln.Close(); err != nil {
			t.Fatalf("close listener: %v", err)
		}

		srv, _, token := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"smtp_host":     "localhost",
			"smtp_port":     closedPort,
			"smtp_from":     "a@example.com",
			"smtp_security": "none",
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPost, "/admin/settings/test-email", token,
			map[string]any{"to": "x@example.com"})
		assertStatus(t, status, http.StatusBadGateway, body)
		if msg := decodeError(t, body).Error.Message; msg != "failed to send test email" {
			t.Errorf("error = %q, want failed to send test email", msg)
		}
	})

	t.Run("non admin forbidden", func(t *testing.T) {
		srv, store, _ := newAdminServer(t)
		_, groupToken := seedUser(t, store, "group-admin", model.RoleGroupAdmin, true)
		status, body := doRequest(t, srv, http.MethodPost, "/admin/settings/test-email", groupToken,
			map[string]any{"to": "x@example.com"})
		assertStatus(t, status, http.StatusForbidden, body)
	})
}

// setupSMTPWithCorruptPassword 写入一套合法 SMTP 配置，再把已存密码密文替换为无法解密的值，
// 模拟主密钥不匹配或备份恢复到错误密钥的场景。
func setupSMTPWithCorruptPassword(t *testing.T, srv *httptest.Server, store *model.Store, token string) {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"smtp_host":     "localhost",
		"smtp_port":     2525,
		"smtp_username": "u",
		"smtp_password": "p",
		"smtp_from":     "a@example.com",
		"smtp_security": "none",
	})
	assertStatus(t, status, http.StatusOK, body)
	if _, err := store.UpdateSettings(context.Background(), map[string]any{"smtp_password": "enc:v1:corrupted"}); err != nil {
		t.Fatalf("corrupt smtp_password: %v", err)
	}
}

// TestSettingsUpdateDecoupledFromSMTPState 校验 SMTP 密码无法解密或已存 SMTP 配置非法时，
// 无关设置字段仍可更新；只有提交 SMTP 字段才校验配置，且无需解密旧密码即可写入新密码。
func TestSettingsUpdateDecoupledFromSMTPState(t *testing.T) {
	withTestMasterKey(t, testMasterKey)
	ctx := context.Background()

	t.Run("unrelated update ignores corrupt saved password", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		setupSMTPWithCorruptPassword(t, srv, store, token)

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"user_key_limit": 5,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsUserKeyResp](t, body)
		if got.UserKeyLimit != 5 {
			t.Errorf("user_key_limit = %d, want 5", got.UserKeyLimit)
		}
		if !got.SMTPPasswordSet || got.SMTPHost != "localhost" {
			t.Errorf("SMTP fields must be preserved, got %+v", got.settingsResp)
		}

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"global_rpm_limit": 10,
		})
		assertStatus(t, status, http.StatusOK, body)

		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.SMTPPassword != "enc:v1:corrupted" {
			t.Errorf("unrelated update must not rewrite smtp_password, got %q", st.SMTPPassword)
		}
	})

	t.Run("unrelated update ignores invalid saved smtp config", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		if _, err := store.GetSettings(ctx); err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if _, err := store.UpdateSettings(ctx, map[string]any{
			"smtp_host":     "bad host",
			"smtp_port":     0,
			"smtp_security": "starttls",
		}); err != nil {
			t.Fatalf("seed invalid smtp config: %v", err)
		}

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"user_key_limit": 7,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsUserKeyResp](t, body)
		if got.UserKeyLimit != 7 {
			t.Errorf("user_key_limit = %d, want 7", got.UserKeyLimit)
		}
	})

	t.Run("new password overrides corrupt saved password", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		setupSMTPWithCorruptPassword(t, srv, store, token)
		if _, err := store.GetSMTPSettings(ctx); err == nil {
			t.Fatal("GetSMTPSettings with corrupt password succeeded, want decrypt error")
		}

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"smtp_password": "new",
		})
		assertStatus(t, status, http.StatusOK, body)
		cfg, err := store.GetSMTPSettings(ctx)
		if err != nil {
			t.Fatalf("GetSMTPSettings after password update: %v", err)
		}
		if cfg.Password != "new" {
			t.Errorf("password after update = %q, want new", cfg.Password)
		}
		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if !strings.HasPrefix(st.SMTPPassword, "enc:v2:") {
			t.Errorf("stored smtp_password want enc:v2: ciphertext, got %q", st.SMTPPassword)
		}
	})

	t.Run("smtp field update treats corrupt saved password as present", func(t *testing.T) {
		srv, store, token := newAdminServer(t)
		setupSMTPWithCorruptPassword(t, srv, store, token)

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
			"smtp_host": "localhost",
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsResp](t, body)
		if !got.SMTPPasswordSet {
			t.Errorf("smtp_password_set want true, got false")
		}
		st, err := store.GetSettings(ctx)
		if err != nil {
			t.Fatalf("GetSettings: %v", err)
		}
		if st.SMTPPassword != "enc:v1:corrupted" {
			t.Errorf("smtp_host update must keep stored password, got %q", st.SMTPPassword)
		}
	})
}
