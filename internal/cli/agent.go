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

// agentCommands 返回 agent 资源（上游 A2A Agent 登记项、卡片发现、详情、汇总、刷新与删除）的
// 8 条命令，对应 /admin/agents* 管理面端点。
func agentCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "agent list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/agents",
				}, "enabled")
			},
		},
		"create": {
			Usage: "agent create --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/agents",
					Body:   ctx.Data,
				})
			},
		},
		"discover": {
			Usage: "agent discover --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/agents/discover",
					Body:   ctx.Data,
				})
			},
		},
		"get": {
			Usage: "agent get --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   agentPath(ctx),
				})
			},
		},
		"update": {
			Usage: "agent update --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   agentPath(ctx),
					Body:   ctx.Data,
				})
			},
		},
		"delete": {
			Usage: "agent delete --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path:   agentPath(ctx),
				})
			},
		},
		"refresh": {
			Usage: "agent refresh --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   agentPath(ctx) + "/refresh",
				})
			},
		},
		"summary": {
			Usage: "agent summary --id <id> [--start <start>] [--end <end>]",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   agentPath(ctx) + "/summary",
				}, "start", "end")
			},
		},
	}
}

func agentPath(ctx *Context) string {
	return "/admin/agents/" + strconv.FormatUint(ctx.ID, 10)
}

func init() {
	Register("agent", agentCommands())
}
