import { describe, expect, it } from "vitest";

import { parseTokenCount } from "./tokens";

describe("parseTokenCount", () => {
  it("accepts plain integers", () => {
    expect(parseTokenCount("128000")).toBe(128_000);
    expect(parseTokenCount(" 128000 ")).toBe(128_000);
    expect(parseTokenCount("0")).toBe(0);
  });

  it("accepts K/M shorthand as decimal multiples", () => {
    expect(parseTokenCount("128K")).toBe(128_000);
    expect(parseTokenCount("128k")).toBe(128_000);
    expect(parseTokenCount("1M")).toBe(1_000_000);
    expect(parseTokenCount("1m")).toBe(1_000_000);
    expect(parseTokenCount("1.5M")).toBe(1_500_000);
    expect(parseTokenCount("512 K")).toBe(512_000);
  });

  it("treats empty input as unconfigured", () => {
    expect(parseTokenCount("")).toBe(0);
    expect(parseTokenCount("   ")).toBe(0);
  });

  it("rejects malformed or out-of-range input", () => {
    expect(parseTokenCount("abc")).toBeNull();
    expect(parseTokenCount("-1")).toBeNull();
    expect(parseTokenCount("1.5")).toBeNull();
    expect(parseTokenCount("1e3")).toBeNull();
    expect(parseTokenCount("128,000")).toBeNull();
    expect(parseTokenCount("9007199254740993")).toBeNull();
  });
});