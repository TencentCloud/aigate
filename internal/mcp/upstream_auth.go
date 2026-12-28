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

// 上游鉴权：自定义 RoundTripper，按 auth_mode 逐请求解析凭据并注入请求头（§8.6）。
package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"aigate/internal/model"
)

// errUpstreamCredential 是凭据解析失败的哨兵；调用侧据此映射成 JSON-RPC -32603，不回落。
var errUpstreamCredential = errors.New("upstream credential unavailable")

// errUpstreamUnauthorized 是上游以 401/403 拒绝请求的哨兵；与凭据解析失败区分，供提示明确鉴权错误。
var errUpstreamUnauthorized = errors.New("upstream rejected credential")

// upstreamCredentialMode 是 M1 唯一需要实时解析凭据的模式；passthrough/OAuth 属 M3。
const upstreamCredentialMode = "credential"

// upstreamBearerMode 复用凭据库的首条 header 密钥值，注入 Authorization: Bearer。
const upstreamBearerMode = "bearer"

// authTransport 在每个出站请求上实时解析凭据并注入 header。
// M3 的 passthrough 不能从「上游会话的 context」取入站 token：SDK 在 Connect 时
// Detach 了 ctx，缓存会话里没有本次请求身份，需由 Gateway 按会话绑定显式传入。
type authTransport struct {
	base  http.RoundTripper // provider.SSRFSafeHTTPClient().Transport
	srv   *Server
	store *model.Store

	// injectedMu 保护 injected：本连接曾注入过的头名集合（只存头名，不存明文）。
	// 累积不删除，凭据轮换改头名后旧头名仍能被跨源分支剥掉。
	injectedMu sync.RWMutex
	injected   map[string]struct{}
}

// RoundTrip 解析凭据（每请求实时，不缓存明文）→ 克隆请求避免污染 → 注入 header → 交 base。
// 只在与 srv.URL 同源时注入：规定路径下跨主机重定向会被跟随并剥头，本层不得重新注入。
func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !sameUpstreamHost(req.URL, t.srv.URL) {
		return t.roundTripChecked(t.stripInjectedHeaders(req))
	}
	headers, err := t.resolveHeaders(req.Context())
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	for key, value := range headers {
		clone.Header.Set(key, value)
	}
	t.rememberHeaders(headers)
	return t.roundTripChecked(clone)
}

// roundTripChecked 发出请求并把上游 401/403 归类为鉴权失败，避免后续代码误报为 unreachable。
func (t *authTransport) roundTripChecked(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_ = resp.Body.Close()
		return nil, errUpstreamUnauthorized
	}
	return resp, nil
}

// rememberHeaders 记录本次注入的头名，供后续跨源请求剥头；不记录值，不缓存明文凭据。
func (t *authTransport) rememberHeaders(headers map[string]string) {
	t.injectedMu.Lock()
	defer t.injectedMu.Unlock()
	if t.injected == nil {
		t.injected = make(map[string]struct{}, len(headers))
	}
	for key := range headers {
		t.injected[http.CanonicalHeaderKey(key)] = struct{}{}
	}
}

// resolveHeaders 汇总自定义头与 header 位置的密钥项；密钥项覆盖同名自定义头。
func (t *authTransport) resolveHeaders(ctx context.Context) (map[string]string, error) {
	headers := make(map[string]string, len(t.srv.CustomHeaders))
	for key, value := range t.srv.CustomHeaders {
		headers[key] = value
	}
	if t.srv.AuthMode != upstreamCredentialMode && t.srv.AuthMode != upstreamBearerMode {
		return headers, nil
	}
	items, err := t.secretItems(ctx)
	if err != nil {
		return nil, err
	}
	if t.srv.AuthMode == upstreamBearerMode {
		value, ok := firstHeaderSecretValue(items)
		if !ok {
			return nil, fmt.Errorf("resolve mcp upstream bearer credential: %w", errUpstreamCredential)
		}
		headers["Authorization"] = bearerAuthorizationValue(value)
		return headers, nil
	}
	for _, it := range items {
		if isHeaderSecret(it) && strings.TrimSpace(it.Key) != "" {
			headers[it.Key] = it.Value
		}
	}
	return headers, nil
}

// firstHeaderSecretValue 取首条非空 header 密钥值；location 空串按 header 处理。
func firstHeaderSecretValue(items []model.SecretItem) (string, bool) {
	for _, it := range items {
		if !isHeaderSecret(it) {
			continue
		}
		if value := strings.TrimSpace(it.Value); value != "" {
			return value, true
		}
	}
	return "", false
}

// bearerAuthorizationValue 为原始令牌补 Bearer 前缀；已带该前缀（scheme 不区分大小写）时原样使用。
func bearerAuthorizationValue(value string) string {
	if len(value) >= len("bearer ") && strings.EqualFold(value[:len("bearer ")], "bearer ") {
		return value
	}
	return "Bearer " + value
}

// secretItems 逐请求读取凭据；不存在、停用、密文不可解一律返回哨兵，绝不回落到其他凭据。
func (t *authTransport) secretItems(ctx context.Context) ([]model.SecretItem, error) {
	if t.store == nil || t.srv.CredentialID == 0 {
		return nil, fmt.Errorf("resolve mcp upstream credential: %w", errUpstreamCredential)
	}
	cred, err := t.store.GetCredentialByID(ctx, t.srv.CredentialID)
	if err != nil {
		slog.Warn("MCP 上游凭据加载失败", "server_id", t.srv.ID,
			"credential_id", t.srv.CredentialID, "error", err)
		return nil, fmt.Errorf("load mcp upstream credential: %w", errUpstreamCredential)
	}
	if !cred.Enabled {
		return nil, fmt.Errorf("mcp upstream credential %d disabled: %w", cred.ID, errUpstreamCredential)
	}
	items, err := cred.GetSecrets()
	if err != nil {
		slog.Error("MCP 上游凭据解密失败", "server_id", t.srv.ID,
			"credential_id", cred.ID, "error", err)
		return nil, fmt.Errorf("decrypt mcp upstream credential: %w", errUpstreamCredential)
	}
	return items, nil
}

// stripInjectedHeaders 无条件剥掉本连接曾注入过的头名，补上 provider.CheckRedirect
// 只剥三个标准鉴权头的缺口（SecretItem.Key 可以是任意头名）。
// 只查内存集合、不二次读凭据表：凭据停用/删除/密文损坏/DB 抖动/轮换改头名
// 都不会留下漏剥的头，也不存在「解析失败后继续发请求」的 fail-open 分支。
func (t *authTransport) stripInjectedHeaders(req *http.Request) *http.Request {
	clone := req.Clone(req.Context())
	t.injectedMu.RLock()
	defer t.injectedMu.RUnlock()
	for key := range t.injected {
		clone.Header.Del(key)
	}
	return clone
}

// isHeaderSecret 判定密钥项位置；空 Location 按 header 处理，与 model.FirstHeaderSecretValue 一致。
func isHeaderSecret(it model.SecretItem) bool {
	switch strings.ToLower(strings.TrimSpace(it.Location)) {
	case "", model.SecretLocationHeader:
		return true
	default:
		return false
	}
}

// sameUpstreamHost 按 host+port 判同源（忽略 scheme），与 provider.sameHost 一致。
func sameUpstreamHost(reqURL *url.URL, rawServerURL string) bool {
	base, err := url.Parse(rawServerURL)
	if err != nil || base.Host == "" || reqURL == nil {
		return false
	}
	return strings.EqualFold(base.Host, reqURL.Host)
}
