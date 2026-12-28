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

package billing

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestEstimatePlatformNanos 验证配额 cost 预估的平台币种纳元返回与失败语义：
// Compute 的错误原样上抛，币种不完整时拒绝，正常同币种返回 PlatformNanos，免费模型返回 0。
func TestEstimatePlatformNanos(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 4, 3, 6, 0, 0, 0, time.UTC)
	newPrice := func(currency string) DatedPrice {
		return DatedPrice{
			ID:          1,
			EffectiveAt: at.Add(-time.Hour),
			Currency:    currency,
			Base:        BasePrice{Output: 4_000_000},
		}
	}

	t.Run("same currency returns platform nanos equal to vendor nanos", func(t *testing.T) {
		src := fakeSource{
			model:    ModelInfo{Currency: "CNY"},
			prices:   []DatedPrice{newPrice("CNY")},
			platform: "CNY",
		}
		engine := NewEngine(src, time.UTC)
		tokens := Tokens{Output: 1_000_000}
		got, err := engine.EstimatePlatformNanos(ctx, 7, at, tokens)
		if err != nil {
			t.Fatalf("EstimatePlatformNanos: %v", err)
		}
		want, err := engine.Compute(ctx, 7, Input{At: at, Tokens: tokens})
		if err != nil {
			t.Fatalf("Compute: %v", err)
		}
		if got != want.VendorNanos || got == 0 {
			t.Fatalf("platform nanos = %d, want vendor nanos %d (non-zero)", got, want.VendorNanos)
		}
	})

	t.Run("no effective price returns error", func(t *testing.T) {
		src := fakeSource{
			model:    ModelInfo{Currency: "CNY"},
			platform: "CNY",
		}
		got, err := NewEngine(src, time.UTC).EstimatePlatformNanos(ctx, 7, at, Tokens{Output: 1})
		if err == nil {
			t.Fatalf("EstimatePlatformNanos = %d, nil; want error for empty prices", got)
		}
	})

	t.Run("missing rate keeps ErrMissingRate and returns error", func(t *testing.T) {
		src := fakeSource{
			model:    ModelInfo{Currency: "USD"},
			prices:   []DatedPrice{newPrice("USD")},
			platform: "CNY",
		}
		got, err := NewEngine(src, time.UTC).EstimatePlatformNanos(ctx, 7, at, Tokens{Output: 1})
		if err == nil {
			t.Fatalf("EstimatePlatformNanos = %d, nil; want missing rate error", got)
		}
		if !errors.Is(err, ErrMissingRate) {
			t.Fatalf("error = %v, want errors.Is(err, ErrMissingRate)", err)
		}
	})

	t.Run("empty platform currency returns error", func(t *testing.T) {
		src := fakeSource{
			model:    ModelInfo{Currency: "CNY"},
			prices:   []DatedPrice{newPrice("CNY")},
			rate:     []DatedRate{{EffectiveAt: at.Add(-time.Hour), RateMicros: 1_000_000}},
			platform: "",
		}
		got, err := NewEngine(src, time.UTC).EstimatePlatformNanos(ctx, 7, at, Tokens{Output: 1})
		if err == nil {
			t.Fatalf("EstimatePlatformNanos = %d, nil; want error for empty platform currency", got)
		}
	})

	t.Run("empty model currency returns error", func(t *testing.T) {
		src := fakeSource{
			model:    ModelInfo{Currency: ""},
			prices:   []DatedPrice{newPrice("")},
			rate:     []DatedRate{{EffectiveAt: at.Add(-time.Hour), RateMicros: 1_000_000}},
			platform: "CNY",
		}
		got, err := NewEngine(src, time.UTC).EstimatePlatformNanos(ctx, 7, at, Tokens{Output: 1})
		if err == nil {
			t.Fatalf("EstimatePlatformNanos = %d, nil; want error for empty model currency", got)
		}
	})

	t.Run("free model estimates zero without error", func(t *testing.T) {
		src := fakeSource{
			model:    ModelInfo{Currency: "CNY"},
			prices:   []DatedPrice{{ID: 1, EffectiveAt: at.Add(-time.Hour), Currency: "CNY"}},
			platform: "CNY",
		}
		got, err := NewEngine(src, time.UTC).EstimatePlatformNanos(ctx, 7, at, Tokens{Output: 1_000_000})
		if err != nil {
			t.Fatalf("EstimatePlatformNanos: %v", err)
		}
		if got != 0 {
			t.Fatalf("platform nanos = %d, want 0 for free model", got)
		}
	})
}
