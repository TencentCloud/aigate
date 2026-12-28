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

	"aigate/internal/client"
)

// usageCommands 返回 usage 资源的 9 条子命令。其中七条带 query flag 的命令，其 flag 集合逐字取自
// docs/openapi.yaml（见 query-flags.md）：--group-by 在 summary 与 dashboard，--page/
// --page-size 在 logs 与 turns，--format 只在 export，--endpoint/--sort/--order/--limit/
// --offset 只在 dashboard，--start/--end 在 summary、logs、turns、export、dashboard、
// group-tree 与 reconciliation，--include-descendants 只在 summary（需配合 --group-id
// 查询含子组口径）；budgets 不接受 query flag，outbox-retry 以可选 --data 作为 JSON 请求体
// （无 --data 时发空 body，等价于重驱动全部死信）；路径取自管理面契约，均经 execRequest
// 统一解析 flag、编排退出码与输出（解析失败退出 2 不发出请求）。
func usageCommands() map[string]Command {
	return map[string]Command{
		"summary": {
			Usage: "usage summary",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/summary",
				}, "group-by", "start", "end", "user-id", "group-id", "include-descendants", "api-key-id", "provider-model-id", "service-model-id")
			},
		},
		"logs": {
			Usage: "usage logs",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/logs",
				}, "start", "end", "user-id", "group-id", "api-key-id", "provider-model-id", "service-model-id", "page", "page-size")
			},
		},
		"turns": {
			Usage: "usage turns",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/turns",
				}, "start", "end", "user-id", "group-id", "api-key-id", "provider-model-id", "service-model-id", "page", "page-size")
			},
		},
		"export": {
			Usage: "usage export",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/export",
				}, "format", "start", "end", "user-id", "group-id", "api-key-id", "provider-model-id", "service-model-id")
			},
		},
		"dashboard": {
			Usage: "usage dashboard",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/dashboard",
				}, "group-by", "start", "end", "provider-model-id", "service-model-id", "api-key-id", "user-id", "group-id", "endpoint", "agent", "sort", "order", "limit", "offset")
			},
		},
		"group-tree": {
			Usage: "usage group-tree",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/group-tree",
				}, "start", "end")
			},
		},
		"budgets": {
			Usage: "usage budgets",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/budgets",
				})
			},
		},
		"reconciliation": {
			Usage: "usage reconciliation",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/usage/reconciliation",
				}, "start", "end")
			},
		},
		"outbox-retry": {
			Usage: "usage outbox-retry",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/usage/outbox/retry",
					Body:   ctx.Data,
				})
			},
		},
	}
}

// init 把 usage 命令表注册到全局注册表，供 cli.Run 分发。
func init() {
	Register("usage", usageCommands())
}
