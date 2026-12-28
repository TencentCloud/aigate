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

package finops

import (
	"context"
	"fmt"
	"testing"
	"time"

	"aigate/internal/event"
	"aigate/internal/model"
	"aigate/internal/quota"
)

// assertPayloadString 断言载荷中某字符串字段的精确取值。
func assertPayloadString(t *testing.T, payload map[string]any, key, want string) {
	t.Helper()
	got, ok := payload[key].(string)
	if !ok || got != want {
		t.Errorf("payload[%q] = %#v, want %q", key, payload[key], want)
	}
}

// assertPayloadNumber 断言载荷中某数值字段的取值（兼容 int/int64/uint/float64）。
func assertPayloadNumber(t *testing.T, payload map[string]any, key string, want float64) {
	t.Helper()
	switch v := payload[key].(type) {
	case float64:
		if v != want {
			t.Errorf("payload[%q] = %v, want %g", key, v, want)
		}
	case int:
		if float64(v) != want {
			t.Errorf("payload[%q] = %v, want %g", key, v, want)
		}
	case int64:
		if float64(v) != want {
			t.Errorf("payload[%q] = %v, want %g", key, v, want)
		}
	case uint:
		if float64(v) != want {
			t.Errorf("payload[%q] = %v, want %g", key, v, want)
		}
	default:
		t.Errorf("payload[%q] = %#v (%T), want number %g", key, payload[key], payload[key], want)
	}
}

