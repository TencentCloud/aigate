import { describe, expect, it } from "vitest";

import type { PriceRate, ProviderModelPrice } from "@/api/types";

import { PRICE_COMPONENTS, compileDraft, draftFromPrice, previewTiers } from "./priceTiers";
import type { PriceComponent, TierDraft } from "./priceTiers";

function makePrice(overrides: Partial<ProviderModelPrice> = {}): ProviderModelPrice {
  return {
    id: 1,
    provider_model_id: 1,
    currency: "CNY",
    effective_at: "2026-01-01T00:00:00Z",
    peak_hours: "{}",
    base: {
      input_nanos: "1000000000",
      output_nanos: "2000000000",
      cache_read_nanos: "3000000000",
      cache_write_nanos: "4000000000",
    },
    rates: [],
    usage_count: 0,
    created_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function rate(
  component: PriceComponent,
  period: PriceRate["period"],
  contextMinTokens: number,
  amountNanos: string,
): PriceRate {
  return { component, period, context_min_tokens: contextMinTokens, amount_nanos: amountNanos };
}

function zeros(): Record<PriceComponent, string> {
  return { input: "0", output: "0", cache_read: "0", cache_write: "0" };
}

function empties(): Record<PriceComponent, string> {
  return { input: "", output: "", cache_read: "", cache_write: "" };
}

function tier(
  threshold: string,
  base: Partial<Record<PriceComponent, string>> = {},
  peak: Partial<Record<PriceComponent, string>> = {},
): TierDraft {
  return { threshold, base: { ...zeros(), ...base }, peak: { ...zeros(), ...peak } };
}

const samplePrice = makePrice({
  base: {
    input_nanos: "1000000000",
    output_nanos: "4000000000",
    cache_read_nanos: "20000000",
    cache_write_nanos: "0",
  },
  rates: [
    rate("output", "peak", 0, "8000000000"),
    rate("input", "", 128000, "2000000000"),
    rate("input", "peak", 128000, "3000000000"),
  ],
});

describe("priceTiers", () => {
  it("exposes components in stable order", () => {
    expect(PRICE_COMPONENTS).toEqual(["input", "output", "cache_read", "cache_write"]);
  });

  it("draftFromPrice(null) yields a single zeroed default tier", () => {
    const expected: TierDraft[] = [
      { threshold: "0", base: zeros(), peak: empties() },
    ];
    expect(draftFromPrice(null, true)).toEqual(expected);
    expect(draftFromPrice(null, false)).toEqual(expected);
  });

  it("maps base, peak and higher-context rates into inherited draft tiers", () => {
    const tiers = draftFromPrice(samplePrice, true);
    expect(tiers).toEqual([
      {
        threshold: "0",
        base: { input: "1", output: "4", cache_read: "0.02", cache_write: "0" },
        peak: { input: "", output: "8", cache_read: "", cache_write: "" },
      },
      {
        threshold: "128000",
        base: { input: "2", output: "", cache_read: "", cache_write: "" },
        peak: { input: "3", output: "", cache_read: "", cache_write: "" },
      },
    ]);
    // 关闭峰谷只改变基础价的解析口径，已录入的高峰价不丢。
    expect(draftFromPrice(samplePrice, false)).toEqual(tiers);
  });

  it("previewTiers resolves inherited values for every tier", () => {
    const tiers = draftFromPrice(samplePrice, true);
    expect(previewTiers(tiers)).toEqual([
      {
        base: {
          input: "1000000000",
          output: "4000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
        peak: {
          input: "1000000000",
          output: "8000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
      },
      {
        base: {
          input: "2000000000",
          output: "4000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
        peak: {
          input: "3000000000",
          output: "8000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
      },
    ]);
  });

  it("previewTiers keeps explicit empty and invalid values as null or inherited", () => {
    const tiers: TierDraft[] = [
      { threshold: "0", base: { ...zeros(), input: "abc" }, peak: empties() },
    ];
    expect(previewTiers(tiers)).toEqual([
      {
        base: { input: null, output: "0", cache_read: "0", cache_write: "0" },
        peak: { input: null, output: "0", cache_read: "0", cache_write: "0" },
      },
    ]);
    expect(previewTiers([])).toEqual([]);
  });

  it("compileDraft emits base changes per component then peak rows", () => {
    const result = compileDraft(draftFromPrice(samplePrice, true));
    expect(result.ok).toBe(true);
    if (!result.ok) throw new Error("unreachable");
    expect(result.base).toEqual({
      input_nanos: "1000000000",
      output_nanos: "4000000000",
      cache_read_nanos: "20000000",
      cache_write_nanos: "0",
    });
    expect(result.rates).toEqual([
      { component: "input", period: "", context_min_tokens: 128000, amount_nanos: "2000000000" },
      { component: "input", period: "peak", context_min_tokens: 128000, amount_nanos: "3000000000" },
      { component: "output", period: "peak", context_min_tokens: 0, amount_nanos: "8000000000" },
      { component: "output", period: "peak", context_min_tokens: 128000, amount_nanos: "8000000000" },
    ]);
    for (const emitted of result.rates) {
      expect(Object.keys(emitted).sort()).toEqual([
        "amount_nanos",
        "component",
        "context_min_tokens",
        "period",
      ]);
      expect(emitted.period).not.toBe("offpeak");
    }
    expect(result.tiers).toEqual([
      {
        threshold: 0,
        base: {
          input: "1000000000",
          output: "4000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
        peak: {
          input: "1000000000",
          output: "8000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
      },
      {
        threshold: 128000,
        base: {
          input: "2000000000",
          output: "4000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
        peak: {
          input: "3000000000",
          output: "8000000000",
          cache_read: "20000000",
          cache_write: "0",
        },
      },
    ]);
  });

  it("compileDraft emits a peak row when a tier returns its peak to base", () => {
    const tiers: TierDraft[] = [
      {
        threshold: "0",
        base: { input: "1", output: "0", cache_read: "0", cache_write: "0" },
        peak: { input: "2", output: "", cache_read: "", cache_write: "" },
      },
      {
        threshold: "128000",
        base: empties(),
        peak: { input: "1", output: "", cache_read: "", cache_write: "" },
      },
    ];
    const result = compileDraft(tiers);
    expect(result.ok).toBe(true);
    if (!result.ok) throw new Error("unreachable");
    expect(result.rates).toEqual([
      { component: "input", period: "peak", context_min_tokens: 0, amount_nanos: "2000000000" },
      { component: "input", period: "peak", context_min_tokens: 128000, amount_nanos: "1000000000" },
    ]);
    expect(result.tiers[1]).toEqual({
      threshold: 128000,
      base: { input: "1000000000", output: "0", cache_read: "0", cache_write: "0" },
      peak: { input: "1000000000", output: "0", cache_read: "0", cache_write: "0" },
    });
  });

  it("maps legacy offpeak rows to base and high-peak prices", () => {
    const price = makePrice({
      base: {
        input_nanos: "1000000000",
        output_nanos: "0",
        cache_read_nanos: "0",
        cache_write_nanos: "0",
      },
      rates: [rate("input", "offpeak", 0, "500000000")],
    });

    const enabled = draftFromPrice(price, true);
    expect(enabled).toEqual([
      {
        threshold: "0",
        base: { input: "0.5", output: "0", cache_read: "0", cache_write: "0" },
        peak: { input: "1", output: "", cache_read: "", cache_write: "" },
      },
    ]);
    const compiledEnabled = compileDraft(enabled);
    expect(compiledEnabled.ok).toBe(true);
    if (!compiledEnabled.ok) throw new Error("unreachable");
    expect(compiledEnabled.base.input_nanos).toBe("500000000");
    expect(compiledEnabled.rates).toEqual([
      { component: "input", period: "peak", context_min_tokens: 0, amount_nanos: "1000000000" },
    ]);
    expect(compiledEnabled.rates.some((r) => r.period === "offpeak")).toBe(false);

    const disabled = draftFromPrice(price, false);
    expect(disabled).toEqual([
      {
        threshold: "0",
        base: { input: "1", output: "0", cache_read: "0", cache_write: "0" },
        peak: { input: "", output: "", cache_read: "", cache_write: "" },
      },
    ]);
    const compiledDisabled = compileDraft(disabled);
    expect(compiledDisabled.ok).toBe(true);
    if (!compiledDisabled.ok) throw new Error("unreachable");
    expect(compiledDisabled.base.input_nanos).toBe("1000000000");
    expect(compiledDisabled.rates).toEqual([]);
  });

  it("compileDraft reports threshold errors", () => {
    const cases: TierDraft[] = [tier("0"), tier("1.5"), tier("-1"), tier("9007199254740992"), tier("")];
    cases.forEach((invalid) => {
      const result = compileDraft([tier("0"), invalid]);
      expect(result).toEqual({
        ok: false,
        errors: [{ kind: "threshold", tierIndex: 1 }],
      });
    });

    const duplicate = compileDraft([tier("0"), tier("128000"), tier("128000")]);
    expect(duplicate).toEqual({
      ok: false,
      errors: [{ kind: "threshold", tierIndex: 2 }],
    });

    const descending = compileDraft([tier("0"), tier("128000"), tier("100000")]);
    expect(descending).toEqual({
      ok: false,
      errors: [{ kind: "threshold", tierIndex: 2 }],
    });
  });

  it("compileDraft reports amount errors", () => {
    const missingDefault = tier("0");
    missingDefault.base.input = "";
    expect(compileDraft([missingDefault])).toEqual({
      ok: false,
      errors: [{ kind: "amount", tierIndex: 0, field: { column: "base", component: "input" } }],
    });

    const badPeak = tier("0", {}, { output: "abc" });
    expect(compileDraft([badPeak])).toEqual({
      ok: false,
      errors: [{ kind: "amount", tierIndex: 0, field: { column: "peak", component: "output" } }],
    });

    const badHigherBase = tier("128000");
    badHigherBase.base.cache_read = "1.2.3";
    expect(compileDraft([tier("0"), badHigherBase])).toEqual({
      ok: false,
      errors: [{ kind: "amount", tierIndex: 1, field: { column: "base", component: "cache_read" } }],
    });
  });

  it("compileDraft accepts an all-empty peak and the maximum safe threshold", () => {
    const result = compileDraft([tier("0"), tier("9007199254740991")]);
    expect(result.ok).toBe(true);
    if (!result.ok) throw new Error("unreachable");
    expect(result.tiers.map((t) => t.threshold)).toEqual([0, Number.MAX_SAFE_INTEGER]);
    expect(result.rates).toEqual([]);
  });
});