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

package quota_test

import (
	"fmt"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
)

// mustCreateQuotaRequest 入库一张待审批的月度额度追加申请单。
func mustCreateQuotaRequest(
	t *testing.T,
	store *model.Store,
	targetUserID uint,
	month, unit string,
	amount int64,
) *model.QuotaRequest {
	t.Helper()
	pendingKey := month
	req := &model.QuotaRequest{
		TargetUserID:    targetUserID,
		RequesterUserID: targetUserID,
		Month:           month,
		Unit:            unit,
		Amount:          amount,
		Reason:          "test",
		Status:          model.QuotaRequestStatusPending,
		PendingKey:      &pendingKey,
	}
	if err := store.CreateQuotaRequest(testCtx(), req); err != nil {
		t.Fatalf("create quota request: %v", err)
	}
	return req
}

// mustApproveQuotaRequest 创建并审批通过一张月度额度追加申请单。
func mustApproveQuotaRequest(
	t *testing.T,
	store *model.Store,
	targetUserID uint,
	month, unit string,
	amount int64,
) {
	t.Helper()
	req := mustCreateQuotaRequest(t, store, targetUserID, month, unit, amount)
	ok, err := store.ApproveQuotaRequest(testCtx(), req.ID, targetUserID, "ok", time.Now())
	if err != nil {
		t.Fatalf("approve quota request: %v", err)
	}
	if !ok {
		t.Fatalf("approve quota request = false, want true")
	}
}

// assertMonthlyIncrease 逐字段断言可提额资格。
func assertMonthlyIncrease(t *testing.T, got, want quota.MonthlyIncrease) {
	t.Helper()
	if got != want {
		t.Fatalf("MonthlyIncrease = %+v, want %+v", got, want)
	}
}

// assertRuleModeLimitUnit 断言规则的 mode / limit / 生效单位。
func assertRuleModeLimitUnit(t *testing.T, got quota.Rule, mode string, limit int, unit string) {
	t.Helper()
	if got.Mode != mode || got.Limit != limit || got.EffectiveUnit() != unit {
		t.Fatalf("rule = %+v, want mode=%s limit=%d unit=%s", got, mode, limit, unit)
	}
}

// TestMonthKeyUsesBusinessLocation 证明 MonthKey 按业务时区（而非 UTC）划分业务月。
func TestMonthKeyUsesBusinessLocation(t *testing.T) {
	prev := model.BusinessLocation()
	model.SetLocation(time.FixedZone("UTC+8", 8*3600))
	t.Cleanup(func() { model.SetLocation(prev) })

	// 2026-12-31 16:30 UTC = 2027-01-01 00:30 UTC+8 → 已进入下一个业务月。
	if got := quota.MonthKey(time.Date(2026, 12, 31, 16, 30, 0, 0, time.UTC)); got != "2027-01" {
		t.Fatalf("MonthKey = %q, want 2027-01", got)
	}
	// 2026-12-31 15:59 UTC = 2026-12-31 23:59 UTC+8 → 仍在当月。
	if got := quota.MonthKey(time.Date(2026, 12, 31, 15, 59, 0, 0, time.UTC)); got != "2026-12" {
		t.Fatalf("MonthKey = %q, want 2026-12", got)
	}
}

