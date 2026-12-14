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

// Package callback 实现 LLM 调用日志回调能力的插件契约、注册表与异步投递框架。
//
// 数据面中间件在推理入口采集请求/响应正文，proxy 在记账点通过 ctx 收集器注入
// 结构化事实；请求结束后组装成 Event，经有界队列批量交给所选实现异步投递。
// 回调失败只记日志，绝不影响数据面；核心只认 Plugin 接口与三个配置字符串。
package callback

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Usage 是一次 LLM 调用的 token 用量，与计费口径同源。
type Usage struct {
	PromptTokens           int
	CompletionTokens       int
	TotalTokens            int
	PromptCacheReadTokens  int
	PromptCacheWriteTokens int
}

// Facts 是数据面记账点注入的结构化事实（来自 proxy.logUsage）。
// 同一请求多次注入（fallback）时后写覆盖，attempts 由收集器累计。
type Facts struct {
	APIKeyID, UserID, GroupID uint
	ModelResolved, Provider   string
	Usage                     *Usage
	StatusCode, LatencyMS     int
}

// Event 是一次推理请求的完整观测记录，交给实现映射成后端事件。
type Event struct {
	ID                        string // trace id（16 字节 hex 或客户端指定）
	RequestID                 string // 网关请求 id（与 requestlog 共用，不受客户端 trace 覆盖）
	Start, End, CompletionAt  time.Time
	Path                      string
	Stream                    bool
	ModelRequested            string
	ModelResolved             string
	Provider                  string
	APIKeyID, UserID, GroupID uint
	EndUser                   string
	SessionID                 string
	StatusCode, LatencyMS     int
	BillingStatusCode         int // 记账点状态；已输出部分 SSE 后上游中断时可能与客户端可见状态不同
	Attempts                  int
	Error                     string
	Input, Output             []byte
	Truncated                 bool // 请求或响应任一侧被截断即为 true
	Usage                     *Usage
}

// Plugin 是日志回调实现的完整能力：装配期 Init、异步批量投递与关闭。
// Init 失败时 Open 会调用 Close 回收；实现必须保证 Close 在 Init 未完成的实例上安全（不得依赖 Init 已设置的字段）。
// Stop 的 ctx 到期时，Close 可能与尚未返回的 Deliver 并发，实现必须保证 Close 并发安全。
type Plugin interface {
	Name() string
	Init(ctx context.Context, raw json.RawMessage) error
	Deliver(ctx context.Context, events []Event) error
	Close() error
}

// Factory 创建某个实现的新实例。
type Factory func() Plugin

// Sink 是组装结果的下游出口（由异步 Dispatcher 实现），Submit 必须非阻塞。
type Sink interface {
	Submit(e Event)
}

var (
	factoriesMu sync.RWMutex
	factories   = map[string]Factory{}
)

// Register 注册一个实现，由各实现的 init 调用；空名或重名直接 panic（同 requestlog）。
func Register(name string, f Factory) {
	factoriesMu.Lock()
	defer factoriesMu.Unlock()
	if name == "" {
		panic("callback: plugin registered without a name")
	}
	if _, dup := factories[name]; dup {
		panic("callback: duplicate plugin registration: " + name)
	}
	factories[name] = f
}

// Names 返回全部已注册实现名，按字典序排序，供启动错误提示使用。
func Names() []string {
	factoriesMu.RLock()
	defer factoriesMu.RUnlock()
	names := make([]string, 0, len(factories))
	for name := range factories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Open 按名字取实现、创建实例并调用 Init；未知名字或 Init 失败都直接返回错误。
func Open(ctx context.Context, name string, raw json.RawMessage) (Plugin, error) {
	factoriesMu.RLock()
	f, ok := factories[name]
	factoriesMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown callback implementation %q (available: %s)", name, strings.Join(Names(), ", "))
	}
	p := f()
	if err := p.Init(ctx, raw); err != nil {
		_ = p.Close()
		return nil, fmt.Errorf("init callback plugin %q: %w", name, err)
	}
	return p, nil
}

// newID 生成 16 随机字节的 32 位十六进制 ID（Go 1.24 起 crypto/rand 不会返回错误）。
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
