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

// 黑盒单测：用户邮箱/密码哈希字段与登录会话表（user_sessions）的 Store 方法。

import (
	"testing"
	"time"

	"aigate/internal/model"
)

// strPtr 返回字符串指针，便于构造可空邮箱字段。
func strPtr(s string) *string { return &s }

// TestUserEmailAndSessions 覆盖邮箱唯一约束与密码哈希持久化。
func TestUserEmailAndSessions(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	alice := &model.User{
		Username:     "alice",
		Email:        strPtr("alice@example.com"),
		PasswordHash: "fixture-hash",
	}
	if err := store.CreateUser(ctx, alice); err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}

	got, err := store.GetUserByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail(alice@example.com): %v", err)
	}
	if got.ID != alice.ID || got.Username != alice.Username {
		t.Fatalf("GetUserByEmail = %+v, want id=%d name=alice", got, alice.ID)
	}
	if got.PasswordHash != alice.PasswordHash {
		t.Fatalf("PasswordHash = %q, want persisted value", got.PasswordHash)
	}

	if _, err := store.GetUserByEmail(ctx, "nobody@example.com"); !model.IsNotFound(err) {
		t.Fatalf("GetUserByEmail(unknown) err = %v, want not found", err)
	}
	// 空邮箱按「不存在」处理，不做全表匹配。
	if _, err := store.GetUserByEmail(ctx, ""); !model.IsNotFound(err) {
		t.Fatalf("GetUserByEmail(empty) err = %v, want not found", err)
	}

	// 同一邮箱插入第二个用户必须被唯一键拒绝。
	dup := &model.User{Username: "alice2", Email: strPtr("alice@example.com")}
	if err := store.CreateUser(ctx, dup); !model.IsDuplicated(err) {
		t.Fatalf("重复邮箱应返回 IsDuplicated，实得 %v", err)
	}
}

// TestUserUsernameUnique 覆盖普通用户名大小写不敏感唯一约束与按用户名查询。
func TestUserUsernameUnique(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()

	alice, _ := newTestUser(t, "Alice")
	if err := store.CreateUser(ctx, alice); err != nil {
		t.Fatalf("CreateUser(Alice): %v", err)
	}
	got, err := store.GetUserByUsername(ctx, " alice ")
	if err != nil || got.ID != alice.ID {
		t.Fatalf("GetUserByUsername( alice ) = %+v, %v; want id=%d", got, err, alice.ID)
	}
	if _, err := store.GetUserByUsername(ctx, ""); !model.IsNotFound(err) {
		t.Fatalf("GetUserByUsername(empty) err = %v, want not found", err)
	}
	dup, _ := newTestUser(t, "ALICE")
	if err := store.CreateUser(ctx, dup); !model.IsDuplicated(err) {
		t.Fatalf("重复用户名应返回 IsDuplicated，实得 %v", err)
	}

	// 项目行与普通用户名不共享唯一约束。
	proj, _ := newTestUser(t, "alice")
	proj.Type = model.UserTypeProject
	if err := store.CreateUser(ctx, proj); err != nil {
		t.Fatalf("CreateUser(project): %v", err)
	}
}

