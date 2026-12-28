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

// 工具目录：上游 tools/list 的 cursor 翻页、TTL 缓存与并发上限。
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/model"
)

const (
	// catalogTTL 是上游未声明 TTL 提示时的目录缓存时长。
	catalogTTL = 60 * time.Second
	// maxCatalogConcurrency 限制并发拉目录的 fan-out，避免上游拖慢数据面。
	maxCatalogConcurrency = 16
	// defaultRPCTimeout 是 timeout_seconds 未配置时单次 RPC 的超时。
	defaultRPCTimeout = 60 * time.Second
)

// catalogEntry 是一台上游服务器翻页拼成的完整目录；outcomes 只登记失败原因，
// ttlMS 是上游声明的 TTL 提示（0 表示未声明）。
type catalogEntry struct {
	tools    []*mcp.Tool
	outcomes map[string]string
	ttlMS    int64
}

// catalogCacheKey 是目录缓存键：注册表版本、服务器、凭据指纹、调用者/范围与协商出的协议版本。
// 过滤与加前缀每次现算，不进缓存；AllowedTools 因此不参与 key。
type catalogCacheKey struct {
	registryVersion       uint64
	serverID              uint
	credentialFingerprint string
	scope                 string
	protocolVersion       string
}

type cachedCatalog struct {
	entry     catalogEntry
	expiresAt time.Time
}

type catalogCache struct {
	mu      sync.Mutex
	entries map[catalogCacheKey]cachedCatalog
	byBase  map[catalogCacheKey]catalogCacheKey // 去掉协议版本的 base -> 实际完整 key
}

// gatewayCatalogCaches 按网关隔离缓存；Gateway 的字段由后续任务装配，本任务不改 gateway.go。
var gatewayCatalogCaches sync.Map // *Gateway -> *catalogCache

// catalogFetchSem 是全局的目录拉取并发上限；与缓存对象解耦，显式失效时不放宽上限。
var catalogFetchSem = make(chan struct{}, maxCatalogConcurrency)

func newCatalogCache() *catalogCache {
	return &catalogCache{
		entries: make(map[catalogCacheKey]cachedCatalog),
		byBase:  make(map[catalogCacheKey]catalogCacheKey),
	}
}

func (g *Gateway) catalogCache() *catalogCache {
	if c, ok := gatewayCatalogCaches.Load(g); ok {
		return c.(*catalogCache)
	}
	c, _ := gatewayCatalogCaches.LoadOrStore(g, newCatalogCache())
	return c.(*catalogCache)
}

// invalidateCatalog 显式失效目录缓存（管理面写操作与凭据轮换时调用）。
// 整体替换缓存对象：在途抓取仍持有旧对象，其结果不会被写回新缓存。
func (g *Gateway) invalidateCatalog() {
	gatewayCatalogCaches.Store(g, newCatalogCache())
}

func (c *catalogCache) get(key catalogCacheKey) (catalogEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cached, ok := c.entries[key]
	if !ok {
		return catalogEntry{}, false
	}
	if !time.Now().Before(cached.expiresAt) {
		delete(c.entries, key)
		if base := baseOf(key); c.byBase[base] == key {
			delete(c.byBase, base)
		}
		return catalogEntry{}, false
	}
	entry := cached.entry
	entry.tools = slices.Clone(entry.tools)
	return entry, true
}

// getByBase 在握手前按 base 查缓存。协议版本只有 connectUpstream 之后才可知；
// base 索引指向含协议版本的完整 key，让命中路径连握手都省掉。
func (c *catalogCache) getByBase(base catalogCacheKey) (catalogEntry, bool) {
	c.mu.Lock()
	full, ok := c.byBase[base]
	c.mu.Unlock()
	if !ok {
		return catalogEntry{}, false
	}
	entry, ok := c.get(full)
	return entry, ok
}

func (c *catalogCache) put(key catalogCacheKey, entry catalogEntry) {
	ttl := catalogTTL
	if entry.ttlMS > 0 {
		if hint := time.Duration(entry.ttlMS) * time.Millisecond; hint < ttl {
			ttl = hint
		}
	}
	entry.tools = slices.Clone(entry.tools)
	c.mu.Lock()
	defer c.mu.Unlock()
	// 同一 base 的协商协议版本变化时，旧完整 key 的条目立即失效。
	base := baseOf(key)
	if old, ok := c.byBase[base]; ok && old != key {
		delete(c.entries, old)
	}
	c.byBase[base] = key
	c.entries[key] = cachedCatalog{entry: entry, expiresAt: time.Now().Add(ttl)}
}

func baseOf(key catalogCacheKey) catalogCacheKey {
	key.protocolVersion = ""
	return key
}

