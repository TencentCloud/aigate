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

package callback_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"aigate/internal/callback"
)

func TestOpenNone(t *testing.T) {
	p, err := callback.Open(context.Background(), "none", json.RawMessage("{}"))
	if err != nil {
		t.Fatalf("Open(none) 失败：%v", err)
	}
	if p.Name() != "none" {
		t.Errorf("Name() = %q，want none", p.Name())
	}
	if err := p.Deliver(context.Background(), nil); err != nil {
		t.Errorf("none Deliver 不应报错：%v", err)
	}
	if err := p.Close(); err != nil {
		t.Errorf("none Close 不应报错：%v", err)
	}
}

func TestOpenUnknownRejected(t *testing.T) {
	_, err := callback.Open(context.Background(), "datadog", json.RawMessage("{}"))
	if err == nil {
		t.Fatal("未知实现应拒绝")
	}
	if !strings.Contains(err.Error(), `unknown callback implementation "datadog"`) {
		t.Errorf("错误应含未知实现名，实得 %v", err)
	}
	if !strings.Contains(err.Error(), "none") {
		t.Errorf("错误应附可用实现清单，实得 %v", err)
	}
}

func TestNamesSorted(t *testing.T) {
	names := callback.Names()
	if !slices.Contains(names, "none") {
		t.Fatalf("Names() = %v，至少应含 none", names)
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] > names[i] {
			t.Fatalf("Names() 未排序：%v", names)
		}
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("重复注册应 panic")
		}
	}()
	callback.Register("none", func() callback.Plugin { return nil })
}
