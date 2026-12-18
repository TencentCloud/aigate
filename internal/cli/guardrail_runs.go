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

// guardrailRunsCommands 返回只读的 guardrail-runs 资源（护栏运行记录）两条命令。
func guardrailRunsCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "guardrail-runs list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/guardrail-runs",
				}, "request-id", "guardrail-id", "action", "start", "end", "page", "page-size")
			},
		},
		"get": {
			Usage: "guardrail-runs get --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/guardrail-runs/" + strconv.FormatUint(ctx.ID, 10),
				})
			},
		},
	}
}

func init() {
	Register("guardrail-runs", guardrailRunsCommands())
}
