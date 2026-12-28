const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { MeContext } from "@/components/MeContext";

import { EntitySummary } from "./EntitySummary";
import type { SummaryCopy, SummaryEntity } from "./types";

vi.mock("recharts", () => ({
  ResponsiveContainer: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  LineChart: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  CartesianGrid: (props: { stroke?: string; style?: { stroke?: string } }) => (
    <div data-testid="chart-grid" data-stroke={String(props.stroke)} data-style-stroke={props.style?.stroke ?? ""} />
  ),
  Tooltip: () => null,
  XAxis: (props: { tick?: { fill?: string; style?: { fill?: string } } }) => (
    <div
      data-testid="chart-x-axis"
      data-fill={String(props.tick?.fill)}
      data-style-fill={props.tick?.style?.fill ?? ""}
    />
  ),
  YAxis: (props: { tick?: { fill?: string; style?: { fill?: string } } }) => (
    <div
      data-testid="chart-y-axis"
      data-fill={String(props.tick?.fill)}
      data-style-fill={props.tick?.style?.fill ?? ""}
    />
  ),
  Line: (props: { dataKey?: string; stroke?: string; style?: { stroke?: string } }) => (
    <div
      data-testid="chart-line"
      data-key={props.dataKey}
      data-stroke={String(props.stroke)}
      data-style-stroke={props.style?.stroke ?? ""}
    />
  ),
}));

const apiMock = vi.hoisted(() => {
  function call(path: string): Promise<unknown> {
    const parsed = new URL(path, "http://localhost");
    if (parsed.pathname === "/api/user/quota") {
      return Promise.resolve({ user_id: 7, usages: [] });
    }
    if (parsed.pathname === "/api/user/usage/summary") {
      if (parsed.searchParams.get("group_by") === "date") {
        return Promise.resolve({
          group_by: "date",
          rows: [
            {
              date: "2026-12-01",
              request_count: 3,
              prompt_tokens: 400,
              completion_tokens: 100,
              total_tokens: 500,
              prompt_cache_read_tokens: 100,
              cost_platform_nanos: "2500000000",
            },
          ],
          total_cost_platform_nanos: "2500000000",
          platform_currency: "CNY",
        });
      }
      return Promise.resolve({ group_by: parsed.searchParams.get("group_by"), rows: [] });
    }
    if (parsed.pathname === "/admin/user-groups") return Promise.resolve({ user_groups: [] });
    if (parsed.pathname === "/admin/settings") {
      return Promise.resolve({
        default_token_quota_rules: "",
        global_token_quota_rules: "",
        global_quota_scope: "site",
        quota_unit: "token",
        platform_currency: "CNY",
        user_key_limit: 0,
      });
    }
    if (parsed.pathname === "/admin/provider-models") return Promise.resolve({ provider_models: [] });
    if (parsed.pathname === "/admin/service-models") return Promise.resolve({ service_models: [] });
    return Promise.resolve({});
  }
  return { call: vi.fn(call) };
});

vi.mock("@/lib/api", () => ({ api: apiMock.call }));

const entity: SummaryEntity = {
  id: 7,
  name: "alice",
  enabled: true,
  groupId: 3,
  createdAt: "",
  tokenQuotaRules: "",
  rpmLimit: 0,
  tpmLimit: 0,
  maxParallelRequests: 0,
};
const copy: SummaryCopy = {
  backLabel: "Back",
  notFoundTitle: "Not found",
  notFoundHint: "Not found",
  rateLimitsTitle: "Rate limits",
  rateHint: "Rate hint",
  entityRuleSource: "User rules",
  unlimitedPolicyHint: "Unlimited",
};

function renderSummary(role: "admin" | "group_admin" = "admin") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ id: 1, username: "admin", role, group_id: 0, group_name: "" }}>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <EntitySummary
            entity={entity}
            copy={copy}
            saveQuota={() => Promise.resolve()}
            invalidateKeys={[]}
            backTo="/users"
          />
        </MemoryRouter>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

describe("EntitySummary", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    apiMock.call.mockClear();
  });

  it("uses valid themed inline colors for the trend chart grid, axes, and line", async () => {
    renderSummary();

    const grid = await screen.findByTestId("chart-grid");
    const line = screen.getByTestId("chart-line");
    expect(grid.getAttribute("data-stroke")).toBe("#e2e8f0");
    expect(grid.getAttribute("data-style-stroke")).toBe("rgb(var(--chart-grid))");
    expect(line.getAttribute("data-key")).toBe("cost");
    expect(line.getAttribute("data-stroke")).toBe("#2563eb");
    expect(line.getAttribute("data-style-stroke")).toBe("rgb(var(--chart-requests))");
    expect(String(grid.getAttribute("data-stroke"))).not.toContain("var(");
    expect(String(line.getAttribute("data-stroke"))).not.toContain("var(");

    for (const testId of ["chart-x-axis", "chart-y-axis"]) {
      const axis = screen.getByTestId(testId);
      expect(axis.getAttribute("data-fill")).toBe("#64748b");
      expect(axis.getAttribute("data-style-fill")).toBe("rgb(var(--slate-500))");
    }
  });

  it("skips admin-only queries for group admins and shows an explanatory note", async () => {
    renderSummary("group_admin");

    expect(await screen.findByText("Quota and usage details are visible to admins only.")).toBeTruthy();
    const paths = vi.mocked(apiMock.call).mock.calls.map(([path]) => String(path));
    expect(paths).not.toContain("/admin/settings");
    expect(paths.some((path) => path.startsWith("/api/user/quota"))).toBe(false);
    expect(paths.some((path) => path.startsWith("/api/user/usage/summary"))).toBe(false);
    expect(paths).not.toContain("/admin/provider-models");
  });
});