// TestBurnTriggersAtThresholdOnceAndResolves 覆盖 10% 门槛、命中触发、同窗口去重、
// 不命中恢复、同窗口恢复后不再触发，以及跨窗口重新触发。
func TestBurnTriggersAtThresholdOnceAndResolves(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Alpha", `[{"mode":"day","limit":10,"unit":"cost"}]`, 0)
	seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))

	// elapsed 30m/24h < 10%：门槛内不评估。
	h.setNow(time.Date(2026, 12, 27, 0, 30, 0, 0, time.UTC))
	h.evaluate(t)
	if got := len(h.events.all()); got != 0 {
		t.Fatalf("elapsed<10%%: events = %d, want 0", got)
	}
	if got := len(h.notifies.all()); got != 0 {
		t.Fatalf("elapsed<10%%: notifies = %d, want 0", got)
	}

	// elapsed 12h/24h = 50%：projected = 4.5e9*24/12 = 9e9 == 阈值 10e9*90%。
	h.setNow(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	h.evaluate(t)
	notifies := h.notifies.all()
	if len(notifies) != 1 {
		t.Fatalf("notifies = %d, want 1", len(notifies))
	}
	ruleKey := fmt.Sprintf("cost_burn:project:%d:0", p.ID)
	trig := notifies[0]
	if trig.eventType != event.TypeAlertTriggered {
		t.Fatalf("eventType = %q, want %q", trig.eventType, event.TypeAlertTriggered)
	}
	assertPayloadString(t, trig.payload, "kind", model.FinOpsAlertTypeBurn)
	assertPayloadString(t, trig.payload, "rule", ruleKey)
	assertPayloadString(t, trig.payload, "scope_type", model.FinOpsScopeProject)
	assertPayloadNumber(t, trig.payload, "scope_id", float64(p.ID))
	assertPayloadString(t, trig.payload, "scope_name", "Alpha")
	assertPayloadString(t, trig.payload, "currency", "CNY")
	assertPayloadString(t, trig.payload, "window", "day")
	assertPayloadString(t, trig.payload, "window_start", "2026-12-27T00:00:00Z")
	assertPayloadString(t, trig.payload, "window_end", "2026-12-28T00:00:00Z")
	assertPayloadString(t, trig.payload, "triggered_at", "2026-12-27T12:00:00Z")
	assertPayloadNumber(t, trig.payload, "value", 9.0)
	assertPayloadNumber(t, trig.payload, "threshold", 9.0)
	assertPayloadNumber(t, trig.payload, "spent", 4.5)
	assertPayloadNumber(t, trig.payload, "threshold_percent", 90)
	assertPayloadString(t, trig.payload, "spent_nanos", "4500000000")
	assertPayloadString(t, trig.payload, "projected_nanos", "9000000000")
	assertPayloadString(t, trig.payload, "budget_nanos", "10000000000")
	events := h.events.all()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].eventType != event.TypeAlertTriggered {
		t.Fatalf("emitted type = %q, want %q", events[0].eventType, event.TypeAlertTriggered)
	}
	assertPayloadString(t, events[0].payload, "rule", ruleKey)
	assertPayloadString(t, events[0].payload, "spent_nanos", "4500000000")

	// 同 now 重复评估：仍只 1 次。
	h.evaluate(t)
	if got := len(h.notifies.all()); got != 1 {
		t.Fatalf("re-evaluate: notifies = %d, want 1", got)
	}

	// now=22:00：projected = 4.5e9*24/22 < 9e9 -> 恢复 1 次。
	h.setNow(time.Date(2026, 12, 27, 22, 0, 0, 0, time.UTC))
	h.evaluate(t)
	notifies = h.notifies.all()
	if len(notifies) != 2 {
		t.Fatalf("notifies after resolve = %d, want 2", len(notifies))
	}
	res := notifies[1]
	if res.eventType != event.TypeAlertResolved {
		t.Fatalf("eventType = %q, want %q", res.eventType, event.TypeAlertResolved)
	}
	assertPayloadString(t, res.payload, "kind", model.FinOpsAlertTypeBurn)
	assertPayloadString(t, res.payload, "rule", ruleKey)
	assertPayloadString(t, res.payload, "triggered_at", "2026-12-27T12:00:00Z")
	assertPayloadString(t, res.payload, "resolved_at", "2026-12-27T22:00:00Z")
	assertPayloadString(t, res.payload, "spent_nanos", "4500000000")
	assertPayloadString(t, res.payload, "projected_nanos", "4909090909")

	// 22:30 追加 5e9，now=23:00：projected >= 9e9，但本窗口已 resolved -> 不再触发。
	seedSpend(t, store, p.ID, 0, 5_000_000_000, time.Date(2026, 12, 27, 22, 30, 0, 0, time.UTC))
	h.setNow(time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC))
	h.evaluate(t)
	if got := len(h.notifies.all()); got != 2 {
		t.Fatalf("already resolved in window: notifies = %d, want 2", got)
	}
	if got := h.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("triggers in first window = %d, want 1", got)
	}

	// 次日 09:00 追加 4.5e9，now=2026-12-28T12:00：新窗口重新触发。
	seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
	h.setNow(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	h.evaluate(t)
	notifies = h.notifies.all()
	if len(notifies) != 3 {
		t.Fatalf("notifies after rollover = %d, want 3", len(notifies))
	}
	second := notifies[2]
	if second.eventType != event.TypeAlertTriggered {
		t.Fatalf("eventType = %q, want %q", second.eventType, event.TypeAlertTriggered)
	}
	assertPayloadString(t, second.payload, "rule", ruleKey)
	assertPayloadString(t, second.payload, "window_start", "2026-12-28T00:00:00Z")
	assertPayloadString(t, second.payload, "window_end", "2026-12-29T00:00:00Z")
	assertPayloadString(t, second.payload, "triggered_at", "2026-12-28T12:00:00Z")
	assertPayloadNumber(t, second.payload, "value", 9.0)
	assertPayloadNumber(t, second.payload, "spent", 4.5)
	assertPayloadString(t, second.payload, "spent_nanos", "4500000000")
	assertPayloadString(t, second.payload, "projected_nanos", "9000000000")
	if got := h.events.count(event.TypeAlertTriggered); got != 2 {
		t.Fatalf("triggers total = %d, want 2", got)
	}
	if got := h.events.count(event.TypeAlertResolved); got != 1 {
		t.Fatalf("resolves total = %d, want 1", got)
	}
}

// TestBurnWindowRolloverResolvesActiveBeforeGate 覆盖窗口翻篇：旧 active 在新窗口
// 10% 门槛之前就要补发 resolved，且旧状态行被删除、不发新 trigger。
func TestBurnWindowRolloverResolvesActiveBeforeGate(t *testing.T) {
	store := newFinopsStore(t)
	h := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "Rollover", `[{"mode":"day","limit":10,"unit":"cost"}]`, 0)
	seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))

	h.setNow(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	h.evaluate(t)
	if got := h.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("triggers = %d, want 1", got)
	}

	h.setNow(time.Date(2026, 12, 28, 0, 5, 0, 0, time.UTC))
	h.evaluate(t)
	notifies := h.notifies.all()
	if len(notifies) != 2 {
		t.Fatalf("notifies = %d, want 2", len(notifies))
	}
	res := notifies[1]
	if res.eventType != event.TypeAlertResolved {
		t.Fatalf("eventType = %q, want %q", res.eventType, event.TypeAlertResolved)
	}
	assertPayloadString(t, res.payload, "triggered_at", "2026-12-27T12:00:00Z")
	assertPayloadString(t, res.payload, "resolved_at", "2026-12-28T00:05:00Z")
	if got := h.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("triggers after rollover = %d, want 1", got)
	}

	state, err := store.GetFinOpsAlertState(context.Background(), fmt.Sprintf("cost_burn:project:%d:0", p.ID))
	if err != nil || state != nil {
		t.Fatalf("state after rollover = %+v, %v; want nil, nil", state, err)
	}
}

