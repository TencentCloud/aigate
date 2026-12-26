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

package crypto_test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"aigate/internal/crypto"
)

// 约定的测试主密钥：hexKey 为 64 位 hex；base64Key / rawBase64Key 为同一 32 字节的两条 base64 变体。
var (
	hexKey       = strings.Repeat("0123456789abcdef", 4)
	keyBytes     = []byte("0123456789abcdef0123456789abcdef") // 32 字节
	base64Key    = base64.StdEncoding.EncodeToString(keyBytes)
	rawBase64Key = base64.RawStdEncoding.EncodeToString(keyBytes)
)

// configureKey 配置主密钥并在测试结束时恢复为禁用态（避免包级状态串扰其它用例）。
func configureKey(t *testing.T, key string) {
	t.Helper()
	if err := crypto.Configure(key, ""); err != nil {
		t.Fatalf("Configure(%q): %v", key, err)
	}
	t.Cleanup(func() { _ = crypto.Configure("", "") })
}

// configureKeyring 配置 current/previous 两把主密钥并在测试结束时恢复为禁用态。
func configureKeyring(t *testing.T, current, previous string) {
	t.Helper()
	if err := crypto.Configure(current, previous); err != nil {
		t.Fatalf("Configure(%q, %q): %v", current, previous, err)
	}
	t.Cleanup(func() { _ = crypto.Configure("", "") })
}

// mustRawKey 把测试里 64 位 hex 主密钥解码为原始 32 字节。
func mustRawKey(t *testing.T, key string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(strings.TrimSpace(key))
	if err != nil || len(raw) != 32 {
		t.Fatalf("test key %q is not 32-byte hex: %v", key, err)
	}
	return raw
}

// wantKeyID 按约定计算密钥指纹：sha256(原始密钥) 前 8 字节的小写 hex。
func wantKeyID(t *testing.T, key string) string {
	t.Helper()
	sum := sha256.Sum256(mustRawKey(t, key))
	return hex.EncodeToString(sum[:8])
}

// legacySealV1 按旧格式（enc:v1: + base64(nonce||ciphertext)）手工产出密文，
// 用于验证密钥环对存量 v1 密文的兼容。
func legacySealV1(t *testing.T, key, plain string) string {
	t.Helper()
	block, err := aes.NewCipher(mustRawKey(t, key))
	if err != nil {
		t.Fatalf("new aes cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("new gcm: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("rand nonce: %v", err)
	}
	return crypto.CiphertextPrefix + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))
}

// splitV2 断言密文为 enc:v2:<key-id>:<payload> 形态并拆出两段。
func splitV2(t *testing.T, sealed string) (id, payload string) {
	t.Helper()
	rest, ok := strings.CutPrefix(sealed, crypto.CiphertextPrefixV2)
	if !ok {
		t.Fatalf("ciphertext %q missing %q prefix", sealed, crypto.CiphertextPrefixV2)
	}
	id, payload, ok = strings.Cut(rest, ":")
	if !ok {
		t.Fatalf("ciphertext %q missing key-id/payload separator", sealed)
	}
	return id, payload
}

// v2WithID 用指定 key-id 与 payload 拼出 v2 密文。
func v2WithID(id, payload string) string {
	return crypto.CiphertextPrefixV2 + id + ":" + payload
}

// flipFirst 把字符串首字符换成另一个合法 base64 字符，保证与原文不同。
func flipFirst(s string) string {
	if s == "" {
		return s
	}
	flipped := "A"
	if s[0] == 'A' {
		flipped = "B"
	}
	return flipped + s[1:]
}

func TestConfigure_AcceptsHexAndBase64(t *testing.T) {
	for _, key := range []string{hexKey, base64Key, rawBase64Key, "  " + hexKey + "  "} {
		if err := crypto.Configure(key, ""); err != nil {
			t.Fatalf("Configure(%q) should succeed, got %v", key, err)
		}
		if !crypto.Enabled() {
			t.Fatalf("Enabled = false after Configure(%q), want true", key)
		}
		_ = crypto.Configure("", "")
	}
}

