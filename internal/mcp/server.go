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
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"aigate/internal/httpx"
	"aigate/internal/version"
)

const (
	// maxMCPBodyBytes 是两种下游传输共用的请求体上限（8 MiB）。
	maxMCPBodyBytes = 8 << 20
	// maxSSEProbeBytes 是捕获 SSE endpoint 事件时最多缓存的字节数。
	maxSSEProbeBytes = 1024
)

// newMCPServer 构造全进程唯一一份 SDK server：显式声明 tools 能力，但不注册任何静态工具。
func (g *Gateway) newMCPServer() *mcp.Server {
	// 不设 PageSize：0 即 SDK 默认 1000、负值会 panic；下游不分页靠中间件短路而非配置。
	server := mcp.NewServer(&mcp.Implementation{Name: "aigate-mcp", Version: version.Version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case "tools/list", "tools/call":
				// Task 9 在此短路到 g.handleListTools / g.handleCallTool；本任务不实现业务逻辑。
			}
			return next(ctx, method, req)
		}
	})
	return server
}

// Close 在停机预算内关闭所有下游 SDK 会话，并清空会话绑定表。
func (g *Gateway) Close(ctx context.Context) error {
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
	g.sessions.Range(func(key, _ any) bool {
		g.sessions.Delete(key)
		return true
	})
	return closeErr
}

// wrapStreamable 逐请求鉴权与会话复核，并在 initialize 响应写出前绑定新会话。
func (g *Gateway) wrapStreamable(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(streamableSessionHeader)
		_, scope, ok := g.authKeyMCP(w, r)
		if !ok {
			return
		}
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
			// GET 建连：SDK 把新 session id 写进首个 endpoint 事件，捕获后绑定身份。
			w = &sseSessionWriter{ResponseWriter: w, gateway: g, scope: scope}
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
		w.gateway.bindSession(id, w.scope)
		w.bound = true
		return
	}
}

// Unwrap 让 SDK 的 ResponseController 仍能刷新 SSE 流。
func (w *sseSessionWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
