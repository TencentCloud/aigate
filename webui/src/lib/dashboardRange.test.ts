import { describe, expect, it } from "vitest";

import {
  addDaysUtc,
  diffDaysUtc,
  formatDateLabelUtc,
  isValidDashboardRange,
  parseDateLabelUtc,
  presetRange,
  startOfWeekUtc,
} from "./dashboardRange";

// 固定“今天”为本地时间 2026-12-25 中午，用例不依赖真实当前时间。
const TODAY = new Date(2026, 11, 25, 12, 0, 0);

function label(value: string): Date {
  const date = parseDateLabelUtc(value);
  if (!date) throw new Error("非法日期标签: " + value);
  return date;
}

describe("presetRange", () => {
  it("按本地日期计算预设范围（含首尾）", () => {
    expect(presetRange("today", TODAY)).toEqual({ start: "2026-12-25", end: "2026-12-25" });
    expect(presetRange("yesterday", TODAY)).toEqual({ start: "2026-12-24", end: "2026-12-24" });
    expect(presetRange("week", TODAY)).toEqual({ start: "2026-12-21", end: "2026-12-25" });
    expect(presetRange("month", TODAY)).toEqual({ start: "2026-12-01", end: "2026-12-25" });
    expect(presetRange("30d", TODAY)).toEqual({ start: "2026-11-26", end: "2026-12-25" });
  });

  it("week 预设在周一当天仍返回当天；30d 跨月/跨年正确", () => {
    const monday = new Date(2026, 11, 21, 8, 0, 0);
    expect(presetRange("week", monday)).toEqual({ start: "2026-12-21", end: "2026-12-21" });
    const jan5 = new Date(2027, 0, 5, 9, 0, 0);
    expect(presetRange("30d", jan5)).toEqual({ start: "2026-12-07", end: "2027-01-05" });
  });

  it("today 缺省时使用当前时间", () => {
    const range = presetRange("today");
    expect(isValidDashboardRange(range.start, range.end)).toBe(true);
    expect(range.start).toBe(range.end);
  });
});

describe("isValidDashboardRange", () => {
  it("接受同一天与恰为 366 天的范围", () => {
    expect(isValidDashboardRange("2026-01-01", "2026-01-01")).toBe(true);
    expect(isValidDashboardRange("2026-01-01", "2027-01-01")).toBe(true);
  });

  it("拒绝 367 天、倒序、非法日历日期、未补零与空串", () => {
    expect(isValidDashboardRange("2026-01-01", "2027-01-02")).toBe(false);
    expect(isValidDashboardRange("2026-12-25", "2026-12-24")).toBe(false);
    expect(isValidDashboardRange("2026-02-30", "2026-03-01")).toBe(false);
    expect(isValidDashboardRange("2026-1-1", "2026-01-01")).toBe(false);
    expect(isValidDashboardRange("", "")).toBe(false);
    expect(isValidDashboardRange("2026-01-01", "")).toBe(false);
    expect(isValidDashboardRange("", "2026-01-01")).toBe(false);
  });

  it("接受闰日、拒绝非闰年的 2 月 29 日", () => {
    expect(isValidDashboardRange("2024-02-29", "2024-02-29")).toBe(true);
    expect(isValidDashboardRange("2026-02-29", "2026-03-01")).toBe(false);
  });
});

describe("日期标签与 UTC 运算", () => {
  it("解析真实日历日期为 UTC 零点，非法输入返回 null", () => {
    expect(parseDateLabelUtc("2026-02-30")).toBeNull();
    expect(parseDateLabelUtc("2026-13-01")).toBeNull();
    expect(parseDateLabelUtc("2026-1-1")).toBeNull();
    expect(parseDateLabelUtc("")).toBeNull();
    const date = label("2026-12-25");
    expect(date.toISOString()).toBe("2026-12-25T00:00:00.000Z");
  });

  it("formatDateLabelUtc 补零并做 UTC 往返", () => {
    expect(formatDateLabelUtc(label("2026-01-05"))).toBe("2026-01-05");
    expect(formatDateLabelUtc(new Date(Date.UTC(2026, 0, 5, 23, 59)))).toBe("2026-01-05");
  });

  it("addDaysUtc 跨月与跨年正确", () => {
    expect(formatDateLabelUtc(addDaysUtc(label("2026-12-31"), 1))).toBe("2027-01-01");
    expect(formatDateLabelUtc(addDaysUtc(label("2026-03-01"), -1))).toBe("2026-02-28");
    expect(formatDateLabelUtc(addDaysUtc(label("2024-03-01"), -1))).toBe("2024-02-29");
    expect(formatDateLabelUtc(addDaysUtc(label("2026-01-01"), 0))).toBe("2026-01-01");
  });

  it("startOfWeekUtc 回退到周一", () => {
    expect(formatDateLabelUtc(startOfWeekUtc(label("2026-12-25")))).toBe("2026-12-21");
    expect(formatDateLabelUtc(startOfWeekUtc(label("2026-12-21")))).toBe("2026-12-21");
    expect(formatDateLabelUtc(startOfWeekUtc(label("2026-12-27")))).toBe("2026-12-21");
    expect(formatDateLabelUtc(startOfWeekUtc(label("2027-01-01")))).toBe("2026-12-28");
  });

  it("diffDaysUtc 返回 a - b 的整天数", () => {
    expect(diffDaysUtc(label("2026-12-25"), label("2026-12-21"))).toBe(4);
    expect(diffDaysUtc(label("2027-01-01"), label("2026-12-31"))).toBe(1);
    expect(diffDaysUtc(label("2026-12-25"), label("2026-12-25"))).toBe(0);
    expect(diffDaysUtc(label("2026-12-21"), label("2026-12-25"))).toBe(-4);
  });
});
