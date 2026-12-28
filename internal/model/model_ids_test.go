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

package model_test

import (
	"reflect"
	"testing"

	"aigate/internal/model"
)

// TestModelIDListRoundTrip 覆盖 ModelIDList 的编解码与 Contains：
// nil/空切片编码为空串，非空编码为 JSON 数组且 Scan 往返一致，非法 JSON 返回错误。
func TestModelIDListRoundTrip(t *testing.T) {
	for name, list := range map[string]model.ModelIDList{
		"nil":   nil,
		"empty": {},
	} {
		v, err := list.Value()
		if err != nil {
			t.Fatalf("%s: Value() error: %v", name, err)
		}
		if v != "" {
			t.Errorf("%s: Value() = %v, want empty string", name, v)
		}
		scanned := model.ModelIDList{9}
		if err := scanned.Scan(v); err != nil {
			t.Fatalf("%s: Scan() error: %v", name, err)
		}
		if len(scanned) != 0 {
			t.Errorf("%s: Scan('') = %v, want empty", name, scanned)
		}
	}

	want := model.ModelIDList{3, 1}
	v, err := want.Value()
	if err != nil {
		t.Fatalf("Value() error: %v", err)
	}
	if v != "[3,1]" {
		t.Errorf("Value() = %v, want [3,1]", v)
	}
	var got model.ModelIDList
	if err := got.Scan(v); err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Scan(Value()) = %v, want %v", got, want)
	}
	// []byte 也须可扫描。
	var gotBytes model.ModelIDList
	if err := gotBytes.Scan([]byte(v.(string))); err != nil {
		t.Fatalf("Scan([]byte) error: %v", err)
	}
	if !reflect.DeepEqual(gotBytes, want) {
		t.Errorf("Scan([]byte) = %v, want %v", gotBytes, want)
	}

	var bad model.ModelIDList
	if err := bad.Scan("not-json"); err == nil {
		t.Error("Scan(not-json) error = nil, want error")
	}

	if !want.Contains(3) {
		t.Error("Contains(3) = false, want true")
	}
	if want.Contains(2) {
		t.Error("Contains(2) = true, want false")
	}
	if model.ModelIDList(nil).Contains(1) {
		t.Error("nil.Contains(1) = true, want false")
	}
}
