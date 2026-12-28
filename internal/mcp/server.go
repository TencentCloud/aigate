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

// 下游服务端实现层：SDK server 装配、两种传输的鉴权/会话包装与停机清理。
package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/requestlog"
	"aigate/internal/version"
)

const (
	// maxMCPBodyBytes 是两种下游传输共用的请求体上限（8 MiB）。
	maxMCPBodyBytes = 8 << 20
	// maxSSEProbeBytes 是捕获 SSE endpoint 事件时最多缓存的字节数。
	maxSSEProbeBytes = 1024
	// mcpScopeHeader 是 wrapStreamable 逐请求覆盖的内部收窄头：本次范围的 server_id 逗号分隔。
	// SDK 不把 URL/PathValue 交给中间件，只把入站 Header 放进 RequestExtra.Header。
	mcpScopeHeader = "x-aigate-mcp-scope"
	// emptyScopeHeaderValue 表示本次范围为空；与「未提供收窄通道」的空串区分。
	emptyScopeHeaderValue = "-"
	// 对外 API 错误文案统一用英文；固定文案绝不拼接上游错误链（可能含 URL/响应体/token）。
	msgMCPScopeUnavailable   = "request scope unavailable"
	msgMCPAllCatalogsFailed  = "every MCP server in scope failed to list tools"
	msgMCPCredentialMissing  = "upstream credential unavailable"
	msgMCPCredentialRejected = "upstream rejected credential"
	msgMCPAggregateFailed    = "failed to aggregate tool catalog"
)

// errScopeUnavailable 是中间件内部哨兵；固定文案由 internalRPCError 给出。
var errScopeUnavailable = errors.New("mcp request scope unavailable")

// scopeContextKey 是中间件派生给 handleListTools/handleCallTool 的本次范围；绝不写入 SDK 的 next ctx。
type scopeContextKey struct{}

// sseScopeContextKey 是 wrapSSE 建流时注入 GET 请求 ctx 的范围：SSE 不填 RequestExtra.Header，
// 而 SDK 的 jsonrpc handler ctx 派生自该 GET 请求。
type sseScopeContextKey struct{}

// streamableScopeContextKey 是 wrapStreamable 注入 r.WithContext 的本次范围（§8.8）。
// SDK 只在建连时把 req.Context() 交给 jsonrpc handler，故仅建连那次请求的中间件可见；
// 后续消息的逐请求通道是 mcpScopeHeader，本 key 只作回落。
type streamableScopeContextKey struct{}

// newMCPServer 构造全进程唯一一份 SDK server：显式声明 tools 能力，但不注册任何静态工具。
func (g *Gateway) newMCPServer() *mcp.Server {
	// 不设 PageSize：0 即 SDK 默认 1000、负值会 panic；下游不分页靠中间件短路而非配置。
	server := mcp.NewServer(&mcp.Implementation{Name: "aigate-mcp", Version: version.Version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case "tools/list", "tools/call":
				// 每次请求现算范围，派生 ctx 给自己的 handler；不调 next，短路 SDK 的静态注册。
				scope, err := g.requestScope(ctx, req)
				if err != nil {
					return nil, internalRPCError(msgMCPScopeUnavailable)
				}
				derived := context.WithValue(ctx, scopeContextKey{}, scope)
				if method == "tools/list" {
					return g.handleListTools(derived, req)
				}
				return g.handleCallTool(derived, req)
			}
			return next(ctx, method, req)
		}
	})
	return server
}

// requestScope 从本次请求头现算范围；SSE 无 Extra.Header 时按建流 GET 的冻结集合与
// 当次授权求交现算，缺失一律失败。
func (g *Gateway) requestScope(ctx context.Context, req mcp.Request) (*Scope, error) {
	scope, err := g.scopeFromRequest(req)
	if err == nil {
		// 优先与本次请求的收窄范围求交：内部头由 wrapStreamable 逐请求覆盖，SDK 会把
		// 入站 Header 原样放进 RequestExtra.Header，因此 PathValue/?servers= 求值结果可达。
		// handler ctx 只在建连那次请求里派生自当次 req.Context()，故 ctx 值仅作回落。
		if extra := req.GetExtra(); extra != nil && extra.Header != nil {
			if ids := parseScopeHeader(extra.Header.Get(mcpScopeHeader)); ids != nil {
				return narrowScope(scope, ids), nil
			}
		}
		if s, ok := ctx.Value(streamableScopeContextKey{}).(*Scope); ok && s != nil {
			scope = narrowScope(scope, serverIDSet(s.Servers))
		}
		return scope, nil
	}
	if extra := req.GetExtra(); extra == nil || extra.Header == nil {
		if s, ok := ctx.Value(sseScopeContextKey{}).(*Scope); ok && s != nil {
			return g.sseRequestScope(ctx, s)
		}
	}
	return nil, err
}

