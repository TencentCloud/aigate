// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到开发构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { MeContext } from "@/components/MeContext";
import { api } from "@/lib/api";
import { formatDate } from "@/lib/format";

import { GroupSummaryPage } from "./SummaryPage";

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
  const state = {
    failPut: false,
    groups: [
      {
        id: 2,
        name: "platform",
        parent_group_id: 0,
        token_quota_rules: "",
        global_token_quota_rules: "",
        rpm_limit: 0,
        tpm_limit: 0,
        max_parallel_requests: 0,
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "",
      },
      {
        id: 7,
        name: "team-a",
        parent_group_id: 2,
        token_quota_rules: '[{"mode":"month","limit":10,"unit":"cost"}]',
        global_token_quota_rules: '[{"mode":"day","limit":100}]',
        rpm_limit: 5,
        tpm_limit: 10,
        max_parallel_requests: 2,
        created_at: "2026-01-02T00:00:00Z",
        updated_at: "",
      },
    ],
  };

  function call(path: string, init?: RequestInit): Promise<unknown> {
    const parsed = new URL(path, "http://localhost");
    if (parsed.pathname === "/admin/user-groups" && (!init?.method || init.method === "GET")) {
      return Promise.resolve({ user_groups: state.groups });
    }
    if (parsed.pathname === "/admin/user-groups/7/quota") {
      return Promise.resolve({
        group_id: 7,
        usages: [
          {
            rule_index: 0,
            mode: "day",
            limit: 100,
            unit: "token",
            used: "10",
            active: true,
            period_start: 1_700_000_000,
            period_end: 1_800_000_000,
          },
        ],
      });
    }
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
    if (parsed.pathname === "/admin/usage/summary") {
      return Promise.resolve({
        group_by: parsed.searchParams.get("group_by"),
        rows: [],
        total_cost_platform_nanos: "0",
        platform_currency: "CNY",
      });
    }
    if (parsed.pathname === "/admin/user-groups/7" && init?.method === "PUT") {
      if (state.failPut) return Promise.reject(new Error("quota save failed"));
      return Promise.resolve({ id: 7 });
    }
    return Promise.resolve({});
  }
  return { call: vi.fn(call), state };
});

vi.mock("@/lib/api", () => ({ api: apiMock.call }));

function renderPage(entry = "/groups/7", role: "admin" | "group_admin" = "admin") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ id: 1, username: "admin", role, group_id: 0, group_name: "" }}>
        <MemoryRouter
          initialEntries={[entry]}
          future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
        >
          <Routes>
            <Route path="/groups/:groupId" element={<GroupSummaryPage />} />
          </Routes>
        </MemoryRouter>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

function usageCalls() {
  return vi
    .mocked(api)
    .mock.calls.filter(([path]) => String(path).startsWith("/admin/usage/summary"))
    .map(([path]) => new URL(String(path), "http://localhost"));
}

function quotaCalls() {
  return vi.mocked(api).mock.calls.filter(([path]) => String(path).endsWith("/quota"));
}

