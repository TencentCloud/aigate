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

package model

import "testing"

// TestEffectivePrefix 覆盖工具名前缀的分配口径：Alias 非空取 Alias，否则取 Name。
func TestEffectivePrefix(t *testing.T) {
	for _, tc := range []struct {
		alias string
		name  string
		want  string
	}{
		{alias: "", name: "github", want: "github"},
		{alias: "hub", name: "github", want: "hub"},
	} {
		if got := effectivePrefix(tc.alias, tc.name); got != tc.want {
			t.Errorf("effectivePrefix(%q, %q) = %q, want %q", tc.alias, tc.name, got, tc.want)
		}
	}
}