// scopeFromRequest 用 req.GetExtra().Header 现算本次范围：复原最小 HTTP 请求后复用
// authKeyMCP 的密钥校验、范围求值与会话复核，不把 Scope 写进 SDK 的 handler ctx。
func (g *Gateway) scopeFromRequest(req mcp.Request) (*Scope, error) {
	extra := req.GetExtra()
	if extra == nil || extra.Header == nil || g.store == nil {
		return nil, errScopeUnavailable
	}
	headers := extra.Header.Clone()
	// 复原请求没有 URL 查询与 PathValue：客户端自带的 x-mcp-servers 会与内部头二次求交，
	// 与 §8.8「取其一（query 优先）」冲突。内部头由 wrapStreamable 逐请求覆盖，是唯一收窄通道。
	headers.Del(mcpServersHeader)
	r := &http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{Path: "/mcp"},
		Header: headers,
	}
	capture := &authCaptureWriter{header: make(http.Header)}
	// 外层包装已生成请求 ID 并回写响应头；沿用同一 ID，供后续审计行对账。
	if id := extra.Header.Get(requestlog.RequestIDHeader); id != "" {
		capture.header.Set(requestlog.RequestIDHeader, id)
	}
	_, scope, ok := g.authKeyMCP(capture, r)
	if !ok {
		return nil, errScopeUnavailable
	}
	return scope, nil
}

// sseRequestScope 逐请求按 s.KeyID 重读服务器授权，与建流 GET 冻结的服务器集合求交，
// 再用注册表丢掉已停用/删除的服务器。SSE 的 SDK handler ctx 派生自该 GET，收窄条件
// 只在建流时可见；但撤销授权必须立刻生效，且不能被后续授权扩大（只收窄不扩大）。
// 工具级 AllowedTools 仍由 keyToolGrants 每请求重读，作用在正确的服务器集合上。
func (g *Gateway) sseRequestScope(ctx context.Context, frozen *Scope) (*Scope, error) {
	if frozen == nil || g.store == nil {
		return nil, errScopeUnavailable
	}
	rows, err := g.store.ListKeyMCPServers(ctx, frozen.KeyID)
	if err != nil {
		return nil, fmt.Errorf("list key mcp servers for sse: %w", err)
	}
	granted := make(map[uint]bool, len(rows))
	for i := range rows {
		granted[rows[i].MCPServerID] = true
	}
	servers := make([]*Server, 0, len(frozen.Servers))
	for _, srv := range frozen.Servers {
		if srv == nil || !granted[srv.ID] {
			continue
		}
		if current := g.registry.ByID(srv.ID); current != nil {
			servers = append(servers, current)
		}
	}
	scope := *frozen
	scope.Servers = servers
	return &scope, nil
}

// serverIDSet 把服务器集合规范化成 ID 集合，供范围求交。
func serverIDSet(servers []*Server) map[uint]bool {
	ids := make(map[uint]bool, len(servers))
	for _, srv := range servers {
		if srv != nil {
			ids[srv.ID] = true
		}
	}
	return ids
}

// scopeHeaderValue 把本次范围编码成内部头值：只含数字 ID，不含 URL 或明文凭据。
func scopeHeaderValue(scope *Scope) string {
	if scope == nil {
		return emptyScopeHeaderValue
	}
	ids := make([]string, 0, len(scope.Servers))
	for _, srv := range scope.Servers {
		if srv != nil {
			ids = append(ids, strconv.FormatUint(uint64(srv.ID), 10))
		}
	}
	if len(ids) == 0 {
		return emptyScopeHeaderValue
	}
	return strings.Join(ids, ",")
}

