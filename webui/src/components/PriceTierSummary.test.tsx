// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { render, screen, within } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it } from "vitest";

import type { PriceBase, PriceRate, ProviderModelPrice } from "@/api/types";
import { setLang, translate } from "@/i18n";

import { PriceTierSummary } from "./PriceTierSummary";
import { draftFromPrice } from "./priceTiers";

function makePrice(rates: PriceRate[] = []): ProviderModelPrice {
  const base: PriceBase = {
    input_nanos: "1000000000",
    output_nanos: "4000000000",
    cache_read_nanos: "0",
    cache_write_nanos: "0",
  };
  return {
    id: 1,
    provider_model_id: 1,
    currency: "CNY",
    effective_at: "2026-01-01T00:00:00Z",
    peak_hours: "{}",
    base,
    rates,
    usage_count: 0,
    created_at: "2026-01-01T00:00:00Z",
  };
}

describe("PriceTierSummary", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("renders effective base and peak prices from draft tiers", () => {
    const tiers = draftFromPrice(
      makePrice([
        { component: "output", period: "peak", context_min_tokens: 0, amount_nanos: "8000000000" },
      ]),
      true,
    );
    render(<PriceTierSummary tiers={tiers} showPeak />);
    expect(screen.getByTestId("price-row-base")).toHaveTextContent("Output 4");
    expect(screen.getByTestId("price-row-peak")).toHaveTextContent("Output 8");
  });

  it("hides the peak row when showPeak is false", () => {
    const tiers = draftFromPrice(
      makePrice([
        { component: "output", period: "peak", context_min_tokens: 0, amount_nanos: "8000000000" },
      ]),
      true,
    );
    render(<PriceTierSummary tiers={tiers} showPeak={false} />);
    expect(screen.queryByTestId("price-row-peak")).toBeNull();
    expect(screen.getByTestId("price-row-base")).toHaveTextContent("Output 4");
  });

  it("renders a context tier row with threshold text and effective price", () => {
    const tiers = draftFromPrice(
      makePrice([
        { component: "input", period: "", context_min_tokens: 128000, amount_nanos: "2000000000" },
      ]),
      true,
    );
    render(<PriceTierSummary tiers={tiers} showPeak />);
    const row = screen.getByTestId("price-row-tier");
    expect(row).toHaveTextContent(translate("en", "price.tier.atLeast", { tokens: 128000 }));
    expect(within(row).getAllByText("Input 2").length).toBeGreaterThan(0);
  });
});
