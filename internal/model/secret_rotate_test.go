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

// 黑盒单测：密文轮换（RotateSecrets）与密文分类计数（CountSecretRows）。
// 覆盖 v1/旧 v2 重加密、明文与当前 v2 跳过、损坏与未知 key-id 行不可恢复但不阻断、
// 幂等重跑，以及禁用加密时的分类口径。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"

	"aigate/internal/crypto"
	"aigate/internal/model"
)

// rotateUnknownKeyID 是不存在于密钥环中的 key-id，用于构造未知密钥行。
const rotateUnknownKeyID = "ffffffffffffffff"

// legacyV1Ciphertext 按旧 v1 格式（enc:v1: + base64(nonce||ciphertext)）手工构造密文，
// 用于验证轮换对存量 v1 行的迁移（crypto 只提供 v2 Seal）。
func legacyV1Ciphertext(t *testing.T, masterKey, plain string) string {
	t.Helper()
	raw, err := hex.DecodeString(masterKey)
	if err != nil {
		t.Fatalf("decode master key: %v", err)
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		t.Fatalf("init aes cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("init aes-gcm: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("generate nonce: %v", err)
	}
	payload := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))
	return crypto.CiphertextPrefix + payload
}

// insertSecretRow 直接写入单列原始值（绕过应用层加密），用于构造轮换/分类所需的各类种子。
func insertSecretRow(t *testing.T, db *gorm.DB, table, value string) uint {
	t.Helper()
	switch table {
	case "credentials":
		row := &model.Credential{Name: "rotate", SecretsJSON: value}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("insert credential row: %v", err)
		}
		return row.ID
	case "webhooks":
		row := &model.Webhook{Name: "rotate", URL: "https://example.invalid/hook", Secret: value, EventTypes: "[]", Enabled: true}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("insert webhook row: %v", err)
		}
		return row.ID
	case "settings":
		row := &model.Setting{SMTPPassword: value}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("insert settings row: %v", err)
		}
		return row.ID
	}
	t.Fatalf("insertSecretRow: unknown table %q", table)
	return 0
}

// readSecretValue 从表侧直读单行密文列原值。
func readSecretValue(t *testing.T, db *gorm.DB, table string, id uint) string {
	t.Helper()
	switch table {
	case "credentials":
		var row model.Credential
		if err := db.First(&row, id).Error; err != nil {
			t.Fatalf("read credential row %d: %v", id, err)
		}
		return row.SecretsJSON
	case "webhooks":
		var row model.Webhook
		if err := db.First(&row, id).Error; err != nil {
			t.Fatalf("read webhook row %d: %v", id, err)
		}
		return row.Secret
	case "settings":
		var row model.Setting
		if err := db.First(&row, id).Error; err != nil {
			t.Fatalf("read settings row %d: %v", id, err)
		}
		return row.SMTPPassword
	}
	t.Fatalf("readSecretValue: unknown table %q", table)
	return ""
}

// rawSecretRow 记录某个种子行的 ID 与其原值（轮换后必须保持不变）。
type rawSecretRow struct {
	id    uint
	value string
}

// rotateColumnSeed 记录单列三类种子的 ID 与预期。
type rotateColumnSeed struct {
	table, column          string
	oldV1ID, oldV2ID       uint
	oldV1Plain, oldV2Plain string
	unchanged              []rawSecretRow
}

