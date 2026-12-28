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

// finopsCommands 返回 finops 资源的月度成本分摊（showback）导出命令。
// query flag 逐字取自 docs/openapi.yaml：--scope（必填，project/group）、
// --period（可选 YYYY-MM，缺省当前业务月）、--format（可选 json/csv，缺省 json）；
// 参数值原样透传，由服务端校验（非法值返回 400，走远端业务错误退出码）。
func finopsCommands() map[string]Command {
	return map[string]Command{
		"showback": {
			Usage: "finops showback",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/finops/showback",
				}, "scope", "period", "format")
			},
		},
	}
}

// init 把 finops 命令表注册到全局注册表，供 cli.Run 分发。
func init() {
	Register("finops", finopsCommands())
}
