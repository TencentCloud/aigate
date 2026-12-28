import { describe, expect, it } from "vitest";

import type { DashboardGroupBy, UsageDashboardResponse, UsageDashboardRow, UsageDashboardTotals } from "@/api/types";
import { averageLatency, cacheReadRatio, compareNanos, sharePercent, successRate } from "./aggregation";

describe("usage aggregation calculations", () => {
  it("returns null for a zero denominator in successRate", () => {
    expect(successRate(0, 0)).toBeNull();
    expect(successRate(2, 4)).toBe(50);
  });

  it("uses prompt_tokens as the cache read denominator", () => {
    expect(cacheReadRatio(30, 100)).toBe(30);
    expect(cacheReadRatio(0, 0)).toBeNull();
  });

  it("compares nanos strings without Number precision loss", () => {
    expect(compareNanos("100000000000000000000", "9")).toBeGreaterThan(0);
    expect(compareNanos("9", "100000000000000000000")).toBeLessThan(0);
    expect(compareNanos("100", "100")).toBe(0);
    expect(compareNanos("not-a-number", "0")).toBe(0);
    expect(compareNanos("-5", "5")).toBeLessThan(0);
  });

  it("computes a clamped integer share percent from nanos strings", () => {
    expect(sharePercent("25", "100")).toBe(25);
    expect(sharePercent("1", "3")).toBe(33);
    expect(sharePercent("150", "100")).toBe(100);
    expect(sharePercent("25", "0")).toBe(0);
    expect(sharePercent("25", "-100")).toBe(0);
    expect(sharePercent("invalid", "100")).toBe(0);
    expect(sharePercent("-25", "100")).toBe(0);
  });

  it("averages latency and returns null when nothing was timed", () => {
    expect(averageLatency({ latency_sum_ms: 100, timed_requests: 4 })).toBe(25);
    expect(averageLatency({ latency_sum_ms: 0, timed_requests: 0 })).toBeNull();
    expect(averageLatency({})).toBeNull();
  });

  it("models the dashboard response contract", () => {
    const groupBy: DashboardGroupBy = "model";
    const response: UsageDashboardResponse = {
      group_by: groupBy,
      platform_currency: "CNY",
      row_count: 1,
      coverage_start: null,
      rows: [{ provider_model_id: 1, service_model_id: 0, request_count: 2 }],
      totals: {
        request_count: 2,
        success_count: 0,
        failure_count: 2,
        prompt_tokens: 0,
        prompt_cache_read_tokens: 0,
        prompt_cache_write_tokens: 0,
        total_tokens: 0,
        completion_tokens: 0,
        latency_sum_ms: 0,
        timed_requests: 0,
        cost_platform_nanos: "0",
      },
    };
    expect(response.totals.request_count).toBe(2);

    // status_code 维度行与仅含 request_count 的 totals。
    const statusRows: UsageDashboardRow[] = [{ status_code: 500, request_count: 3 }];
    const partialTotals: UsageDashboardTotals = { request_count: 3 };
    const statusResponse: UsageDashboardResponse = {
      group_by: "status_code",
      platform_currency: "CNY",
      row_count: statusRows.length,
      coverage_start: null,
      rows: statusRows,
      totals: partialTotals,
    };
    expect(statusResponse.rows[0].status_code).toBe(500);
    expect(statusResponse.totals.success_count).toBeUndefined();
  });
});