// TestMonthlyIncreaseEligibility 覆盖可提额资格的判定与本月已通过金额的汇总口径：
// 只有基础月度规则（不含祖先成员上限）可申请；按业务月与单位精确匹配；不限量不可申请。
func TestMonthlyIncreaseEligibility(t *testing.T) {
	t.Run("personal monthly cost rule counts only approved same-month cost requests", func(t *testing.T) {
		store := newTestStore(t)
		now := localTime(t, "2026-12-15 12:00:00")
		mustSetSettings(t, store, "[]", "[]", "site")
		u := mustCreateUserWithRules(t, store, "u-inc", `[{"mode":"month","limit":100,"unit":"cost"}]`)

		got, err := quota.MonthlyIncreaseEligibility(testCtx(), store, u.ID, 0, now)
		if err != nil {
			t.Fatalf("MonthlyIncreaseEligibility: %v", err)
		}
		assertMonthlyIncrease(t, got, quota.MonthlyIncrease{
			Eligible: true, Unit: quota.UnitCost, Limit: 100, ApprovedAmount: 0,
		})

		// 本月已通过 cost 30 计入；token 单位通过 50、上一个月通过 40、待审批 20 均不计入。
		mustApproveQuotaRequest(t, store, u.ID, "2026-12", quota.UnitCost, 30)
		mustApproveQuotaRequest(t, store, u.ID, "2026-12", quota.UnitToken, 50)
		mustApproveQuotaRequest(t, store, u.ID, "2026-11", quota.UnitCost, 40)
		mustCreateQuotaRequest(t, store, u.ID, "2026-12", quota.UnitCost, 20)

		got, err = quota.MonthlyIncreaseEligibility(testCtx(), store, u.ID, 0, now)
		if err != nil {
			t.Fatalf("MonthlyIncreaseEligibility: %v", err)
		}
		assertMonthlyIncrease(t, got, quota.MonthlyIncrease{
			Eligible: true, Unit: quota.UnitCost, Limit: 130, ApprovedAmount: 30,
		})
	})

	t.Run("inherits group monthly rule and ignores other users requests", func(t *testing.T) {
		store := newTestStore(t)
		now := localTime(t, "2026-12-15 12:00:00")
		mustSetSettings(t, store, "[]", "[]", "site")
		g := mustCreateGroup(t, store, "g-inc", `[{"mode":"month","limit":200,"unit":"cost"}]`)
		u := mustCreateUser(t, store, "u-inherit")
		peer := mustCreateUser(t, store, "u-peer")
		mustApproveQuotaRequest(t, store, peer.ID, "2026-12", quota.UnitCost, 50)

		got, err := quota.MonthlyIncreaseEligibility(testCtx(), store, u.ID, g.ID, now)
		if err != nil {
			t.Fatalf("MonthlyIncreaseEligibility: %v", err)
		}
		assertMonthlyIncrease(t, got, quota.MonthlyIncrease{
			Eligible: true, Unit: quota.UnitCost, Limit: 200, ApprovedAmount: 0,
		})
	})

	t.Run("ancestor member cap alone does not allow increase", func(t *testing.T) {
		store := newTestStore(t)
		now := localTime(t, "2026-12-15 12:00:00")
		mustSetSettings(t, store, "[]", "[]", "site")
		g := mustCreateGroupUnder(t, store, "g-cap", `[{"mode":"day","limit":10}]`, "", 0)
		mustSetGroupCaps(t, store, g, `[{"mode":"month","limit":300,"unit":"cost"}]`, "")
		u := mustCreateUser(t, store, "u-cap")

		got, err := quota.MonthlyIncreaseEligibility(testCtx(), store, u.ID, g.ID, now)
		if err != nil {
			t.Fatalf("MonthlyIncreaseEligibility: %v", err)
		}
		assertMonthlyIncrease(t, got, quota.MonthlyIncrease{
			Eligible: false, Reason: quota.IncreaseReasonNoMonthlyRule,
		})
	})

	t.Run("unlimited monthly rule is not eligible", func(t *testing.T) {
		store := newTestStore(t)
		now := localTime(t, "2026-12-15 12:00:00")
		mustSetSettings(t, store, "[]", "[]", "site")
		u := mustCreateUserWithRules(t, store, "u-unlimited", `[{"mode":"month","limit":-1}]`)

		got, err := quota.MonthlyIncreaseEligibility(testCtx(), store, u.ID, 0, now)
		if err != nil {
			t.Fatalf("MonthlyIncreaseEligibility: %v", err)
		}
		assertMonthlyIncrease(t, got, quota.MonthlyIncrease{
			Eligible: false, Reason: quota.IncreaseReasonUnlimited,
		})
	})
}

