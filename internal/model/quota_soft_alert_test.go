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
	"testing"

	"aigate/internal/model"
)

// 软告警落库按 (scope, scope_id, rule_index, window_start) 去重：
// 首次写入返回 true；同一窗口重复写入返回 false 且不报错；换窗口后再次返回 true。
func TestRecordQuotaSoftAlertIdempotent(t *testing.T) {
	store, dsn := newTestStoreAt(t)
	ctx := testCtx()

	first := &model.QuotaSoftAlert{Scope: "user", ScopeID: 7, RuleIndex: 1, WindowStart: 1700000000}
	created, err := store.RecordQuotaSoftAlert(ctx, first)
	if err != nil {
		t.Fatalf("RecordQuotaSoftAlert(first): %v", err)
	}
	if !created {
		t.Fatal("first RecordQuotaSoftAlert = false, want true")
	}

	dup := &model.QuotaSoftAlert{Scope: "user", ScopeID: 7, RuleIndex: 1, WindowStart: 1700000000}
	created, err = store.RecordQuotaSoftAlert(ctx, dup)
	if err != nil {
		t.Fatalf("RecordQuotaSoftAlert(dup): %v", err)
	}
	if created {
		t.Fatal("duplicate RecordQuotaSoftAlert = true, want false")
	}

	nextWindow := &model.QuotaSoftAlert{Scope: "user", ScopeID: 7, RuleIndex: 1, WindowStart: 1700000060}
	created, err = store.RecordQuotaSoftAlert(ctx, nextWindow)
	if err != nil {
		t.Fatalf("RecordQuotaSoftAlert(next window): %v", err)
	}
	if !created {
		t.Fatal("next-window RecordQuotaSoftAlert = false, want true")
	}

	db := openReadDB(t, dsn)
	if n := countRows(t, db, &model.QuotaSoftAlert{}, ""); n != 2 {
		t.Fatalf("quota_soft_alerts rows = %d, want 2", n)
	}
}
