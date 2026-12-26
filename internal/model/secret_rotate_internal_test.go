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

// 白盒单测：条件更新 helper updateSecretIfUnchanged 的并发写保护语义。

import (
	"context"
	"path/filepath"
	"testing"
)

// TestUpdateSecretIfUnchanged 覆盖条件更新：oldValue 不匹配（并发写已改写）时返回 false 且不覆盖库值；
// oldValue 匹配时才返回 true 并更新。
func TestUpdateSecretIfUnchanged(t *testing.T) {
	ctx := context.Background()
	store, err := Open(DBTypeSQLite, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}

	hook := &Webhook{Name: "cond", URL: "https://example.invalid/hook", Secret: "old-secret", EventTypes: "[]", Enabled: true}
	if err := store.db.WithContext(ctx).Create(hook).Error; err != nil {
		t.Fatalf("create webhook: %v", err)
	}
	readSecret := func() string {
		t.Helper()
		var row Webhook
		if err := store.db.WithContext(ctx).First(&row, hook.ID).Error; err != nil {
			t.Fatalf("read webhook row: %v", err)
		}
		return row.Secret
	}

	// oldValue 不匹配（等价于期间被并发改写）：不更新、返回 false。
	updated, err := updateSecretIfUnchanged(ctx, store, "webhooks", "secret", hook.ID, "stale-secret", "new-secret")
	if err != nil {
		t.Fatalf("updateSecretIfUnchanged (mismatch): %v", err)
	}
	if updated {
		t.Fatal("updateSecretIfUnchanged with mismatched oldValue = true, want false")
	}
	if got := readSecret(); got != "old-secret" {
		t.Fatalf("secret after mismatched update = %q, want old-secret", got)
	}

	// oldValue 匹配：更新并返回 true。
	updated, err = updateSecretIfUnchanged(ctx, store, "webhooks", "secret", hook.ID, "old-secret", "new-secret")
	if err != nil {
		t.Fatalf("updateSecretIfUnchanged (match): %v", err)
	}
	if !updated {
		t.Fatal("updateSecretIfUnchanged with matching oldValue = false, want true")
	}
	if got := readSecret(); got != "new-secret" {
		t.Fatalf("secret after matched update = %q, want new-secret", got)
	}
}
