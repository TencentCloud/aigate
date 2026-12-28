const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { render, screen } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { QuotaRule, QuotaRuleUsage } from "@/api/types";
import { setLang } from "@/i18n";

import { QuotaSummary } from "./QuotaSummary";
import type { SummaryEntity } from "./types";

const entity: SummaryEntity = {
  id: 7, name: "alice", enabled: true, groupId: 3, createdAt: "",
  tokenQuotaRules: "", rpmLimit: 0, tpmLimit: 0, maxParallelRequests: 0,
};
const copy = {
  rateLimitsTitle: "Project rate limits",
  rateHint: "Group and site limits also apply; this page edits only the project level.",
  entityRuleSource: "Project rules",
};

function usage(overrides: Partial<QuotaRuleUsage> = {}): QuotaRuleUsage {
  return {
    rule_index: 0,
    mode: "month",
    limit: 10,
    unit: "cost",
    used: "2500000000",
    active: true,
    period_start: 1_700_000_000,
    period_end: 1_800_000_000,
    ...overrides,
  };
}

function renderSummary(rules: QuotaRule[], usages: QuotaRuleUsage[], source: "user" | "group" | "site" | "none" | "unknown") {
  return render(
    <QuotaSummary
      entity={entity}
      rules={rules}
      usages={usages}
      source={source}
      currency="CNY"
      copy={copy}
      onEdit={() => undefined}
    />,
  );
}

describe("QuotaSummary", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("shows the source and formats cost usage against a cost limit", () => {
    renderSummary([{ mode: "month", limit: 10, unit: "cost" }], [usage()], "group");

    expect(screen.getByText(/Group default/)).toBeTruthy();
    expect(screen.getByText(/¥2\.50 \/ ¥10\.00/)).toBeTruthy();
  });

  it("uses the entity-specific rule source label and limit copy", () => {
    renderSummary([], [], "user");

    expect(screen.getByText(/Project rules/)).toBeTruthy();
    expect(screen.getByText("Project rate limits")).toBeTruthy();
    expect(screen.getByText(/this page edits only the project level/)).toBeTruthy();
  });

  it("shows 100 percent for a zero limit and Unlimited for a negative limit", () => {
    renderSummary(
      [
        { mode: "day", limit: 0, unit: "token" },
        { mode: "month", limit: -1, unit: "token" },
      ],
      [
        usage({ rule_index: 0, mode: "day", limit: 0, unit: "token", used: "5" }),
        usage({ rule_index: 1, limit: -1, unit: "token", used: "5" }),
      ],
      "user",
    );

    expect(screen.getByText("100%")).toBeTruthy();
    expect(screen.getAllByText(/Unlimited$/)).toHaveLength(4);
  });

  it("marks an unavailable source instead of guessing", () => {
    renderSummary([], [], "unknown");

    expect(screen.getAllByText("Source unavailable")).toHaveLength(1);
  });

  it("distinguishes an explicit unlimited policy from an unset one", () => {
    const { rerender } = renderSummary([], [], "user");
    expect(screen.getByText("Unlimited")).toBeTruthy();

    rerender(
      <QuotaSummary
        entity={entity}
        rules={[]}
        usages={[]}
        source="none"
        currency="CNY"
        copy={copy}
        onEdit={() => undefined}
      />,
    );
    expect(screen.getByText("No periodic quota configured")).toBeTruthy();
  });

  it("does not crash when a usage has no matching rule", () => {
    renderSummary([], [usage({ rule_index: 9 })], "user");

    expect(screen.getByText(/¥2\.50 \/ ¥10\.00/)).toBeTruthy();
  });
});