// TestResolveUserRulesAppliesApprovedIncrease 证明生效规则只在内存副本上叠加本月已通过额度：
// 基础月度规则按单位与业务月叠加，祖先 member_token_quota_cap 硬上限不叠加，store 规则 JSON 不变。
func TestResolveUserRulesAppliesApprovedIncrease(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-12-15 12:00:00")
	mustSetSettings(t, store, "[]", "[]", "site")
	g := mustCreateGroupUnder(t, store, "g-base", "[]", "", 0)
	mustSetGroupCaps(t, store, g, `[{"mode":"month","limit":120,"unit":"cost"}]`, "")
	u := mustCreateUserWithRules(t, store, "u-apply", `[{"mode":"month","limit":100,"unit":"cost"}]`)
	mustApproveQuotaRequest(t, store, u.ID, "2026-12", quota.UnitCost, 50)
	mustApproveQuotaRequest(t, store, u.ID, "2026-12", quota.UnitToken, 60)

	rules, err := quota.ResolveUserRules(testCtx(), store, u.ID, g.ID, now)
	if err != nil {
		t.Fatalf("ResolveUserRules: %v", err)
	}
	if len(rules) != 2 {
		t.Fatalf("rules len = %d, want 2 (%+v)", len(rules), rules)
	}
	// 基础月度规则：100 + 50（本月已通过 cost）；token 单位的通过记录不加到 cost 规则。
	assertRuleModeLimitUnit(t, rules[0], quota.ModeMonth, 150, quota.UnitCost)
	// 祖先成员上限保持原值。
	assertRuleModeLimitUnit(t, rules[1], quota.ModeMonth, 120, quota.UnitCost)

	// 下个业务月不再叠加本月通过记录。
	nextMonth := localTime(t, "2027-01-15 12:00:00")
	rules, err = quota.ResolveUserRules(testCtx(), store, u.ID, g.ID, nextMonth)
	if err != nil {
		t.Fatalf("ResolveUserRules(next month): %v", err)
	}
	if len(rules) != 2 {
		t.Fatalf("rules(next month) len = %d, want 2 (%+v)", len(rules), rules)
	}
	assertRuleModeLimitUnit(t, rules[0], quota.ModeMonth, 100, quota.UnitCost)
	assertRuleModeLimitUnit(t, rules[1], quota.ModeMonth, 120, quota.UnitCost)

	// 规则 JSON 未被改写（加成不落库）。
	reloaded, err := store.GetUserByID(testCtx(), u.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if want := `[{"mode":"month","limit":100,"unit":"cost"}]`; reloaded.TokenQuotaRules != want {
		t.Fatalf("TokenQuotaRules = %q, want %q", reloaded.TokenQuotaRules, want)
	}
}

// TestResolveUserRulesKeepsBaseAboveTokenIncreaseCap 回归：管理员配置的 token 基础限额本身
// 高于 MaxTokenIncreaseLimit 时，叠加本月已通过追加额度后不得被夹低到上界以下。
func TestResolveUserRulesKeepsBaseAboveTokenIncreaseCap(t *testing.T) {
	store := newTestStore(t)
	now := localTime(t, "2026-12-15 12:00:00")
	mustSetSettings(t, store, "[]", "[]", "site")
	baseLimit := int(quota.MaxTokenIncreaseLimit) + 1000
	u := mustCreateUserWithRules(
		t,
		store,
		"u-above-cap",
		fmt.Sprintf(`[{"mode":"month","limit":%d}]`, baseLimit),
	)
	mustApproveQuotaRequest(t, store, u.ID, "2026-12", quota.UnitToken, 40)

	rules, err := quota.ResolveUserRules(testCtx(), store, u.ID, 0, now)
	if err != nil {
		t.Fatalf("ResolveUserRules: %v", err)
	}
	if len(rules) != 1 {
		t.Fatalf("rules len = %d, want 1 (%+v)", len(rules), rules)
	}
	assertRuleModeLimitUnit(t, rules[0], quota.ModeMonth, baseLimit+40, quota.UnitToken)
}

// TestIncreaseLimitFits 覆盖追加额度上界判断：边界可取/不可取、溢出安全与非法入参。
func TestIncreaseLimitFits(t *testing.T) {
	cases := []struct {
		name         string
		currentLimit int
		amount       int64
		unit         string
		want         bool
	}{
		{name: "cost at cap", currentLimit: quota.MaxCostLimit, amount: 1, unit: quota.UnitCost, want: false},
		{name: "cost below cap", currentLimit: quota.MaxCostLimit - 1, amount: 1, unit: quota.UnitCost, want: true},
		{name: "cost exceeds cap", currentLimit: quota.MaxCostLimit - 1, amount: 2, unit: quota.UnitCost, want: false},
		{
			name:         "token below cap",
			currentLimit: int(quota.MaxTokenIncreaseLimit) - 1,
			amount:       1,
			unit:         quota.UnitToken,
			want:         true,
		},
		{
			name:         "token at cap",
			currentLimit: int(quota.MaxTokenIncreaseLimit),
			amount:       1,
			unit:         quota.UnitToken,
			want:         false,
		},
		{
			name:         "empty unit uses token cap",
			currentLimit: int(quota.MaxTokenIncreaseLimit) - 1,
			amount:       1,
			unit:         "",
			want:         true,
		},
		{name: "zero amount", currentLimit: 100, amount: 0, unit: quota.UnitCost, want: false},
		{name: "negative amount", currentLimit: 100, amount: -1, unit: quota.UnitCost, want: false},
		{name: "negative current limit", currentLimit: -1, amount: 1, unit: quota.UnitCost, want: false},
		{name: "current limit above cap", currentLimit: quota.MaxCostLimit + 1, amount: 1, unit: quota.UnitCost, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := quota.IncreaseLimitFits(tc.currentLimit, tc.amount, tc.unit); got != tc.want {
				t.Fatalf(
					"IncreaseLimitFits(%d, %d, %q) = %v, want %v",
					tc.currentLimit, tc.amount, tc.unit, got, tc.want,
				)
			}
		})
	}
}
