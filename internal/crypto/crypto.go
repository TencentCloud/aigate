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

// Package crypto 提供密钥类字段的对称加密（AES-256-GCM）。
//
// 当前密文格式：`enc:v2:<key-id>:<base64(nonce||ciphertext)>`，key-id 为
// sha256(原始主密钥) 前 8 字节的小写 hex；旧格式 `enc:v1:<base64(nonce||ciphertext)>` 保持可读。
// 主密钥经 Configure 注入（进程级唯一）：空串表示禁用加密，此时 Seal 原样返回明文、
// Open 只接受明文；非空主密钥必须为 64 位 hex 或 base64 且解码后 32 字节，否则返回错误。
// Configure 可同时注入 current 与 previous 两把主密钥：写入只用 current，
// 读取按 v2 的 key-id 命中 current/previous，v1 依次尝试 current/previous。
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// CiphertextPrefix 是旧版（v1）密文标识前缀，继续可用于读取存量密文。
const CiphertextPrefix = "enc:v1:"

// CiphertextPrefixV2 是当前密文前缀：`enc:v2:<key-id>:<base64(nonce||ciphertext)>`。
const CiphertextPrefixV2 = "enc:v2:"

const (
	keySize   = 32 // AES-256 主密钥长度
	nonceSize = 12 // GCM 标准 nonce 长度
)

// keyEntry 是密钥环中的一把主密钥，包含加解密器、原始密钥与指纹。
type keyEntry struct {
	aead cipher.AEAD
	// raw 保留解码后的主密钥，仅供 DeriveKey 派生子密钥；Seal/Open 不读它。
	raw []byte
	id  string
}

// keyring 是某一时刻生效的密钥环快照。
type keyring struct {
	current  *keyEntry
	previous *keyEntry
}

var (
	mu          sync.RWMutex
	currentKey  *keyEntry
	previousKey *keyEntry
)

// ErrNoMasterKey 表示未配置主密钥，无法派生子密钥。
var ErrNoMasterKey = errors.New("cannot derive key: master key is not configured")

// Configure 设置当前（current）与轮换期旧主密钥（previous）。
//
// current 为空串表示禁用加密（后续 Seal 原样返回），此时 previous 必须也为空；
// previous 可为空。非空密钥必须是 64 位 hex 或 base64 且解码后 32 字节，
// 且 previous 与 current 解码后的字节不得相同。任一校验失败都返回错误，
// 并保持原有密钥环不变。
func Configure(current, previous string) error {
	cur, err := buildKey(current)
	if err != nil {
		return err
	}
	prev, err := buildKey(previous)
	if err != nil {
		return fmt.Errorf("previous master key: %w", err)
	}
	if cur == nil && prev != nil {
		return errors.New("previous master key requires a current master key")
	}
	if cur != nil && prev != nil && bytes.Equal(cur.raw, prev.raw) {
		return errors.New("previous master key must differ from current master key")
	}
	mu.Lock()
	currentKey = cur
	previousKey = prev
	mu.Unlock()
	return nil
}

// buildKey 解析并构造单把主密钥；空串或空白串返回 (nil, nil)。
func buildKey(masterKey string) (*keyEntry, error) {
	key := strings.TrimSpace(masterKey)
	if key == "" {
		return nil, nil
	}
	raw, err := decodeMasterKey(key)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("init aes-gcm: %w", err)
	}
	return &keyEntry{aead: gcm, raw: raw, id: keyID(raw)}, nil
}

// keyID 计算密钥指纹：sha256(raw) 前 8 字节的小写 hex（16 字符）。
func keyID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// snapshot 返回当前生效的密钥环快照。
func snapshot() keyring {
	mu.RLock()
	defer mu.RUnlock()
	return keyring{current: currentKey, previous: previousKey}
}

// DeriveKey 从主密钥经 HKDF-SHA256 派生 32 字节子密钥。
//
// purpose 是用途标签（不同用途必须用不同标签，派生结果互不相关）。
// 未配置主密钥时返回 ErrNoMasterKey——调用方据此禁用依赖子密钥的能力，
// 而不是退化成裸哈希。
func DeriveKey(purpose string) ([]byte, error) {
	current := snapshot().current
	if current == nil {
		return nil, ErrNoMasterKey
	}
	if strings.TrimSpace(purpose) == "" {
		return nil, errors.New("cannot derive key: purpose is empty")
	}
	out, err := hkdf.Key(sha256.New, current.raw, nil, purpose, keySize)
	if err != nil {
		return nil, fmt.Errorf("derive key for %q: %w", purpose, err)
	}
	return out, nil
}

// Enabled 报告是否已配置主密钥：true 表示 Seal 产出密文且 Open 可解密密文。
func Enabled() bool {
	return snapshot().current != nil
}

// KeyID 返回当前主密钥指纹（sha256 前 8 字节的小写 hex）；未配置时为 ""。
func KeyID() string {
	current := snapshot().current
	if current == nil {
		return ""
	}
	return current.id
}

// PreviousKeyID 返回轮换期旧主密钥指纹；未配置时为 ""。
func PreviousKeyID() string {
	previous := snapshot().previous
	if previous == nil {
		return ""
	}
	return previous.id
}

// IsSealed 判断字符串是否为密文（以 enc:v1: 或 enc:v2: 开头），其余按明文处理。
func IsSealed(s string) bool {
	return strings.HasPrefix(s, CiphertextPrefix) || strings.HasPrefix(s, CiphertextPrefixV2)
}

