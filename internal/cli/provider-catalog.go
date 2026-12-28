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

// providerCatalogCommands 返回内置供应商与模型目录资源的命令：list 逐字对应
// GET /admin/provider-catalog，返回编译进二进制的只读目录快照（响应体原样写 stdout）。
func providerCatalogCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "provider-catalog list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/provider-catalog",
					Body:   nil,
				})
			},
		},
	}
}

// init 把内置目录资源注册到全局注册表，供 cli.Run 分发。
func init() {
	Register("provider-catalog", providerCatalogCommands())
}