// TestBurnRuleRemovalAndExclusions 覆盖组共享规则作用域、非 cost/不限量/无结束窗口
// 规则的排除，以及规则移除后的 resolved 与状态清理。
func TestBurnRuleRemovalAndExclusions(t *testing.T) {
	t.Run("group shared rule", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		g := seedGroup(t, store, &model.Group{
			Name:                  "Shared",
			GlobalTokenQuotaRules: `[{"mode":"day","limit":10,"unit":"cost"}]`,
		})
		p := seedProject(t, store, "ProjInGroup", "", g.ID)
		seedSpend(t, store, p.ID, g.ID, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))

		h.setNow(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
		h.evaluate(t)

		notifies := h.notifies.all()
		if len(notifies) != 1 {
			t.Fatalf("notifies = %d, want 1 (group only)", len(notifies))
		}
		if notifies[0].eventType != event.TypeAlertTriggered {
			t.Fatalf("eventType = %q, want %q", notifies[0].eventType, event.TypeAlertTriggered)
		}
		payload := notifies[0].payload
		assertPayloadString(t, payload, "rule", fmt.Sprintf("cost_burn:group:%d:0", g.ID))
		assertPayloadString(t, payload, "scope_type", model.FinOpsScopeGroup)
		assertPayloadNumber(t, payload, "scope_id", float64(g.ID))
		assertPayloadString(t, payload, "scope_name", "Shared")
		for _, ev := range h.events.all() {
			if ev.payload["scope_type"] != model.FinOpsScopeGroup {
				t.Fatalf("unexpected event scope_type = %#v, want group only", ev.payload["scope_type"])
			}
		}
	})

	t.Run("non-cost and endless custom rules", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		pUnlimited := seedProject(t, store, "UnlimitedOrToken",
			`[{"mode":"month","limit":-1,"unit":"cost"},{"mode":"day","limit":10}]`, 0)
		pCustom := seedProject(t, store, "CustomEndless",
			`[{"mode":"custom","limit":10,"start":1,"refresh":"none","unit":"cost"}]`, 0)
		seedSpend(t, store, pUnlimited.ID, 0, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))
		seedSpend(t, store, pCustom.ID, 0, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))

		h.setNow(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
		h.evaluate(t)
		if got := len(h.notifies.all()); got != 0 {
			t.Fatalf("notifies = %d, want 0", got)
		}
		if got := len(h.events.all()); got != 0 {
			t.Fatalf("events = %d, want 0", got)
		}
	})

	t.Run("removed rule resolves and deletes state", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		p := seedProject(t, store, "Removed", `[{"mode":"day","limit":10,"unit":"cost"}]`, 0)
		seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))

		h.setNow(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
		h.evaluate(t)
		if got := h.events.count(event.TypeAlertTriggered); got != 1 {
			t.Fatalf("triggers = %d, want 1", got)
		}

		if _, err := store.UpdateUser(context.Background(), p.ID, map[string]any{
			"token_quota_rules": "[]",
		}); err != nil {
			t.Fatalf("clear project rules: %v", err)
		}
		h.evaluate(t)

		notifies := h.notifies.all()
		if len(notifies) != 2 {
			t.Fatalf("notifies = %d, want 2", len(notifies))
		}
		if notifies[1].eventType != event.TypeAlertResolved {
			t.Fatalf("eventType = %q, want %q", notifies[1].eventType, event.TypeAlertResolved)
		}
		if got := h.events.count(event.TypeAlertTriggered); got != 1 {
			t.Fatalf("triggers = %d, want 1", got)
		}
		if got := h.events.count(event.TypeAlertResolved); got != 1 {
			t.Fatalf("resolves = %d, want 1", got)
		}
		state, err := store.GetFinOpsAlertState(context.Background(), fmt.Sprintf("cost_burn:project:%d:0", p.ID))
		if err != nil || state != nil {
			t.Fatalf("state after rule removal = %+v, %v; want nil, nil", state, err)
		}
	})
}

