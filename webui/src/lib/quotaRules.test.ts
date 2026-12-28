import { describe, expect, it } from "vitest";

import type { QuotaRuleUsage } from "@/api/types";

import {
  formatQuotaAmount,
  parseQuotaRules,
  pickMonthQuota,
  quotaPolicy,
  quotaUsagePercent,
  resolveQuotaSource,
  storedQuotaRules,
  validateQuotaRules,
} from "./quotaRules";

describe("quotaRules", () => {
  it("parses unset, unlimited and custom quota rules", () => {
    expect(parseQuotaRules("")).toBeNull();
    expect(parseQuotaRules("not-json")).toBeNull();
    expect(parseQuotaRules("{}")).toBeNull();
    expect(parseQuotaRules("null")).toEqual([]);
    expect(parseQuotaRules("[null]")).toBeNull();
    expect(parseQuotaRules("[]")).toEqual([]);
    expect(parseQuotaRules('[{"mode":"day","limit":10}]')).toEqual([{ mode: "day", limit: 10 }]);
  });

  it("maps stored rules to the three editor policies", () => {
    expect(quotaPolicy("")).toBe("inherit");
    expect(quotaPolicy("not-json")).toBe("inherit");
    expect(quotaPolicy("[]")).toBe("unlimited");
    expect(quotaPolicy('[{"mode":"day","limit":10}]')).toBe("custom");
  });

  it("resolves quota source precedence", () => {
    expect(resolveQuotaSource('[{"mode":"day","limit":1}]', undefined, undefined)).toEqual({
      source: "user",
      rules: [{ mode: "day", limit: 1 }],
    });
    expect(resolveQuotaSource("", '[{"mode":"month","limit":5}]', "")).toEqual({
      source: "group",
      rules: [{ mode: "month", limit: 5 }],
    });
    expect(resolveQuotaSource("", "[]", "")).toEqual({ source: "group", rules: [] });
    expect(resolveQuotaSource("", "not-json", "[]")).toEqual({ source: "site", rules: [] });
    expect(resolveQuotaSource("", "", "[]")).toEqual({ source: "site", rules: [] });
    expect(resolveQuotaSource("", undefined, "")).toEqual({ source: "unknown", rules: [] });
    expect(resolveQuotaSource("", "", undefined)).toEqual({ source: "unknown", rules: [] });
    expect(resolveQuotaSource("", "", "")).toEqual({ source: "none", rules: [] });
  });

  it("serializes editor policies back to stored rules", () => {
    expect(storedQuotaRules("unlimited", [{ mode: "day", limit: 1 }])).toBe("[]");
    expect(storedQuotaRules("inherit", [{ mode: "day", limit: 1 }])).toBe("");
    expect(storedQuotaRules("custom", [{ mode: "day", limit: 1 }])).toBe('[{"mode":"day","limit":1}]');
  });

  it("validates quota rule bounds and custom date ranges", () => {
    expect(validateQuotaRules([])).toBe("empty");
    expect(validateQuotaRules([{ mode: "day", limit: -1 }])).toBeNull();
    expect(validateQuotaRules([{ mode: "day", limit: 0 }])).toBeNull();
    expect(validateQuotaRules([{ mode: "day", limit: -2 }])).toBe("limit");
    expect(validateQuotaRules([{ mode: "bad" as never, limit: 1 }])).toBe("mode");
    expect(
      validateQuotaRules([
        { mode: "day", limit: 1 },
        { mode: "day", limit: 2 },
      ]),
    ).toBe("duplicateMode");
    expect(validateQuotaRules([{ mode: "custom", limit: 10, start: 2, end: 2 }])).toBe("dateRange");
    expect(validateQuotaRules([{ mode: "day", limit: 10, unit: "cost" }])).toBeNull();
    expect(validateQuotaRules([{ mode: "day", limit: 9_223_372_037, unit: "cost" }])).toBe("limit");
    expect(validateQuotaRules([{ mode: "day", limit: 10, soft_limit: 10 }])).toBe("softLimit");
    expect(validateQuotaRules([{ mode: "day", limit: 10, soft_limit: 9 }])).toBeNull();
  });

  it("computes cost and token percentages after unit normalization", () => {
    expect(quotaUsagePercent("2500000000", 10, "cost")).toBe(25);
    expect(quotaUsagePercent("5", 0, "token")).toBe(100);
    expect(quotaUsagePercent("0", 0, "token")).toBe(0);
    expect(quotaUsagePercent("1234", 1000, "token")).toBe(123);
    expect(quotaUsagePercent("1", -1, "token")).toBeNull();
  });

  it("formats cost nanos and token counts", () => {
    expect(formatQuotaAmount("2500000000", "cost", "CNY")).toBe("¥2.50");
    expect(formatQuotaAmount("1234", "token", "CNY")).toBe("1,234");
  });
});

function ruleUsage(overrides: Partial<QuotaRuleUsage>): QuotaRuleUsage {
  return {
    rule_index: 0,
    mode: "month",
    limit: 1000,
    unit: "token",
    used: "0",
    active: true,
    period_start: null,
    period_end: null,
    ...overrides,
  };
}

describe("pickMonthQuota", () => {
  it("returns null when there is no active month rule", () => {
    expect(pickMonthQuota([])).toBeNull();
    expect(
      pickMonthQuota([
        ruleUsage({ mode: "month", active: false, limit: 5000 }),
        ruleUsage({ mode: "month", active: false, limit: 20000 }),
      ]),
    ).toBeNull();
    expect(
      pickMonthQuota([
        ruleUsage({ mode: "day", limit: 100 }),
        ruleUsage({ mode: "year", limit: 100000 }),
      ]),
    ).toBeNull();
  });

  it("picks the strictest finite active month limit", () => {
    const strictest = ruleUsage({ rule_index: 0, limit: 5000 });
    const usages = [
      ruleUsage({ rule_index: 1, limit: 20000 }),
      strictest,
      ruleUsage({ rule_index: 2, limit: -1 }),
    ];
    expect(pickMonthQuota(usages)).toBe(strictest);
  });

  it("prefers a finite active month limit over unlimited rules", () => {
    const unlimited = ruleUsage({ rule_index: 0, limit: -1 });
    const finite = ruleUsage({ rule_index: 1, limit: 8000 });
    expect(pickMonthQuota([unlimited, finite])).toBe(finite);
  });

  it("returns the first active month rule when all are unlimited", () => {
    const first = ruleUsage({ rule_index: 0, limit: -1 });
    const second = ruleUsage({ rule_index: 1, limit: -1 });
    expect(pickMonthQuota([first, second])).toBe(first);
  });

  it("ignores inactive month rules when choosing the strictest limit", () => {
    const active = ruleUsage({ rule_index: 1, limit: 20000 });
    const usages = [
      ruleUsage({ rule_index: 0, limit: 5000, active: false }),
      active,
    ];
    expect(pickMonthQuota(usages)).toBe(active);
  });

  it("does not mutate the input array", () => {
    const usages = [
      ruleUsage({ rule_index: 0, limit: 20000 }),
      ruleUsage({ rule_index: 1, limit: 5000 }),
      ruleUsage({ rule_index: 2, limit: -1 }),
    ];
    const snapshot = usages.map((usage) => ({ ...usage }));
    pickMonthQuota(usages);
    expect(usages).toEqual(snapshot);
  });
});
