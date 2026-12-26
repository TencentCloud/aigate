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
	"errors"
	"fmt"
	"strings"
	"testing"

	"aigate/internal/model"
)

// TestIsRetryableTxError 验证只有死锁/锁等待/序列化冲突类事务错误可重试，
// 业务错误、唯一冲突与 nil 均不重试。
func TestIsRetryableTxError(t *testing.T) {
	retryable := errors.New("Error 1213 (40001): Deadlock found when trying to get lock")
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "mysql deadlock 1213", err: retryable, want: true},
		{name: "mysql lock wait timeout 1205", err: errors.New("Error 1205 (HY000): Lock wait timeout exceeded; try restarting transaction"), want: true},
		{name: "lock wait timeout text", err: errors.New("lock wait timeout exceeded"), want: true},
		{name: "sqlite busy", err: errors.New("SQLITE_BUSY: database is locked"), want: true},
		{name: "sqlite locked", err: errors.New("database table is locked"), want: true},
		{name: "serialization failure", err: errors.New("Serialization failure: 40001"), want: true},
		{name: "could not serialize access", err: errors.New("could not serialize access due to concurrent update"), want: true},
		{name: "wrapped retryable", err: fmt.Errorf("ensure quota buckets: %w", retryable), want: true},
		{name: "unique constraint", err: errors.New("UNIQUE constraint failed: quota_buckets.scope"), want: false},
		{name: "mysql duplicate 1062", err: errors.New("Error 1062 (23000): Duplicate entry"), want: false},
		{name: "reservation rejection", err: errors.New("quota reservation exceeded"), want: false},
		{name: "context canceled", err: errors.New("context canceled"), want: false},
		{name: "connection refused", err: errors.New("dial tcp 127.0.0.1:3306: connect: connection refused"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := model.IsRetryableTxError(tc.err); got != tc.want {
				t.Fatalf("IsRetryableTxError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestWithTxRetryRetriesTransientErrorThenSucceeds 验证可重试错误后第二次尝试成功即返回，
// 且每次尝试都重新进入事务回调。
func TestWithTxRetryRetriesTransientErrorThenSucceeds(t *testing.T) {
	store := newTestStore(t)
	attempts := 0
	deadlock := errors.New("Error 1213 (40001): Deadlock found when trying to get lock")
	err := store.WithTxRetry(testCtx(), 3, func(tx *model.Store) error {
		attempts++
		if tx == nil {
			t.Fatal("WithTxRetry passed nil transaction store")
		}
		if attempts == 1 {
			return fmt.Errorf("ensure quota buckets: %w", deadlock)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithTxRetry returned error after transient failure: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}

// TestWithTxRetryDoesNotRetryBusinessError 验证业务错误只尝试 1 次并原样返回。
func TestWithTxRetryDoesNotRetryBusinessError(t *testing.T) {
	store := newTestStore(t)
	attempts := 0
	business := errors.New("quota reservation exceeded")
	err := store.WithTxRetry(testCtx(), 3, func(*model.Store) error {
		attempts++
		return business
	})
	if !errors.Is(err, business) {
		t.Fatalf("err = %v, want %v", err, business)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

// TestWithTxRetryStopsAfterAttempts 验证连续可重试错误在达到总尝试次数上限后停止，
// 并返回最后一次尝试的错误。
func TestWithTxRetryStopsAfterAttempts(t *testing.T) {
	store := newTestStore(t)
	attempts := 0
	locked := errors.New("database table is locked")
	err := store.WithTxRetry(testCtx(), 3, func(*model.Store) error {
		attempts++
		return fmt.Errorf("attempt %d: %w", attempts, locked)
	})
	if !errors.Is(err, locked) {
		t.Fatalf("err = %v, want wrapped %v", err, locked)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if !strings.Contains(err.Error(), "attempt 3") {
		t.Fatalf("err = %q, want last attempt error", err.Error())
	}
}

// TestWithTxRetrySingleAttempt 验证 attempts 为 0/1 时至少执行一次且不重试。
func TestWithTxRetrySingleAttempt(t *testing.T) {
	store := newTestStore(t)
	attempts := 0
	locked := errors.New("SQLITE_BUSY: database is locked")
	err := store.WithTxRetry(testCtx(), 0, func(*model.Store) error {
		attempts++
		return locked
	})
	if !errors.Is(err, locked) {
		t.Fatalf("err = %v, want %v", err, locked)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}
