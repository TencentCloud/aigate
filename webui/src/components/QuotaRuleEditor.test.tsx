const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { QuotaUnit } from "@/api/types";
import { MeContext } from "@/components/MeContext";
import { setLang } from "@/i18n";

import { QuotaRuleEditor } from "./QuotaRuleEditor";

function Controlled({
  initial,
  onChange,
  unit,
}: {
  initial: string;
  onChange: (next: string) => void;
  unit?: QuotaUnit;
}) {
  const [value, setValue] = useState(initial);
  return (
    <QuotaRuleEditor
      detailed
      unit={unit}
      value={value}
      onChange={(next) => {
        onChange(next);
        setValue(next);
      }}
    />
  );
}

describe("QuotaRuleEditor", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("uses the global cost unit without a per-rule unit selector and preserves custom window fields", () => {
    const onChange = vi.fn();
    render(
      <Controlled
        unit="cost"
        initial={JSON.stringify([{ mode: "custom", limit: 100, start: 1, end: 2, refresh: "daily" }])}
        onChange={onChange}
      />,
    );

    expect(screen.queryByLabelText("Unit")).toBeNull();
    expect(screen.getByTestId("quota-rule-unit").textContent).toBe("Amount");

    fireEvent.change(screen.getByLabelText(/Soft limit/), { target: { value: "80" } });

    expect(JSON.parse(String(onChange.mock.calls.at(-1)?.[0]))).toEqual([
      { mode: "custom", limit: 100, unit: "cost", soft_limit: 80, start: 1, end: 2, refresh: "daily" },
    ]);
  });

  it("drops stale cost units when the global unit is token", () => {
    const onChange = vi.fn();
    render(
      <Controlled
        unit="token"
        initial={JSON.stringify([{ mode: "day", limit: 100, unit: "cost" }])}
        onChange={onChange}
      />,
    );

    fireEvent.change(screen.getByLabelText(/^Limit/), { target: { value: "150" } });

    expect(JSON.parse(String(onChange.mock.calls.at(-1)?.[0]))).toEqual([{ mode: "day", limit: 150 }]);
  });

  it("shows the read-only unit label for cost and defaults to token without a provider", () => {
    const { unmount } = render(
      <Controlled
        unit="cost"
        initial={JSON.stringify([{ mode: "day", limit: 100 }])}
        onChange={vi.fn()}
      />,
    );
    expect(screen.getByTestId("quota-rule-unit").textContent).toBe("Amount");
    unmount();

    render(
      <Controlled initial={JSON.stringify([{ mode: "day", limit: 100 }])} onChange={vi.fn()} />,
    );
    expect(screen.getByTestId("quota-rule-unit").textContent).toContain("Token");
  });

  it("falls back to the session quota unit when no unit prop is given", () => {
    const { unmount } = render(
      <MeContext.Provider
        value={{ id: 1, username: "u", role: "user", group_id: 0, group_name: "", quota_unit: "cost" }}
      >
        <QuotaRuleEditor value={JSON.stringify([{ mode: "day", limit: 100 }])} onChange={() => undefined} />
      </MeContext.Provider>,
    );
    expect(screen.getByTestId("quota-rule-unit").textContent).toBe("Amount");
    unmount();

    render(<QuotaRuleEditor value={JSON.stringify([{ mode: "day", limit: 100 }])} onChange={() => undefined} />);
    expect(screen.getByTestId("quota-rule-unit").textContent).toContain("Token");
  });

  it("removes the soft limit instead of writing zero when cleared", () => {
    const onChange = vi.fn();
    render(
      <Controlled
        initial={JSON.stringify([{ mode: "day", limit: 100, soft_limit: 80 }])}
        onChange={onChange}
      />,
    );

    fireEvent.change(screen.getByLabelText(/Soft limit/), { target: { value: "" } });

    expect(JSON.parse(String(onChange.mock.calls.at(-1)?.[0]))).toEqual([{ mode: "day", limit: 100 }]);
  });

  it("keeps the compact editor when detailed is omitted", () => {
    render(<QuotaRuleEditor value="[]" onChange={() => undefined} />);

    expect(screen.queryByLabelText("Unit")).toBeNull();
    expect(screen.queryByLabelText("Soft limit")).toBeNull();
  });

  it("uses a caller-provided empty hint", () => {
    render(<QuotaRuleEditor value="" onChange={() => undefined} emptyHint="Add at least one rule" />);

    expect(screen.getByText("Add at least one rule")).toBeTruthy();
  });

  it("starts a newly added rule as unlimited instead of a hard zero limit", () => {
    const onChange = vi.fn();
    render(<QuotaRuleEditor value="" onChange={onChange} />);

    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));

    expect(JSON.parse(onChange.mock.calls.at(-1)?.[0])).toEqual([{ mode: "day", limit: -1 }]);
  });
});
