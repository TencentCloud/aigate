const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

const rechartsProps = vi.hoisted(() => ({
  lines: [] as Array<Record<string, unknown>>,
  yAxes: [] as Array<Record<string, unknown>>,
  grids: [] as Array<Record<string, unknown>>,
  tooltips: [] as Array<Record<string, unknown>>,
  legends: [] as Array<Record<string, unknown>>,
}));

const apiState = vi.hoisted(() => ({
  costNanos: "2230681230",
  providerModels: null as Array<Record<string, unknown>> | null,
}));

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang, translate } from "@/i18n";
import { api } from "@/lib/api";

import { DashboardPage, formatCompactNumber } from "./index";

vi.mock("recharts", () => ({
  ResponsiveContainer: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  LineChart: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  CartesianGrid: (props: Record<string, unknown>) => {
    rechartsProps.grids.push(props);
    return null;
  },
  Tooltip: (props: Record<string, unknown>) => {
    rechartsProps.tooltips.push(props);
    return null;
  },
  Legend: (props: Record<string, unknown>) => {
    rechartsProps.legends.push(props);
    return null;
  },
  XAxis: () => null,
  YAxis: (props: Record<string, unknown>) => {
    rechartsProps.yAxes.push(props);
    return null;
  },
  Line: (props: Record<string, unknown>) => {
    rechartsProps.lines.push(props);
    return null;
  },
}));

const row = (overrides: Record<string, unknown>) => ({
  prompt_tokens: 0,
  completion_tokens: 0,
  total_tokens: 0,
  prompt_cache_read_tokens: 0,
  prompt_cache_write_tokens: 0,
  request_count: 1,
  cost_vendor_nanos: "0",
  cost_platform_nanos: "0",
  ...overrides,
});

