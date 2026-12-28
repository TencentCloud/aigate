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

import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { afterAll, afterEach, describe, expect, it, vi } from "vitest";

import { useAuth } from "@/lib/auth";
import { clearCSRFToken, clearToken, getCSRFToken } from "@/lib/session";

import { AuthGuard } from "./AuthGuard";

function AuthProbe() {
  const user = useAuth();
  return <div data-testid="auth-probe">{`${user.username}:${user.role}`}</div>;
}

function meResponse() {
  return {
    ok: true,
    status: 200,
    json: async () => ({
      id: 7,
      username: "admin",
      email: "admin@example.com",
      role: "admin",
      csrf_token: "csrf-abc",
    }),
  } as Response;
}

function renderGuard(path = "/") {
  const router = createMemoryRouter(
    [
      {
        element: <AuthGuard />,
        children: [{ path: "/", element: <AuthProbe /> }],
      },
      { path: "/login", element: <div>login page</div> },
    ],
    { initialEntries: [path], future: { v7_relativeSplatPath: true } },
  );
  render(<RouterProvider router={router} />);
  return router;
}

describe("AuthGuard", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    clearToken();
    clearCSRFToken();
  });

  it("loads /api/user/me and provides the user through useAuth", async () => {
    const fetchMock = vi.fn().mockResolvedValue(meResponse());
    vi.stubGlobal("fetch", fetchMock);

    renderGuard();

    expect((await screen.findByTestId("auth-probe")).textContent).toBe("admin:admin");
    expect(fetchMock.mock.calls[0][0]).toBe("/api/user/me");
    expect(getCSRFToken()).toBe("csrf-abc");
  });

  it("redirects to /login when /api/user/me rejects the session", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({ ok: false, status: 401, json: async () => ({}) } as Response),
    );

    const router = renderGuard();

    expect(await screen.findByText("login page")).toBeTruthy();
    await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
    expect(getCSRFToken()).toBeNull();
  });

  it("throws when useAuth is called outside AuthGuard", () => {
    expect(() => render(<AuthProbe />)).toThrow("useAuth");
  });
});
