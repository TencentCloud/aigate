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

// projectsDataBody 是 create/update 用例经 --data 传入并期望逐字节送达的请求体。
var projectsDataBody = []byte(`{"name":"p"}`)

// TestProjectsCommands 逐字覆盖 §5 新增的 4 条 projects 命令。
func TestProjectsCommands(t *testing.T) {
	runCommandCases(t, []commandCase{
		{
			name:       "projects list",
			args:       []string{"projects", "list"},
			wantMethod: http.MethodGet,
			wantPath:   "/admin/projects",
		},
		{
			name:       "projects create --data",
			args:       []string{"projects", "create", "--data", string(projectsDataBody)},
			wantMethod: http.MethodPost,
			wantPath:   "/admin/projects",
			wantBody:   projectsDataBody,
		},
		{
			name:       "projects update --id 2 --data",
			args:       []string{"projects", "update", "--id", "2", "--data", string(projectsDataBody)},
			wantMethod: http.MethodPut,
			wantPath:   "/admin/projects/2",
			wantBody:   projectsDataBody,
		},
		{
			name:       "projects delete --id 2",
			args:       []string{"projects", "delete", "--id", "2"},
			wantMethod: http.MethodDelete,
			wantPath:   "/admin/projects/2",
		},
	})
}
