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

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// ModelIDList 是一组下游服务模型 ID，以 JSON 数组文本存于 TEXT 列。
// 空集合编码为空串（与历史空列兼容）；非空编码为 JSON 数组，保持写入时的顺序。
type ModelIDList []uint

// JSON 返回存储用的 JSON 数组文本；空集合返回空串。
func (m ModelIDList) JSON() string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal([]uint(m))
	if err != nil {
		return ""
	}
	return string(b)
}

// Value 实现 driver.Valuer：列内容即 JSON 文本。
func (m ModelIDList) Value() (driver.Value, error) {
	return m.JSON(), nil
}

// Scan 实现 sql.Scanner：接受 nil、string、[]byte；空串视为空集合，
// 其余按 JSON 无符号整数数组解析，非法内容返回错误。
func (m *ModelIDList) Scan(src any) error {
	if m == nil {
		return fmt.Errorf("model id list: scan into nil receiver")
	}
	*m = nil
	var raw []byte
	switch v := src.(type) {
	case nil:
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("model id list: unsupported scan source %T", src)
	}
	if len(raw) == 0 {
		return nil
	}
	var out []uint
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("model id list: decode json: %w", err)
	}
	*m = out
	return nil
}

// Contains 判断 ID 是否在列表内。
func (m ModelIDList) Contains(id uint) bool {
	for _, v := range m {
		if v == id {
			return true
		}
	}
	return false
}
