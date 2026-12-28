const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { MeContext } from "@/components/MeContext";
import { todayISO } from "@/lib/format";
import { SummaryPage } from "./SummaryPage";

vi.mock("recharts", () => ({
  ResponsiveContainer: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  LineChart: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  CartesianGrid: () => null,
  Tooltip: () => null,
  XAxis: () => null,
  YAxis: () => null,
  Line: () => null,
}));

const apiMock = vi.hoisted(() => {
  const state = { failGroups: false };

  function user(overrides: Record<string, unknown> = {}) {
    return {
      id: 7,
      username: "alice",
      role: "user",
      group_id: 3,
      enabled: true,
      token_quota_rules: "",
      rpm_limit: 0,
      tpm_limit: 0,
      max_parallel_requests: 0,
      created_at: "2026-01-02T00:00:00Z",
      updated_at: "",
      ...overrides,
    };
  }

  function call(path: string): Promise<unknown> {
    const parsed = new URL(path, "http://localhost");
    if (path === "/admin/users") {
      return Promise.resolve({
        users: [
          user(),
          user({ id: 8, username: "empty-user" }),
        ],
      });
    }
    if (path === "/admin/user-groups") {
      if (state.failGroups) return Promise.reject(new Error("group lookup failed"));
      return Promise.resolve({
        user_groups: [
          {
            id: 3,
            name: "team-a",
            token_quota_rules: '[{"mode":"month","limit":10,"unit":"cost"}]',
            global_token_quota_rules: "",
            created_at: "",
            updated_at: "",
          },
        ],
      });
    }
    if (path === "/admin/settings") {
      return Promise.resolve({
        default_token_quota_rules: "",
        global_token_quota_rules: "",
        global_quota_scope: "site",
        quota_unit: "token",
        platform_currency: "CNY",
        user_key_limit: 0,
      });
    }
    if (parsed.pathname === "/api/user/quota") {
      const userId = Number(parsed.searchParams.get("user_id"));
      if (userId === 8) return Promise.resolve({ user_id: 8, usages: [] });
      return Promise.resolve({
        user_id: 7,
        usages: [
          {
            rule_index: 0,
            mode: "month",
            limit: 10,
            unit: "cost",
            used: "2500000000",
            active: true,
            period_start: 1_700_000_000,
            period_end: 1_800_000_000,
          },
        ],
      });
    }
    if (parsed.pathname === "/api/user/usage/summary") {
      const userId = Number(parsed.searchParams.get("user_id"));
      const groupBy = parsed.searchParams.get("group_by");
      if (userId === 8) {
        return Promise.resolve({
          group_by: groupBy,
          rows: [],
          total_cost_platform_nanos: "0",
          platform_currency: "CNY",
        });
      }
      if (groupBy === "key") {
        return Promise.resolve({
          group_by: "key",
          rows: [
            {
              api_key_id: 31,
              request_count: 3,
              prompt_tokens: 400,
              completion_tokens: 100,
              total_tokens: 500,
              prompt_cache_read_tokens: 100,
              cost_platform_nanos: "2500000000",
            },
            {
              api_key_id: 32,
              request_count: 0,
              total_tokens: 0,
              cost_platform_nanos: "0",
            },
          ],
          total_cost_platform_nanos: "2500000000",
          platform_currency: "CNY",
        });
      }
      if (groupBy === "model") {
        return Promise.resolve({
          group_by: "model",
          rows: [
            {
              provider_model_id: 11,
              service_model_id: 21,
              request_count: 2,
              total_tokens: 300,
              cost_platform_nanos: "2000000000",
            },
            {
              provider_model_id: 12,
              service_model_id: 21,
              request_count: 1,
              total_tokens: 200,
              cost_platform_nanos: "500000000",
            },
          ],
          total_cost_platform_nanos: "2500000000",
          platform_currency: "CNY",
        });
      }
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
    if (path === "/admin/provider-models") {
      return Promise.resolve({
        models: [
          { id: 11, provider: "openai", model_id: "m-a", model_name: "Upstream A" },
          { id: 12, provider: "openai", model_id: "m-b", model_name: "Upstream B" },
        ],
      });
    }
    if (path === "/admin/service-models") {
      return Promise.resolve({
        service_models: [
          { id: 21, name: "svc-a", display_name: "Service A" },
        ],
      });
    }
    if (path === "/admin/keys") {
      return Promise.resolve({
        keys: [
          { id: 31, name: "key-a", user_id: 7 },
          { id: 32, name: "key-a", user_id: 7 },
        ],
      });
    }
    return Promise.resolve({});
  }
  return { call: vi.fn(call), state };
});

vi.mock("@/lib/api", () => ({ api: apiMock.call }));

function renderPage(entry = "/users/7?start=2026-12-01&end=2026-12-07") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ id: 1, username: "admin", role: "admin", group_id: 0, group_name: "" }}>
        <MemoryRouter initialEntries={[entry]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <Routes>
            <Route path="/users/:userId" element={<SummaryPage />} />
          </Routes>
        </MemoryRouter>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

describe("SummaryPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    apiMock.call.mockClear();
    apiMock.state.failGroups = false;
  });

  it("shows the user identity, quota source, and usage metrics", async () => {
    renderPage();

    expect(await screen.findByText("alice")).toBeTruthy();
    expect(screen.queryByText("Token prefix")).toBeNull();
    expect(await screen.findByText(/Group default/)).toBeTruthy();
    expect(await screen.findByText("¥2.50 / ¥10.00")).toBeTruthy();
    expect(screen.getByTestId("summary-cost").textContent).toBe("¥2.50");
    expect(screen.getByTestId("summary-requests").textContent).toBe("3");
    expect(screen.getByTestId("summary-tokens").textContent).toBe("500");
    expect(screen.getByTestId("summary-cache").textContent).toBe("25%");
    const usageCall = apiMock.call.mock.calls.find(([path]) => String(path).startsWith("/api/user/usage/summary"));
    expect(String(usageCall?.[0])).toContain("user_id=7");
    expect(String(usageCall?.[0])).toContain("start=2026-12-01");
    expect(String(usageCall?.[0])).toContain("end=2026-12-07");
  });

  it("disambiguates model rows that share a service model name", async () => {
    renderPage();

    expect(await screen.findByText("Service A · Upstream A")).toBeTruthy();
    expect(await screen.findByText("Service A · Upstream B")).toBeTruthy();
  });

  it("loads the key breakdown when switching tabs", async () => {
    renderPage();

    await screen.findByText("Service A · Upstream A");
    fireEvent.click(screen.getByRole("tab", { name: "By key" }));

    expect(await screen.findByText("key-a (#31)")).toBeTruthy();
    expect(await screen.findByText("key-a (#32)")).toBeTruthy();
    const keyCall = apiMock.call.mock.calls.find(
      ([path]) => String(path).includes("group_by=key") && String(path).includes("user_id=7"),
    );
    expect(keyCall).toBeTruthy();
  });

  it("shows empty metrics and a friendly error when the user does not exist", async () => {
    const { unmount } = renderPage("/users/8?start=2026-12-01&end=2026-12-07");

    expect(await screen.findByText("empty-user")).toBeTruthy();
    expect((await screen.findByTestId("summary-cost")).textContent).toBe("¥0.00");
    expect(screen.getByTestId("summary-requests").textContent).toBe("0");
    expect(screen.getByTestId("summary-cache").textContent).toBe("—");
    expect(await screen.findByText("No periodic quota configured")).toBeTruthy();
    unmount();

    renderPage("/users/999?start=2026-12-01&end=2026-12-07");
    expect(await screen.findByText("User not found")).toBeTruthy();
    expect(screen.queryByTestId("summary-cost")).toBeNull();
  });

  it("rejects an invalid range without querying usage with it", async () => {
    renderPage();
    await screen.findByText("alice");
    await screen.findByTestId("summary-cost");
    const callsBefore = apiMock.call.mock.calls.length;

    fireEvent.change(screen.getByLabelText("Start date"), { target: { value: "2026-12-08" } });

    expect(screen.getByRole("alert").textContent).toContain("Start date must not be after the end date");
    expect(apiMock.call.mock.calls.length).toBe(callsBefore);
  });

  it("falls back to the default range when the URL carries an invalid range", async () => {
    renderPage("/users/7?start=2026-12-08&end=2026-12-01");

    await screen.findByText("alice");
    await screen.findByTestId("summary-cost");

    expect(screen.queryByRole("alert")).toBeNull();
    const usageCall = apiMock.call.mock.calls.find(([path]) => String(path).startsWith("/api/user/usage/summary"));
    const params = new URL(String(usageCall?.[0]), "http://localhost").searchParams;
    expect(params.get("start")).toBe(todayISO(-6));
    expect(params.get("end")).toBe(todayISO());
  });

  it("disables custom quota editing when the inherited source cannot be loaded", async () => {
    apiMock.state.failGroups = true;
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit quota" }));

    expect(await screen.findByText(/inherited quota source is unavailable/)).toBeTruthy();
    expect(screen.getByRole("option", { name: "Custom rules" }).hasAttribute("disabled")).toBe(true);
  });

  it("refetches the user and quota after saving", async () => {
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit quota" }));
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiMock.call.mock.calls.filter(([path]) => path === "/admin/users")).toHaveLength(2);
      expect(
        apiMock.call.mock.calls.filter(([path]) => String(path).startsWith("/api/user/quota?")),
      ).toHaveLength(2);
    });
  });
});
