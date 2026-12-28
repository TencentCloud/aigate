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

func TestProviderCatalogCommands(t *testing.T) {
	runCommandCases(t, []commandCase{{
		name:       "provider-catalog list",
		args:       []string{"provider-catalog", "list"},
		wantMethod: http.MethodGet,
		wantPath:   "/admin/provider-catalog",
	}})
}
