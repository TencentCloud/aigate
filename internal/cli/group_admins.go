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

// groupAdminsCommands 返回 group-admins 资源的子命令（映射到 /admin/user-groups/{id}/admins）。
// get 查询绑定列表；set 以 --data 全量替换管理员绑定。
func groupAdminsCommands() map[string]Command {
	return map[string]Command{
		"get": {
			Usage: "group-admins get",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/user-groups/" + strconv.FormatUint(ctx.ID, 10) + "/admins",
					Body:   nil,
				})
			},
		},
		"set": {
			Usage: "group-admins set",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPut,
					Path:   "/admin/user-groups/" + strconv.FormatUint(ctx.ID, 10) + "/admins",
					Body:   ctx.Data,
				})
			},
		},
	}
}

// init 把 group-admins 命令表注册到全局注册表。
func init() {
	Register("group-admins", groupAdminsCommands())
}