// TestUserSessionLifecycle 覆盖会话创建、按哈希查询、过期清理、保留指定会话、按用户清空与用户级联删除。
func TestUserSessionLifecycle(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now()

	alice := mustCreateUser(t, store, "alice")
	// 第二个用户用于断言按用户删除不影响他人。
	bob := mustCreateUser(t, store, "bob")

	mkSession := func(userID uint, tokenHash string, expiresAt time.Time) *model.UserSession {
		t.Helper()
		s := &model.UserSession{
			UserID:    userID,
			TokenHash: tokenHash,
			CSRF:      "csrf-" + tokenHash,
			ExpiresAt: expiresAt,
		}
		if err := store.CreateUserSession(ctx, s); err != nil {
			t.Fatalf("CreateUserSession(%q): %v", tokenHash, err)
		}
		if s.ID == 0 {
			t.Fatalf("CreateUserSession(%q): ID 未回填", tokenHash)
		}
		return s
	}

	expired := mkSession(alice.ID, "hash-expired", now.Add(-time.Hour))
	valid := mkSession(alice.ID, "hash-valid", now.Add(time.Hour))
	bobSession := mkSession(bob.ID, "hash-bob", now.Add(time.Hour))

	// 按哈希查询不过期过滤：过期行同样可查（过期判定由认证层负责）。
	for _, want := range []*model.UserSession{expired, valid} {
		got, err := store.GetUserSessionByTokenHash(ctx, want.TokenHash)
		if err != nil {
			t.Fatalf("GetUserSessionByTokenHash(%q): %v", want.TokenHash, err)
		}
		if got.ID != want.ID || got.UserID != alice.ID || got.CSRF != want.CSRF {
			t.Fatalf("GetUserSessionByTokenHash(%q) = %+v, want id=%d csrf=%q",
				want.TokenHash, got, want.ID, want.CSRF)
		}
		if got.ExpiresAt.IsZero() || got.CreatedAt.IsZero() {
			t.Fatalf("GetUserSessionByTokenHash(%q) 时间字段未持久化: %+v", want.TokenHash, got)
		}
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, "hash-missing"); !model.IsNotFound(err) {
		t.Fatalf("GetUserSessionByTokenHash(unknown) err = %v, want not found", err)
	}

	// 过期清理只删过期行，未过期行与他人会话保留。
	if err := store.DeleteExpiredUserSessions(ctx, now); err != nil {
		t.Fatalf("DeleteExpiredUserSessions: %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, expired.TokenHash); !model.IsNotFound(err) {
		t.Fatalf("过期会话未被删除: err = %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, valid.TokenHash); err != nil {
		t.Fatalf("未过期会话被误删: %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, bobSession.TokenHash); err != nil {
		t.Fatalf("他人会话被误删: %v", err)
	}

	// DeleteUserSessionsExcept 保留指定 ID，删除该用户其余会话。
	second := mkSession(alice.ID, "hash-second", now.Add(time.Hour))
	if err := store.DeleteUserSessionsExcept(ctx, alice.ID, second.ID); err != nil {
		t.Fatalf("DeleteUserSessionsExcept: %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, valid.TokenHash); !model.IsNotFound(err) {
		t.Fatalf("DeleteUserSessionsExcept 未删除非保留会话: err = %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, second.TokenHash); err != nil {
		t.Fatalf("DeleteUserSessionsExcept 误删保留会话: %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, bobSession.TokenHash); err != nil {
		t.Fatalf("DeleteUserSessionsExcept 误删他人会话: %v", err)
	}

	// DeleteUserSessionsByUserID 清空该用户全部会话。
	third := mkSession(alice.ID, "hash-third", now.Add(time.Hour))
	if err := store.DeleteUserSessionsByUserID(ctx, alice.ID); err != nil {
		t.Fatalf("DeleteUserSessionsByUserID: %v", err)
	}
	for _, h := range []string{second.TokenHash, third.TokenHash} {
		if _, err := store.GetUserSessionByTokenHash(ctx, h); !model.IsNotFound(err) {
			t.Fatalf("DeleteUserSessionsByUserID 未删除 %q: err = %v", h, err)
		}
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, bobSession.TokenHash); err != nil {
		t.Fatalf("DeleteUserSessionsByUserID 误删他人会话: %v", err)
	}

	// DeleteUser 必须在事务内级联删除该用户会话。
	last := mkSession(alice.ID, "hash-last", now.Add(time.Hour))
	if err := store.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, last.TokenHash); !model.IsNotFound(err) {
		t.Fatalf("DeleteUser 未级联删除会话: err = %v", err)
	}
	if _, err := store.GetUserSessionByTokenHash(ctx, bobSession.TokenHash); err != nil {
		t.Fatalf("DeleteUser 误删他人会话: %v", err)
	}
}
