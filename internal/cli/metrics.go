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

// metricsCommands 返回 metrics 资源的唯一子命令。按「默认 action」约定，action
// 名与 resource 同名，故 aigatectl metrics 单 token 即命中；/metrics 默认要求
// admin 鉴权，使用 PlaneAdmin 携带 admin token。Prometheus 文本响应体经 Exec
// 原样写 stdout，便于核对 scrape 内容。多余参数经 execRequest 退出 2 不发请求。
func metricsCommands() map[string]Command {
	return map[string]Command{
		"metrics": {
			Usage: "metrics",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/metrics",
					Body:   nil,
				})
			},
		},
	}
}

// init 把 metrics 命令表注册到全局注册表，供 cli.Run 分发。
func init() {
	Register("metrics", metricsCommands())
}
