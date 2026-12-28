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

package agentua

import _ "embed"

//go:embed default_rules.json
var defaultRulesJSON []byte

// DefaultRulesJSON 返回初始规则 JSON 的副本；只用于引擎首次启动写入配置。
func DefaultRulesJSON() []byte { return append([]byte(nil), defaultRulesJSON...) }
