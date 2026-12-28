// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { MyProjectPage } from "./project";

const managedProject = {
  id: 7,
  name: "proj-a",
  group_id: 2,
  group_name: "team-b",
  enabled: true,
  token_quota_rules: "[]",
  rpm_limit: 5,
  tpm_limit: 10,
  max_parallel_requests: 2,
  allowed_model_ids: [11],
  created_at: "",
  updated_at: "",
};

const keyRow = {
  id: 5,
  name: "studio-key",
  user_id: 7,
  group_id: 2,
  proxy_token_prefix: "sk-ag-abc",
  max_tokens: 1000,
  token_quota_rules: "",
  enabled: true,
  bindings: [{ service_model_id: 11, name: "chat-model" }],
};

const usageSummary = {
  group_by: "date",
  rows: [
    {
      date: "2026-12-24",
      prompt_tokens: 100,
      completion_tokens: 50,
      total_tokens: 150,
      prompt_cache_read_tokens: 0,
      prompt_cache_write_tokens: 0,
      request_count: 2,
      cost_vendor_nanos: "0",
      cost_platform_nanos: "1500000000",
    },
  ],
  total_cost_platform_nanos: "1500000000",
  platform_currency: "CNY",
};

const usageLogs = {
  logs: [
    {
      id: 9,
      api_key_id: 5,
      user_id: 7,
      group_id: 2,
      service_model_id: 11,
      service_model_name: "gpt-5-mini",
      agent: "codex",
      prompt_tokens: 100,
      completion_tokens: 50,
      total_tokens: 150,
      prompt_cache_read_tokens: 0,
      prompt_cache_write_tokens: 0,
      status_code: 200,
      latency: 120,
      currency: "CNY",
      cost_platform_nanos: "1500000000",
      created_at: "2026-12-24T08:00:00Z",
    },
  ],
  total: 1,
  page: 1,
  page_size: 20,
};

const quota = {
  user_id: 7,
  usages: [
    {
      rule_index: 0,
      mode: "day",
      limit: 1000,
      unit: "token",
      used: "250",
      active: true,
      period_start: 1766505600,
      period_end: 1766592000,
    },
  ],
};

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    const { pathname } = new URL(path, "http://localhost");
    if (pathname === "/api/user/projects") return Promise.resolve({ projects: [managedProject] });
    if (pathname === "/api/user/keys") return Promise.resolve({ keys: [keyRow] });
    if (pathname === "/api/user/models") {
      return Promise.resolve({ service_models: [{ id: 11, name: "chat-model" }] });
    }
    if (pathname === "/api/user/usage/summary") return Promise.resolve(usageSummary);
    if (pathname === "/api/user/usage/logs") return Promise.resolve(usageLogs);
    if (pathname === "/api/user/quota") return Promise.resolve(quota);
    return Promise.resolve({});
  }),
}));

function renderPage(entry = "/my/projects/7") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter
        initialEntries={[entry]}
        future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
      >
        <Routes>
          <Route path="/my/projects/:projectId" element={<MyProjectPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("MyProjectPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
  });

  it("shows read-only project information and reuses personal key, usage and quota views", async () => {
    renderPage();

    expect(await screen.findByRole("heading", { name: "proj-a" })).toBeTruthy();
    expect(await screen.findByRole("heading", { name: "Project information" })).toBeTruthy();
    const info = screen.getByTestId("my-project-info");
    expect(within(info).getByText("team-b")).toBeTruthy();
    expect(within(info).getByText("Enabled")).toBeTruthy();
    expect(within(info).getByText("5")).toBeTruthy();
    expect(within(info).getByText("10")).toBeTruthy();
    expect(within(info).getByText("2")).toBeTruthy();
    expect(within(info).getByText("[]")).toBeTruthy();
    expect(screen.getAllByText("chat-model").length).toBeGreaterThan(0);
    expect(await screen.findByText("studio-key")).toBeTruthy();
    expect(await screen.findByText("2026-12-24")).toBeTruthy();
    expect(await screen.findByText("250 / 1,000")).toBeTruthy();
  });

  it("sends project_id on every project-scoped personal API request", async () => {
    renderPage();

    await screen.findByText("250 / 1,000");
    const paths = vi.mocked(api).mock.calls.map(([path]) => String(path));
    expect(paths).toContain("/api/user/projects");
    expect(paths).toContain("/api/user/keys?project_id=7");
    expect(paths).toContain("/api/user/models?project_id=7");
    expect(paths).toContain("/api/user/usage/summary?group_by=date&project_id=7");
    expect(paths).toContain("/api/user/usage/logs?page=1&page_size=20&project_id=7");
    expect(paths).toContain("/api/user/quota?project_id=7");
    for (const path of paths) {
      expect(path.startsWith("/api/user/")).toBe(true);
      if (path === "/api/user/projects") continue;
      expect(new URL(path, "http://localhost").searchParams.get("project_id")).toBe("7");
    }
  });

  it("shows a not-found state when the project is not assigned to the viewer", async () => {
    renderPage("/my/projects/99");

    expect(await screen.findByRole("heading", { name: "Project not found" })).toBeTruthy();
    expect(screen.getByRole("link", { name: /Back to my projects/ }).getAttribute("href")).toBe(
      "/my/projects",
    );
    await waitFor(() => {
      expect(vi.mocked(api).mock.calls.map(([path]) => String(path))).toEqual(["/api/user/projects"]);
    });
  });
});
