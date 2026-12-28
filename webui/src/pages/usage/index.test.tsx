// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { UsagePage } from "./index";

const mockApi = vi.hoisted(() => {
  const calls: string[] = [];
  const fn = vi.fn((path: string) => {
    calls.push(path);
    if (path === "/admin/provider-models") {
      return Promise.resolve({
        models: [
          { id: 11, provider: "openai", model_id: "gpt-4o", model_name: "Mock A", currency: "CNY" },
          { id: 12, provider: "anthropic", model_id: "claude-sonnet-4", model_name: "Mock B", currency: "CNY" },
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
      return Promise.resolve({ keys: [{ id: 31, name: "key-a" }] });
    }
    if (path === "/admin/users") {
      return Promise.resolve({ users: [{ id: 41, username: "alice" }] });
    }
    if (path === "/admin/projects") {
      return Promise.resolve({ projects: [{ id: 42, name: "beta-project" }] });
    }
    if (path === "/admin/user-groups") {
      return Promise.resolve({ user_groups: [{ id: 51, name: "team-a" }] });
    }
    if (path.startsWith("/admin/usage/dashboard?")) {
      const params = new URL(path, "http://localhost").searchParams;
      const groupBy = params.get("group_by");
      const modelFilter = params.has("provider_model_id") || params.has("service_model_id");
      if (groupBy === "date") {
        if (modelFilter) {
          return Promise.resolve({
            group_by: "date",
            platform_currency: "CNY",
            row_count: 1,
            coverage_start: "2026-12-01",
            totals: { request_count: 4, success_count: 3, failure_count: 1, prompt_tokens: 500, prompt_cache_read_tokens: 100, total_tokens: 600, cost_platform_nanos: "2000000000" },
            rows: [
              { date: "2026-12-20", request_count: 4, success_count: 3, failure_count: 1, prompt_tokens: 500, prompt_cache_read_tokens: 100, prompt_cache_write_tokens: 20, completion_tokens: 80, total_tokens: 600, latency_sum_ms: 400, timed_requests: 4, cost_platform_nanos: "2000000000" },
            ],
          });
        }
        return Promise.resolve({
          group_by: "date",
          platform_currency: "CNY",
          row_count: 2,
          coverage_start: "2026-12-01",
          totals: { request_count: 10, success_count: 8, failure_count: 2, prompt_tokens: 1000, prompt_cache_read_tokens: 250, prompt_cache_write_tokens: 30, completion_tokens: 180, total_tokens: 1500, latency_sum_ms: 400, timed_requests: 10, cost_platform_nanos: "4000000000" },
          rows: [
            { date: "2026-12-20", request_count: 4, success_count: 3, failure_count: 1, prompt_tokens: 500, prompt_cache_read_tokens: 100, prompt_cache_write_tokens: 20, completion_tokens: 80, total_tokens: 600, latency_sum_ms: 400, timed_requests: 4, cost_platform_nanos: "2000000000" },
            { date: "2026-12-21", request_count: 6, success_count: 5, failure_count: 1, prompt_tokens: 500, prompt_cache_read_tokens: 150, prompt_cache_write_tokens: 10, completion_tokens: 100, total_tokens: 900, latency_sum_ms: 400, timed_requests: 6, cost_platform_nanos: "2000000000" },
          ],
        });
      }
      if (groupBy === "model" && !modelFilter) {
        if (params.get("limit") === "5") {
          return Promise.resolve({
            group_by: "model",
            platform_currency: "CNY",
            row_count: 3,
            coverage_start: "2026-12-01",
            totals: { request_count: 5, success_count: 4, failure_count: 1, prompt_tokens: 400, prompt_cache_read_tokens: 100, total_tokens: 460, cost_platform_nanos: "2000000000" },
            rows: [
              { provider_model_id: 11, service_model_id: 21, request_count: 5, success_count: 4, failure_count: 1, total_tokens: 460, cost_platform_nanos: "2000000000" },
              { provider_model_id: 12, service_model_id: 21, request_count: 2, success_count: 1, failure_count: 1, total_tokens: 120, cost_platform_nanos: "100000000" },
              { provider_model_id: 99, service_model_id: 0, request_count: 1, total_tokens: 10, cost_platform_nanos: "0" },
            ],
          });
        }
        return Promise.resolve({
          group_by: "model",
          platform_currency: "CNY",
          row_count: 3,
          coverage_start: "2026-12-01",
          totals: { request_count: 5, success_count: 4, failure_count: 1, prompt_tokens: 400, prompt_cache_read_tokens: 100, total_tokens: 460, cost_platform_nanos: "2000000000" },
          rows: [
            { provider_model_id: 11, service_model_id: 21, request_count: 5, success_count: 4, failure_count: 1, prompt_tokens: 400, prompt_cache_read_tokens: 100, prompt_cache_write_tokens: 20, completion_tokens: 60, total_tokens: 460, latency_sum_ms: 500, timed_requests: 5, cost_platform_nanos: "2000000000" },
            { provider_model_id: 12, service_model_id: 22, request_count: 2, success_count: 1, failure_count: 1, prompt_tokens: 100, prompt_cache_read_tokens: 10, prompt_cache_write_tokens: 2, completion_tokens: 20, total_tokens: 120, latency_sum_ms: 200, timed_requests: 2, cost_platform_nanos: "100000000" },
          ],
        });
      }
      if (groupBy === "model") {
        return Promise.resolve({
          group_by: "model",
          platform_currency: "CNY",
          row_count: 1,
          coverage_start: "2026-12-01",
          totals: { request_count: 5, success_count: 4, failure_count: 1, prompt_tokens: 400, prompt_cache_read_tokens: 100, total_tokens: 460, cost_platform_nanos: "2000000000" },
          rows: [
            { provider_model_id: 11, service_model_id: 21, request_count: 5, success_count: 4, failure_count: 1, prompt_tokens: 400, prompt_cache_read_tokens: 100, prompt_cache_write_tokens: 20, completion_tokens: 60, total_tokens: 460, latency_sum_ms: 500, timed_requests: 5, cost_platform_nanos: "2000000000" },
          ],
        });
      }
      if (groupBy === "key") {
        return Promise.resolve({
          group_by: "key",
          platform_currency: "CNY",
          row_count: 2,
          coverage_start: "2026-12-01",
          totals: { request_count: 6, success_count: 5, failure_count: 1, prompt_tokens: 600, prompt_cache_read_tokens: 150, total_tokens: 800, cost_platform_nanos: "3000000000" },
          rows: [
            { api_key_id: 31, request_count: 6, success_count: 5, failure_count: 1, prompt_tokens: 600, prompt_cache_read_tokens: 150, prompt_cache_write_tokens: 10, completion_tokens: 100, total_tokens: 800, latency_sum_ms: 600, timed_requests: 6, cost_platform_nanos: "3000000000" },
          ],
        });
      }
      if (groupBy === "user") {
        return Promise.resolve({
          group_by: "user",
          platform_currency: "CNY",
          row_count: 2,
          coverage_start: "2026-12-01",
          totals: { request_count: 2, success_count: 2, failure_count: 0, prompt_tokens: 100, prompt_cache_read_tokens: 20, total_tokens: 120, cost_platform_nanos: "100000000" },
          rows: [
            { user_id: 41, request_count: 2, success_count: 2, failure_count: 0, prompt_tokens: 100, prompt_cache_read_tokens: 20, prompt_cache_write_tokens: 5, completion_tokens: 20, total_tokens: 120, latency_sum_ms: 200, timed_requests: 2, cost_platform_nanos: "100000000" },
            { user_id: 42, request_count: 1, success_count: 1, failure_count: 0, prompt_tokens: 50, prompt_cache_read_tokens: 10, prompt_cache_write_tokens: 0, completion_tokens: 10, total_tokens: 60, latency_sum_ms: 100, timed_requests: 1, cost_platform_nanos: "50000000" },
          ],
        });
      }
      if (groupBy === "group") {
        return Promise.resolve({
          group_by: "group",
          platform_currency: "CNY",
          row_count: 1,
          coverage_start: "2026-12-01",
          totals: { request_count: 1, success_count: 1, failure_count: 0, prompt_tokens: 50, prompt_cache_read_tokens: 10, total_tokens: 60, cost_platform_nanos: "50000000" },
          rows: [
            { group_id: 0, request_count: 1, success_count: 1, failure_count: 0, prompt_tokens: 50, prompt_cache_read_tokens: 10, prompt_cache_write_tokens: 2, completion_tokens: 10, total_tokens: 60, latency_sum_ms: 100, timed_requests: 1, cost_platform_nanos: "50000000" },
          ],
        });
      }
      if (groupBy === "agent") {
        return Promise.resolve({
          group_by: "agent",
          platform_currency: "CNY",
          row_count: 2,
          coverage_start: "2026-12-01",
          totals: { request_count: 4, success_count: 4, failure_count: 0, prompt_tokens: 40, total_tokens: 45, cost_platform_nanos: "90000000" },
          rows: [
            { agent: "dsh", request_count: 3, total_tokens: 35 },
            { agent: "codex", request_count: 1, total_tokens: 10 },
          ],
        });
      }
      if (groupBy === "endpoint") {
        return Promise.resolve({
          group_by: "endpoint",
          platform_currency: "CNY",
          row_count: 1,
          coverage_start: "2026-12-01",
          totals: { request_count: 3, success_count: 2, failure_count: 1, prompt_tokens: 300, prompt_cache_read_tokens: 50, total_tokens: 350, cost_platform_nanos: "500000000" },
          rows: [
            { endpoint: "/v1/chat/completions", request_count: 3, success_count: 2, failure_count: 1, prompt_tokens: 300, prompt_cache_read_tokens: 50, prompt_cache_write_tokens: 5, completion_tokens: 50, total_tokens: 350, latency_sum_ms: 300, timed_requests: 3, cost_platform_nanos: "500000000" },
          ],
        });
      }
      if (groupBy === "status_code") {
        return Promise.resolve({
          group_by: "status_code",
          platform_currency: "CNY",
          row_count: 3,
          coverage_start: "2026-12-01",
          totals: { request_count: 3 },
          rows: [
            { status_code: 500, endpoint: "/v1/chat/completions", date: "2026-12-20", request_count: 1 },
            { status_code: 500, endpoint: "/v1/chat/completions", date: "2026-12-21", request_count: 1 },
            { status_code: 502, endpoint: "/v1/chat/completions", date: "2026-12-21", request_count: 1 },
          ],
        });
      }
      return Promise.resolve({});
    }
    if (path.startsWith("/admin/usage/turns?")) {
      return Promise.resolve({
        turns: [
          {
            key: "turn-header-1",
            source: "header",
            turn_id: "hdr-1",
            started_at: "2026-12-20T10:00:00Z",
            ended_at: "2026-12-20T10:00:05Z",
            duration_ms: 5000,
            api_key_id: 31,
            user_id: 41,
            group_id: 51,
            call_count: 2,
            success_count: 1,
            failure_count: 1,
            prompt_tokens: 30,
            completion_tokens: 5,
            total_tokens: 35,
            prompt_cache_read_tokens: 2,
            prompt_cache_write_tokens: 2,
            cost_platform_nanos: "0",
            calls: [
              {
                id: 1,
                created_at: "2026-12-20T10:00:01Z",
                api_key_id: 31,
                user_id: 41,
                group_id: 51,
                provider_model_id: 11,
                service_model_id: 21,
                model: "gpt-4o",
                provider: "openai",
                agent: "codex",
                endpoint: "/v1/chat/completions",
                status_code: 200,
                latency: 100,
                prompt_tokens: 20,
                completion_tokens: 5,
                total_tokens: 25,
                prompt_cache_read_tokens: 1,
                prompt_cache_write_tokens: 1,
                currency: "CNY",
                cost_vendor_nanos: "0",
                cost_platform_nanos: "0",
                count_toward_quota: true,
                request_id: "req-log-1",
              },
              {
                id: 2,
                created_at: "2026-12-20T10:00:02Z",
                api_key_id: 0,
                user_id: 0,
                group_id: 0,
                provider_model_id: 12,
                service_model_id: 21,
                model: "gpt-4o-mini",
                provider: "openai",
                agent: "codex",
                endpoint: "/v1/chat/completions",
                status_code: 500,
                latency: 50,
                prompt_tokens: 10,
                completion_tokens: 0,
                total_tokens: 10,
                prompt_cache_read_tokens: 1,
                prompt_cache_write_tokens: 1,
                currency: "CNY",
                cost_vendor_nanos: "0",
                cost_platform_nanos: "0",
                count_toward_quota: false,
                request_id: "",
              },
            ],
          },
          {
            key: "turn-inferred-2",
            source: "inferred",
            turn_id: "",
            started_at: "2026-12-20T11:00:00Z",
            ended_at: "2026-12-20T11:00:01Z",
            duration_ms: 1000,
            api_key_id: 31,
            user_id: 41,
            group_id: 51,
            call_count: 1,
            success_count: 1,
            failure_count: 0,
            prompt_tokens: 10,
            completion_tokens: 2,
            total_tokens: 12,
            prompt_cache_read_tokens: 0,
            prompt_cache_write_tokens: 0,
            cost_platform_nanos: "0",
            calls: [
              {
                id: 3,
                created_at: "2026-12-20T11:00:00Z",
                api_key_id: 31,
                user_id: 41,
                group_id: 51,
                provider_model_id: 12,
                service_model_id: 22,
                model: "claude-sonnet-4",
                provider: "anthropic",
                agent: "dsh",
                endpoint: "/v1/messages",
                status_code: 200,
                latency: 1000,
                prompt_tokens: 10,
                completion_tokens: 2,
                total_tokens: 12,
                prompt_cache_read_tokens: 0,
                prompt_cache_write_tokens: 0,
                currency: "CNY",
                cost_vendor_nanos: "0",
                cost_platform_nanos: "0",
                count_toward_quota: true,
                request_id: "req-log-2",
              },
            ],
          },
          {
            key: "r:99",
            source: "single",
            turn_id: "",
            started_at: "2026-12-20T12:00:00Z",
            ended_at: "2026-12-20T12:00:01Z",
            duration_ms: 500,
            api_key_id: 31,
            user_id: 41,
            group_id: 51,
            call_count: 1,
            success_count: 1,
            failure_count: 0,
            prompt_tokens: 5,
            completion_tokens: 1,
            total_tokens: 6,
            prompt_cache_read_tokens: 0,
            prompt_cache_write_tokens: 0,
            cost_platform_nanos: "0",
            calls: [
              {
                id: 4,
                created_at: "2026-12-20T12:00:00Z",
                api_key_id: 31,
                user_id: 41,
                group_id: 51,
                provider_model_id: 11,
                service_model_id: 21,
                model: "gpt-4o",
                provider: "openai",
                agent: "codex",
                endpoint: "/v1/chat/completions",
                status_code: 200,
                latency: 500,
                prompt_tokens: 5,
                completion_tokens: 1,
                total_tokens: 6,
                prompt_cache_read_tokens: 0,
                prompt_cache_write_tokens: 0,
                currency: "CNY",
                cost_vendor_nanos: "0",
                cost_platform_nanos: "0",
                count_toward_quota: true,
                request_id: "",
              },
            ],
          },
        ],
        total: 3,
        page: 1,
        page_size: 20,
        currency: "CNY",
      });
    }
    return Promise.resolve({});
  });
  return { fn, calls };
});

vi.mock("@/lib/api", () => ({
  api: mockApi.fn,
  downloadFile: vi.fn(),
}));

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="location">{location.search}</div>;
}

function renderPage(initial = "/usage") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[initial]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <UsagePage />
        <LocationProbe />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("UsagePage dashboard", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    mockApi.calls.length = 0;
  });

  it("renders overview by default and issues the three overview queries", async () => {
    const { container } = renderPage();

    await screen.findByTestId("usage-total-cost");
    await waitFor(() => {
      const dashboardCalls = mockApi.calls.filter((path) => path.startsWith("/admin/usage/dashboard?"));
      expect(dashboardCalls).toHaveLength(3);
    });
    const dashboardCalls = mockApi.calls.filter((path) => path.startsWith("/admin/usage/dashboard?"));
    expect(dashboardCalls.filter((path) => path.includes("group_by=date&limit=500"))).toHaveLength(1);
    expect(dashboardCalls.filter((path) => path.includes("group_by=model&sort=cost&order=desc&limit=5"))).toHaveLength(1);
    expect(dashboardCalls.filter((path) => path.includes("group_by=key&sort=cost&order=desc&limit=5"))).toHaveLength(1);

    expect(screen.getByTestId("usage-total-cost").textContent).toBe("¥4.00");
    expect(screen.getByRole("button", { name: /Service A · Mock A/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Service A · Mock B/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Model #99/ })).toBeTruthy();
    expect(screen.getByText("80%")).toBeTruthy();
    expect(screen.getByText("25%")).toBeTruthy();
    expect(screen.getByText("3")).toBeTruthy();
    expect(screen.getByText("2")).toBeTruthy();
    expect(container.querySelector('[data-brand-icon="openai"]')).toBeTruthy();
    expect(container.querySelector('[data-brand-icon="claude"]')).toBeTruthy();
  });

  it("maps legacy group_by=model to Models tab and normalizes the URL", async () => {
    renderPage("/usage?group_by=model");

    await waitFor(() => {
      expect(screen.getByTestId("location").textContent).toBe("?tab=models");
    });
    expect(screen.getByRole("tab", { name: "Models" }).getAttribute("aria-selected")).toBe("true");
    await waitFor(() => {
      expect(
        mockApi.calls.some(
          (path) => path.startsWith("/admin/usage/dashboard?") && path.includes("group_by=model") && path.includes("limit=50"),
        ),
      ).toBe(true);
    });
    expect(mockApi.calls.some((path) => path.includes("group_by=date&limit=500"))).toBe(false);
  });

  it("expands a model row and queries daily detail once with dimension filters", async () => {
    renderPage("/usage?tab=models");

    const row = (await screen.findByText("Service A")).closest("tr");
    expect(row).toBeTruthy();
    expect((row as HTMLElement).querySelector('[data-brand-icon="openai"]')).toBeTruthy();
    const expandButton = within(row as HTMLElement).getByRole("button", { name: "Expand" });
    expect(expandButton.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(expandButton);

    await waitFor(() => {
      expect(
        mockApi.calls.filter(
          (path) =>
            path.startsWith("/admin/usage/dashboard?") &&
            path.includes("group_by=date") &&
            path.includes("provider_model_id=11") &&
            path.includes("service_model_id=21"),
        ),
      ).toHaveLength(1);
    });
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Collapse" }).getAttribute("aria-expanded")).toBe("true");
    });
  });

  it("triggers a server-side query with sort when a sortable header is clicked", async () => {
    renderPage("/usage?tab=models");

    await screen.findByText("Service A");
    const table = screen.getByRole("table");
    const requestsHeader = within(table).getByRole("button", { name: /Requests/ });
    fireEvent.click(requestsHeader);

    await waitFor(() => {
      expect(
        mockApi.calls.some(
          (path) => path.startsWith("/admin/usage/dashboard?") && path.includes("sort=requests") && path.includes("order=desc"),
        ),
      ).toBe(true);
    });
    expect(screen.getByTestId("location").textContent).toContain("sort=requests");
    await waitFor(() => {
      const header = screen.getByRole("button", { name: /Requests/ }).closest("th");
      expect(header?.getAttribute("aria-sort")).toBe("descending");
    });
  });

  it("requests /admin/usage/turns on the logs tab", async () => {
    renderPage("/usage?tab=logs");

    await waitFor(() => {
      expect(mockApi.calls.some((path) => path.startsWith("/admin/usage/turns?"))).toBe(true);
    });
    expect(mockApi.calls.some((path) => path.startsWith("/admin/usage/logs?"))).toBe(false);
    const turnsPath = mockApi.calls.find((path) => path.startsWith("/admin/usage/turns?")) ?? "";
    const params = new URLSearchParams(turnsPath.split("?")[1]);
    expect(params.get("page")).toBe("1");
    expect(params.get("page_size")).toBe("20");
    expect(params.get("start")).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    expect(params.get("end")).toMatch(/^\d{4}-\d{2}-\d{2}$/);
  });

  it("renders one row per turn with source badges and aggregates", async () => {
    renderPage("/usage?tab=logs");

    const table = (await screen.findByRole("table")) as HTMLTableElement;
    await waitFor(() => {
      expect(table.tBodies[0].rows).toHaveLength(3);
    });
    expect(within(table).getByText("Header")).toBeTruthy();
    expect(within(table).getByText("Inferred")).toBeTruthy();
    expect(within(table).getByText("Single")).toBeTruthy();

    const firstRow = table.tBodies[0].rows[0] as HTMLElement;
    expect(within(firstRow).getByText("2")).toBeTruthy();
    expect(within(firstRow).getByText("2 models")).toBeTruthy();
    expect(within(firstRow).getByText("1 succeeded · 1 failed")).toBeTruthy();
    expect(within(firstRow).getByText("codex")).toBeTruthy();
    expect(firstRow.querySelector('[data-brand-icon="codex"]')).toBeTruthy();
  });

  it("expands a turn and links calls to request logs", async () => {
    renderPage("/usage?tab=logs");

    const table = (await screen.findByRole("table")) as HTMLTableElement;
    await waitFor(() => {
      expect(table.tBodies[0].rows).toHaveLength(3);
    });
    const firstRow = table.tBodies[0].rows[0] as HTMLElement;
    const expandButton = within(firstRow).getByRole("button", { name: "Expand" });
    expect(expandButton.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(expandButton);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Collapse" }).getAttribute("aria-expanded")).toBe("true");
    });
    expect(screen.getByText("Turn ID")).toBeTruthy();
    expect(screen.getByText("hdr-1")).toBeTruthy();
    const tables = screen.getAllByRole("table");
    expect(tables).toHaveLength(2);
    const callsTable = tables[1] as HTMLTableElement;
    expect(callsTable.tBodies[0].rows).toHaveLength(2);
    expect(within(callsTable).getByText("Internal")).toBeTruthy();
    expect(within(callsTable).getByText("gpt-4o-mini")).toBeTruthy();

    const links = within(callsTable).getAllByRole("link", { name: "View request log" });
    expect(links).toHaveLength(1);
    expect(links[0].getAttribute("href")).toContain("/request-logs?request_log_id=req-log-1");
    expect(links[0].getAttribute("target")).toBe("_blank");
  });

  it("passes filters from URL to the turns query", async () => {
    renderPage("/usage?tab=logs&api_key_id=31&provider_model_id=11");

    await waitFor(() => {
      expect(mockApi.calls.some((path) => path.startsWith("/admin/usage/turns?"))).toBe(true);
    });
    const turnsPath = mockApi.calls.find((path) => path.startsWith("/admin/usage/turns?")) ?? "";
    const params = new URLSearchParams(turnsPath.split("?")[1]);
    expect(params.get("api_key_id")).toBe("31");
    expect(params.get("provider_model_id")).toBe("11");
  });

  it("shows the agents tab and drills into a date series", async () => {
    renderPage("/usage?tab=agents");

    const row = (await screen.findByText("dsh")).closest("tr");
    expect(row).toBeTruthy();
    expect((row as HTMLElement).querySelector('[data-brand-icon="deepseek-harness"]')).toBeTruthy();
    const codexRow = screen.getByText("codex").closest("tr");
    expect((codexRow as HTMLElement).querySelector('[data-brand-icon="codex"]')).toBeTruthy();
    fireEvent.click(within(row as HTMLElement).getByRole("button", { name: "Expand" }));

    await waitFor(() => {
      expect(
        mockApi.calls.some((path) => {
          if (!path.startsWith("/admin/usage/dashboard?")) return false;
          const params = new URL(path, "http://localhost").searchParams;
          return params.get("group_by") === "date" && params.get("agent") === "dsh";
        }),
      ).toBe(true);
    });
  });

  it("selects the model from overview Top 5 via URL filters", async () => {
    renderPage();

    const modelButton = await screen.findByRole("button", { name: /Service A · Mock A/ });
    fireEvent.click(modelButton);

    await waitFor(() => {
      const search = screen.getByTestId("location").textContent ?? "";
      expect(search).toContain("tab=models");
      expect(search).toContain("provider_model_id=11");
      expect(search).toContain("service_model_id=21");
    });
    expect(screen.getByRole("tab", { name: "Models" }).getAttribute("aria-selected")).toBe("true");
  });

  it("aggregates status codes when expanding an endpoint row", async () => {
    renderPage("/usage?tab=endpoints");

    const row = (await screen.findByText("/v1/chat/completions")).closest("tr");
    expect(row).toBeTruthy();
    fireEvent.click(within(row as HTMLElement).getByRole("button", { name: "Expand" }));

    await waitFor(() => {
      const statusCall = mockApi.calls
        .filter((path) => path.startsWith("/admin/usage/dashboard?"))
        .map((path) => new URL(path, "http://localhost").searchParams)
        .find((params) => params.get("group_by") === "status_code");
      expect(statusCall?.get("endpoint")).toBe("/v1/chat/completions");
    });

    const statusList = await screen.findByRole("list", { name: "Status code breakdown" });
    const items = within(statusList).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0].textContent).toContain("500");
    expect(items[0].textContent).toContain("2");
    expect(items[1].textContent).toContain("502");
    expect(items[1].textContent).toContain("1");
  });

  it("labels project usage rows with the project name", async () => {
    renderPage("/usage?tab=users");

    expect(await screen.findByText("beta-project")).toBeTruthy();
    expect(await screen.findByText("alice")).toBeTruthy();
  });
});
