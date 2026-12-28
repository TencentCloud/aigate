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

package admin

// 本文件实现内置供应商与模型目录的只读接口：直接返回编译进二进制的目录快照，
// 不访问数据库、不发起外部请求。

import (
	"net/http"

	"aigate/internal/httpx"
	"aigate/internal/providercatalog"
)

// handleGetProviderCatalog 实现 `GET /admin/provider-catalog`：返回内置目录快照
// （只读、进程内共享只读）。鉴权由注册处的 RequireAdmin 统一处理。
func handleGetProviderCatalog() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, providercatalog.Get())
	}
}
