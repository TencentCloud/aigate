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

// auditLogsCommands 返回只读的 audit-logs 资源（管理操作审计记录）命令。
// 列表支持按 actor/action/resource/时间过滤与分页；导出复用同一组筛选但不接受分页；
// 参数值原样透传，由服务端校验。
func auditLogsCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "audit-logs list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/audit-logs",
				}, "actor-id", "action", "resource-type", "resource-id", "start", "end", "page", "page-size")
			},
		},
		"export": {
			Usage: "audit-logs export",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/audit-logs/export",
				}, "actor-id", "action", "resource-type", "resource-id", "start", "end")
			},
		},
	}
}

func init() {
	Register("audit-logs", auditLogsCommands())
}
