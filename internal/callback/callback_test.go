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
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"aigate/internal/callback"
)

// boomClosed 记录 boom 插件的 Close 是否被调用，供 Init 失败回收测试断言。
var boomClosed bool

// boomPlugin 是 Init 必定失败的实现，用于验证 Open 的错误回收路径。
type boomPlugin struct{}

func (*boomPlugin) Name() string { return "boom" }

func (*boomPlugin) Init(_ context.Context, _ json.RawMessage) error {
	return errors.New("boom failed")
}

func (*boomPlugin) Deliver(_ context.Context, _ []callback.Event) error { return nil }

func (*boomPlugin) Close() error {
	boomClosed = true
	return nil
}

// 用包级 init 注册，避免 go test -count=2 时同一进程内重复注册 panic。
func init() {
	callback.Register("boom", func() callback.Plugin { return &boomPlugin{} })
}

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
	if !strings.Contains(err.Error(), `unknown callback implementation "datadog"`) ||
		!strings.Contains(err.Error(), "(available: boom, langfuse, langfuse_otel, none)") {
		t.Errorf("错误应含未知实现名与完整可用清单，实得 %v", err)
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

func TestOpenInitFailureCloses(t *testing.T) {
	boomClosed = false
	_, err := callback.Open(context.Background(), "boom", json.RawMessage("{}"))
	if err == nil {
		t.Fatal("Init 失败应返回错误")
	}
	if !strings.Contains(err.Error(), `init callback plugin "boom"`) {
		t.Errorf("错误应含实现名，实得 %v", err)
	}
	if !strings.Contains(err.Error(), "boom failed") {
		t.Errorf("错误应含底层错误，实得 %v", err)
	}
	if !boomClosed {
		t.Error("Init 失败后应调用 Close 回收实例")
	}
}

func TestRegisterDuplicatePanics(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("重复注册应 panic")
		}
		if !strings.Contains(fmt.Sprint(r), "duplicate plugin registration") {
			t.Fatalf("panic 文本应含重复注册提示，实得 %v", r)
		}
	}()
	callback.Register("none", func() callback.Plugin { return nil })
}

func TestRegisterEmptyNamePanics(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("空名注册应 panic")
		}
		if !strings.Contains(fmt.Sprint(r), "plugin registered without a name") {
			t.Fatalf("panic 文本应含空名提示，实得 %v", r)
		}
	}()
	callback.Register("", func() callback.Plugin { return nil })
}
