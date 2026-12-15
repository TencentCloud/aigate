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

// 聚合：工具名前缀加/解、三级过滤与下游 tools/list 结果组装。
package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// ToolPrefixSeparator 是前缀与上游工具名之间的分隔符。
	ToolPrefixSeparator = "-"
	// maxCatalogTools 是单次 tools/list 返回的工具总数上限，超限截断且不分页。
	maxCatalogTools    = 2000
	metaServerName     = "aigate/server_name"
	metaServerOutcomes = "aigate/server_outcomes"
	metaTruncated      = "aigate/truncated"
)

// splitToolName 反解工具名：在已知前缀里取最长匹配，不按第一个分隔符切。
// 前缀列表本身无需有序；历史数据里前缀自带分隔符时也能正确反解。
func splitToolName(name string, prefixes []string) (prefix, bare string, ok bool) {
	for _, candidate := range prefixes {
		if candidate == "" || len(candidate) <= len(prefix) {
			continue
		}
		if strings.HasPrefix(name, candidate+ToolPrefixSeparator) {
			prefix = candidate
		}
	}
	if prefix == "" {
		return "", "", false
	}
	return prefix, strings.TrimPrefix(name, prefix+ToolPrefixSeparator), true
}

// namespacedName 把前缀与上游原始工具名拼成下游工具名。
func namespacedName(prefix, bare string) string {
	return prefix + ToolPrefixSeparator + bare
}

// aggregateCatalog 把各台目录按本次范围过滤、加前缀并聚合成一份下游 tools/list 结果。
// 过滤与加前缀每次现算，不进缓存，权限变更立刻生效。
func (g *Gateway) aggregateCatalog(ctx context.Context, scope *Scope, entries map[uint]catalogEntry) (*mcp.ListToolsResult, error) {
	grants, err := g.keyToolGrants(ctx, scope)
	if err != nil {
		return nil, err
	}
	var tools []*mcp.Tool
	outcomes := map[string]string{}
	if scope != nil {
		for _, srv := range scope.Servers {
			if srv == nil {
				continue
			}
			entry, ok := entries[srv.ID]
			if !ok {
				continue
			}
			for name, outcome := range entry.outcomes {
				outcomes[name] = outcome
			}
			tools = append(tools, namespaceTools(filterTools(entry.tools, srv, grants[srv.ID]), srv)...)
		}
	}
	return buildListToolsResult(tools, outcomes), nil
}

// keyToolGrants 逐请求读取密钥级 AllowedTools（空 = 不收窄），不进目录缓存。
func (g *Gateway) keyToolGrants(ctx context.Context, scope *Scope) (map[uint][]string, error) {
	grants := map[uint][]string{}
	if scope == nil || scope.KeyID == 0 || g.store == nil {
		return grants, nil
	}
	rows, err := g.store.ListKeyMCPServers(ctx, scope.KeyID)
	if err != nil {
		return nil, fmt.Errorf("list key mcp servers: %w", err)
	}
	for i := range rows {
		allowed, err := decodeJSONStringSlice(rows[i].AllowedTools)
		if err != nil {
			return nil, fmt.Errorf("decode allowed tools for mcp server %d: %w", rows[i].MCPServerID, err)
		}
		grants[rows[i].MCPServerID] = allowed
	}
	return grants, nil
}

// filterTools 依次施加服务器级白名单 → 黑名单（优先于白名单）→ 密钥级 AllowedTools。
func filterTools(tools []*mcp.Tool, srv *Server, keyAllowed []string) []*mcp.Tool {
	allow := stringSet(srv.ToolAllowlist)
	deny := stringSet(srv.ToolDenylist)
	keySet := stringSet(keyAllowed)
	out := make([]*mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		if tool == nil || tool.Name == "" {
			continue
		}
		if len(allow) > 0 && !allow[tool.Name] {
			continue
		}
		if deny[tool.Name] {
			continue
		}
		if len(keySet) > 0 && !keySet[tool.Name] {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// namespaceTools 复制工具并加前缀、带上服务器名调试元数据；不改缓存里的上游原始对象。
func namespaceTools(tools []*mcp.Tool, srv *Server) []*mcp.Tool {
	out := make([]*mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		clone := *tool
		clone.Name = namespacedName(srv.Prefix, tool.Name)
		meta := make(mcp.Meta, len(tool.Meta)+1)
		for k, v := range tool.Meta {
			meta[k] = v
		}
		meta[metaServerName] = srv.Name
		clone.Meta = meta
		out = append(out, &clone)
	}
	return out
}

// buildListToolsResult 组装下游结果：不返回 nextCursor，超限时截断并标 _meta["aigate/truncated"]。
func buildListToolsResult(tools []*mcp.Tool, outcomes map[string]string) *mcp.ListToolsResult {
	res := &mcp.ListToolsResult{Tools: tools}
	if len(tools) > maxCatalogTools {
		res.Tools = tools[:maxCatalogTools]
		res.Meta = mcp.Meta{metaTruncated: true}
		slog.Warn("MCP 工具目录超过上限，已截断", "limit", maxCatalogTools, "total", len(tools))
	}
	if len(outcomes) > 0 {
		if res.Meta == nil {
			res.Meta = mcp.Meta{}
		}
		res.Meta[metaServerOutcomes] = outcomes
	}
	return res
}

func stringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		// 空串不是工具名；白名单 [""] 会被误判成「非空收窄」而隐藏全部工具。
		if value == "" {
			continue
		}
		out[value] = true
	}
	return out
}
