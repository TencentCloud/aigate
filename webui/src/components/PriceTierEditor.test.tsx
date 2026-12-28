// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";

import { PriceTierEditor } from "./PriceTierEditor";
import type { TierDraft } from "./priceTiers";

function emptyValues(): Record<"input" | "output" | "cache_read" | "cache_write", string> {
  return { input: "", output: "", cache_read: "", cache_write: "" };
}

function makeDraft(overrides: Partial<TierDraft> = {}): TierDraft {
  return {
    threshold: "0",
    base: { input: "1", output: "2", cache_read: "0", cache_write: "0" },
    peak: emptyValues(),
    ...overrides,
  };
}

function Harness({
  initial,
  peakEnabled,
  onChange,
}: {
  initial: TierDraft[];
  peakEnabled: boolean;
  onChange?: (next: TierDraft[]) => void;
}) {
  const [tiers, setTiers] = useState<TierDraft[]>(initial);
  return (
    <PriceTierEditor
      tiers={tiers}
      onChange={(next) => {
        onChange?.(next);
        setTiers(next);
      }}
      peakEnabled={peakEnabled}
      currency="CNY"
    />
  );
}

describe("PriceTierEditor", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("hides peak inputs when peak pricing is disabled", () => {
    const { container } = render(<Harness initial={[makeDraft()]} peakEnabled={false} />);
    expect(screen.getByTestId("price-base-input")).toBeInTheDocument();
    expect(screen.getByTestId("price-base-output")).toBeInTheDocument();
    expect(container.querySelector('[data-testid^="price-peak-"]')).toBeNull();
  });

  it("shows peak inputs and falls back to the same tier base price as placeholder", () => {
    render(<Harness initial={[makeDraft({ base: emptyValues() })]} peakEnabled />);
    expect(screen.getByTestId("price-peak-input")).toBeInTheDocument();
    expect(screen.getByTestId("price-peak-output")).toBeInTheDocument();
    expect(screen.getByTestId("price-peak-input")).toHaveAttribute("placeholder", "");
    fireEvent.change(screen.getByTestId("price-base-input"), { target: { value: "1" } });
    expect(screen.getByTestId("price-peak-input")).toHaveAttribute("placeholder", "1");
  });

  it("adds a tier, edits threshold and prices, then removes it", () => {
    const onChange = vi.fn();
    render(<Harness initial={[makeDraft()]} peakEnabled onChange={onChange} />);

    fireEvent.click(screen.getByTestId("price-tier-add"));
    expect(screen.getByTestId("price-tier-0-threshold")).toBeInTheDocument();

    fireEvent.change(screen.getByTestId("price-tier-0-threshold"), { target: { value: "128000" } });
    fireEvent.change(screen.getByTestId("price-tier-0-base-input"), { target: { value: "2" } });
    fireEvent.change(screen.getByTestId("price-tier-0-peak-output"), { target: { value: "3" } });

    expect(onChange).toHaveBeenLastCalledWith([
      { threshold: "0", base: { input: "1", output: "2", cache_read: "0", cache_write: "0" }, peak: emptyValues() },
      {
        threshold: "128000",
        base: { input: "2", output: "", cache_read: "", cache_write: "" },
        peak: { input: "", output: "3", cache_read: "", cache_write: "" },
      },
    ]);

    fireEvent.click(screen.getByTestId("price-tier-0-remove"));
    expect(screen.queryByTestId("price-tier-0")).toBeNull();
    expect(onChange).toHaveBeenLastCalledWith([
      { threshold: "0", base: { input: "1", output: "2", cache_read: "0", cache_write: "0" }, peak: emptyValues() },
    ]);
  });

  it("shows inherited placeholders from the previous tier", () => {
    render(
      <Harness
        initial={[
          makeDraft({ peak: { input: "", output: "4", cache_read: "", cache_write: "" } }),
          makeDraft({ threshold: "128000", base: emptyValues(), peak: emptyValues() }),
        ]}
        peakEnabled
      />,
    );
    expect(screen.getByTestId("price-tier-0-peak-output")).toHaveAttribute("placeholder", "4");
    expect(screen.getByTestId("price-tier-0-base-output")).toHaveAttribute("placeholder", "2");
  });
});
