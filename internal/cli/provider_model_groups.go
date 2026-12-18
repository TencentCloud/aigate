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

// providerModelGroupsCommands 返回 provider-model-groups 资源的 7 条命令：同一
// 上游模型的多凭据变体分组及其价目、变体端点。带两段路径参数的命令（prices /
// variants）用 --id 作为分组 id、--sub-id 作为价目/变体 id。
func providerModelGroupsCommands() map[string]Command {
	return map[string]Command{
		"create": {
			Usage: "provider-model-groups create --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/provider-model-groups",
					Body:   ctx.Data,
				})
			},
		},
		"update": {
			Usage: "provider-model-groups update --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   providerModelGroupBasePath(ctx),
					Body:   ctx.Data,
				})
			},
		},
		"delete": {
			Usage: "provider-model-groups delete --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path:   providerModelGroupBasePath(ctx),
				})
			},
		},
		"prices": {
			Usage: "provider-model-groups prices --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   providerModelGroupBasePath(ctx) + "/prices",
					Body:   ctx.Data,
				})
			},
		},
		"prices-delete": {
			Usage: "provider-model-groups prices-delete --id <id> --sub-id <price_id>",
			Run: func(ctx *Context, argv []string) int {
				return execSubIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path:   providerModelGroupBasePath(ctx) + "/prices/" + strconv.FormatUint(ctx.SubID, 10),
				})
			},
		},
		"prices-correct": {
			Usage: "provider-model-groups prices-correct --id <id> --sub-id <price_id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execSubIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   providerModelGroupBasePath(ctx) + "/prices/" + strconv.FormatUint(ctx.SubID, 10) + "/correct",
					Body:   ctx.Data,
				})
			},
		},
		"variants": {
			Usage: "provider-model-groups variants --id <id> --data <json>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   providerModelGroupBasePath(ctx) + "/variants",
					Body:   ctx.Data,
				})
			},
		},
	}
}

func providerModelGroupBasePath(ctx *Context) string {
	return "/admin/provider-model-groups/" + strconv.FormatUint(ctx.ID, 10)
}

func init() {
	Register("provider-model-groups", providerModelGroupsCommands())
	RegisterSubID("provider-model-groups", "prices-delete")
	RegisterSubID("provider-model-groups", "prices-correct")
}
