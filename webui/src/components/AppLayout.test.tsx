// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, afterEach, describe, expect, it, vi } from "vitest";

import { setLang, translate } from "@/i18n";
import { clearToken, setToken } from "@/lib/session";

import { AppLayout } from "./AppLayout";

function expectClasses(el: Element | null, classes: string[]) {
  expect(el).not.toBeNull();
  for (const name of classes) {
    expect(el?.classList.contains(name)).toBe(true);
  }
}

function mockFetch(role = "admin", unreadCount = 0) {
  return vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === "/api/user/me") {
      return {
        ok: true,
        json: async () => ({
          id: 1,
          username: "tester",
          role,
          group_id: 0,
          group_name: "",
        }),
      };
    }
    if (url === "/api/user/notifications?status=unread&page_size=1") {
      return {
        ok: true,
        json: async () => ({
          notifications: [],
          total: 0,
          unread_count: unreadCount,
          page: 1,
          page_size: 1,
        }),
      };
    }
    return {
      ok: true,
      json: async () => ({
        version: "v0.1.0",
        commit: "[REDACTED]",
        build_time: "unknown",
        started_at: "unknown",
        go_version: "go1.27",
        dirty: false,
      }),
    };
  });
}

function renderLayout() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter
        initialEntries={["/"]}
        future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
      >
        <Routes>
          <Route element={<AppLayout />}>
            <Route index element={<div>content</div>} />
            <Route path="my/notifications" element={<div>notifications page</div>} />
          </Route>
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AppLayout", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  afterEach(() => {
    localStorage.clear();
    clearToken();
    setLang("system");
    vi.unstubAllGlobals();
  });

  it("keeps all sidebar entries in one scrollable nav with the build badge outside it", async () => {
    setToken("test-token");
    vi.stubGlobal("fetch", mockFetch());

    const { container } = renderLayout();
    await waitFor(() => {
      expect(container.querySelectorAll("aside nav a")).toHaveLength(23);
    });
    const nav = container.querySelector("aside nav");
    expectClasses(nav, ["min-h-0", "flex-1", "overflow-y-auto"]);
    expect(nav?.querySelectorAll("a")).toHaveLength(23);

    await waitFor(() => {
      expect(container.querySelector('[data-testid="build-info"]')).not.toBeNull();
    });
    const badge = container.querySelector('[data-testid="build-info"]');
    expect(badge).not.toBeNull();
    expect(nav?.contains(badge)).toBe(false);
    expectClasses(badge?.parentElement ?? null, ["shrink-0"]);
  });

  it("keeps the collapsed icon rail scrollable without a footer", async () => {
    localStorage.setItem("aigate.ui.sidebar", "collapsed");
    setToken("test-token");
    vi.stubGlobal("fetch", mockFetch());

    const { container } = renderLayout();
    const aside = container.querySelector("aside");
    expectClasses(aside, ["w-14"]);
    const nav = aside?.querySelector("nav") ?? null;
    expectClasses(nav, ["min-h-0", "flex-1", "overflow-y-auto"]);
    expect(nav?.querySelectorAll("a")).toHaveLength(23);
    expect(container.querySelector('[data-testid="build-info"]')).toBeNull();
  });

  it("shows the unread badge and opens the notifications page from the bell", async () => {
    setLang("en");
    setToken("test-token");
    vi.stubGlobal("fetch", mockFetch("admin", 3));

    renderLayout();
    const bell = await screen.findByRole("button", {
      name: translate("en", "notification.bell"),
    });
    await waitFor(() => {
      expect(within(bell).getByText("3")).toBeTruthy();
    });

    fireEvent.click(bell);
    expect(await screen.findByText("notifications page")).toBeTruthy();
  });

  it("caps the unread badge at 99+", async () => {
    setLang("en");
    setToken("test-token");
    vi.stubGlobal("fetch", mockFetch("admin", 150));

    renderLayout();
    const bell = await screen.findByRole("button", {
      name: translate("en", "notification.bell"),
    });
    await waitFor(() => {
      expect(within(bell).getByText("99+")).toBeTruthy();
    });
  });

  it("keeps the bell usable without a badge when nothing is unread", async () => {
    setLang("en");
    setToken("test-token");
    vi.stubGlobal("fetch", mockFetch("admin", 0));

    renderLayout();
    const bell = await screen.findByRole("button", {
      name: translate("en", "notification.bell"),
    });
    await waitFor(() => {
      expect(within(bell).queryByText("0")).toBeNull();
    });

    fireEvent.click(bell);
    expect(await screen.findByText("notifications page")).toBeTruthy();
  });
});
