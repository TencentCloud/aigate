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

package proxy

// 本文件实现流式响应的尾帧门 terminalGate。
//
// 设计要点：
//   - 非 text/event-stream 响应直通（不缓存、立即写、Flush 透传），普通非流式路径零变化；
//   - SSE 响应按空行（\n\n 或 \r\n\r\n）切分事件，始终只扣住最后一个完整事件与尾部
//     未成帧字节，之前的完整事件立即写到底层并 Flush；
//   - 记账成功调用 Release 写出扣住的尾部；记账失败调用 Abort 丢弃尾部（不写成功终态）。
//     Release/Abort 之后到达的写入直接透传，使错误响应/错误终态不被误扣；
//   - 与 guardrailSink 兼容：实现 Header/WriteHeader/Write/Flush/Unwrap，
//     且 Header 返回底层同一张 map，使响应头与 http.ResponseController 行为不受影响。

import (
	"context"
	"net/http"
	"strings"
)

// terminalGateKey 是尾帧门的 context 键（空结构体避免跨包冲突）。
type terminalGateKey struct{}

// withTerminalGate 用尾帧门包裹 writer，并把门挂到请求 ctx 上供记账阶段取用。
func withTerminalGate(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request) {
	g := &terminalGate{w: w}
	return g, r.WithContext(context.WithValue(r.Context(), terminalGateKey{}, g))
}

// terminalGateFromContext 读取请求 ctx 上的尾帧门；未挂载或 ctx 为 nil 时返回 nil。
func terminalGateFromContext(ctx context.Context) *terminalGate {
	if ctx == nil {
		return nil
	}
	g, _ := ctx.Value(terminalGateKey{}).(*terminalGate)
	return g
}

// registerAccountingSuccess 登记一个仅在记账成功且结果为 2xx 时、成功终态/响应放行前执行的回调。
// 典型用途是同步 response_states 落库：记账失败或结果失败时回调不执行。
func registerAccountingSuccess(ctx context.Context, fn func()) {
	if fn == nil {
		return
	}
	if g := terminalGateFromContext(ctx); g != nil {
		g.successCallbacks = append(g.successCallbacks, fn)
	}
}

// terminalGate 扣住 SSE 流最后一个完整事件，等记账成功后再释放。
type terminalGate struct {
	w http.ResponseWriter

	// pending 是已扣住但尚未写到底层的字节：最后一个完整事件与尾部未成帧字节。
	pending []byte
	// decided 标记是否已按 Content-Type 判定响应形态；sse 为判定结果。
	decided bool
	sse     bool
	// finished 标记已 Release（写出尾部）或 Abort（丢弃尾部）。
	// 此后所有写入直通底层，避免已进入错误收尾阶段的错误响应/错误终态被误扣。
	finished bool
	// successCallbacks 是记账成功后、成功终态/响应放行前执行的回调（仅执行一次）。
	successCallbacks []func()
}

// 编译期断言：门必须满足 http.ResponseWriter、Flusher 与 ResponseController 契约。
var (
	_ http.ResponseWriter                       = (*terminalGate)(nil)
	_ http.Flusher                              = (*terminalGate)(nil)
	_ interface{ Unwrap() http.ResponseWriter } = (*terminalGate)(nil)
)

// Header 返回底层真实 writer 的 header（同一张 map）。
func (g *terminalGate) Header() http.Header { return g.w.Header() }

// Unwrap 供 http.ResponseController 取得底层 ResponseWriter。
func (g *terminalGate) Unwrap() http.ResponseWriter { return g.w }

// decide 按 Content-Type 判定是否为 SSE 响应（判定一次后固定）。
func (g *terminalGate) decide() bool {
	if !g.decided {
		g.decided = true
		ct := strings.ToLower(g.w.Header().Get("Content-Type"))
		g.sse = strings.Contains(ct, "text/event-stream")
	}
	return g.sse
}

// WriteHeader 立即把状态码透传到底层：SSE 响应头必须先发给客户端，
// 且 buffer 模式下的 guardrailSink 在真正下发前不会调用到这里。
func (g *terminalGate) WriteHeader(code int) {
	_ = g.decide()
	g.w.WriteHeader(code)
}