describe("GroupSummaryPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    apiMock.state.failPut = false;
  });

  it("renders the group identity, parent link, and creation time without status badges", async () => {
    renderPage();

    expect(await screen.findByRole("heading", { name: "team-a" })).toBeTruthy();
    const parentLink = screen.getByRole("link", { name: "platform" });
    expect(parentLink.getAttribute("href")).toBe("/groups/2");
    expect(screen.getByText(/Created/).textContent).toContain(formatDate("2026-01-02T00:00:00Z"));
    expect(screen.queryByText("Enabled")).toBeNull();
  });

  it("defaults to the subtree scope and switches scopes while preserving the range and tab", async () => {
    renderPage("/groups/7?start=2026-12-01&end=2026-12-07&tab=key");

    await screen.findByRole("heading", { name: "team-a" });
    const subtreeButton = screen.getByRole("button", { name: "Including subgroups" });
    const directButton = screen.getByRole("button", { name: "This group" });
    expect(subtreeButton.getAttribute("aria-pressed")).toBe("true");
    expect(directButton.getAttribute("aria-pressed")).toBe("false");

    await waitFor(() => {
      expect(
        usageCalls().some(
          (url) =>
            url.searchParams.get("group_id") === "7" &&
            url.searchParams.get("include_descendants") === "true" &&
            url.searchParams.get("group_by") === "key",
        ),
      ).toBe(true);
    });

    fireEvent.click(directButton);
    await waitFor(() => {
      expect(directButton.getAttribute("aria-pressed")).toBe("true");
      expect(
        usageCalls().some(
          (url) =>
            url.searchParams.get("group_id") === "7" &&
            !url.searchParams.has("include_descendants") &&
            url.searchParams.get("group_by") === "key" &&
            url.searchParams.get("start") === "2026-12-01" &&
            url.searchParams.get("end") === "2026-12-07",
        ),
      ).toBe(true);
    });

    const subtreeCallsBefore = usageCalls().filter(
      (url) => url.searchParams.get("include_descendants") === "true",
    ).length;
    fireEvent.click(subtreeButton);
    await waitFor(() => {
      expect(subtreeButton.getAttribute("aria-pressed")).toBe("true");
      expect(
        usageCalls().filter((url) => url.searchParams.get("include_descendants") === "true").length,
      ).toBeGreaterThan(subtreeCallsBefore);
    });
  });

  it("shows shared quota usage and saves the five quota fields", async () => {
    renderPage();

    expect(await screen.findByText("10 / 100")).toBeTruthy();
    expect(screen.getByText("Member default policy")).toBeTruthy();
    const quotaCallsBefore = quotaCalls().length;

    fireEvent.click(await screen.findByRole("button", { name: "Edit quota" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit quota" });
    fireEvent.change(within(drawer).getByLabelText("RPM"), { target: { value: "9" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(
        vi.mocked(api).mock.calls.some(
          ([path, init]) => path === "/admin/user-groups/7" && init?.method === "PUT",
        ),
      ).toBe(true);
    });
    const putCall = vi
      .mocked(api)
      .mock.calls.find(([path, init]) => path === "/admin/user-groups/7" && init?.method === "PUT");
    const body = JSON.parse(String(putCall?.[1]?.body));
    expect(Object.keys(body).sort()).toEqual([
      "global_token_quota_rules",
      "max_parallel_requests",
      "rpm_limit",
      "token_quota_rules",
      "tpm_limit",
    ]);
    expect(body).toEqual({
      global_token_quota_rules: '[{"mode":"day","limit":100}]',
      token_quota_rules: '[{"mode":"month","limit":10,"unit":"cost"}]',
      rpm_limit: 9,
      tpm_limit: 10,
      max_parallel_requests: 2,
    });
    await waitFor(() => {
      expect(quotaCalls().length).toBeGreaterThan(quotaCallsBefore);
    });
  });

  it("shows the save error inside the drawer", async () => {
    apiMock.state.failPut = true;
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit quota" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit quota" });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    expect((await within(drawer).findByRole("alert")).textContent).toContain("quota save failed");
  });

  it("shows a not-found link for invalid and missing group ids without querying quota", async () => {
    const { unmount } = renderPage("/groups/abc");

    expect(await screen.findByText("Group not found")).toBeTruthy();
    const invalidLink = screen.getByRole("link", { name: /Back to groups/ });
    expect(invalidLink.getAttribute("href")).toBe("/groups");
    expect(quotaCalls()).toHaveLength(0);
    unmount();

    vi.mocked(api).mockClear();
    renderPage("/groups/99");

    expect(await screen.findByText("Group not found")).toBeTruthy();
    const missingLink = screen.getByRole("link", { name: /Back to groups/ });
    expect(missingLink.getAttribute("href")).toBe("/groups");
    expect(quotaCalls()).toHaveLength(0);
  });

  it("skips admin-only usage and settings queries for group admins", async () => {
    renderPage("/groups/7", "group_admin");

    expect(await screen.findByRole("heading", { name: "team-a" })).toBeTruthy();
    expect(await screen.findByText("Usage statistics are visible to admins only.")).toBeTruthy();
    const paths = vi.mocked(api).mock.calls.map(([path]) => String(path));
    expect(paths).not.toContain("/admin/settings");
    expect(paths.some((path) => path.startsWith("/admin/usage/summary"))).toBe(false);
    expect(quotaCalls().length).toBeGreaterThan(0);
  });
});
