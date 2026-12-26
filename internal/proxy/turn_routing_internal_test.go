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

package proxy

// 本文件钉住路由内部调用（决策模型 / 大模型判定）的用量记账：继承当前请求的轮次归属，
// 但绝不写入请求日志行 ID（内部调用没有对应的请求日志）。

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/model"
	"aigate/internal/requestlog"
)

func TestLogRoutingCallInheritsTurnWithoutRequestID(t *testing.T) {
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	usageRecorder := accounting.NewRecorder(store, nil)
	h := NewHandler(store, usageRecorder, 429)

	ctx := withTurnInfo(requestlog.WithRequestID(context.Background(), "req-1"), turnInfo{
		Key:    "turn-key",
		Source: turnSourceHeader,
		TurnID: "turn-1",
	})
	if err := h.logRoutingCall(ctx, &model.Resolved{ProviderModelID: 9, ModelID: "judge", Provider: "mock"}, nil, 200, time.Now(), 0); err != nil {
		t.Fatalf("logRoutingCall: %v", err)
	}

	rows, _, err := store.ListUsageLogs(context.Background(), model.UsageFilter{}, 1, 10)
	if err != nil {
		t.Fatalf("list usage logs: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("usage rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.TurnKey != "turn-key" {
		t.Fatalf("TurnKey = %q, want turn-key", row.TurnKey)
	}
	if row.TurnSource != "header" {
		t.Fatalf("TurnSource = %q, want header", row.TurnSource)
	}
	if row.TurnID != "turn-1" {
		t.Fatalf("TurnID = %q, want turn-1", row.TurnID)
	}
	if row.RequestID != "" {
		t.Fatalf("RequestID = %q, want empty for routing internal call", row.RequestID)
	}
	if row.CountsTowardQuota() {
		t.Fatal("routing internal call must not count toward quota")
	}
}