const model = (overrides: Record<string, unknown>) => ({
  id: 11,
  provider: "openai",
  model_id: "gpt-4o",
  model_name: "Mock A",
  currency: "CNY",
  current_price: null,
  ...overrides,
});

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path.startsWith("/admin/usage/summary?group_by=date")) {
      return Promise.resolve({
        group_by: "date",
        platform_currency: "CNY",
        total_cost_platform_nanos: apiState.costNanos,
        rows: [row({ date: "2026-12-21", request_count: 10, total_tokens: 1000 })],
      });
    }
    if (path.startsWith("/admin/usage/summary?group_by=model")) {
      return Promise.resolve({
        rows: [
          row({ provider_model_id: 11, service_model_id: 21, total_tokens: 500 }),
          row({ provider_model_id: 12, service_model_id: 21, total_tokens: 300 }),
          row({ provider_model_id: 13, service_model_id: 22, total_tokens: 200 }),
          row({ provider_model_id: 99, service_model_id: 0, total_tokens: 100 }),
        ],
      });
    }
    if (path.startsWith("/admin/usage/summary?group_by=user")) {
      return Promise.resolve({
        rows: [
          row({ user_id: 41, total_tokens: 800 }),
          row({ user_id: 99, total_tokens: 100 }),
          row({ user_id: 55, total_tokens: 950 }),
        ],
      });
    }
    if (path === "/admin/provider-models") {
      return Promise.resolve({
        models: apiState.providerModels ?? [
          model({ id: 11, provider: "openai", model_id: "gpt-4o", model_name: "Mock A" }),
          model({ id: 12, provider: "anthropic", model_id: "claude-sonnet-4", model_name: "Mock A" }),
          model({ id: 13, provider: "deepseek", model_id: "deepseek-chat", model_name: "Mock B" }),
        ],
      });
    }
    if (path.startsWith("/admin/usage/dashboard?") && path.includes("group_by=agent")) {
      return Promise.resolve({
        rows: [
          row({ agent: "codex", total_tokens: 420 }),
          row({ agent: "codebuddy-code", total_tokens: 120 }),
        ],
      });
    }
    if (path === "/admin/service-models") {
      return Promise.resolve({
        service_models: [
          { id: 21, name: "svc-a", display_name: "Service A" },
          { id: 22, name: "svc-b", display_name: "Service B" },
        ],
      });
    }
    if (path === "/admin/keys") {
      return Promise.resolve({ keys: [{ id: 1, name: "key-a" }] });
    }
    if (path === "/admin/users") {
      return Promise.resolve({ users: [{ id: 41, username: "admin" }] });
    }
    if (path === "/admin/projects") {
      return Promise.resolve({ projects: [{ id: 55, name: "Gamma" }] });
    }
    return Promise.resolve({});
  }),
}));

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <DashboardPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("DashboardPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    apiState.costNanos = "2230681230";
    apiState.providerModels = null;
    rechartsProps.lines.length = 0;
    rechartsProps.yAxes.length = 0;
    rechartsProps.grids.length = 0;
    rechartsProps.tooltips.length = 0;
    rechartsProps.legends.length = 0;
  });

  const lastFor = (items: Array<Record<string, unknown>>, key: string, value: unknown) => {
    const matched = items.filter((item) => item[key] === value);
    expect(matched.length).toBeGreaterThan(0);
    return matched[matched.length - 1];
  };

  it("formats spend compactly and disambiguates duplicate model names", async () => {
    const { container } = renderPage();

    expect((await screen.findByTestId("dashboard-cost")).textContent).toBe("¥2.2307");
    expect(screen.getByText("Service A (#11:21)")).toBeTruthy();
    expect(screen.getByText("Service A (#12:21)")).toBeTruthy();
    expect(screen.getByText("Service B")).toBeTruthy();
    expect(screen.getByText("Model #99")).toBeTruthy();
    expect(screen.getByText("User #99")).toBeTruthy();
    expect(container.querySelector('[data-brand-icon="openai"]')).toBeTruthy();
    expect(container.querySelector('[data-brand-icon="claude"]')).toBeTruthy();
  });

  it("shows top agents with their brand icons", async () => {
    const { container } = renderPage();

    expect(await screen.findByText("Top agents")).toBeTruthy();
    expect(screen.getByText("codex")).toBeTruthy();
    expect(screen.getByText("codebuddy-code")).toBeTruthy();
    expect(container.querySelector('[data-brand-icon="codex"]')).toBeTruthy();
    expect(container.querySelector('[data-brand-icon="codebuddy"]')).toBeTruthy();
  });

  it("adds a projects KPI and top projects card while keeping projects out of top users", async () => {
    renderPage();

    expect((await screen.findByTestId("dashboard-cost")).textContent).toBe("¥2.2307");
    expect(screen.getByText("Projects")).toBeTruthy();
    expect(screen.getByText("Top projects")).toBeTruthy();
    expect(screen.getByText("Gamma")).toBeTruthy();

    const topUsers = screen.getByText("Top users").closest("div") as HTMLElement;
    expect(within(topUsers).queryByText("Gamma")).toBeNull();
    expect(within(topUsers).getByText("admin")).toBeTruthy();
    expect(within(topUsers).getByText("User #99")).toBeTruthy();
  });

  it("uses valid themed colors and dual value axes for the trend chart", async () => {
    renderPage();
    expect(await screen.findByTestId("dashboard-chart")).toBeTruthy();

    const requests = lastFor(rechartsProps.lines, "dataKey", "requests");
    const tokens = lastFor(rechartsProps.lines, "dataKey", "tokens");
    expect(requests.yAxisId).toBe("left");
    expect(tokens.yAxisId).toBe("right");
    expect(String(requests.stroke)).not.toContain("var(");
    expect(String(tokens.stroke)).not.toContain("var(");
    expect((requests.style as { stroke?: string }).stroke).toBe("rgb(var(--chart-requests))");
    expect((tokens.style as { stroke?: string }).stroke).toBe("rgb(var(--chart-tokens))");

    const leftAxis = lastFor(rechartsProps.yAxes, "yAxisId", "left");
    const rightAxis = lastFor(rechartsProps.yAxes, "yAxisId", "right");
    expect(leftAxis.orientation).toBe("left");
    expect(rightAxis.orientation).toBe("right");
    expect(typeof leftAxis.tickFormatter).toBe("function");
    expect(typeof rightAxis.tickFormatter).toBe("function");
    expect((leftAxis.tickFormatter as (value: number) => string)(26_000_000)).toBe("26M");
    expect((rightAxis.tickFormatter as (value: number) => string)(260_000_000)).toBe("260M");
    expect((leftAxis.tick as { style?: { fill?: string } }).style?.fill).toBe("rgb(var(--slate-500))");

    const grid = rechartsProps.grids[rechartsProps.grids.length - 1];
    expect(String(grid.stroke)).not.toContain("var(");
    expect((grid.style as { stroke?: string }).stroke).toBe("rgb(var(--chart-grid))");

    expect(rechartsProps.legends.length).toBeGreaterThan(0);
    const tooltip = rechartsProps.tooltips[rechartsProps.tooltips.length - 1];
    expect(typeof tooltip.formatter).toBe("function");
    expect((tooltip.formatter as (value: unknown) => string)(26_000_000)).toBe("26,000,000");
  });

  it("abbreviates axis ticks compactly per locale", () => {
    expect(formatCompactNumber(0, "en")).toBe("0");
    expect(formatCompactNumber(1234, "en")).toBe("1.2K");
    expect(formatCompactNumber(26_000_000, "en")).toBe("26M");
    expect(formatCompactNumber(26_000_000, "zh-CN")).toBe("2600万");
    expect(formatCompactNumber(260_000_000, "zh-CN")).toBe("2.6亿");
  });

  it("hints missing prices when every model lacks an effective price", async () => {
    apiState.costNanos = "0";
    apiState.providerModels = [
      model({ id: 11, provider: "openai", model_id: "gpt-4o", model_name: "Mock A" }),
      model({ id: 12, provider: "anthropic", model_id: "claude-sonnet-4", model_name: "Mock B" }),
    ];
    renderPage();

    expect((await screen.findByTestId("dashboard-cost")).textContent).toBe("¥0.00");
    const link = screen.getByTestId("dashboard-cost-config-link");
    expect(link.getAttribute("href")).toBe("/providers");
    expect(link.textContent).toContain(translate("en", "dashboard.costUnpricedHint"));
  });

  it("does not hint missing prices when a model has an effective price even with zero spend", async () => {
    apiState.costNanos = "0";
    apiState.providerModels = [
      model({ id: 11, provider: "openai", model_id: "gpt-4o", model_name: "Mock A" }),
      model({
        id: 12,
        provider: "anthropic",
        model_id: "claude-sonnet-4",
        model_name: "Mock B",
        current_price: {
          id: 1,
          provider_model_id: 12,
          currency: "CNY",
          effective_at: "2026-01-01T00:00:00Z",
          peak_hours: "{}",
          base: { input_nanos: "1000000000", output_nanos: "2000000000", cache_read_nanos: "0", cache_write_nanos: "0" },
          rates: [],
          usage_count: 0,
          created_at: "2026-01-01T00:00:00Z",
        },
      }),
    ];
    renderPage();

    expect((await screen.findByTestId("dashboard-cost")).textContent).toBe("¥0.00");
    expect(screen.queryByTestId("dashboard-cost-config-link")).toBeNull();
    expect(screen.queryByText(translate("en", "dashboard.costUnpricedHint"))).toBeNull();
  });
});
