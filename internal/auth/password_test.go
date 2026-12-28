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

package auth_test

import (
	"strings"
	"testing"

	"aigate/internal/auth"
)

// TestPasswordHashAndVerify 覆盖 PBKDF2 哈希的往返验证、错误密码、非法编码与随机盐。
func TestPasswordHashAndVerify(t *testing.T) {
	const password = "correct horse battery"
	encoded, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(encoded, "pbkdf2-sha256$600000$") {
		t.Errorf("encoded format: %q", encoded)
	}
	if strings.Contains(encoded, password) {
		t.Errorf("encoded hash must not contain plaintext password")
	}
	if !auth.VerifyPassword(encoded, password) {
		t.Errorf("VerifyPassword(correct) = false, want true")
	}
	if auth.VerifyPassword(encoded, "wrong") {
		t.Errorf("VerifyPassword(wrong) = true, want false")
	}
	if auth.VerifyPassword("garbage", "x") {
		t.Errorf("VerifyPassword(garbage) = true, want false")
	}

	other, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword second time: %v", err)
	}
	if other == encoded {
		t.Errorf("two hashes of the same password must differ (random salt)")
	}
	if !auth.VerifyPassword(other, password) {
		t.Errorf("VerifyPassword(other) = false, want true")
	}
}

// TestPasswordHashLengthBounds 覆盖最小/最大长度边界与非法迭代数的编码。
func TestPasswordHashLengthBounds(t *testing.T) {
	if _, err := auth.HashPassword("1234567"); err == nil {
		t.Errorf("HashPassword(7 bytes) = nil error, want error")
	}
	if _, err := auth.HashPassword(strings.Repeat("a", 129)); err == nil {
		t.Errorf("HashPassword(129 bytes) = nil error, want error")
	}
	if _, err := auth.HashPassword("12345678"); err != nil {
		t.Errorf("HashPassword(8 bytes): %v", err)
	}
	if _, err := auth.HashPassword(strings.Repeat("a", 128)); err != nil {
		t.Errorf("HashPassword(128 bytes): %v", err)
	}

	// 迭代数为 0 或越界的编码一律视为非法。
	encoded, err := auth.HashPassword("correct horse battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 {
		t.Fatalf("encoded format: %q", encoded)
	}
	for _, iterations := range []string{"0", "-1", "abc", "999999999"} {
		tampered := parts[0] + "$" + iterations + "$" + parts[2] + "$" + parts[3]
		if auth.VerifyPassword(tampered, "correct horse battery") {
			t.Errorf("VerifyPassword with iterations %q = true, want false", iterations)
		}
	}
}

// TestNormalizeEmail 覆盖去空白、转小写与非法邮箱拒绝。
func TestNormalizeEmail(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "trim and lowercase", raw: "  Alice@Example.COM ", want: "alice@example.com"},
		{name: "plain", raw: "bob@example.com", want: "bob@example.com"},
		{name: "empty", raw: "", wantErr: true},
		{name: "whitespace only", raw: "   ", wantErr: true},
		{name: "missing at", raw: "alice.example.com", wantErr: true},
		{name: "display name", raw: "Alice <alice@example.com>", wantErr: true},
		{name: "quoted display name", raw: `"Alice" <alice@example.com>`, wantErr: true},
		{name: "multiple addresses", raw: "alice@example.com, bob@example.com", wantErr: true},
		{name: "empty local part", raw: "@example.com", wantErr: true},
		{name: "too long", raw: strings.Repeat("a", 250) + "@example.com", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := auth.NormalizeEmail(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Errorf("NormalizeEmail(%q) = %q, nil; want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeEmail(%q): %v", tc.raw, err)
			}
			if got != tc.want {
				t.Errorf("NormalizeEmail(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
