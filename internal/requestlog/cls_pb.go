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

package requestlog

// 本文件手写腾讯云 CLS 上传协议（cls.proto）的 protobuf 编码，避免引入 protoc 工具链：
// 协议只有三层嵌套（LogGroupList → LogGroup → Log → Content），字段类型仅 int64 与
// string，因此只需 varint 与 length-delimited 两种 wire 编码。字段编号与 cls.proto
// 严格一致，改动会破坏服务端解析。

import "encoding/binary"

// pbWireVarint / pbWireBytes 是 protobuf 的两种 wire type。
const (
	pbWireVarint = 0
	pbWireBytes  = 2
)

// pbEntry 是一条日志字段（对应 cls.Log.Content）。
type pbEntry struct {
	Key   string
	Value string
}

// pbLog 是一条日志（对应 cls.Log）。
type pbLog struct {
	TimeMs   int64
	Contents []pbEntry
}

// pbLog 按 cls.Log 编码：time(1, int64) 后接 contents(2, repeated Content)。
func (l pbLog) marshal() []byte {
	buf := make([]byte, 0, 64)
	buf = pbAppendTag(buf, 1, pbWireVarint)
	buf = binary.AppendUvarint(buf, uint64(l.TimeMs))
	for _, c := range l.Contents {
		buf = pbAppendTag(buf, 2, pbWireBytes)
		inner := c.marshal()
		buf = pbAppendBytes(buf, inner)
	}
	return buf
}

// pbEntry 按 cls.Log.Content 编码：key(1, string)、value(2, string)。
func (c pbEntry) marshal() []byte {
	buf := make([]byte, 0, len(c.Key)+len(c.Value)+8)
	buf = pbAppendTag(buf, 1, pbWireBytes)
	buf = pbAppendString(buf, c.Key)
	buf = pbAppendTag(buf, 2, pbWireBytes)
	buf = pbAppendString(buf, c.Value)
	return buf
}

// pbLogGroupList 把一个 LogGroup 包成 LogGroupList 编码（一个 LogGroup 装多条 Log）。
// 调用方按字节预算切分批次，每个批次对应一次 UploadLog 调用。
func pbLogGroupList(logs []pbLog) []byte {
	// 先编码 LogGroup（logs 字段编号 1，repeated Log），再包进 LogGroupList（字段编号 1）。
	group := make([]byte, 0, 64)
	for _, l := range logs {
		group = pbAppendTag(group, 1, pbWireBytes)
		inner := l.marshal()
		group = pbAppendBytes(group, inner)
	}
	buf := make([]byte, 0, len(group)+8)
	buf = pbAppendTag(buf, 1, pbWireBytes)
	buf = pbAppendBytes(buf, group)
	return buf
}

// pbAppendTag 写入字段头：wire type 低 3 位，field number 高位。
func pbAppendTag(buf []byte, field int, wire int) []byte {
	return binary.AppendUvarint(buf, uint64(field<<3|wire))
}

// pbAppendBytes 以 length-delimited 形式写入一段原始字节。
func pbAppendBytes(buf []byte, b []byte) []byte {
	buf = binary.AppendUvarint(buf, uint64(len(b)))
	return append(buf, b...)
}

// pbAppendString 以 length-delimited 形式写入一个字符串。
func pbAppendString(buf []byte, s string) []byte {
	buf = binary.AppendUvarint(buf, uint64(len(s)))
	return append(buf, s...)
}
