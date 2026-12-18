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

// guardrailsCommands 返回 guardrails 资源（护栏配置）的 12 条子命令，对应
// /admin/guardrails* 管理面端点。带 --id 的命令用服务端护栏 id；
// templates/instantiate 的 --id 是模板标识（字符串路径段，不要求正整数），
// 因此经 RegisterPathID 放行并原样拼接。
func guardrailsCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "guardrails list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/guardrails",
				})
			},
		},
		"create": {
			Usage: "guardrails create",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/guardrails",
					Body:   ctx.Data,
				})
			},
		},
		"kinds": {
			Usage: "guardrails kinds",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/guardrails/kinds",
				})
			},
		},
		"presets": {
			Usage: "guardrails presets",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/guardrails/presets",
				})
			},
		},
		"templates": {
			Usage: "guardrails templates",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/guardrails/templates",
				}, "lang")
			},
		},
		"instantiate": {
			Usage: "guardrails instantiate --id <template> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDPathRequest(ctx, argv, "/admin/guardrails/templates/", "/instantiate", client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Body:   ctx.Data,
				})
			},
		},
		"get": {
			Usage: "guardrails get --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   guardrailPath(ctx),
				})
			},
		},
		"update": {
			Usage: "guardrails update --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   guardrailPath(ctx),
					Body:   ctx.Data,
				})
			},
		},
		"delete": {
			Usage: "guardrails delete --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path:   guardrailPath(ctx),
				})
			},
		},
		"bindings": {
			Usage: "guardrails bindings --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   guardrailPath(ctx) + "/bindings",
				})
			},
		},
		"bindings-set": {
			Usage: "guardrails bindings-set --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   guardrailPath(ctx) + "/bindings",
					Body:   ctx.Data,
				})
			},
		},
		"test": {
			Usage: "guardrails test --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   guardrailPath(ctx) + "/test",
					Body:   ctx.Data,
				})
			},
		},
	}
}

func guardrailPath(ctx *Context) string {
	return "/admin/guardrails/" + strconv.FormatUint(ctx.ID, 10)
}

func init() {
	Register("guardrails", guardrailsCommands())
	RegisterPathID("guardrails", "instantiate")
}
