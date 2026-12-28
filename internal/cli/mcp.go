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

package cli

import (
	"net/http"
	"strconv"

	"aigate/internal/client"
)

// mcpCommands 返回 mcp 资源（上游 MCP 服务器注册、连通性测试、工具目录与汇总）的 9 条命令，
// 对应 /admin/mcp/servers* 管理面端点。
func mcpCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "mcp list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/mcp/servers",
				}, "enabled", "keyword")
			},
		},
		"create": {
			Usage: "mcp create --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/mcp/servers",
					Body:   ctx.Data,
				})
			},
		},
		"test-form": {
			Usage: "mcp test-form --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/mcp/servers/test",
					Body:   ctx.Data,
				})
			},
		},
		"get": {
			Usage: "mcp get --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   mcpServerPath(ctx),
				})
			},
		},
		"update": {
			Usage: "mcp update --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   mcpServerPath(ctx),
					Body:   ctx.Data,
				})
			},
		},
		"delete": {
			Usage: "mcp delete --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path:   mcpServerPath(ctx),
				})
			},
		},
		"test": {
			Usage: "mcp test --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   mcpServerPath(ctx) + "/test",
				})
			},
		},
		"tools": {
			Usage: "mcp tools --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   mcpServerPath(ctx) + "/tools",
				})
			},
		},
		"summary": {
			Usage: "mcp summary --id <id> [--start <start>] [--end <end>]",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   mcpServerPath(ctx) + "/summary",
				}, "start", "end")
			},
		},
	}
}

func mcpServerPath(ctx *Context) string {
	return "/admin/mcp/servers/" + strconv.FormatUint(ctx.ID, 10)
}

func init() {
	Register("mcp", mcpCommands())
}