func TestConfigure_EmptyDisables(t *testing.T) {
	configureKey(t, hexKey)
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("Configure(\"\"): %v", err)
	}
	if crypto.Enabled() {
		t.Fatal("Enabled = true after Configure(\"\"), want false")
	}
	// 空白串同样视为未配置。
	if err := crypto.Configure("   ", ""); err != nil {
		t.Fatalf("Configure(\"   \"): %v", err)
	}
	if crypto.Enabled() {
		t.Fatal("Enabled = true after Configure(whitespace), want false")
	}
}

func TestConfigure_RejectsInvalidKeys(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{name: "too-short", key: "abc"},
		{name: "not-hex-nor-base64", key: "not-a-valid-master-key!!"},
		{name: "hex-wrong-length", key: strings.Repeat("ab", 16)},
		{name: "base64-wrong-length", key: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))},
		{name: "base64-48-bytes", key: strings.Repeat("z", 64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := crypto.Configure(tt.key, ""); err == nil {
				t.Fatalf("Configure(%q) should fail, got success", tt.key)
			}
			if crypto.Enabled() {
				t.Fatal("invalid master key must not enable encryption")
			}
		})
	}
}

// 非法主密钥不得破坏已生效的配置。
func TestConfigure_InvalidKeepsPreviousKey(t *testing.T) {
	configureKey(t, hexKey)
	sealed, err := crypto.Seal("sk-keep-me")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := crypto.Configure("bad-key", ""); err == nil {
		t.Fatal("Configure(bad-key) should fail")
	}
	if !crypto.Enabled() {
		t.Fatal("Enabled = false after invalid master key, want true")
	}
	got, err := crypto.Open(sealed)
	if err != nil || got != "sk-keep-me" {
		t.Fatalf("Open after failed Configure = (%q, %v), want plaintext", got, err)
	}
}

func TestSealOpen_RoundTrip(t *testing.T) {
	plaintexts := []string{"sk-upstream-secret", "", "中文密钥-值", strings.Repeat("x", 4096)}
	for _, key := range []string{"", hexKey, base64Key, rawBase64Key} {
		if err := crypto.Configure(key, ""); err != nil {
			t.Fatalf("Configure(%q): %v", key, err)
		}
		for _, plain := range plaintexts {
			sealed, err := crypto.Seal(plain)
			if err != nil {
				t.Fatalf("key=%q Seal(%q): %v", key, plain, err)
			}
			if key == "" && sealed != plain {
				t.Fatalf("Seal(%q) with encryption disabled = %q, want passthrough", plain, sealed)
			}
			got, err := crypto.Open(sealed)
			if err != nil {
				t.Fatalf("key=%q Open(%q): %v", key, sealed, err)
			}
			if got != plain {
				t.Fatalf("key=%q round trip = %q, want %q", key, got, plain)
			}
		}
	}
	_ = crypto.Configure("", "")
}

func TestSeal_EmitsPrefixAndRandomNonce(t *testing.T) {
	configureKey(t, hexKey)
	first, err := crypto.Seal("sk-same")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	second, err := crypto.Seal("sk-same")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if want := crypto.CiphertextPrefixV2 + crypto.KeyID() + ":"; !strings.HasPrefix(first, want) {
		t.Fatalf("ciphertext %q missing prefix %q", first, want)
	}
	if first == second {
		t.Fatal("same plaintext encrypted twice gives equal results, want random nonce")
	}
	if strings.Contains(first, "sk-same") {
		t.Fatalf("plaintext found in ciphertext: %q", first)
	}
}

func TestKeyIDAndV2Format(t *testing.T) {
	configureKey(t, hexKey)
	wantID := wantKeyID(t, hexKey)
	if len(wantID) != 16 {
		t.Fatalf("wantID = %q, want 16 hex chars", wantID)
	}
	if got := crypto.KeyID(); got != wantID {
		t.Fatalf("KeyID = %q, want %q", got, wantID)
	}
	if got := crypto.PreviousKeyID(); got != "" {
		t.Fatalf("PreviousKeyID = %q, want empty", got)
	}

	sealed, err := crypto.Seal("s")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	id, payload := splitV2(t, sealed)
	if id != wantID {
		t.Fatalf("ciphertext key-id = %q, want %q", id, wantID)
	}
	if payload == "" {
		t.Fatal("ciphertext payload is empty")
	}
	if !crypto.IsSealed(sealed) {
		t.Fatalf("IsSealed(%q) = false, want true", sealed)
	}
	if crypto.IsLegacyCiphertext(sealed) {
		t.Fatalf("IsLegacyCiphertext(%q) = true, want false", sealed)
	}
	if got := crypto.CiphertextKeyID(sealed); got != wantID {
		t.Fatalf("CiphertextKeyID = %q, want %q", got, wantID)
	}
	if got := crypto.CiphertextKeyID(crypto.CiphertextPrefix + "AAAA"); got != "" {
		t.Fatalf("CiphertextKeyID(v1) = %q, want empty", got)
	}
	if got := crypto.CiphertextKeyID(crypto.CiphertextPrefixV2 + wantID); got != "" {
		t.Fatalf("CiphertextKeyID(malformed) = %q, want empty", got)
	}
	if got := crypto.CiphertextKeyID("plain"); got != "" {
		t.Fatalf("CiphertextKeyID(plain) = %q, want empty", got)
	}
	if got, err := crypto.Open(sealed); err != nil || got != "s" {
		t.Fatalf("Open(sealed) = (%q, %v), want \"s\"", got, err)
	}
}