// parseScopeHeader 解析内部头；空串表示本次请求没有收窄通道，返回 nil。
func parseScopeHeader(raw string) map[uint]bool {
	if raw == "" {
		return nil
	}
	ids := map[uint]bool{}
	if raw == emptyScopeHeaderValue {
		return ids
	}
	for _, part := range strings.Split(raw, ",") {
		if id, err := strconv.ParseUint(part, 10, 64); err == nil {
			ids[uint(id)] = true
		}
	}
	return ids
}

// narrowScope 只收窄不扩大：逐请求现算的授权集合与本次请求的服务器 ID 集合求交。
func narrowScope(scope *Scope, ids map[uint]bool) *Scope {
	if scope == nil || ids == nil {
		return scope
	}
	out := make([]*Server, 0, len(scope.Servers))
	for _, srv := range scope.Servers {
		if srv != nil && ids[srv.ID] {
			out = append(out, srv)
		}
	}
	scope.Servers = out
	return scope
}

// handleListTools 并发拉各台上游目录、三级过滤、加前缀、截断，并汇总失败 outcomes。
func (g *Gateway) handleListTools(ctx context.Context, req mcp.Request) (mcp.Result, error) {
	scope, ok := scopeFromContext(ctx)
	if !ok || scope == nil {
		return nil, internalRPCError(msgMCPScopeUnavailable)
	}
	if _, ok := req.GetParams().(*mcp.ListToolsParams); !ok {
		return nil, invalidParamsError("invalid tools/list params")
	}
	entries := make(map[uint]catalogEntry, len(scope.Servers))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failures atomic.Int64
	attempts := 0
	for _, srv := range scope.Servers {
		if srv == nil {
			continue
		}
		attempts++
		wg.Add(1)
		go func(srv *Server) {
			defer wg.Done()
			// fetchCatalog 的 %w 链含上游 URL/响应体：只登记结构化 outcome，不外传 err。
			entry, err := g.fetchCatalog(ctx, srv, scope)
			if err != nil {
				failures.Add(1)
			}
			mu.Lock()
			entries[srv.ID] = entry
			mu.Unlock()
		}(srv)
	}
	wg.Wait()
	if attempts > 0 && failures.Load() == int64(attempts) {
		return nil, internalRPCError(msgMCPAllCatalogsFailed)
	}
	res, err := g.aggregateCatalog(ctx, scope, entries)
	if err != nil {
		// 只记结构化字段，不记原始 err（数据库错误也不进客户端文案）。
		slog.Warn("MCP 工具目录聚合失败", "key_id", scope.KeyID, "outcome", catalogOutcome(err))
		return nil, internalRPCError(msgMCPAggregateFailed)
	}
	return res, nil
}

