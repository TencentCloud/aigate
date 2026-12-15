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

// 管理面导出访问器：连通性探测、完整工具目录、注册表与目录缓存失效。
// 连接与目录逻辑留在本包，管理面 handler 只做编解码。

package mcp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"aigate/internal/model"
)

// maxProbePreviewTools 限制探测响应里的工具摘要数量（完整目录走 ToolCatalog）。
const maxProbePreviewTools = 10

// ProbeTool 是探测结果里的工具摘要。
type ProbeTool struct {
	Name        string
	Description string
}

// ProbeResult 是一台上游服务器的探测结果；凭据解析失败以 error 返回，其余失败
// 体现在 ErrorKind/Message（由管理面按 200 + ok=false 写出）。
type ProbeResult struct {
	LatencyMS     int64
	ServerName    string
	ServerVersion string
	ToolCount     int
	Tools         []ProbeTool
	ErrorKind     string
	Message       string
}

// CatalogTool 是完整工具目录的一项；Allowed 由服务器级白/黑名单判定。
type CatalogTool struct {
	Name        string
	Description string
	Allowed     bool
}

// ServerFromModel 把数据层实体解码成运行时视图，供管理面读取已保存服务器与探测未保存表单。
func ServerFromModel(row *model.MCPServer) (*Server, error) {
	return serverFromModel(row)
}

// Registry 返回进程内注册表（只读使用；写操作后 Version 递增）。
func (g *Gateway) Registry() *Registry { return g.registry }

// InvalidateCatalog 失效目录缓存，供管理面写操作调用。
func (g *Gateway) InvalidateCatalog() { g.invalidateCatalog() }

// ClassifyUpstreamError 把上游错误归类成 §8.9 的封闭枚举，供管理面写结构化日志。
// 只返回枚举，不带上游 URL、query token、凭据明文或响应体。
func ClassifyUpstreamError(err error) string { return catalogOutcome(err) }

// ProbeUpstream 连接一台上游、完成 initialize 并拉完整 tools/list；
// 探测失败不是接口调用失败，除凭据解析失败外一律以结果形式返回。
func (g *Gateway) ProbeUpstream(ctx context.Context, srv *Server) (ProbeResult, error) {
	start := time.Now()
	_, session, err := connectUpstream(ctx, srv, g.store)
	if err != nil {
		if errors.Is(err, errUpstreamCredential) {
			return ProbeResult{}, fmt.Errorf("connect mcp upstream for probe: %w", err)
		}
		return probeFailure(start, err), nil
	}
	defer func() { _ = session.Close() }()

	var name, version string
	if init := session.InitializeResult(); init != nil && init.ServerInfo != nil {
		name, version = init.ServerInfo.Name, init.ServerInfo.Version
	}
	rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout(srv))
	defer cancel()
	tools, _, err := listAllTools(rpcCtx, session)
	if err != nil {
		if errors.Is(err, errUpstreamCredential) {
			return ProbeResult{}, fmt.Errorf("list mcp tools for probe: %w", err)
		}
		return probeFailure(start, err), nil
	}
	preview := tools
	if len(preview) > maxProbePreviewTools {
		preview = preview[:maxProbePreviewTools]
	}
	out := make([]ProbeTool, 0, len(preview))
	for _, tool := range preview {
		if tool == nil {
			continue
		}
		out = append(out, ProbeTool{Name: tool.Name, Description: tool.Description})
	}
	return ProbeResult{
		LatencyMS:     probeLatencyMS(start),
		ServerName:    name,
		ServerVersion: version,
		ToolCount:     len(tools),
		Tools:         out,
	}, nil
}

// ToolCatalog 取一台服务器的完整目录（含被服务器级白/黑名单过滤掉的），逐项标注 allowed。
func (g *Gateway) ToolCatalog(ctx context.Context, srv *Server) ([]CatalogTool, error) {
	entry, err := g.fetchCatalog(ctx, srv, &Scope{Servers: []*Server{srv}})
	if err != nil {
		return nil, fmt.Errorf("fetch mcp tool catalog: %w", err)
	}
	allowed := make(map[string]bool)
	for _, tool := range filterTools(entry.tools, srv, nil) {
		allowed[tool.Name] = true
	}
	out := make([]CatalogTool, 0, len(entry.tools))
	for _, tool := range entry.tools {
		if tool == nil || tool.Name == "" {
			continue
		}
		out = append(out, CatalogTool{
			Name:        tool.Name,
			Description: tool.Description,
			Allowed:     allowed[tool.Name],
		})
	}
	return out, nil
}

// probeFailure 把上游错误归类成封闭枚举；不回显原始错误链（可能含 URL 与凭据明文）。
func probeFailure(start time.Time, err error) ProbeResult {
	outcome := catalogOutcome(err)
	message := "upstream mcp server is unreachable"
	switch outcome {
	case "timeout":
		message = "upstream mcp server timed out"
	case "unauthorized":
		message = "upstream credential unavailable"
	}
	return ProbeResult{LatencyMS: probeLatencyMS(start), ErrorKind: outcome, Message: message}
}

// probeLatencyMS 把往返耗时取整为毫秒；耗时为正但不足 1ms 时记为 1。
func probeLatencyMS(start time.Time) int64 {
	d := time.Since(start)
	ms := d.Milliseconds()
	if ms == 0 && d > 0 {
		return 1
	}
	return ms
}
