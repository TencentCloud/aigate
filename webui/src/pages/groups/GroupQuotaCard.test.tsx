const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { fireEvent, render, screen } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { QuotaRuleUsage, UserGroup } from "@/api/types";
import { setLang } from "@/i18n";

import { GroupQuotaCard } from "./GroupQuotaCard";

function group(overrides: Partial<UserGroup> = {}): UserGroup {
  return {
    id: 7,
    name: "team-a",
    parent_group_id: 2,
    token_quota_rules: '[{"mode":"month","limit":10,"unit":"cost"}]',
    global_token_quota_rules: '[{"mode":"day","limit":100}]',
    rpm_limit: 5,
    tpm_limit: 0,
    max_parallel_requests: 2,
    cost_spike_multiplier: null,
    cost_spike_min_amount: null,
    created_at: "",
    updated_at: "",
    ...overrides,
  };
}

const usage: QuotaRuleUsage = {
  rule_index: 0,
  mode: "day",
  limit: 100,
  unit: "token",
  used: "10",
  active: true,
  period_start: 1_700_000_000,
  period_end: 1_800_000_000,
};

describe("GroupQuotaCard", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
  });

  it("renders shared quota usage, member default rules and rate limits", () => {
    const onEdit = vi.fn();
    render(<GroupQuotaCard group={group()} usages={[usage]} currency="CNY" onEdit={onEdit} />);

    expect(screen.getByText("Group shared quota")).toBeTruthy();
    expect(screen.getByText("10 / 100")).toBeTruthy();
    expect(screen.getByText('[{"mode":"month","limit":10,"unit":"cost"}]')).toBeTruthy();
    expect(screen.getByText("Member default policy")).toBeTruthy();
    expect(screen.getByText("Inherited by members; not a group usage total.")).toBeTruthy();
    expect(screen.getByText("Member default caps; upper groups may be stricter.")).toBeTruthy();
    expect(
      screen.getByText(
        "Quotas from upper groups and the site still apply; this page shows only this group's rules.",
      ),
    ).toBeTruthy();
    expect(screen.getByText("RPM: 5")).toBeTruthy();
    expect(screen.getByText("TPM: Unlimited")).toBeTruthy();
    expect(screen.getByText("Concurrency: 2")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Edit quota" }));
    expect(onEdit).toHaveBeenCalledTimes(1);
  });

  it("switches between unlimited, unset and empty member default rules", () => {
    const { rerender } = render(
      <GroupQuotaCard group={group()} usages={[usage]} currency="CNY" onEdit={() => undefined} />,
    );
    expect(screen.getByText("10 / 100")).toBeTruthy();

    rerender(
      <GroupQuotaCard
        group={group({ global_token_quota_rules: "[]" })}
        usages={[]}
        currency="CNY"
        onEdit={() => undefined}
      />,
    );
    expect(screen.queryByText("10 / 100")).toBeNull();
    expect(screen.getByText("Unlimited")).toBeTruthy();
    expect(screen.getByText("TPM: Unlimited")).toBeTruthy();
    expect(screen.queryByText("No group shared quota configured")).toBeNull();

    rerender(
      <GroupQuotaCard
        group={group({ global_token_quota_rules: "", token_quota_rules: "" })}
        usages={[]}
        currency="CNY"
        onEdit={() => undefined}
      />,
    );
    expect(screen.getByText("No group shared quota configured")).toBeTruthy();
    expect(screen.queryByText("Unlimited")).toBeNull();
    expect(screen.getByText("TPM: Unlimited")).toBeTruthy();
    expect(screen.getByText("—")).toBeTruthy();
  });
});