// TestBurnApprovedIncreaseRaisesLimit 覆盖月度 cost 规则的已批准提额抬升阈值线。
func TestBurnApprovedIncreaseRaisesLimit(t *testing.T) {
	const rules = `[{"mode":"month","limit":10,"unit":"cost"}]`
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("no approved increase triggers", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		p := seedProject(t, store, "MonthNoIncrease", rules, 0)
		seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC))

		h.setNow(now)
		h.evaluate(t)
		notifies := h.notifies.all()
		if len(notifies) != 1 {
			t.Fatalf("notifies = %d, want 1", len(notifies))
		}
		if notifies[0].eventType != event.TypeAlertTriggered {
			t.Fatalf("eventType = %q, want %q", notifies[0].eventType, event.TypeAlertTriggered)
		}
		payload := notifies[0].payload
		assertPayloadString(t, payload, "window", "month")
		assertPayloadString(t, payload, "window_start", "2026-12-01T00:00:00Z")
		assertPayloadString(t, payload, "window_end", "2027-01-01T00:00:00Z")
		assertPayloadNumber(t, payload, "value", 9.0)
		assertPayloadNumber(t, payload, "threshold", 9.0)
		assertPayloadNumber(t, payload, "threshold_percent", 90)
		assertPayloadString(t, payload, "spent_nanos", "4500000000")
		assertPayloadString(t, payload, "projected_nanos", "9000000000")
		assertPayloadString(t, payload, "budget_nanos", "10000000000")
	})

	t.Run("approved increase raises threshold", func(t *testing.T) {
		store := newFinopsStore(t)
		h := newFinopsEvaluator(t, store)
		p := seedProject(t, store, "MonthIncrease", rules, 0)
		if err := store.CreateQuotaRequest(t.Context(), &model.QuotaRequest{
			TargetUserID:    p.ID,
			RequesterUserID: p.ID,
			Month:           "2026-12",
			Unit:            quota.UnitCost,
			Amount:          5,
			Reason:          "test approved increase",
			Status:          model.QuotaRequestStatusApproved,
			CreatedAt:       now,
			UpdatedAt:       now,
		}); err != nil {
			t.Fatalf("create approved quota request: %v", err)
		}
		seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC))

		h.setNow(now)
		h.evaluate(t)
		if got := len(h.notifies.all()); got != 0 {
			t.Fatalf("notifies = %d, want 0 (threshold 13.5e9)", got)
		}
		if got := len(h.events.all()); got != 0 {
			t.Fatalf("events = %d, want 0", got)
		}
		state, err := store.GetFinOpsAlertState(context.Background(), fmt.Sprintf("cost_burn:project:%d:0", p.ID))
		if err != nil || state != nil {
			t.Fatalf("state = %+v, %v; want nil, nil", state, err)
		}
	})
}

// TestBurnTwoEvaluatorsEmitOnce 覆盖多实例并发去重：同一 store/clock 两个评估器
// 各评估一次，合计只发 1 条 trigger 与 1 条通知。
func TestBurnTwoEvaluatorsEmitOnce(t *testing.T) {
	store := newFinopsStore(t)
	h1 := newFinopsEvaluator(t, store)
	h2 := newFinopsEvaluator(t, store)
	p := seedProject(t, store, "SharedDB", `[{"mode":"day","limit":10,"unit":"cost"}]`, 0)
	seedSpend(t, store, p.ID, 0, 4_500_000_000, time.Date(2026, 12, 27, 0, 10, 0, 0, time.UTC))
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	h1.setNow(now)
	h2.setNow(now)

	h1.evaluate(t)
	h2.evaluate(t)

	if got := h1.events.count(event.TypeAlertTriggered) + h2.events.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("total triggers = %d, want 1", got)
	}
	if got := len(h1.notifies.all()) + len(h2.notifies.all()); got != 1 {
		t.Fatalf("total notifies = %d, want 1", got)
	}
	if got := h1.notifies.count(event.TypeAlertTriggered) + h2.notifies.count(event.TypeAlertTriggered); got != 1 {
		t.Fatalf("total trigger notifies = %d, want 1", got)
	}
}
