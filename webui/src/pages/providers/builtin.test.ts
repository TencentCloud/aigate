import { describe, expect, it } from "vitest";
import type { ProviderCatalogModel, ProviderCatalogProvider } from "@/api/types";
import {
  catalogModelFields,
  catalogPriceBase,
  catalogPriceRates,
  catalogPriceSnapshot,
  catalogProviderByKey,
} from "./builtin";

const model: ProviderCatalogModel = {
  id: "deepseek-chat", name: "deepseek-chat", protocols: ["openai-completions"],
  context_window: 131072, max_output_tokens: 8192, supports_image: false, effort_levels: [],
  pricing: { currency: "USD", input_per_million: "0.28", output_per_million: "1.1", cache_read_per_million: "0.028", cache_write_per_million: "" },
};
const provider: ProviderCatalogProvider = {
  key: "deepseek", name: "DeepSeek", default_url: "https://api.deepseek.com/v1",
  protocols: ["openai-completions"], models: [model],
};

describe("builtin catalog helpers", () => {
  it("finds a provider by exact key", () => {
    expect(catalogProviderByKey([provider], "deepseek")?.name).toBe("DeepSeek");
    expect(catalogProviderByKey([provider], "")).toBeUndefined();
    expect(catalogProviderByKey([provider], "DeepSeek")).toBeUndefined();
  });
  it("converts per-million USD strings to nanos with empty as zero", () => {
    expect(catalogPriceBase(model)).toEqual({
      input_nanos: "280000000", output_nanos: "1100000000", cache_read_nanos: "28000000", cache_write_nanos: "0",
    });
    expect(catalogPriceBase({ ...model, pricing: undefined })).toBeNull();
  });
  it("rounds long-decimal prices half-up to nanos precision instead of zeroing", () => {
    const long = {
      ...model,
      pricing: {
        currency: "USD",
        input_per_million: "0.0833333333333333",
        output_per_million: "1.2345678905",
        cache_read_per_million: "0.9999999999",
        cache_write_per_million: "abc",
      },
    };
    expect(catalogPriceBase(long)).toEqual({
      input_nanos: "83333333", output_nanos: "1234567891", cache_read_nanos: "1000000000", cache_write_nanos: "0",
    });
  });
  it("builds create fields and price body with currency", () => {
    const now = new Date("2026-12-25T00:00:00.000Z");
    const { fields, price } = catalogModelFields("deepseek", "https://api.deepseek.com/v1", model, true, now);
    expect(fields).toMatchObject({
      provider: "deepseek", model_id: "deepseek-chat", model_name: "deepseek-chat",
      url: "https://api.deepseek.com/v1", protocol_types: ["openai-completions"],
      enabled: true, rpm_limit: 0, tpm_limit: 0, context_window: 131072,
      max_output_tokens: 8192, supports_image: false, effort_levels: [], currency: "USD",
    });
    expect(price).toEqual({
      currency: "USD", effective_at: "2026-12-25T00:00:00.000Z", peak_hours: "{}",
      base: { input_nanos: "280000000", output_nanos: "1100000000", cache_read_nanos: "28000000", cache_write_nanos: "0" },
      rates: [],
    });
  });
  it("omits currency and price when import disabled or unpriced", () => {
    const now = new Date("2026-12-25T00:00:00.000Z");
    const off = catalogModelFields("deepseek", "https://api.deepseek.com/v1", model, false, now);
    expect(off.price).toBeNull();
    expect("currency" in off.fields).toBe(false);
    const unpriced = catalogModelFields("deepseek", "https://api.deepseek.com/v1", { ...model, pricing: undefined }, true, now);
    expect(unpriced.price).toBeNull();
    expect("currency" in unpriced.fields).toBe(false);
  });
  it("imports CNY peak and context-tier configuration", () => {
    const now = new Date("2026-12-25T00:00:00.000Z");
    const peakHours = {
      timezone: "Asia/Shanghai",
      windows: [
        { workdays: true, start: "09:00", end: "12:00" },
        { workdays: true, start: "14:00", end: "18:00" },
      ],
    };
    const cnyModel: ProviderCatalogModel = {
      ...model,
      id: "deepseek-v4-pro",
      pricing: {
        currency: "CNY",
        input_per_million: "4.5",
        output_per_million: "13.5",
        cache_read_per_million: "0.15",
        cache_write_per_million: "",
        peak_hours: peakHours,
        rates: [
          { component: "input", period: "peak", context_min_tokens: 0, amount_per_million: "9" },
          { component: "output", period: "peak", context_min_tokens: 0, amount_per_million: "27" },
          { component: "cache_read", period: "peak", context_min_tokens: 0, amount_per_million: "0.3" },
          { component: "input", period: "", context_min_tokens: 128000, amount_per_million: "10" },
        ],
      },
    };
    const { fields, price } = catalogModelFields("deepseek", "https://api.deepseek.com/v1", cnyModel, true, now);
    expect(fields).toMatchObject({ currency: "CNY", enable_peak_pricing: true });
    expect(price).toEqual({
      currency: "CNY",
      effective_at: "2026-12-25T00:00:00.000Z",
      peak_hours: JSON.stringify(peakHours),
      base: {
        input_nanos: "4500000000",
        output_nanos: "13500000000",
        cache_read_nanos: "150000000",
        cache_write_nanos: "0",
      },
      rates: [
        { component: "input", period: "peak", context_min_tokens: 0, amount_nanos: "9000000000" },
        { component: "output", period: "peak", context_min_tokens: 0, amount_nanos: "27000000000" },
        { component: "cache_read", period: "peak", context_min_tokens: 0, amount_nanos: "300000000" },
        { component: "input", period: "", context_min_tokens: 128000, amount_nanos: "10000000000" },
      ],
    });
    expect(catalogPriceBase(cnyModel)).toEqual(price?.base);
    expect(catalogPriceRates(cnyModel)).toEqual(price?.rates);
    expect(catalogPriceSnapshot(cnyModel)).toEqual({
      id: 0,
      provider_model_id: 0,
      currency: "CNY",
      effective_at: "",
      peak_hours: JSON.stringify(peakHours),
      base: price?.base,
      rates: price?.rates,
      usage_count: 0,
      created_at: "",
    });
  });
  it("imports plain context tiers without enabling peak pricing", () => {
    const now = new Date("2026-12-25T00:00:00.000Z");
    const tieredModel: ProviderCatalogModel = {
      ...model,
      id: "gpt-tiered",
      pricing: {
        currency: "USD",
        input_per_million: "2.5",
        output_per_million: "15",
        cache_read_per_million: "0.25",
        cache_write_per_million: "",
        rates: [{ component: "input", period: "", context_min_tokens: 272000, amount_per_million: "5" }],
      },
    };
    const { fields, price } = catalogModelFields("openai", "https://api.openai.com/v1", tieredModel, true, now);
    expect(fields.currency).toBe("USD");
    expect("enable_peak_pricing" in fields).toBe(false);
    expect(price).toMatchObject({
      currency: "USD",
      peak_hours: "{}",
      rates: [{ component: "input", period: "", context_min_tokens: 272000, amount_nanos: "5000000000" }],
    });
  });
});
