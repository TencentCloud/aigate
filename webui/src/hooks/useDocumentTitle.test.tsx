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

import "@testing-library/jest-dom/vitest";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { createMemoryRouter, MemoryRouter, Route, RouterProvider, Routes } from "react-router-dom";
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AppLayout } from "@/components/AppLayout";
import { setLang, translate } from "@/i18n";
import { clearToken, setToken } from "@/lib/session";

import { routes } from "../router";
import { titleKeyForPath } from "./useDocumentTitle";

function expectedTitle(lang: "en" | "zh-CN", key: Parameters<typeof translate>[1]) {
  return `${translate(lang, key)} · ${translate(lang, "app.name")}`;
}

function renderAppLayout(path: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter
        initialEntries={[path]}
        future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
      >
        <Routes>
          <Route element={<AppLayout />}>
            <Route path="*" element={<div>content</div>} />
          </Route>
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("titleKeyForPath", () => {
  it.each([
    ["/", "nav.dashboard"],
    ["/usage", "nav.usage"],
    ["/request-logs", "nav.requestLogs"],
    ["/audit-logs", "nav.auditLogs"],
    ["/providers", "nav.providers"],
    ["/credentials", "nav.credentials"],
    ["/service-models", "nav.serviceModels"],
    ["/mcp", "nav.mcp"],
    ["/agents", "nav.agents"],
    ["/agent-context", "nav.agentContext"],
    ["/keys", "nav.keys"],
    ["/users", "nav.users"],
    ["/users/u-1", "nav.users"],
    ["/projects", "nav.projects"],
    ["/projects/p-1", "nav.projects"],
    ["/groups", "nav.groups"],
    ["/quota-requests", "nav.quotaRequests"],
    ["/guardrails", "nav.guardrails"],
    ["/billing-calendar", "nav.billingCalendar"],
    ["/currency-rates", "nav.currencyRates"],
    ["/budget-usage", "nav.budgetUsage"],
    ["/finops", "nav.finops"],
    ["/settings", "nav.settings"],
    ["/webhooks", "nav.webhooks"],
    ["/import", "nav.import"],
    ["/my/keys", "nav.myKeys"],
    ["/my/usage", "nav.myUsage"],
    ["/my/quota", "nav.myQuota"],
    ["/my/notifications", "nav.myNotifications"],
    ["/my/profile", "nav.myProfile"],
    ["/my/projects", "nav.myProjects"],
    ["/my/projects/p-1", "nav.myProjects"],
    ["/my", "nav.myDashboard"],
    ["/usage/", "nav.usage"],
    ["/unknown", null],
    ["/toString", null],
  ])("maps %s to the matching nav key", (path, key) => {
    expect(titleKeyForPath(path)).toBe(key);
  });
});

describe("document title", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    localStorage.clear();
    setToken("test-token");
    setLang("en");
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === "/api/user/me") {
          return {
            ok: true,
            status: 200,
            json: async () => ({
              id: 1,
              username: "tester",
              role: "admin",
              group_id: 0,
              group_name: "",
            }),
          };
        }
        return { ok: false };
      }),
    );
  });

  afterEach(() => {
    cleanup();
    clearToken();
    vi.unstubAllGlobals();
    setLang("system");
  });

  it("updates when navigating and when the language changes", async () => {
    const view = renderAppLayout("/usage");
    expect(document.title).toBe(expectedTitle("en", "nav.usage"));

    act(() => setLang("zh-CN"));
    expect(document.title).toBe(expectedTitle("zh-CN", "nav.usage"));

    act(() => setLang("en"));
    await waitFor(() => {
      expect(view.getByRole("link", { name: translate("en", "nav.users") })).toBeTruthy();
    });
    fireEvent.click(view.getByRole("link", { name: translate("en", "nav.users") }));
    await waitFor(() => {
      expect(document.title).toBe(expectedTitle("en", "nav.users"));
    });
  });

  it("uses the detail page's list title and falls back to the app name when unknown", () => {
    const detail = renderAppLayout("/users/u-1");
    expect(document.title).toBe(expectedTitle("en", "nav.users"));
    detail.unmount();

    const unknown = renderAppLayout("/not-a-page");
    expect(document.title).toBe(translate("en", "app.name"));
    act(() => setLang("zh-CN"));
    expect(document.title).toBe(translate("zh-CN", "app.name"));
    unknown.unmount();
  });

  it("uses the finops title for the showback page", () => {
    const view = renderAppLayout("/finops");
    expect(document.title).toBe(expectedTitle("en", "nav.finops"));
    view.unmount();
  });

  it("uses the notifications title for the notifications page", () => {
    const view = renderAppLayout("/my/notifications");
    expect(document.title).toBe(expectedTitle("en", "nav.myNotifications"));
    view.unmount();
  });

  it("resets to the app name when leaving the layout and on the login route", () => {
    const layout = renderAppLayout("/usage");
    expect(document.title).toBe(expectedTitle("en", "nav.usage"));
    layout.unmount();
    expect(document.title).toBe(translate("en", "app.name"));

    const router = createMemoryRouter(routes, {
      initialEntries: ["/login"],
      future: { v7_relativeSplatPath: true },
    });
    render(<RouterProvider router={router} />);
    expect(document.title).toBe(translate("en", "app.name"));
    act(() => setLang("zh-CN"));
    expect(document.title).toBe(translate("zh-CN", "app.name"));
  });
});