// TestRotateSecretsClassifiesAndIsIdempotent 覆盖轮换分类、幂等与并发写保护口径：
// 旧密钥 A 写入的 v1/旧 v2 行（三列各一）被重加密；明文、当前密钥 B 的 v2 与空行跳过；
// 损坏密文与未知 key-id 行计入 Unrecoverable 且不阻断完成、不被改写；第二次调用不再迁移；
// 去掉旧密钥后旧行仍可解且新值为当前密钥的 enc:v2 密文。
func TestRotateSecretsClassifiesAndIsIdempotent(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	columns := []struct{ table, column string }{
		{"credentials", "secrets_json"},
		{"webhooks", "secret"},
		{"settings", "smtp_password"},
	}

	// 先用旧密钥 A 生成旧 v2 密文，再用当前密钥 B 生成当前 v2 密文。
	if err := crypto.Configure(testMasterKey, ""); err != nil {
		t.Fatalf("configure legacy master key: %v", err)
	}
	oldV2ByTable := make(map[string]string, len(columns))
	for _, c := range columns {
		sealed, err := crypto.Seal("legacy-v2-" + c.table)
		if err != nil {
			t.Fatalf("seal legacy v2 for %s: %v", c.table, err)
		}
		oldV2ByTable[c.table] = sealed
	}
	if err := crypto.Configure(otherMasterKey, ""); err != nil {
		t.Fatalf("configure current master key: %v", err)
	}
	currentByTable := make(map[string]string, len(columns))
	for _, c := range columns {
		sealed, err := crypto.Seal("current-" + c.table)
		if err != nil {
			t.Fatalf("seal current v2 for %s: %v", c.table, err)
		}
		currentByTable[c.table] = sealed
	}

	seeds := make([]rotateColumnSeed, 0, len(columns))
	for _, c := range columns {
		v1Plain := "legacy-v1-" + c.table
		v2Plain := "legacy-v2-" + c.table
		plaintext := "plain-" + c.table
		corrupt := crypto.CiphertextPrefix + "AAAA"
		unknown := crypto.CiphertextPrefixV2 + rotateUnknownKeyID + ":AAAA"

		oldV1ID := insertSecretRow(t, db, c.table, legacyV1Ciphertext(t, testMasterKey, v1Plain))
		oldV2ID := insertSecretRow(t, db, c.table, oldV2ByTable[c.table])
		plaintextID := insertSecretRow(t, db, c.table, plaintext)
		currentID := insertSecretRow(t, db, c.table, currentByTable[c.table])
		emptyID := insertSecretRow(t, db, c.table, "")
		corruptID := insertSecretRow(t, db, c.table, corrupt)
		unknownID := insertSecretRow(t, db, c.table, unknown)

		seeds = append(seeds, rotateColumnSeed{
			table: c.table, column: c.column,
			oldV1ID: oldV1ID, oldV2ID: oldV2ID,
			oldV1Plain: v1Plain, oldV2Plain: v2Plain,
			unchanged: []rawSecretRow{
				{plaintextID, plaintext},
				{currentID, currentByTable[c.table]},
				{emptyID, ""},
				{corruptID, corrupt},
				{unknownID, unknown},
			},
		})
	}

	// 双密钥窗口：current=B, previous=A。
	if err := crypto.Configure(otherMasterKey, testMasterKey); err != nil {
		t.Fatalf("configure rotation keys: %v", err)
	}

	first, err := model.RotateSecrets(ctx, store)
	if err != nil {
		t.Fatalf("RotateSecrets: %v", err)
	}
	if first.Migrated != 6 || first.Skipped != 6 || first.Unrecoverable != 6 || first.Failed != 0 {
		t.Fatalf("first run = %+v, want migrated=6 skipped=6 unrecoverable=6 failed=0", first)
	}

	currentPrefix := crypto.CiphertextPrefixV2 + crypto.KeyID() + ":"
	for _, s := range seeds {
		for _, old := range []struct {
			id    uint
			plain string
		}{{s.oldV1ID, s.oldV1Plain}, {s.oldV2ID, s.oldV2Plain}} {
			raw := readSecretValue(t, db, s.table, old.id)
			if !strings.HasPrefix(raw, currentPrefix) {
				t.Fatalf("%s row %d not rotated to current key ciphertext: %q", s.table, old.id, raw)
			}
			if plain, err := crypto.Open(raw); err != nil || plain != old.plain {
				t.Fatalf("%s row %d decrypts to (%q, %v), want (%q, nil)", s.table, old.id, plain, err, old.plain)
			}
		}
		for _, row := range s.unchanged {
			if got := readSecretValue(t, db, s.table, row.id); got != row.value {
				t.Fatalf("%s row %d changed from %q to %q", s.table, row.id, row.value, got)
			}
		}
	}

	// 幂等重跑：不能再迁移；Migrated+Skipped 总数稳定；Unrecoverable 行保持原样。
	second, err := model.RotateSecrets(ctx, store)
	if err != nil {
		t.Fatalf("RotateSecrets (second run): %v", err)
	}
	if second.Migrated != 0 || second.Skipped != 12 || second.Unrecoverable != 6 || second.Failed != 0 {
		t.Fatalf("second run = %+v, want migrated=0 skipped=12 unrecoverable=6 failed=0", second)
	}
	if first.Migrated+first.Skipped != second.Migrated+second.Skipped {
		t.Fatalf("migrated+skipped not stable: %d -> %d", first.Migrated+first.Skipped, second.Migrated+second.Skipped)
	}
	for _, s := range seeds {
		for _, row := range s.unchanged {
			if got := readSecretValue(t, db, s.table, row.id); got != row.value {
				t.Fatalf("%s row %d changed on second run: %q -> %q", s.table, row.id, row.value, got)
			}
		}
	}

	// 移除旧密钥 A 后：已轮换行仍可解，且值为当前密钥 B 的 enc:v2 密文。
	if err := crypto.Configure(otherMasterKey, ""); err != nil {
		t.Fatalf("drop previous master key: %v", err)
	}
	for _, s := range seeds {
		for _, old := range []struct {
			id    uint
			plain string
		}{{s.oldV1ID, s.oldV1Plain}, {s.oldV2ID, s.oldV2Plain}} {
			raw := readSecretValue(t, db, s.table, old.id)
			if !strings.HasPrefix(raw, currentPrefix) {
				t.Fatalf("%s row %d new value is not enc:v2:current: %q", s.table, old.id, raw)
			}
			if plain, err := crypto.Open(raw); err != nil || plain != old.plain {
				t.Fatalf("%s row %d unreadable after dropping previous key: (%q, %v)", s.table, old.id, plain, err)
			}
		}
	}
}

