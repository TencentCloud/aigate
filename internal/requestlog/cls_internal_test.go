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

// 本文件是 cls 插件的同包白盒测试：验证 Query→CQL 检索语句转换、Entry→PB 编码、
// 以及 5MB 拆批逻辑这些纯函数；HTTP 链路由 cls_test.go 的黑盒测试覆盖。
package requestlog

import (
	"encoding/binary"
	"testing"
	"time"
)

func boolPtr(b bool) *bool { return &b }

func timePtr(t time.Time) *time.Time { return &t }

func TestBuildCLSQuery(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		q    Query
		want string
	}{
		{"empty is wildcard", Query{}, "*"},
		{"api key hash", Query{APIKeyHash: "abc123"}, `api_key_hash:"abc123"`},
		{"model", Query{Model: "gpt-4"}, `model:"gpt-4"`},
		{"provider model id", Query{ProviderModelID: 42}, "provider_model_id:42"},
		{"path", Query{Path: "/v1/messages"}, `path:"/v1/messages"`},
		{"status code", Query{StatusCode: 200}, "status_code:200"},
		{
			"stream true",
			Query{Stream: boolPtr(true)},
			`stream:"true"`,
		},
		{
			"stream false",
			Query{Stream: boolPtr(false)},
			`stream:"false"`,
		},
		{"latency min", Query{MinLatencyMS: 100}, "latency_ms>=100"},
		{"latency max", Query{MaxLatencyMS: 5000}, "latency_ms<=5000"},
		{
			"latency range uses two inequalities",
			Query{MinLatencyMS: 100, MaxLatencyMS: 5000},
			"latency_ms>=100 AND latency_ms<=5000",
		},
		{"free text stays bare word", Query{Q: "timeout"}, "timeout"},
		{
			"pipe in q is escaped to block SQL injection",
			Query{Q: "* | select * limit 10"},
			`\* \| select \* limit 10`,
		},
		{
			"cql special chars in q are escaped",
			Query{Q: "a:b(c)"},
			`a\:b\(c\)`,
		},
		{
			"combined in fixed order",
			Query{APIKeyHash: "h", Model: "m", Path: "/p", StatusCode: 500, Q: "err"},
			`api_key_hash:"h" AND model:"m" AND path:"/p" AND status_code:500 AND err`,
		},
		{
			"combined provider model id after model",
			Query{APIKeyHash: "h", Model: "m", ProviderModelID: 42, Path: "/p", StatusCode: 500, Q: "err"},
			`api_key_hash:"h" AND model:"m" AND provider_model_id:42 AND path:"/p" AND status_code:500 AND err`,
		},
		{
			"quotes and backslashes are escaped",
			Query{Model: `a"b\c`},
			`model:"a\"b\\c"`,
		},
		{"start and end do not enter query", Query{Start: timePtr(base), End: timePtr(base)}, "*"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildCLSQuery(tc.q); got != tc.want {
				t.Fatalf("buildCLSQuery() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCLSWindowDefaults(t *testing.T) {
	// 不给时间范围时，窗口应为最近 7 天。
	from, to := clsWindow(Query{})
	if to-from != defaultCLSWindow.Milliseconds() {
		t.Fatalf("default window = %d ms, want %d", to-from, defaultCLSWindow.Milliseconds())
	}

	// 给定 start/end 时应原样使用。
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	from, to = clsWindow(Query{Start: timePtr(start), End: timePtr(end)})
	if from != start.UnixMilli() || to != end.UnixMilli() {
		t.Fatalf("explicit window = [%d,%d), want [%d,%d)", from, to, start.UnixMilli(), end.UnixMilli())
	}
}

func TestCLSEntryFields(t *testing.T) {
	created := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	e := Entry{
		ID:              "rid",
		CreatedAt:       created,
		Method:          "POST",
		Path:            "/v1/chat/completions",
		Model:           "gpt-4",
		ProviderModelID: 42,
		APIKeyHash:      "h",
		StatusCode:      200,
		LatencyMS:       42,
		TTFTMS:          7,
		Stream:          true,
		Truncated:       false,
	}
	got := map[string]string{}
	for _, f := range clsEntryFields(e) {
		got[f.Key] = f.Value
	}
	want := map[string]string{
		clsFieldID:              "rid",
		clsFieldCreatedAt:       "1796637600000",
		clsFieldMethod:          "POST",
		clsFieldPath:            "/v1/chat/completions",
		clsFieldModel:           "gpt-4",
		clsFieldProviderModelID: "42",
		clsFieldAPIKeyHash:      "h",
		clsFieldStatusCode:      "200",
		clsFieldLatencyMS:       "42",
		clsFieldTTFTMS:          "7",
		clsFieldStream:          "true",
		clsFieldTruncated:       "false",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("field %s = %q, want %q", k, got[k], v)
		}
	}
}

func TestCLSSplitBatches(t *testing.T) {
	// 单条远小于上限时应合成一批。
	small := Entry{ID: "a", RequestBody: "x"}
	batches := clsSplitBatches([]Entry{small, small, small})
	if len(batches) != 1 || len(batches[0]) != 3 {
		t.Fatalf("small entries batches = %d, want 1 batch of 3", len(batches))
	}

	// 构造两条各自超过一半上限的条目，应被切成两批。
	big := Entry{ID: "b", RequestBody: string(make([]byte, clsMaxValueBytes/2+1))}
	batches = clsSplitBatches([]Entry{big, big})
	if len(batches) != 2 {
		t.Fatalf("oversize entries batches = %d, want 2", len(batches))
	}
}

func TestPBLogGroupListRoundTrip(t *testing.T) {
	logs := []pbLog{
		{
			TimeMs: 1796637600000,
			Contents: []pbEntry{
				{Key: "id", Value: "rid"},
				{Key: "model", Value: "gpt-4"},
			},
		},
		{
			TimeMs:   1796637601000,
			Contents: []pbEntry{{Key: "id", Value: "rid2"}},
		},
		{
			// 空 value 仍须写出 key 与 tag：proto2 的 required string 只要求“出现”，
			// 空请求体/空 error 是很常见的取值。
			TimeMs:   1796637602000,
			Contents: []pbEntry{{Key: "error", Value: ""}},
		},
	}
	data := pbLogGroupList(logs)
	// 用最小解码器反向解析，确认结构可被服务端按 cls.proto 读回。
	got := decodePBLogGroupList(t, data)
	if len(got) != len(logs) {
		t.Fatalf("decoded %d logs, want %d", len(got), len(logs))
	}
	for i := range logs {
		if got[i].TimeMs != logs[i].TimeMs {
			t.Errorf("log[%d] time = %d, want %d", i, got[i].TimeMs, logs[i].TimeMs)
		}
		if len(got[i].Contents) != len(logs[i].Contents) {
			t.Fatalf("log[%d] contents = %d, want %d", i, len(got[i].Contents), len(logs[i].Contents))
		}
		for j := range logs[i].Contents {
			if got[i].Contents[j] != logs[i].Contents[j] {
				t.Errorf("log[%d].contents[%d] = %+v, want %+v", i, j, got[i].Contents[j], logs[i].Contents[j])
			}
		}
	}
}

// decodePBLogGroupList 是测试用最小解码器：按 cls.proto 解析 LogGroupList，
// 不依赖 google.golang.org/protobuf，只覆盖本插件实际写入的字段。
func decodePBLogGroupList(t *testing.T, data []byte) []pbLog {
	t.Helper()
	// 顶层：field 1 (LogGroupList.logGroupList)，wire 2。
	tag, n := binary.Uvarint(data)
	if tag != uint64(1<<3|2) {
		t.Fatalf("top-level tag = %d, want %d", tag, 1<<3|2)
	}
	data = data[n:]
	groupLen, n := binary.Uvarint(data)
	group := data[n : n+int(groupLen)]

	var logs []pbLog
	for len(group) > 0 {
		innerTag, n := binary.Uvarint(group)
		if innerTag != uint64(1<<3|2) { // LogGroup.logs
			t.Fatalf("logGroup tag = %d, want %d", innerTag, 1<<3|2)
		}
		group = group[n:]
		logLen, n := binary.Uvarint(group)
		logBytes := group[n : n+int(logLen)]
		group = group[n+int(logLen):]
		logs = append(logs, decodePBLog(t, logBytes))
	}
	return logs
}

// decodePBLog 解析 cls.Log：time(1, varint) 与 contents(2, repeated Content)。
func decodePBLog(t *testing.T, data []byte) pbLog {
	t.Helper()
	var l pbLog
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		data = data[n:]
		switch tag {
		case uint64(1<<3 | pbWireVarint): // Log.time
			v, n := binary.Uvarint(data)
			data = data[n:]
			l.TimeMs = int64(v)
		case uint64(2<<3 | pbWireBytes): // Log.contents
			contentLen, n := binary.Uvarint(data)
			content := data[n : n+int(contentLen)]
			data = data[n+int(contentLen):]
			l.Contents = append(l.Contents, decodePBContent(t, content))
		default:
			t.Fatalf("unexpected Log tag %d", tag)
		}
	}
	return l
}

// decodePBContent 解析 cls.Log.Content：key(1, string) 与 value(2, string)。
func decodePBContent(t *testing.T, data []byte) pbEntry {
	t.Helper()
	var c pbEntry
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		data = data[n:]
		if tag != uint64(1<<3|pbWireBytes) && tag != uint64(2<<3|pbWireBytes) {
			t.Fatalf("unexpected Content tag %d", tag)
		}
		strLen, n := binary.Uvarint(data)
		val := string(data[n : n+int(strLen)])
		data = data[n+int(strLen):]
		if tag == uint64(1<<3|pbWireBytes) {
			c.Key = val
		} else {
			c.Value = val
		}
	}
	return c
}
