// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

// jsdom 的 AbortSignal 与 Node undici 的 Request 校验不兼容，测试里剥掉 signal。
vi.hoisted(() => {
  const NativeRequest = globalThis.Request;
  globalThis.Request = class extends NativeRequest {
    constructor(input: RequestInfo | URL, init?: RequestInit) {
      super(input, init?.signal ? { ...init, signal: undefined } : init);
    }
  } as typeof Request;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, configure, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { afterAll, afterEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { clearToken, setToken } from "@/lib/session";

import { routes } from "./router";

// 路由入口测试只关心落点与标题，图表库在 jsdom 下没有尺寸信息，换成最小替身。
vi.mock("recharts", () => ({
  ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  BarChart: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  Bar: () => null,
  CartesianGrid: () => null,
  XAxis: () => null,
  YAxis: () => null,
  Tooltip: () => null,
}));

// 懒加载路由在并发跑全量用例时首次渲染可能超过 1 秒，放宽异步断言等待避免偶发超时。
configure({ asyncUtilTimeout: 3000 });

function jsonResponse(body: unknown) {
  return { ok: true, status: 200, json: async () => body } as Response;
}

interface GatewayState {
  ok: boolean;
  requestLogs: boolean;
}

function versionResponse(requestLogs: boolean) {
  return jsonResponse({
    version: "v0.1.0",
    commit: "unknown",
    build_time: "unknown",
    go_version: "go1.27",
    features: { request_logs: requestLogs },
  });
}

async function renderAt(
  path: string,
  version: GatewayState,
  role: "admin" | "group_admin" | "project_admin" | "user" = "admin",
) {
  window.history.replaceState(null, "", "/ui/");
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === "/api/user/me") {
      return jsonResponse({
        id: 1,
        username: role,
        email: `${role}@example.com`,
        role,
        csrf_token: "csrf-test",
        group_id: 0,
        group_name: "",
      });
    }
    if (url === "/version") {
      if (!version.ok) {
        return { ok: false, status: 500, json: async () => ({}) } as Response;
      }
      return versionResponse(version.requestLogs);
    }
    if (url.startsWith("/admin/request-logs")) {
      return jsonResponse({ logs: [], total: 0, page: 1, page_size: 20 });
    }
    if (url.startsWith("/admin/audit-logs")) {
      return jsonResponse({ logs: [], total: 0, page: 1, page_size: 20 });
    }
    if (url === "/admin/keys") return jsonResponse({ keys: [] });
    if (url === "/admin/settings") return jsonResponse({ platform_currency: "CNY", quota_unit: "token" });
    if (url === "/admin/provider-models") return jsonResponse({ models: [] });
    if (url === "/admin/service-models") return jsonResponse({ service_models: [] });
    if (url === "/admin/users") return jsonResponse({ users: [] });
    if (url === "/admin/projects") return jsonResponse({ projects: [] });
    if (url === "/api/user/projects") {
      return jsonResponse({
        projects: [
          {
            id: 7,
            name: "proj-a",
            group_id: 2,
            group_name: "team-b",
            enabled: true,
            token_quota_rules: "",
            rpm_limit: 0,
            tpm_limit: 0,
            max_parallel_requests: 0,
            allowed_model_ids: [],
            created_at: "",
            updated_at: "",
          },
        ],
      });
    }
    if (url.startsWith("/api/user/keys")) return jsonResponse({ keys: [] });
    if (url.startsWith("/api/user/models")) return jsonResponse({ service_models: [] });
    if (url.startsWith("/api/user/usage/summary")) {
      return jsonResponse({ group_by: "date", rows: [], total_cost_platform_nanos: "0", platform_currency: "CNY" });
    }
    if (url.startsWith("/api/user/usage/dashboard")) {
      return jsonResponse({
        group_by: "agent",
        rows: [],
        totals: {
          request_count: 0,
          prompt_tokens: 0,
          completion_tokens: 0,
          total_tokens: 0,
          cost_platform_nanos: "0",
        },
        platform_currency: "CNY",
      });
    }
    if (url.startsWith("/api/user/usage/logs")) {
      return jsonResponse({ logs: [], total: 0, page: 1, page_size: 20 });
    }
    if (url.startsWith("/api/user/quota")) return jsonResponse({ user_id: 1, usages: [] });
    if (url.startsWith("/api/user/notifications")) {
      return jsonResponse({
        notifications: [],
        total: 0,
        unread_count: 0,
        page: 1,
        page_size: 20,
      });
    }
    if (url.startsWith("/admin/usage/summary")) return jsonResponse({ rows: [] });
    if (url.startsWith("/admin/usage/dashboard")) return jsonResponse({ rows: [] });
    return jsonResponse({});
  });
  vi.stubGlobal("fetch", fetchMock);
  const router = createMemoryRouter(routes, {
    initialEntries: [path],
    future: { v7_relativeSplatPath: true },
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { fetchMock, version, router };
}

describe("request logs feature gate", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    clearToken();
    setLang("system");
  });

  it("shows a disabled notice and never calls the admin endpoint when the feature is off", async () => {
    setLang("en");
    setToken("test-token");
    const { fetchMock } = await renderAt("/request-logs", { ok: true, requestLogs: false });

    expect(await screen.findByText("Request logs are not enabled")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "LLM request logs" })).toBeNull();
    expect(screen.queryByText("Not Found")).toBeNull();
    expect(fetchMock.mock.calls.some(([url]) => String(url).startsWith("/admin/request-logs"))).toBe(
      false,
    );
  });

  it("renders the request logs page and menu entry when the feature is on", async () => {
    setLang("en");
    setToken("test-token");
    const { fetchMock } = await renderAt("/request-logs", { ok: true, requestLogs: true });

    expect(await screen.findByRole("heading", { name: "LLM request logs" })).toBeTruthy();
    expect(await screen.findByRole("link", { name: "LLM request logs" })).toBeTruthy();
    await waitFor(() => {
      expect(
        fetchMock.mock.calls.some(([url]) => String(url).startsWith("/admin/request-logs?")),
      ).toBe(true);
    });
  });

  it("updates the menu and page after a failed version check is retried", async () => {
    setLang("en");
    setToken("test-token");
    const { fetchMock, version } = await renderAt("/request-logs", {
      ok: false,
      requestLogs: false,
    });

    expect(await screen.findByText("Request logs are not enabled")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "LLM request logs" })).toBeNull();
    expect(
      fetchMock.mock.calls.some(([url]) => String(url).startsWith("/admin/request-logs")),
    ).toBe(false);

    version.ok = true;
    version.requestLogs = true;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(screen.queryByText("Request logs are not enabled")).toBeNull();
    });
    expect(await screen.findByRole("link", { name: "LLM request logs" })).toBeTruthy();
    await waitFor(() => {
      expect(
        fetchMock.mock.calls.some(([url]) => String(url).startsWith("/admin/request-logs?")),
      ).toBe(true);
    });
  });

  it("keeps a group_admin on the access routes", async () => {
    setLang("en");
    setToken("test-token");
    const { fetchMock, router } = await renderAt(
      "/settings",
      { ok: true, requestLogs: true },
      "group_admin",
    );

    await waitFor(() => expect(router.state.location.pathname).toBe("/groups"));
    const aside = document.querySelector("aside");
    expect(aside).not.toBeNull();
    await waitFor(() => {
      expect(aside?.querySelectorAll("nav a")).toHaveLength(5);
    });
    expect(screen.getByRole("link", { name: "Quota requests" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Settings" })).toBeNull();
    expect(fetchMock.mock.calls.some(([url]) => String(url) === "/admin/settings")).toBe(false);
  });

  it("renders the quota requests page for an admin identity", async () => {
    setLang("en");
    setToken("test-token");
    const { fetchMock } = await renderAt("/quota-requests", { ok: true, requestLogs: false }, "admin");

    expect(await screen.findByRole("heading", { name: "Quota requests" })).toBeTruthy();
    expect(
      fetchMock.mock.calls.some(([url]) => String(url) === "/admin/quota-requests"),
    ).toBe(true);
  });

  it("lets an admin open the audit logs page while request logs are disabled", async () => {
    setLang("en");
    setToken("test-token");
    const { fetchMock } = await renderAt("/audit-logs", { ok: true, requestLogs: false });

    expect(await screen.findByRole("heading", { name: "Audit logs" })).toBeTruthy();
    expect(await screen.findByRole("link", { name: "Audit logs" })).toBeTruthy();
    await waitFor(() => {
      expect(document.title).toBe("Audit logs · AIGate Console");
    });
    await waitFor(() => {
      expect(
        fetchMock.mock.calls.some(([url]) => String(url).startsWith("/admin/audit-logs?")),
      ).toBe(true);
    });
  });

  it("redirects a group_admin away from audit logs without exposing the link", async () => {
    setLang("en");
    setToken("test-token");
    const { router } = await renderAt(
      "/audit-logs",
      { ok: true, requestLogs: true },
      "group_admin",
    );

    await waitFor(() => expect(router.state.location.pathname).toBe("/groups"));
    expect(screen.queryByRole("link", { name: "Audit logs" })).toBeNull();
  });

  it("renders admin pages for an admin identity", async () => {
    setLang("en");
    setToken("test-token");
    await renderAt("/keys", { ok: true, requestLogs: false }, "admin");

    expect(await screen.findByRole("heading", { name: "Keys" })).toBeTruthy();
  });

  it("sends personal users from the dashboard root to /my with personal navigation", async () => {
    setLang("en");
    setToken("user-token");
    const { router } = await renderAt("/", { ok: true, requestLogs: false }, "user");

    expect(await screen.findByRole("heading", { name: "My dashboard" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my");
    const overview = screen.getByRole("link", { name: "Overview" });
    expect(overview.getAttribute("href")).toBe("/my");
    expect(screen.getByRole("link", { name: "My keys" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Users" })).toBeNull();

    fireEvent.click(screen.getByRole("link", { name: "My keys" }));
    expect(await screen.findByRole("heading", { name: "My keys" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my/keys");
  });

  it("lets a project_admin enter the personal keys workspace with managed projects navigation", async () => {
    setLang("en");
    setToken("project-token");
    const { router } = await renderAt("/my/keys", { ok: true, requestLogs: false }, "project_admin");

    expect(await screen.findByRole("heading", { name: "My keys" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my/keys");
    expect(await screen.findByRole("link", { name: "My projects" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Users" })).toBeNull();
  });

  it("lets a project_admin open the managed projects page", async () => {
    setLang("en");
    setToken("project-token");
    const { router } = await renderAt(
      "/my/projects",
      { ok: true, requestLogs: false },
      "project_admin",
    );

    expect(await screen.findByRole("heading", { name: "My projects" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my/projects");
    expect(await screen.findByRole("link", { name: "proj-a" })).toBeTruthy();
  });

  it("redirects a project_admin away from admin routes to /my", async () => {
    setLang("en");
    setToken("project-token");
    const { router } = await renderAt("/keys", { ok: true, requestLogs: false }, "project_admin");

    expect(await screen.findByRole("heading", { name: "My dashboard" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my");
  });

  it("redirects personal users away from admin routes to /my", async () => {
    setLang("en");
    setToken("user-token");
    const { router } = await renderAt("/keys", { ok: true, requestLogs: false }, "user");

    expect(await screen.findByRole("heading", { name: "My dashboard" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my");
  });

  it.each(["/my", "/my/keys"])("redirects admins away from %s to the dashboard root", async (path) => {
    setLang("en");
    setToken("test-token");
    const { router } = await renderAt(path, { ok: true, requestLogs: false }, "admin");

    expect(await screen.findByRole("heading", { name: "Overview" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/");
  });

  it("lets an admin open the notifications page directly", async () => {
    setLang("en");
    setToken("test-token");
    const { router } = await renderAt("/my/notifications", { ok: true, requestLogs: false }, "admin");

    expect(await screen.findByRole("heading", { name: "My notifications" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my/notifications");
    expect(screen.queryByRole("link", { name: "My notifications" })).toBeNull();
  });

  it("keeps a group_admin on the notifications page instead of redirecting to the console home", async () => {
    setLang("en");
    setToken("test-token");
    const { router } = await renderAt(
      "/my/notifications",
      { ok: true, requestLogs: false },
      "group_admin",
    );

    expect(await screen.findByRole("heading", { name: "My notifications" })).toBeTruthy();
    expect(router.state.location.pathname).toBe("/my/notifications");
  });

  it.each(["user", "project_admin"] as const)(
    "lets a %s reach the notifications page",
    async (role) => {
      setLang("en");
      setToken("test-token");
      const { router } = await renderAt(
        "/my/notifications",
        { ok: true, requestLogs: false },
        role,
      );

      expect(await screen.findByRole("heading", { name: "My notifications" })).toBeTruthy();
      expect(router.state.location.pathname).toBe("/my/notifications");
    },
  );
});
