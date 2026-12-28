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

// agentContextCommands 返回 agent-context 资源（Agent 上下文提示词策略）的 5 条子命令，
// 对应 /admin/agent-context/policies* 管理面端点。策略 id 为正整数，经 --id 传入。
func agentContextCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "agent-context list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/agent-context/policies",
				})
			},
		},
		"create": {
			Usage: "agent-context create --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/agent-context/policies",
					Body:   ctx.Data,
				})
			},
		},
		"get": {
			Usage: "agent-context get --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   agentContextPath(ctx),
				})
			},
		},
		"update": {
			Usage: "agent-context update --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   agentContextPath(ctx),
					Body:   ctx.Data,
				})
			},
		},
		"delete": {
			Usage: "agent-context delete --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path:   agentContextPath(ctx),
				})
			},
		},
	}
}

func agentContextPath(ctx *Context) string {
	return "/admin/agent-context/policies/" + strconv.FormatUint(ctx.ID, 10)
}

func init() {
	Register("agent-context", agentContextCommands())
}