// handleCallTool 反解前缀、复核范围与过滤，再把调用路由到对应上游（bare 名 + 原始参数）。
// 审计行只装元数据，由延后的 Submit 非阻塞投递；客户端取消（ctx 取消）不写行。
func (g *Gateway) handleCallTool(ctx context.Context, req mcp.Request) (mcp.Result, error) {
	started := time.Now()
	audit := model.MCPToolCall{}
	auditReady := false
	defer func() {
		// 客户端取消（含 notifications/cancelled 与会话取消）时 ctx 已结束，不落审计行。
		// M1 已知限制：SDK v1.9.1 对 stateful Streamable/SSE 在 connect 里 detach HTTP
		// 请求 ctx，HTTP 级 TCP 断连不会取消这里的 ctx，调用会在 rpcTimeout 后落一行
		// upstream_timeout；PropagateRequestCancellation 只覆盖 >=2026-07-28 的
		// stateless/ephemeral 路径，M1 无可达实现，留 M2 重连/续传期评估（§8.9 step 7 waiver）。
		if !auditReady || ctx.Err() != nil || g.writer == nil {
			return
		}
		audit.LatencyMS = int(time.Since(started).Milliseconds())
		audit.CreatedAt = time.Now().UTC()
		// 队列满只由 Submit 计数并告警，绝不影响响应。
		g.writer.Submit(audit)
	}()
	scope, ok := scopeFromContext(ctx)
	if !ok || scope == nil {
		return nil, internalRPCError(msgMCPScopeUnavailable)
	}
	// SSE 的 ctx scope 携带建流 GET 的 RequestID；Streamable 的 scope 逐请求现算，同样用它对账。
	audit.RequestID = scope.RequestID
	audit.APIKeyID = scope.KeyID
	audit.UserID = scope.UserID
	audit.GroupID = scope.GroupID
	if extra := req.GetExtra(); extra != nil && extra.Header != nil {
		audit.SessionID = extra.Header.Get(streamableSessionHeader)
	}
	auditReady = true
	params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
	if !ok || params == nil {
		audit.ErrorKind = ErrorKindInvalidArguments
		return nil, invalidParamsError("invalid tools/call params")
	}
	name := params.Name
	audit.NamespacedToolName = name
	prefix, bare, ok := splitToolName(name, g.registry.Prefixes())
	if !ok || bare == "" {
		audit.ErrorKind = ErrorKindToolNotFound
		return nil, invalidParamsError(fmt.Sprintf("unknown tool '%s'", name))
	}
	srv := g.registry.ByPrefix(prefix)
	if srv == nil {
		audit.ErrorKind = ErrorKindToolNotFound
		return nil, invalidParamsError(fmt.Sprintf("unknown tool '%s'", name))
	}
	audit.MCPServerID = srv.ID
	audit.MCPServerName = srv.Name
	audit.ToolName = bare
	audit.ArgumentsBytes = len(params.Arguments)
	if !scopeHasServer(scope, srv.ID) {
		audit.ErrorKind = ErrorKindForbidden
		return nil, invalidParamsError(fmt.Sprintf("tool '%s' is not available to this key", name))
	}
	grants, err := g.keyToolGrants(ctx, scope)
	if err != nil {
		slog.Warn("MCP 密钥工具授权读取失败", "key_id", scope.KeyID, "outcome", catalogOutcome(err))
		audit.ErrorKind = ErrorKindUpstreamError
		return nil, internalRPCError(msgMCPAggregateFailed)
	}
	// 列举期过滤过，调用期再复核一次，防目录缓存陈旧造成越权调用。
	if len(filterTools([]*mcp.Tool{{Name: bare}}, srv, grants[srv.ID])) == 0 {
		audit.ErrorKind = ErrorKindForbidden
		return nil, invalidParamsError(fmt.Sprintf("tool '%s' is not available to this key", name))
	}
	// connectUpstream 对 http 握手按 rpcTimeout 限时（SSE 握手保持无 deadline，
	// 其 ctx 被长期监视）；单次 RPC 另有 context 超时。
	_, session, err := connectUpstream(ctx, srv, g.store)
	if err != nil {
		slog.Warn("MCP 工具调用上游连接失败", "server_id", srv.ID,
			"server_name", srv.Name, "outcome", catalogOutcome(err))
		audit.ErrorKind = connectErrorKind(err)
		return nil, callUpstreamError(srv, err)
	}
	defer func() { _ = session.Close() }()
	rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout(srv))
	defer cancel()
	var args any
	if len(params.Arguments) > 0 {
		args = params.Arguments
	}
	res, err := session.CallTool(rpcCtx, &mcp.CallToolParams{Name: bare, Arguments: args})
	if err != nil {
		slog.Warn("MCP 工具调用上游失败", "server_id", srv.ID,
			"server_name", srv.Name, "outcome", catalogOutcome(err))
		audit.ErrorKind = callErrorKind(err)
		return nil, callUpstreamError(srv, err)
	}
	if res != nil {
		audit.IsError = res.IsError
		audit.ResultBytes = callResultBytes(res)
	}
	return res, nil
}

func scopeHasServer(scope *Scope, id uint) bool {
	for _, srv := range scope.Servers {
		if srv != nil && srv.ID == id {
			return true
		}
	}
	return false
}

// scopeFromContext 取中间件派生给 handler 的本次范围（后续任务的审计字段也由此取）。
func scopeFromContext(ctx context.Context) (*Scope, bool) {
	scope, ok := ctx.Value(scopeContextKey{}).(*Scope)
	return scope, ok && scope != nil
}

