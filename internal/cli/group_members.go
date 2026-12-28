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

// groupMembersCommands 返回 group-members 资源的子命令（映射到 /admin/user-groups/{id}/members）。
// add 以 --data 作为请求体；remove 用 --id 定位分组、--sub-id 定位成员用户，发出带两段路径参数的 DELETE。
func groupMembersCommands() map[string]Command {
	return map[string]Command{
		"add": {
			Usage: "group-members add",
			Run: func(ctx *Context, argv []string) int {
				return execIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodPost,
					Path:   "/admin/user-groups/" + strconv.FormatUint(ctx.ID, 10) + "/members",
					Body:   ctx.Data,
				})
			},
		},
		"remove": {
			Usage: "group-members remove",
			Run: func(ctx *Context, argv []string) int {
				return execSubIDRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodDelete,
					Path: "/admin/user-groups/" + strconv.FormatUint(ctx.ID, 10) +
						"/members/" + strconv.FormatUint(ctx.SubID, 10),
					Body: nil,
				})
			},
		},
	}
}

// init 把 group-members 命令表注册到全局注册表；remove 声明使用 --sub-id。
func init() {
	Register("group-members", groupMembersCommands())
	RegisterSubID("group-members", "remove")
}