// TestRotateSecretsRequiresMasterKey 覆盖未配置主密钥时拒绝执行。
func TestRotateSecretsRequiresMasterKey(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("disable master key: %v", err)
	}
	store := newTestStore(t)

	result, err := model.RotateSecrets(testCtx(), store)
	if !errors.Is(err, model.ErrMasterKeyNotConfigured) {
		t.Fatalf("RotateSecrets err = %v, want %v", err, model.ErrMasterKeyNotConfigured)
	}
	if result != (model.RotateResult{}) {
		t.Fatalf("RotateSecrets result = %+v, want zero", result)
	}
}

// TestCountSecretRows 覆盖三列固定顺序与密文分类：启用加密时当前 v2 计入 CurrentKey，
// 旧 v1 计入 LegacyV1，未知 key-id/非当前 v2 计入 UnknownKey，明文计入 Plaintext，空值忽略；
// 禁用加密时所有 v2 计入 UnknownKey，v1 仍计入 LegacyV1。
func TestCountSecretRows(t *testing.T) {
	t.Cleanup(func() { _ = crypto.Configure("", "") })
	store, dsn := newTestStoreAt(t)
	db := openReadDB(t, dsn)
	ctx := testCtx()

	if err := crypto.Configure(testMasterKey, ""); err != nil {
		t.Fatalf("configure master key: %v", err)
	}
	currentSealed, err := crypto.Seal("current-value")
	if err != nil {
		t.Fatalf("seal current value: %v", err)
	}
	unknown := crypto.CiphertextPrefixV2 + rotateUnknownKeyID + ":AAAA"
	legacyV1 := legacyV1Ciphertext(t, testMasterKey, "legacy-value")

	for _, table := range []string{"credentials", "webhooks", "settings"} {
		insertSecretRow(t, db, table, "plain-value")
		insertSecretRow(t, db, table, currentSealed)
		insertSecretRow(t, db, table, legacyV1)
		insertSecretRow(t, db, table, unknown)
		insertSecretRow(t, db, table, "")
	}

	got, err := model.CountSecretRows(ctx, store)
	if err != nil {
		t.Fatalf("CountSecretRows: %v", err)
	}
	want := []model.SecretColumnCounts{
		{Table: "credentials", Column: "secrets_json", Plaintext: 1, CurrentKey: 1, LegacyV1: 1, UnknownKey: 1},
		{Table: "webhooks", Column: "secret", Plaintext: 1, CurrentKey: 1, LegacyV1: 1, UnknownKey: 1},
		{Table: "settings", Column: "smtp_password", Plaintext: 1, CurrentKey: 1, LegacyV1: 1, UnknownKey: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CountSecretRows (encryption enabled) = %+v, want %+v", got, want)
	}

	// 禁用加密：v2（当前与未知）一律 UnknownKey，v1 仍计 LegacyV1，明文仍为明文。
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("disable master key: %v", err)
	}
	got, err = model.CountSecretRows(ctx, store)
	if err != nil {
		t.Fatalf("CountSecretRows (encryption disabled): %v", err)
	}
	want = []model.SecretColumnCounts{
		{Table: "credentials", Column: "secrets_json", Plaintext: 1, CurrentKey: 0, LegacyV1: 1, UnknownKey: 2},
		{Table: "webhooks", Column: "secret", Plaintext: 1, CurrentKey: 0, LegacyV1: 1, UnknownKey: 2},
		{Table: "settings", Column: "smtp_password", Plaintext: 1, CurrentKey: 0, LegacyV1: 1, UnknownKey: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CountSecretRows (encryption disabled) = %v, want %v", got, want)
	}
}
