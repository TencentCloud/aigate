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
import { api } from "@/lib/api";
import { MeContext } from "@/components/MeContext";

import { ProjectSummaryPage } from "./SummaryPage";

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
  const state = { failProjects: false, projectQuotaRules: "" };

  function project(overrides: Record<string, unknown> = {}) {
    return {
      id: 7,
      name: "proj-a",
      group_id: 3,
      enabled: true,
      token_quota_rules: state.projectQuotaRules,
      rpm_limit: 5,
      tpm_limit: 10,
      max_parallel_requests: 2,
      created_at: "2026-01-02T00:00:00Z",
      updated_at: "",
      ...overrides,
    };
  }

  function call(path: string): Promise<unknown> {
    const parsed = new URL(path, "http://localhost");
    if (path === "/admin/projects") {
      if (state.failProjects) return Promise.reject(new Error("project lookup failed"));
      return Promise.resolve({ projects: [project()] });
    }
    if (path === "/admin/user-groups") {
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
      return Promise.resolve({
        group_by: parsed.searchParams.get("group_by"),
        rows: [],
        total_cost_platform_nanos: "0",
        platform_currency: "CNY",
      });
    }
    return Promise.resolve({});
  }
  return { call: vi.fn(call), state };
});

vi.mock("@/lib/api", () => ({ api: apiMock.call }));

function renderPage(entry = "/projects/7") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ id: 1, username: "admin", role: "admin", group_id: 0, group_name: "" }}>
        <MemoryRouter initialEntries={[entry]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <Routes>
            <Route path="/projects/:projectId" element={<ProjectSummaryPage />} />
          </Routes>
        </MemoryRouter>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

function quotaOrUsageCalls() {
  return vi.mocked(api).mock.calls.filter(
    ([path]) => String(path).startsWith("/api/user/quota") || String(path).startsWith("/api/user/usage/summary"),
  );
}

describe("ProjectSummaryPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    apiMock.state.failProjects = false;
    apiMock.state.projectQuotaRules = "";
  });

  it("renders the project identity, group, and project copy", async () => {
    renderPage();

    expect(await screen.findByText("proj-a")).toBeTruthy();
    expect(screen.getByText("Enabled")).toBeTruthy();
    expect(await screen.findByText(/team-a/)).toBeTruthy();
    expect(screen.queryByText("Token prefix")).toBeNull();
    expect(screen.queryByText("Personal rules")).toBeNull();
  });

  it("labels the quota section with project wording and source", async () => {
    apiMock.state.projectQuotaRules = '[{"mode":"month","limit":10,"unit":"cost"}]';
    renderPage();

    expect(await screen.findByText("Project rate limits")).toBeTruthy();
    expect(await screen.findByText(/Project rules/)).toBeTruthy();
    expect(screen.queryByText("Personal rules")).toBeNull();
  });

  it("saves quota updates through the projects endpoint with the exact body", async () => {
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit quota" }));
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api).mock.calls.some(([path, init]) => path === "/admin/projects/7" && init?.method === "PUT")).toBe(true);
    });
    const putCall = vi.mocked(api).mock.calls.find(
      ([path, init]) => path === "/admin/projects/7" && init?.method === "PUT",
    );
    expect(JSON.parse(String(putCall?.[1]?.body))).toEqual({
      token_quota_rules: "",
      rpm_limit: 5,
      tpm_limit: 10,
      max_parallel_requests: 2,
    });
  });

  it("shows a not-found link for invalid and missing project ids without querying quota", async () => {
    const { unmount } = renderPage("/projects/abc");

    expect(await screen.findByText("Project not found")).toBeTruthy();
    const invalidLink = screen.getByRole("link", { name: /Back to projects/ });
    expect(invalidLink.getAttribute("href")).toBe("/projects");
    expect(quotaOrUsageCalls()).toHaveLength(0);
    unmount();

    vi.mocked(api).mockClear();
    renderPage("/projects/99");

    expect(await screen.findByText("Project not found")).toBeTruthy();
    const missingLink = screen.getByRole("link", { name: /Back to projects/ });
    expect(missingLink.getAttribute("href")).toBe("/projects");
    expect(quotaOrUsageCalls()).toHaveLength(0);
  });

  it("renders a retryable error when the projects lookup fails", async () => {
    apiMock.state.failProjects = true;
    renderPage();

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("project lookup failed");
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
  });
});
