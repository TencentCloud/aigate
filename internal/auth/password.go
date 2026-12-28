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

package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
)

// 密码哈希约束。
const (
	// MinPasswordLen 是密码允许的最小字节数。
	MinPasswordLen = 8
	// MaxPasswordLen 是密码允许的最大字节数。
	MaxPasswordLen = 128

	passwordHashAlgorithm = "pbkdf2-sha256"
	passwordSaltLen       = 16
	passwordKeyLen        = 32
	// passwordIterations 是新密码哈希使用的 PBKDF2 迭代数。
	passwordIterations = 600000
	// passwordMaxIterations 是校验时接受的迭代数上限，防止异常编码拖垮 CPU。
	passwordMaxIterations = 10000000

	maxEmailLen = 254
)

// HashPassword 以 PBKDF2-HMAC-SHA256 计算密码哈希，编码为
// `pbkdf2-sha256$<iter>$<salt-b64>$<key-b64>`；密码长度越界返回错误。
func HashPassword(password string) (string, error) {
	if len(password) < MinPasswordLen || len(password) > MaxPasswordLen {
		return "", fmt.Errorf("password must be %d-%d bytes", MinPasswordLen, MaxPasswordLen)
	}
	salt := make([]byte, passwordSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, passwordIterations, passwordKeyLen)
	if err != nil {
		return "", fmt.Errorf("derive password key: %w", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s", passwordHashAlgorithm, passwordIterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword 校验明文密码与编码哈希是否匹配；任何解码或格式问题都返回 false。
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != passwordHashAlgorithm {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 || iterations > passwordMaxIterations {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) != passwordSaltLen {
		return false
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(key) != passwordKeyLen {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(key))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, key) == 1
}

// NormalizeEmail 规范邮箱：去首尾空白并转小写，要求是单个无显示名的地址且不超过 254 字节。
func NormalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" {
		return "", errors.New("email is required")
	}
	if len(email) > maxEmailLen {
		return "", errors.New("email is too long")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil {
		return "", errors.New("invalid email address")
	}
	// 拒绝显示名、注释等修饰形式，只接受规范化后地址与输入完全一致的单个邮箱。
	if addr.Name != "" || addr.Address != email {
		return "", errors.New("invalid email address")
	}
	return email, nil
}