func TestIsSealed(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "sealed", in: crypto.CiphertextPrefix + "AAAA", want: true},
		{name: "sealed-v2", in: crypto.CiphertextPrefixV2 + "0011223344556677:AAAA", want: true},
		{name: "v2-prefix-without-payload", in: crypto.CiphertextPrefixV2, want: true},
		{name: "plain", in: "sk-plaintext", want: false},
		{name: "empty", in: "", want: false},
		{name: "prefix-without-payload", in: crypto.CiphertextPrefix, want: true},
		{name: "other-version", in: "enc:v3:AAAA", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := crypto.IsSealed(tt.in); got != tt.want {
				t.Fatalf("IsSealed(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestIsLegacyCiphertext(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "legacy", in: crypto.CiphertextPrefix + "AAAA", want: true},
		{name: "legacy-prefix-only", in: crypto.CiphertextPrefix, want: true},
		{name: "v2", in: crypto.CiphertextPrefixV2 + "0011223344556677:AAAA", want: false},
		{name: "plain", in: "sk-plaintext", want: false},
		{name: "empty", in: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := crypto.IsLegacyCiphertext(tt.in); got != tt.want {
				t.Fatalf("IsLegacyCiphertext(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestOpen_PlaintextPassthrough(t *testing.T) {
	_ = crypto.Configure("", "")
	if got, err := crypto.Open("sk-plain"); err != nil || got != "sk-plain" {
		t.Fatalf("Open(plaintext) with encryption disabled = (%q, %v)", got, err)
	}
	configureKey(t, hexKey)
	if got, err := crypto.Open("sk-plain"); err != nil || got != "sk-plain" {
		t.Fatalf("Open(plaintext) with encryption enabled = (%q, %v)", got, err)
	}
}

func TestOpen_SealedWithoutMasterKeyFails(t *testing.T) {
	configureKey(t, hexKey)
	sealed, err := crypto.Seal("sk-secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("Configure(\"\"): %v", err)
	}
	if _, err := crypto.Open(sealed); err == nil {
		t.Fatal("Open(ciphertext) with encryption disabled should fail")
	}
}

func TestOpen_CorruptedCiphertextFails(t *testing.T) {
	configureKey(t, hexKey)
	sealed, err := crypto.Seal("sk-secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	id, payload := splitV2(t, sealed)
	// 首字符替换为另一个合法 base64 字符，保证与原文不同（命中 GCM 认证失败而非解码失败）。
	flipped := flipFirst(payload)
	unknownID := strings.Repeat("0", 16)
	if unknownID == id {
		unknownID = strings.Repeat("f", 16)
	}

	tests := []struct {
		name string
		in   string
	}{
		{name: "unknown-key-id", in: v2WithID(unknownID, payload)},
		{name: "missing-separator", in: crypto.CiphertextPrefixV2 + id},
		{name: "not-base64", in: v2WithID(id, "!!!not-base64!!!")},
		{name: "empty-payload", in: v2WithID(id, "")},
		{name: "truncated-nonce", in: v2WithID(id, payload[:8])},
		{name: "tampered", in: v2WithID(id, flipped)},
		{name: "truncated-ciphertext", in: v2WithID(id, payload[:len(payload)-6])},
		{name: "legacy-not-base64", in: crypto.CiphertextPrefix + "!!!not-base64!!!"},
		{name: "legacy-empty-payload", in: crypto.CiphertextPrefix},
		{name: "legacy-truncated-nonce", in: crypto.CiphertextPrefix + payload[:8]},
		{name: "legacy-tampered", in: crypto.CiphertextPrefix + flipped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := crypto.Open(tt.in); err == nil {
				t.Fatalf("Open(%q) should fail, got success", tt.in)
			}
		})
	}
}

func TestOpen_WrongMasterKeyFails(t *testing.T) {
	configureKey(t, hexKey)
	legacy := legacySealV1(t, hexKey, "sk-legacy")
	sealed, err := crypto.Seal("sk-secret")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	otherKey := strings.Repeat("fedcba9876543210", 4)
	if err := crypto.Configure(otherKey, ""); err != nil {
		t.Fatalf("Configure(other): %v", err)
	}
	for _, tc := range []struct {
		name string
		in   string
	}{
		{name: "v2", in: sealed},
		{name: "v1", in: legacy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := crypto.Open(tc.in)
			if err == nil {
				t.Fatalf("Open(%s) after master key change = %q, want error", tc.name, got)
			}
			if got == tc.in {
				t.Fatalf("Open(%s) returned ciphertext as plaintext", tc.name)
			}
		})
	}
}

func TestKeyringRotation(t *testing.T) {
	keyA := hexKey
	keyB := strings.Repeat("fedcba9876543210", 4)
	idA := wantKeyID(t, keyA)
	idB := wantKeyID(t, keyB)

	configureKey(t, keyA)
	v1 := legacySealV1(t, keyA, "legacy-secret")
	v2, err := crypto.Seal("v2-secret")
	if err != nil {
		t.Fatalf("Seal with key A: %v", err)
	}
	if got := crypto.CiphertextKeyID(v2); got != idA {
		t.Fatalf("CiphertextKeyID = %q, want %q", got, idA)
	}
	_, payloadA := splitV2(t, v2)

	// 双密钥轮换：旧 v1 与旧 v2 均可解密，KeyID/PreviousKeyID 反映当前配置。
	if err := crypto.Configure("  "+keyB+"  ", "  "+keyA+"  "); err != nil {
		t.Fatalf("Configure(keyB, keyA): %v", err)
	}
	if got := crypto.KeyID(); got != idB {
		t.Fatalf("KeyID = %q, want %q", got, idB)
	}
	if got := crypto.PreviousKeyID(); got != idA {
		t.Fatalf("PreviousKeyID = %q, want %q", got, idA)
	}
	if !crypto.IsLegacyCiphertext(v1) || crypto.IsLegacyCiphertext(v2) {
		t.Fatalf("IsLegacyCiphertext(v1, v2) = (%v, %v), want (true, false)",
			crypto.IsLegacyCiphertext(v1), crypto.IsLegacyCiphertext(v2))
	}
	if got, err := crypto.Open(v1); err != nil || got != "legacy-secret" {
		t.Fatalf("Open(v1) = (%q, %v), want legacy-secret", got, err)
	}
	if got, err := crypto.Open(v2); err != nil || got != "v2-secret" {
		t.Fatalf("Open(v2) = (%q, %v), want v2-secret", got, err)
	}

	// 旧 v1 与 previous 密钥的 v2 都要重加密为 current 密钥的新 v2 密文。
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{name: "v1", in: v1, want: "legacy-secret"},
		{name: "v2-previous-key", in: v2, want: "v2-secret"},
	} {
		t.Run("reencrypt-"+tc.name, func(t *testing.T) {
			sealed, changed, err := crypto.Reencrypt(tc.in)
			if err != nil {
				t.Fatalf("Reencrypt: %v", err)
			}
			if !changed {
				t.Fatalf("Reencrypt(%s) changed = false, want true", tc.name)
			}
			id, payload := splitV2(t, sealed)
			if id != idB {
				t.Fatalf("reencrypted key-id = %q, want %q", id, idB)
			}
			if payload == "" {
				t.Fatal("reencrypted payload is empty")
			}
			if got, err := crypto.Open(sealed); err != nil || got != tc.want {
				t.Fatalf("Open(reencrypted) = (%q, %v), want %q", got, err, tc.want)
			}
		})
	}

	// 当前密钥的 v2、明文与空串都不需要重加密。
	current, err := crypto.Seal("current-secret")
	if err != nil {
		t.Fatalf("Seal with key B: %v", err)
	}
	for _, in := range []string{current, "plain", ""} {
		sealed, changed, err := crypto.Reencrypt(in)
		if err != nil || changed || sealed != "" {
			t.Fatalf("Reencrypt(%q) = (%q, %v, %v), want (\"\", false, nil)", in, sealed, changed, err)
		}
	}

	// 未知 key-id 与损坏密文的 Open 必须报错。
	unknownID := strings.Repeat("0", 16)
	if unknownID == idA || unknownID == idB {
		unknownID = strings.Repeat("f", 16)
	}
	broken := []struct {
		name string
		in   string
	}{
		{name: "unknown-key-id", in: v2WithID(unknownID, payloadA)},
		{name: "v2-missing-separator", in: crypto.CiphertextPrefixV2 + idA},
		{name: "v2-not-base64", in: v2WithID(idA, "!!!not-base64!!!")},
		{name: "v2-empty-payload", in: v2WithID(idA, "")},
		{name: "v2-short-nonce", in: v2WithID(idA, payloadA[:8])},
		{name: "v2-tampered", in: v2WithID(idA, flipFirst(payloadA))},
		{name: "v1-not-base64", in: crypto.CiphertextPrefix + "!!!not-base64!!!"},
		{name: "v1-empty-payload", in: crypto.CiphertextPrefix},
		{name: "v1-short-nonce", in: crypto.CiphertextPrefix + payloadA[:8]},
		{name: "v1-tampered", in: crypto.CiphertextPrefix + flipFirst(payloadA)},
	}
	for _, tc := range broken {
		t.Run("open-"+tc.name, func(t *testing.T) {
			if got, err := crypto.Open(tc.in); err == nil {
				t.Fatalf("Open(%q) = %q, want error", tc.in, got)
			}
		})
	}
	// 未知 key-id / 损坏的旧密文 Reencrypt 必须传播错误。
	for _, tc := range []struct {
		name string
		in   string
	}{
		{name: "unknown-key-id", in: v2WithID(unknownID, payloadA)},
		{name: "v2-missing-separator", in: crypto.CiphertextPrefixV2 + idA},
		{name: "v2-not-base64", in: v2WithID(idA, "!!!not-base64!!!")},
		{name: "v1-not-base64", in: crypto.CiphertextPrefix + "!!!not-base64!!!"},
		{name: "v1-tampered", in: crypto.CiphertextPrefix + flipFirst(payloadA)},
	} {
		t.Run("reencrypt-"+tc.name, func(t *testing.T) {
			sealed, changed, err := crypto.Reencrypt(tc.in)
			if err == nil {
				t.Fatalf("Reencrypt(%q) = (%q, %v, nil), want error", tc.in, sealed, changed)
			}
			if changed || sealed != "" {
				t.Fatalf("Reencrypt error = (%q, %v, %v), want (\"\", false, err)", sealed, changed, err)
			}
		})
	}

	// 只配置新密钥（去掉 previous）后，旧 v1/v2 都必须失败且不得按明文返回。
	if err := crypto.Configure(keyB, ""); err != nil {
		t.Fatalf("Configure(keyB, \"\"): %v", err)
	}
	if got := crypto.PreviousKeyID(); got != "" {
		t.Fatalf("PreviousKeyID = %q after dropping previous, want empty", got)
	}
	for _, tc := range []struct {
		name string
		in   string
	}{
		{name: "v1", in: v1},
		{name: "v2", in: v2},
	} {
		t.Run("stale-"+tc.name, func(t *testing.T) {
			got, err := crypto.Open(tc.in)
			if err == nil {
				t.Fatalf("Open(stale %s) = %q, want error", tc.name, got)
			}
			if got == tc.in || got == "legacy-secret" || got == "v2-secret" {
				t.Fatalf("Open(stale %s) leaked %q", tc.name, got)
			}
			if sealed, changed, err := crypto.Reencrypt(tc.in); err == nil {
				t.Fatalf("Reencrypt(stale %s) = (%q, %v, nil), want error", tc.name, sealed, changed)
			}
		})
	}

	// Configure 错误路径不得改变当前已生效的密钥环。
	beforeID, beforePrev := crypto.KeyID(), crypto.PreviousKeyID()
	for _, tc := range []struct {
		name     string
		current  string
		previous string
	}{
		{name: "previous-without-current", current: "", previous: keyA},
		{name: "same-key", current: keyB, previous: keyB},
		{name: "same-decoded-key", current: base64Key, previous: rawBase64Key},
		{name: "invalid-previous", current: keyB, previous: "bad-key"},
		{name: "invalid-current", current: "bad-key", previous: keyA},
	} {
		t.Run("configure-"+tc.name, func(t *testing.T) {
			if err := crypto.Configure(tc.current, tc.previous); err == nil {
				t.Fatalf("Configure(%q, %q) should fail", tc.current, tc.previous)
			}
			if got, prev := crypto.KeyID(), crypto.PreviousKeyID(); got != beforeID || prev != beforePrev {
				t.Fatalf("failed Configure changed keyring to (%q, %q), want (%q, %q)",
					got, prev, beforeID, beforePrev)
			}
			if got, err := crypto.Open(current); err != nil || got != "current-secret" {
				t.Fatalf("Open after failed Configure = (%q, %v), want current-secret", got, err)
			}
		})
	}

	// 未配置任何密钥：Reencrypt 返回 ErrNoMasterKey，Seal 原样返回明文。
	if err := crypto.Configure("", ""); err != nil {
		t.Fatalf("Configure(\"\", \"\"): %v", err)
	}
	if crypto.Enabled() {
		t.Fatal("Enabled = true after Configure(\"\", \"\"), want false")
	}
	if crypto.KeyID() != "" || crypto.PreviousKeyID() != "" {
		t.Fatalf("KeyID/PreviousKeyID after disable = (%q, %q), want empty", crypto.KeyID(), crypto.PreviousKeyID())
	}
	if got, err := crypto.Seal("plain-now"); err != nil || got != "plain-now" {
		t.Fatalf("Seal with encryption disabled = (%q, %v), want passthrough", got, err)
	}
	for _, in := range []string{v2, "plain", ""} {
		sealed, changed, err := crypto.Reencrypt(in)
		if !errors.Is(err, crypto.ErrNoMasterKey) || changed || sealed != "" {
			t.Fatalf("Reencrypt(%q) disabled = (%q, %v, %v), want ErrNoMasterKey", in, sealed, changed, err)
		}
	}
}

func TestDeriveKey(t *testing.T) {
	configureKey(t, hexKey)
	k1, err := crypto.DeriveKey("purpose-a")
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}
	if len(k1) != 32 {
		t.Fatalf("len = %d, want 32", len(k1))
	}
	k2, _ := crypto.DeriveKey("purpose-a")
	if string(k1) != string(k2) {
		t.Fatal("同 purpose 应派生相同子密钥")
	}
	k3, _ := crypto.DeriveKey("purpose-b")
	if string(k1) == string(k3) {
		t.Fatal("不同 purpose 应派生不同子密钥")
	}
	if _, err := crypto.DeriveKey(""); err == nil {
		t.Fatal("空 purpose 应报错")
	}
	// DeriveKey 只随 current 主密钥变化：加入 previous 不改变结果，current 改变则结果改变。
	previousKey := strings.Repeat("fedcba9876543210", 4)
	if err := crypto.Configure(hexKey, previousKey); err != nil {
		t.Fatalf("Configure(hexKey, previous): %v", err)
	}
	kWithPrev, err := crypto.DeriveKey("purpose-a")
	if err != nil {
		t.Fatalf("DeriveKey with previous: %v", err)
	}
	if string(kWithPrev) != string(k1) {
		t.Fatal("加入 previous 主密钥不应改变 DeriveKey 结果")
	}
	if err := crypto.Configure(previousKey, ""); err != nil {
		t.Fatalf("Configure(previous, \"\"): %v", err)
	}
	kOtherCurrent, err := crypto.DeriveKey("purpose-a")
	if err != nil {
		t.Fatalf("DeriveKey after current change: %v", err)
	}
	if string(kOtherCurrent) == string(k1) {
		t.Fatal("current 主密钥改变后 DeriveKey 结果应随之改变")
	}
	_ = crypto.Configure("", "")
	if _, err := crypto.DeriveKey("purpose-a"); !errors.Is(err, crypto.ErrNoMasterKey) {
		t.Fatalf("未配主密钥应返回 ErrNoMasterKey, got %v", err)
	}
}
