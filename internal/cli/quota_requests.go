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

// quotaRequestsCommands 返回管理面 quota-requests 资源的 3 条子命令：list 暴露
// --status query flag（按派生状态过滤），approve/reject 带 --id 拼进路径并以
// ctx.Data 作为可选审批备注请求体；全部走 client.PlaneAdmin。
func quotaRequestsCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "quota-requests list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/quota-requests",
					Body:   nil,
				}, "status")
			},
		},
		"approve": {
			Usage: "quota-requests approve",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/quota-requests/" + strconv.FormatUint(ctx.ID, 10) + "/approve",
					Body:   ctx.Data,
				})
			},
		},
		"reject": {
			Usage: "quota-requests reject",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/quota-requests/" + strconv.FormatUint(ctx.ID, 10) + "/reject",
					Body:   ctx.Data,
				})
			},
		},
	}
}

// init 把 quota-requests 命令表注册到全局注册表，供 cli.Run 分发。
func init() {
	Register("quota-requests", quotaRequestsCommands())
}
