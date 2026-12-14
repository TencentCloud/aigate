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

import (
	"encoding/hex"
	"testing"
)

func TestNewIDIs32Hex(t *testing.T) {
	id := newID()
	if len(id) != 32 {
		t.Fatalf("newID() 长度 = %d，want 32", len(id))
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatalf("newID() = %q 不是合法 hex：%v", id, err)
	}
}

func TestNewIDUnique(t *testing.T) {
	a, b := newID(), newID()
	if a == b {
		t.Fatalf("两次 newID() 结果相同：%q", a)
	}
}