// callUpstreamError 把上游错误归类成固定文案；凭据类失败优先，绝不回落或透传错误链。
func callUpstreamError(srv *Server, err error) error {
	if errors.Is(err, errUpstreamCredential) {
		return internalRPCError(msgMCPCredentialMissing)
	}
	if errors.Is(err, errUpstreamUnauthorized) {
		return internalRPCError(msgMCPCredentialRejected)
	}
	return internalRPCError(fmt.Sprintf("failed to reach MCP server '%s'", srv.Name))
}

// 普通 error 只会被 SDK 包成 -32603；显式给 jsonrpc.Error 才能控制码与文案。
func invalidParamsError(message string) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: message}
}

func internalRPCError(message string) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: message}
}

// Close 在停机预算内关闭所有下游 SDK 会话，并清空会话绑定表。
func (g *Gateway) Close(ctx context.Context) error {
	g.stopRegistryRefresh(ctx)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("close mcp gateway: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		var firstErr error
		for ss := range g.server.Sessions() {
			if err := ss.Close(); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("close mcp server session: %w", err)
			}
		}
		done <- firstErr
	}()
	var closeErr error
	select {
	case closeErr = <-done:
	case <-ctx.Done():
		closeErr = fmt.Errorf("close mcp gateway: %w", ctx.Err())
	}
	// 无论 SDK 会话是否在预算内关完，绑定表都要清掉，避免复用时残留旧身份。
	g.sessions.clear()
	// 最后排空审计队列：与其余 Stop 共用同一停机预算，不延长停机。
	g.writer.Stop(ctx)
	return closeErr
}

// wrapStreamable 逐请求鉴权与会话复核，并在 initialize 响应写出前绑定新会话。
func (g *Gateway) wrapStreamable(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 先清掉客户端自带的同名值：内部收窄头只能由本层生成，且随后用 Set 覆盖。
		r.Header.Del(mcpScopeHeader)
		id := r.Header.Get(streamableSessionHeader)
		_, scope, ok := g.authKeyMCP(w, r)
		if !ok {
			return
		}
		// SDK 把入站请求头放进 RequestExtra.Header；沿用外层生成的请求 ID 供中间件现算范围时对账。
		if rid := w.Header().Get(requestlog.RequestIDHeader); rid != "" {
			r.Header.Set(requestlog.RequestIDHeader, rid)
		}
		// 逐请求覆盖内部头：客户端伪造也只会被服务端值覆盖，且中间件只用它求交（只收窄不扩大）。
		r.Header.Set(mcpScopeHeader, scopeHeaderValue(scope))
		// 注入本次请求算出的范围（含 PathValue 与 ?servers= 收窄），供中间件求交（§8.8）。
		r = r.WithContext(context.WithValue(r.Context(), streamableScopeContextKey{}, scope))
		// 每个带会话 id 的 GET/POST/DELETE 都先复核；未绑定 id 一律 fail-closed 得 403。
		if id != "" && !g.checkSession(id, scope) {
			httpx.WriteError(w, http.StatusForbidden, msgMCPSessionForbidden)
			return
		}
		wrapped := &streamableSessionWriter{ResponseWriter: w, gateway: g, scope: scope}
		next.ServeHTTP(wrapped, r)
		// 204 表示会话正常结束；404 表示 SDK 侧会话已不存在，两种都该清掉绑定。
		if r.Method == http.MethodDelete && id != "" &&
			(wrapped.status == http.StatusNoContent || wrapped.status == http.StatusNotFound) {
			g.unbindSession(id)
		}
	})
}

// streamableSessionWriter 在 SDK 写出 initialize 响应头里的 Mcp-Session-Id 时绑定会话身份。
type streamableSessionWriter struct {
	http.ResponseWriter
	gateway *Gateway
	scope   *Scope
	status  int
	bound   bool
}

func (w *streamableSessionWriter) WriteHeader(code int) {
	w.bindFromHeader()
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *streamableSessionWriter) Write(p []byte) (int, error) {
	w.bindFromHeader()
	return w.ResponseWriter.Write(p)
}

