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

package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// 登录会话 Cookie 与凭据约束。
const (
	// SessionCookieName 是浏览器会话 Cookie 的名称。
	SessionCookieName = "aigate_session"
	// SessionTTL 是登录会话与 Cookie 的有效期。
	SessionTTL = 24 * time.Hour

	sessionSecretBytes = 32
	csrfHeaderName     = "X-CSRF-Token"
)

// SessionInfo 是经 Cookie 会话认证后注入请求 context 的会话信息。
type SessionInfo struct {
	// ID 是登录会话（user_sessions 行）的主键，用于登出与保留当前会话。
	ID uint
	// CSRF 是该会话绑定的 CSRF token 明文。
	CSRF string
}

// sessionContextKey 是 context 中会话信息的私有键类型（仅本包可写）。
type sessionContextKey struct{}

// HashSessionToken 返回会话 token 的 SHA-256 十六进制哈希（库中只存哈希）。
func HashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewSessionCredentials 生成一组随机会话凭据：明文 token、token 哈希与 CSRF token。
func NewSessionCredentials() (token, tokenHash, csrf string, err error) {
	token, err = newSessionSecret()
	if err != nil {
		return "", "", "", err
	}
	csrf, err = newSessionSecret()
	if err != nil {
		return "", "", "", err
	}
	return token, HashSessionToken(token), csrf, nil
}

// newSessionSecret 生成 32 字节随机数的无填充 URL-safe base64 编码。
func newSessionSecret() (string, error) {
	buf := make([]byte, sessionSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate session secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// SetSessionCookie 下发登录会话 Cookie：Path=/、HttpOnly、SameSite=Lax、24 小时有效；
// 请求经 TLS 或 X-Forwarded-Proto=https 时附加 Secure。
func SetSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  time.Now().Add(SessionTTL),
		MaxAge:   int(SessionTTL / time.Second),
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie 清除登录会话 Cookie（Max-Age=0）。
func ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// isSecureRequest 判断是否应按 HTTPS 连接处理：直连 TLS，或反向代理声明 X-Forwarded-Proto=https。
func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// SessionFromContext 取出经会话认证中间件注入的会话信息；Bearer 认证路径不注入。
func SessionFromContext(ctx context.Context) (SessionInfo, bool) {
	info, ok := ctx.Value(sessionContextKey{}).(SessionInfo)
	return info, ok
}

// CSRFValid 以常量时间比较请求头 X-CSRF-Token 与会话绑定的 CSRF token。
func CSRFValid(r *http.Request, info SessionInfo) bool {
	got := r.Header.Get(csrfHeaderName)
	if got == "" || info.CSRF == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(info.CSRF)) == 1
}
