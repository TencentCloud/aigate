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

// projectAdminsCommands 返回 project-admins 资源的子命令（映射到 /admin/projects/{id}/admins）。
// get 查询绑定列表；set 以 --data 全量替换管理员绑定。
func projectAdminsCommands() map[string]Command {
	return map[string]Command{
		"get": {
			Usage: "project-admins get",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/projects/" + strconv.FormatUint(ctx.ID, 10) + "/admins",
					Body:   nil,
				})
			},
		},
		"set": {
			Usage: "project-admins set",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   "/admin/projects/" + strconv.FormatUint(ctx.ID, 10) + "/admins",
					Body:   ctx.Data,
				})
			},
		},
	}
}

// init 把 project-admins 命令表注册到全局注册表。
func init() {
	Register("project-admins", projectAdminsCommands())
}
