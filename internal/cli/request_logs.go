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

// requestLogsCommands 返回只读的 request-logs 资源（数据面请求日志）两条命令。
// 列表支持过滤与分页；--id 是请求日志 id（openapi 约定为 32 位十六进制字符串），
// 按字符串路径段原样发送。
func requestLogsCommands() map[string]Command {
	return map[string]Command{
		"list": {
			Usage: "request-logs list",
			Run: func(ctx *Context, argv []string) int {
				return execRequest(ctx, argv, client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
					Path:   "/admin/request-logs",
				}, "start", "end", "api-key-id", "api-key-hash", "model", "provider-model-id", "path",
					"status-code", "stream", "min-latency-ms", "max-latency-ms",
					"q", "page", "page-size")
			},
		},
		"get": {
			Usage: "request-logs get --id <id>",
			Run: func(ctx *Context, argv []string) int {
				return execPathRequest(ctx, argv, "/admin/request-logs/", client.Request{
					Plane:  client.PlaneAdmin,
					Method: http.MethodGet,
				})
			},
		},
	}
}

func init() {
	Register("request-logs", requestLogsCommands())
	RegisterPathID("request-logs", "get")
}
