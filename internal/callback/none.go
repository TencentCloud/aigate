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

package callback

// 本文件实现内置的 none 实现：不采集、不投递，所有方法都是空操作。
// 它同样注册在表里，使默认配置与其它实现走同一条 Open 代码路径。

import (
	"context"
	"encoding/json"
)

func init() {
	Register("none", func() Plugin { return &nonePlugin{} })
}

// nonePlugin 是 no-op 实现。
type nonePlugin struct{}

func (*nonePlugin) Name() string { return "none" }

// Init 忽略配置；none 不需要解析或校验。
func (*nonePlugin) Init(_ context.Context, _ json.RawMessage) error { return nil }

// Deliver 丢弃批量事件，永不报错。
func (*nonePlugin) Deliver(_ context.Context, _ []Event) error { return nil }

// Close 无需释放资源。
func (*nonePlugin) Close() error { return nil }