// fetchCatalog 取一台上游服务器的完整工具目录：命中缓存则跳过 tools/list，
// 未命中时按 cursor 翻页取全，只缓存拼成的完整目录。
func (g *Gateway) fetchCatalog(ctx context.Context, srv *Server, scope *Scope) (catalogEntry, error) {
	c := g.catalogCache()
	base := catalogCacheKey{
		registryVersion:       g.registry.Version(),
		serverID:              srv.ID,
		credentialFingerprint: credentialFingerprint(ctx, g.store, srv),
		scope:                 scopeFingerprint(scope),
	}
	// 缓存命中连槽位都不占用：16 个卡住的 initialize 不得阻塞纯缓存命中的 tools/list。
	if entry, ok := c.getByBase(base); ok {
		return entry, nil
	}
	// 并发上限覆盖握手 + 翻页：不让 initialize 在 16 槽之外无限 fan-out（§8.13）。
	select {
	case catalogFetchSem <- struct{}{}:
	case <-ctx.Done():
		return catalogFailure(srv, ctx.Err()), fmt.Errorf("wait for catalog concurrency: %w", ctx.Err())
	}
	defer func() { <-catalogFetchSem }()
	// 等待信号量期间可能已有同 key 的抓取完成；命中则连握手都不必做。
	if entry, ok := c.getByBase(base); ok {
		return entry, nil
	}

	// http 握手的超时由 connectContext 按 timeout_seconds 施加；SSE 握手保持无 deadline（§8.5）。
	_, session, err := connectUpstream(ctx, srv, g.store)
	if err != nil {
		return catalogFailure(srv, err), fmt.Errorf("connect mcp upstream for catalog: %w", err)
	}
	defer func() { _ = session.Close() }()
	key := base
	if init := session.InitializeResult(); init != nil {
		key.protocolVersion = init.ProtocolVersion
	}
	if entry, ok := c.get(key); ok {
		return entry, nil
	}

	rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout(srv))
	defer cancel()
	tools, ttlMS, err := listAllTools(rpcCtx, session)
	if err != nil {
		return catalogFailure(srv, err), fmt.Errorf("list tools for mcp server %q: %w", srv.Name, err)
	}
	entry := catalogEntry{tools: tools, outcomes: map[string]string{}, ttlMS: ttlMS}
	c.put(key, entry)
	return entry, nil
}

// listAllTools 按 NextCursor 循环翻页；Session.ListTools 本身只取一页，且客户端另有 TTL 缓存层。
func listAllTools(ctx context.Context, session *mcp.ClientSession) ([]*mcp.Tool, int64, error) {
	var tools []*mcp.Tool
	var ttlMS int64
	var params *mcp.ListToolsParams
	cursor := ""
	for {
		res, err := session.ListTools(ctx, params)
		if err != nil {
			return nil, 0, err
		}
		tools = append(tools, res.Tools...)
		if hint := int64(res.TTLMs); hint > 0 && (ttlMS == 0 || hint < ttlMS) {
			ttlMS = hint
		}
		if res.NextCursor == "" {
			return tools, ttlMS, nil
		}
		if res.NextCursor == cursor {
			return nil, 0, fmt.Errorf("upstream tools/list repeated cursor %q", cursor)
		}
		cursor = res.NextCursor
		params = &mcp.ListToolsParams{Cursor: cursor}
	}
}

func rpcTimeout(srv *Server) time.Duration {
	if srv.TimeoutSeconds > 0 {
		return time.Duration(srv.TimeoutSeconds) * time.Second
	}
	return defaultRPCTimeout
}

// credentialFingerprint 把 auth_mode、凭据 ID 与凭据密文（不解密）哈希成指纹：
// 轮换或停用会改变缓存键，明文密钥不进键。
func credentialFingerprint(ctx context.Context, store *model.Store, srv *Server) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d", srv.AuthMode, srv.CredentialID)
	if (srv.AuthMode == upstreamCredentialMode || srv.AuthMode == upstreamBearerMode) && store != nil && srv.CredentialID > 0 {
		cred, err := store.GetCredentialByID(ctx, srv.CredentialID)
		if err != nil {
			// 凭据不可用时本轮连接也会失败，失败不进缓存；用固定标记占位。
			_, _ = fmt.Fprintf(h, "|unavailable")
		} else {
			_, _ = fmt.Fprintf(h, "|%t|%s|%s", cred.Enabled,
				cred.UpdatedAt.UTC().Format(time.RFC3339Nano), cred.SecretsJSON)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// scopeFingerprint 把调用者与本次服务器集合规范化成缓存键维度；RequestID 逐请求变化，不进 key。
func scopeFingerprint(scope *Scope) string {
	if scope == nil {
		return "-"
	}
	ids := make([]string, 0, len(scope.Servers))
	for _, srv := range scope.Servers {
		if srv != nil {
			ids = append(ids, fmt.Sprintf("%d", srv.ID))
		}
	}
	slices.Sort(ids)
	return fmt.Sprintf("%d/%d/%d/%s", scope.KeyID, scope.UserID, scope.GroupID, strings.Join(ids, ","))
}

// catalogFailure 构造失败目录：空工具集 + 一台服务器的失败原因，错误由调用方包装上报。
func catalogFailure(srv *Server, err error) catalogEntry {
	outcome := catalogOutcome(err)
	// 原始 err 链可能含上游 URL、query token 与响应体：只记结构化字段，err 仅供内部 %w 传播。
	slog.Warn("MCP 上游工具目录拉取失败", "server_id", srv.ID, "server_name", srv.Name, "outcome", outcome)
	return catalogEntry{outcomes: map[string]string{srv.Name: outcome}}
}

// catalogOutcome 把上游错误归类成 §8.9 的封闭取值。
func catalogOutcome(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errUpstreamCredential):
		return "unauthorized"
	case errors.Is(err, errUpstreamUnauthorized):
		return "unauthorized"
	default:
		return "unreachable"
	}
}