// Write 对非 SSE 响应直通；对 SSE 响应累积并尽量下发除最后事件外的完整事件。
func (g *terminalGate) Write(p []byte) (int, error) {
	if !g.decide() || g.finished {
		return g.w.Write(p)
	}
	g.pending = append(g.pending, p...)
	if err := g.emitReady(); err != nil {
		return len(p), err
	}
	return len(p), nil
}

// emitReady 写出除最后一个完整事件外的全部完整事件，保留最后一个完整事件与尾部残余。
func (g *terminalGate) emitReady() error {
	ends := sseEventEnds(g.pending)
	if len(ends) == 0 {
		return nil
	}
	// 仅当至少有两个完整事件时才下发：ends[len-2] 是倒数第二个事件的结束位置。
	if len(ends) < 2 {
		return nil
	}
	emitEnd := ends[len(ends)-2]
	if emitEnd <= 0 {
		return nil
	}
	chunk := g.pending[:emitEnd]
	_, err := g.w.Write(chunk)
	// 已写出的字节从 pending 移除；即使底层报错也不再重复写出。
	g.pending = dropPendingPrefix(g.pending, emitEnd)
	if err == nil {
		g.flushUnderlying()
	}
	return err
}

// dropPendingPrefix 丢弃 pending 的前 n 字节（保留剩余内容，避免持有旧底层数组前缀）。
func dropPendingPrefix(buf []byte, n int) []byte {
	if n >= len(buf) {
		return nil
	}
	rest := make([]byte, len(buf)-n)
	copy(rest, buf[n:])
	return rest
}

// flushUnderlying 透传 Flush 到底层 writer（若其实现 http.Flusher）。
func (g *terminalGate) flushUnderlying() {
	if f, ok := g.w.(http.Flusher); ok {
		f.Flush()
	}
}

// Flush 透传到底层；SSE 尚未结束时不得把扣住的尾部刷出去。
func (g *terminalGate) Flush() {
	if g.finished || !g.decide() {
		g.flushUnderlying()
	}
}

// AccountingSuccess 标记记账成功：先执行登记的成功回调，再放行扣住的尾部。
// 仅用于 2xx 成功结果；记账失败/非 2xx 结果不得调用，以免写出 completed 持久化。
func (g *terminalGate) AccountingSuccess() {
	if g.finished {
		g.successCallbacks = nil
		return
	}
	callbacks := g.successCallbacks
	g.successCallbacks = nil
	for _, fn := range callbacks {
		if fn != nil {
			fn()
		}
	}
	g.releaseTail()
}

// Release 写出扣住的尾部并清理（不执行成功回调）；幂等，Abort 之后调用无操作。
func (g *terminalGate) Release() {
	g.successCallbacks = nil
	g.releaseTail()
}

// releaseTail 是 Release 与 AccountingSuccess 共用的尾部放出逻辑。
func (g *terminalGate) releaseTail() {
	if g.finished {
		return
	}
	if !g.decide() {
		g.finished = true
		return
	}
	pending := g.pending
	g.pending = nil
	g.finished = true
	if len(pending) == 0 {
		return
	}
	_, _ = g.w.Write(pending)
	g.flushUnderlying()
}

// Abort 丢弃扣住的尾部（不写成功终态）；幂等，之后的写入直接透传。
func (g *terminalGate) Abort() {
	g.successCallbacks = nil
	if g.finished {
		return
	}
	g.pending = nil
	g.finished = true
}

// sseEventEnds 返回 buf 中每个完整 SSE 事件结束位置（分隔符之后的下标）。
// 同时识别 \n\n 与 \r\n\r\n 两种空行分隔符；跨 Write 拆分的分隔符由调用方累积后再识别。
func sseEventEnds(buf []byte) []int {
	var ends []int
	for i := 0; i+1 < len(buf); {
		if buf[i] == '\n' && buf[i+1] == '\n' {
			ends = append(ends, i+2)
			i += 2
			continue
		}
		if i+3 < len(buf) && buf[i] == '\r' && buf[i+1] == '\n' && buf[i+2] == '\r' && buf[i+3] == '\n' {
			ends = append(ends, i+4)
			i += 4
			continue
		}
		i++
	}
	return ends
}