// IsLegacyCiphertext 判断字符串是否为旧版 v1 密文（以 enc:v1: 开头）。
func IsLegacyCiphertext(s string) bool {
	return strings.HasPrefix(s, CiphertextPrefix)
}

// CiphertextKeyID 返回 v2 密文的 key-id；非 v2 或缺少 key-id/payload 分隔符时返回 ""。
func CiphertextKeyID(s string) string {
	id, _, ok := parseV2(s)
	if !ok {
		return ""
	}
	return id
}

// Seal 加密明文：未配置主密钥时原样返回；否则只用 current 密钥输出
// `enc:v2:<key-id>:<base64(nonce||ciphertext)>`。
// 每次加密使用随机 nonce，同一明文两次加密的密文不同。
func Seal(plain string) (string, error) {
	current := snapshot().current
	if current == nil {
		return plain, nil
	}
	return sealWith(current, plain)
}

// sealWith 用指定密钥封装明文。
func sealWith(k *keyEntry, plain string) (string, error) {
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	payload := base64.StdEncoding.EncodeToString(k.aead.Seal(nonce, nonce, []byte(plain), nil))
	return CiphertextPrefixV2 + k.id + ":" + payload, nil
}

// Open 解密：非密文视为明文直接返回；v2 按 key-id 命中 current/previous，
// v1 依次尝试 current、previous；未配置主密钥时遇到密文、未知 key-id、
// 密文损坏或密钥不匹配时返回错误（绝不把密文当明文返回）。
func Open(stored string) (string, error) {
	if !IsSealed(stored) {
		return stored, nil
	}
	kr := snapshot()
	if kr.current == nil && kr.previous == nil {
		return "", errors.New("cannot decrypt sealed value: master key is not configured")
	}
	return openWith(kr, stored)
}

// openWith 用给定密钥环快照解密已封存的值；调用方需保证 IsSealed(stored)。
func openWith(kr keyring, stored string) (string, error) {
	if IsLegacyCiphertext(stored) {
		payload := strings.TrimPrefix(stored, CiphertextPrefix)
		var lastErr error
		for _, candidate := range []*keyEntry{kr.current, kr.previous} {
			if candidate == nil {
				continue
			}
			plain, err := candidate.decrypt(payload)
			if err == nil {
				return plain, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			return "", errors.New("cannot decrypt sealed value: master key is not configured")
		}
		return "", lastErr
	}
	id, payload, ok := parseV2(stored)
	if !ok {
		return "", errors.New("sealed value is malformed: missing key id or payload separator")
	}
	var key *keyEntry
	switch {
	case kr.current != nil && kr.current.id == id:
		key = kr.current
	case kr.previous != nil && kr.previous.id == id:
		key = kr.previous
	default:
		return "", fmt.Errorf("cannot decrypt sealed value: unknown key id %q", id)
	}
	return key.decrypt(payload)
}

// decrypt 用指定密钥解开 payload（base64(nonce||ciphertext)）。
func (k *keyEntry) decrypt(payload string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("decode sealed value: %w", err)
	}
	if len(raw) < nonceSize {
		return "", errors.New("sealed value is corrupted: payload shorter than nonce")
	}
	plain, err := k.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt sealed value: %w", err)
	}
	return string(plain), nil
}

// parseV2 把 v2 密文拆成 key-id 与 payload；非 v2 或缺少分隔符时返回 ok=false。
func parseV2(stored string) (id, payload string, ok bool) {
	rest, ok := strings.CutPrefix(stored, CiphertextPrefixV2)
	if !ok {
		return "", "", false
	}
	id, payload, ok = strings.Cut(rest, ":")
	if !ok || id == "" {
		return "", "", false
	}
	return id, payload, true
}

// Reencrypt 把旧密文（v1 或 previous 密钥的 v2）重加密为 current 密钥的 v2 密文。
//
// 未启用加密时返回 ErrNoMasterKey；明文、空串与已是 current 密钥的 v2 返回
// ("", false, nil)；其余已封存值解密后重新封装，返回 (新密文, true, nil)；
// 无法解密或未知 key-id 时返回错误。
func Reencrypt(stored string) (sealed string, changed bool, err error) {
	kr := snapshot()
	if kr.current == nil {
		return "", false, ErrNoMasterKey
	}
	if !IsSealed(stored) {
		return "", false, nil
	}
	if !IsLegacyCiphertext(stored) {
		if id, _, ok := parseV2(stored); ok && id == kr.current.id {
			return "", false, nil
		}
	}
	plain, err := openWith(kr, stored)
	if err != nil {
		return "", false, err
	}
	sealed, err = sealWith(kr.current, plain)
	if err != nil {
		return "", false, err
	}
	return sealed, true, nil
}

// decodeMasterKey 解析主密钥：优先按 64 位 hex，其次按标准/base64url（含无填充）变体。
func decodeMasterKey(key string) ([]byte, error) {
	if len(key) == hex.EncodedLen(keySize) {
		if raw, err := hex.DecodeString(key); err == nil {
			return raw, nil
		}
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		raw, err := enc.DecodeString(key)
		if err != nil {
			continue
		}
		if len(raw) != keySize {
			return nil, fmt.Errorf("invalid master key: decoded length %d, want %d bytes", len(raw), keySize)
		}
		return raw, nil
	}
	return nil, errors.New("invalid master key: must be 64 hex characters or base64-encoded 32 bytes")
}
