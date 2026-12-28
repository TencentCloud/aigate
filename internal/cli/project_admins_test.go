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

package cli_test

import (
	"net/http"
	"testing"
)

// TestProjectAdminsCommands 覆盖 project-admins 资源的 2 条管理面命令：
// get 发送 GET /admin/projects/{id}/admins，set 发送 PUT 同路径并透传 --data；
// 两者都经 PlaneAdmin 携带管理面令牌，且 --id 校验为正整数。
func TestProjectAdminsCommands(t *testing.T) {
	runCommandCases(t, []commandCase{
		{
			name:       "project-admins get",
			args:       []string{"project-admins", "get", "--id", "7"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/projects/7/admins",
		},
		{
			name:       "project-admins set",
			args:       []string{"project-admins", "set", "--id", "7", "--data", `{"user_ids":[2,3]}`},
			wantMethod: http.MethodPut,
			wantPath:   "/admin/projects/7/admins",
			wantBody:   []byte(`{"user_ids":[2,3]}`),
		},
	})
}
