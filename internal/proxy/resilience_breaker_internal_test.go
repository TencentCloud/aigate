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

// 本文件覆盖熔断器的**计数语义**：熔断要表达的是「短时间内连续频繁失败」，
// 而不是「任意长时间内累计失败」。没有窗口与归零语义时，
// 一个每天失败两次的模型会在第二天被熔断；一个持续挂掉的上游会在冷却后
// 因一次探测失败立刻重新熔断，从此再也得不到探测机会。

import (
	"testing"
	"time"
)

// TestModelBreakers_CounterExpiresAfterWindow 断言失败计数有时间窗口：
// 相隔超过窗口的两次失败不构成「连续频繁失败」，不应熔断。
func TestModelBreakers_CounterExpiresAfterWindow(t *testing.T) {
	var b modelBreakers

	// 第一次失败（阈值 2，冷却 1 秒）。
	if b.RecordFailure(1, 2, time.Second) {
		t.Fatalf("breaker opened on the first failure, want closed until threshold")
	}
	// 窗口过去之后再失败一次：上一次计数已过期，从头算起仍达不到阈值 2。
	b.expireForTest(1, defaultBreakerFailureWindow+time.Second)
	if b.RecordFailure(1, 2, time.Second) {
		t.Fatalf("breaker opened from two failures spread beyond the window, want it to stay closed")
	}
}

// TestModelBreakers_FailuresWithinWindowOpenBreaker 断言窗口内的连续失败会熔断。
func TestModelBreakers_FailuresWithinWindowOpenBreaker(t *testing.T) {
	var b modelBreakers

	if b.RecordFailure(1, 2, time.Minute) {
		t.Fatalf("breaker opened on the first failure, want closed until threshold")
	}
	if !b.RecordFailure(1, 2, time.Minute) {
		t.Fatalf("breaker did not open on the second failure inside the window, want open")
	}
	if b.Allow(1) {
		t.Fatalf("breaker is not open right after tripping")
	}
}

// TestModelBreakers_CounterResetsAfterCooldown 断言冷却结束后计数归零：
// 冷却期后的第一次探测若失败，不应立刻重新熔断。
func TestModelBreakers_CounterResetsAfterCooldown(t *testing.T) {
	var b modelBreakers

	b.RecordFailure(1, 2, time.Second)
	if !b.RecordFailure(1, 2, time.Second) {
		t.Fatalf("breaker did not open, want open")
	}
	if b.Allow(1) {
		t.Fatalf("breaker is not open right after tripping")
	}
	// 冷却过去：重新放行探测，且失败计数必须归零。
	b.expireForTest(1, 2*time.Second)
	if !b.Allow(1) {
		t.Fatalf("breaker still open after cooldown elapsed")
	}
	if b.RecordFailure(1, 2, time.Second) {
		t.Fatalf("breaker re-opened on a single probe failure after cooldown, want a full new run of failures")
	}
}

// TestModelBreakers_SuccessResetsCounter 断言一次成功清空计数（已有行为，防止回归）。
func TestModelBreakers_SuccessResetsCounter(t *testing.T) {
	var b modelBreakers

	b.RecordFailure(1, 2, time.Minute)
	b.RecordSuccess(1)
	if b.RecordFailure(1, 2, time.Minute) {
		t.Fatalf("breaker opened after a success reset, want closed until threshold")
	}
}

// TestModelBreakers_UnknownModelAllowed 断言没有记录的模型恒放行。
func TestModelBreakers_UnknownModelAllowed(t *testing.T) {
	var b modelBreakers
	if !b.Allow(42) {
		t.Fatalf("unknown model was rejected, want allowed")
	}
}
