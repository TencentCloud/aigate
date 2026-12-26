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

package main

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aigate/internal/crypto"
	"aigate/internal/model"
)

// 合法且互异的 64 位 hex 主密钥（解码后各 32 字节）。
const (
	rotationTestKeyA = "1111111111111111111111111111111111111111111111111111111111111111"
	rotationTestKeyB = "2222222222222222222222222222222222222222222222222222222222222222"
)

// newRotationStore 建临时 SQLite 库并完成 AutoMigrate。
func newRotationStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "rotation.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// captureRotationLogs 把默认 slog logger 换成写入内存缓冲区的 text handler，用例结束后恢复。
func captureRotationLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// seedRotationCredential 用当前密钥环加密写入一条凭据种子行，返回行 ID 与明文值。
func seedRotationCredential(t *testing.T, store *model.Store, name, value string) uint {
	t.Helper()
	cred := &model.Credential{Name: name, Enabled: true}
	if err := cred.SetSecrets([]model.SecretItem{
		{Key: "Authorization", Value: value, Location: model.SecretLocationHeader},
	}); err != nil {
		t.Fatalf("seal credential secrets: %v", err)
	}
	if err := store.CreateCredential(context.Background(), cred); err != nil {
		t.Fatalf("create credential: %v", err)
	}
	return cred.ID
}

// TestStartSecretRotationRotatesLegacyRows 钉死后台轮换接入启动流程的行为：
// 上一把主密钥存在时，旧密文行被重加密为当前密钥的 enc:v2 密文；
// 去掉旧密钥后（只保留当前密钥）该行仍可读回原明文。
func TestStartSecretRotationRotatesLegacyRows(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store := newRotationStore(t)
	ctx := context.Background()

	if err := crypto.Configure(rotationTestKeyA, ""); err != nil {
		t.Fatalf("configure key A: %v", err)
	}
	const plain = "old-key-secret-value"
	id := seedRotationCredential(t, store, "legacy", plain)

	if err := crypto.Configure(rotationTestKeyB, rotationTestKeyA); err != nil {
		t.Fatalf("configure key B over A: %v", err)
	}
	wantPrefix := crypto.CiphertextPrefixV2 + crypto.KeyID() + ":"
	stop := startSecretRotation(store, 5*time.Millisecond)
	// 轮询等待后台完成首轮轮换后再停止：立即 stop 会取消 ctx，可能抢在轮换之前，
	// 这是用例与实现时序的竞态，不是本用例要验证的语义。
	deadline := time.Now().Add(5 * time.Second)
	var stored string
	for {
		row, err := store.GetCredentialByID(ctx, id)
		if err != nil {
			stop()
			t.Fatalf("read credential: %v", err)
		}
		stored = row.SecretsJSON
		if strings.HasPrefix(stored, wantPrefix) {
			break
		}
		if time.Now().After(deadline) {
			stop()
			t.Fatalf("credential not rotated in time: got %q, want prefix %q", stored, wantPrefix)
		}
		time.Sleep(2 * time.Millisecond)
	}
	stop()

	if err := crypto.Configure(rotationTestKeyB, ""); err != nil {
		t.Fatalf("configure key B only: %v", err)
	}
	row, err := store.GetCredentialByID(ctx, id)
	if err != nil {
		t.Fatalf("read rotated credential: %v", err)
	}
	items, err := row.GetSecrets()
	if err != nil {
		t.Fatalf("decrypt rotated credential with current key only: %v", err)
	}
	if len(items) != 1 || items[0].Value != plain {
		t.Fatalf("rotated plaintext = %v, want single item %q", items, plain)
	}
}

// TestStartSecretRotationNoPreviousKeyIsNoop 钉死未配置旧主密钥时不启动任何轮换（不产生日志）。
func TestStartSecretRotationNoPreviousKeyIsNoop(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store := newRotationStore(t)

	if err := crypto.Configure(rotationTestKeyA, ""); err != nil {
		t.Fatalf("configure key A: %v", err)
	}
	seedRotationCredential(t, store, "current", "value")

	logs := captureRotationLogs(t)
	stop := startSecretRotation(store, 5*time.Millisecond)
	stop()
	if logs.Len() != 0 {
		t.Errorf("no-op rotation logged %q, want no output", logs.String())
	}
}

// TestRunSecretRotationLogsCompletionGuidance 钉死完成日志包含计数与运维提示
// （清理 tokenvault 旧条目后才移除 -previous-master-key），且绝不泄漏明文或密文值。
func TestRunSecretRotationLogsCompletionGuidance(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store := newRotationStore(t)
	ctx := context.Background()

	if err := crypto.Configure(rotationTestKeyA, ""); err != nil {
		t.Fatalf("configure key A: %v", err)
	}
	const plain = "rotation-plain-secret-value"
	seedRotationCredential(t, store, "legacy", plain)

	if err := crypto.Configure(rotationTestKeyB, rotationTestKeyA); err != nil {
		t.Fatalf("configure key B over A: %v", err)
	}
	logs := captureRotationLogs(t)
	runSecretRotation(ctx, store, time.Hour)
	out := logs.String()

	for _, want := range []string{
		"tokenvault", "-previous-master-key",
		"migrated", "skipped", "unrecoverable",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("completion log missing %q: %s", want, out)
		}
	}
	if strings.Contains(out, plain) {
		t.Errorf("log leaked plaintext secret value: %s", out)
	}
	if strings.Contains(out, "enc:v1:") || strings.Contains(out, "enc:v2:") {
		t.Errorf("log leaked ciphertext value: %s", out)
	}
	if strings.Contains(out, "level=WARN") {
		// 无失败行且仅旧密文可恢复：不应出现 WARN 噪音。
		t.Errorf("unexpected warning for clean rotation: %s", out)
	}
}

// TestRunSecretRotationWarnsOnUnrecoverableRows 钉死存在不可恢复密文时仍完成（不重试）并输出告警。
func TestRunSecretRotationWarnsOnUnrecoverableRows(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store := newRotationStore(t)

	if err := crypto.Configure(rotationTestKeyB, ""); err != nil {
		t.Fatalf("configure key B: %v", err)
	}
	corrupt := &model.Credential{
		Name:        "corrupt",
		SecretsJSON: crypto.CiphertextPrefixV2 + "ffffffffffffffff:not-a-payload",
		Enabled:     true,
	}
	if err := store.CreateCredential(context.Background(), corrupt); err != nil {
		t.Fatalf("create corrupt credential: %v", err)
	}

	logs := captureRotationLogs(t)
	runSecretRotation(context.Background(), store, time.Hour)
	out := logs.String()
	if !strings.Contains(out, "level=WARN") {
		t.Errorf("unrecoverable rows must warn: %s", out)
	}
	if !strings.Contains(out, "unrecoverable") {
		t.Errorf("warning/completion log missing unrecoverable count: %s", out)
	}
}

// TestRunSecretRotationRetriesUntilContextCancelled 钉死失败路径按 retryInterval 重试，
// 且 ctx 取消后立即返回（不等待整段 retryInterval）。
func TestRunSecretRotationRetriesUntilContextCancelled(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store := newRotationStore(t)

	// 未配置主密钥使 RotateSecrets 返回错误，触发重试路径。
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("disable crypto: %v", err)
	}
	logs := captureRotationLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	runSecretRotation(ctx, store, time.Hour)
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Errorf("runSecretRotation did not return promptly on cancel: %v", elapsed)
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("failed rotation must warn: %s", logs.String())
	}
}