func (w *streamableSessionWriter) bindFromHeader() {
	if w.bound {
		return
	}
	// 写响应之前绑定，避免客户端拿到 session id 后抢先复用未绑定的会话。
	id := w.Header().Get(streamableSessionHeader)
	if id == "" {
		return
	}
	w.bound = true
	w.gateway.bindSession(id, w.scope)
}

// Unwrap 让 SDK 的 ResponseController 仍能刷新 SSE 流。
func (w *streamableSessionWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// wrapSSE 逐请求鉴权与会话复核：身份不符/未绑定的 ?sessionid= 按 SSE 口径回 401。
func (g *Gateway) wrapSSE(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get(sseSessionParam)
		// authKeyMCP 的会话兜底会写 403；先捕获响应，只重放一次且把 403 换成 SSE 的 401。
		capture := &authCaptureWriter{header: make(http.Header)}
		_, scope, ok := g.authKeyMCP(capture, r)
		copyResponseHeader(w.Header(), capture.header)
		if !ok {
			status := capture.status
			if status == 0 {
				status = http.StatusInternalServerError
			}
			if id != "" && status == http.StatusForbidden {
				httpx.WriteError(w, http.StatusUnauthorized, msgMCPSessionForbidden)
				return
			}
			w.WriteHeader(status)
			_, _ = io.Copy(w, &capture.body)
			return
		}
		if id != "" && !g.checkSession(id, scope) {
			httpx.WriteError(w, http.StatusUnauthorized, msgMCPSessionForbidden)
			return
		}
		if id == "" && r.Method == http.MethodGet {
			// GET 建流：SDK 把新 session id 写进首个 endpoint 事件，捕获后绑定身份。
			writer := &sseSessionWriter{ResponseWriter: w, gateway: g, scope: scope}
			w = writer
			// GET 退出时 SDK 会删掉自己的 SSE 会话；网关绑定表同步解绑，避免条目与 *Scope 泄漏。
			defer func() { g.unbindSession(writer.sessionID) }()
			// SSE 不填 RequestExtra.Header，且其 jsonrpc handler ctx 派生自本次 GET；
			// 逐请求 checkSession 已保证会话身份不变，把本次范围放进 ctx 供中间件求交。
			r = r.WithContext(context.WithValue(r.Context(), sseScopeContextKey{}, scope))
		}
		next.ServeHTTP(w, r)
	})
}

// authCaptureWriter 承接 authKeyMCP 写出的错误响应，不直接发给客户端。
type authCaptureWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *authCaptureWriter) Header() http.Header { return w.header }

func (w *authCaptureWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *authCaptureWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func copyResponseHeader(dst, src http.Header) {
	for name, values := range src {
		for _, v := range values {
			dst.Add(name, v)
		}
	}
}

// sseSessionWriter 从 SDK 的首个 endpoint 事件里捕获 ?sessionid= 并绑定调用方身份。
type sseSessionWriter struct {
	http.ResponseWriter
	gateway *Gateway
	scope   *Scope
	buf     []byte
	bound   bool
	// sessionID 是 capture 从 endpoint 事件里捕获的会话 id，供 GET 返回时解绑。
	sessionID string
}

func (w *sseSessionWriter) Write(p []byte) (int, error) {
	w.capture(p)
	return w.ResponseWriter.Write(p)
}

func (w *sseSessionWriter) capture(p []byte) {
	if w.bound || len(w.buf) >= maxSSEProbeBytes {
		return
	}
	chunk := p
	if remain := maxSSEProbeBytes - len(w.buf); len(chunk) > remain {
		chunk = chunk[:remain]
	}
	w.buf = append(w.buf, chunk...)
	for _, line := range bytes.Split(w.buf, []byte("\n")) {
		data, ok := bytes.CutPrefix(line, []byte("data: "))
		if !ok {
			continue
		}
		u, err := url.Parse(string(data))
		if err != nil {
			continue
		}
		id := u.Query().Get(sseSessionParam)
		if id == "" {
			continue
		}
		w.sessionID = id
		w.gateway.bindSession(id, w.scope)
		w.bound = true
		return
	}
}

// Unwrap 让 SDK 的 ResponseController 仍能刷新 SSE 流。
func (w *sseSessionWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
