// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, afterEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { clearToken, getToken } from "@/lib/session";

import { LoginPage } from "./index";

function jsonResponse(body: unknown) {
  return { ok: true, status: 200, json: async () => body } as Response;
}

function renderLogin(role: string) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    if (String(input) === "/api/user/me") {
      return jsonResponse({ id: 1, username: "tester", role, group_id: 0, group_name: "" });
    }
    return jsonResponse({});
  });
  vi.stubGlobal("fetch", fetchMock);
  render(
    <MemoryRouter initialEntries={["/login"]}>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/" element={<div>home page</div>} />
        <Route path="/groups" element={<div>groups page</div>} />
        <Route path="/my" element={<div>personal page</div>} />
      </Routes>
    </MemoryRouter>,
  );
  return { fetchMock };
}

function submitToken() {
  fireEvent.click(screen.getByRole("button", { name: "Sign in with admin token" }));
  fireEvent.change(screen.getByLabelText("Access token"), { target: { value: "test-token" } });
  fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
}

describe("LoginPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    clearToken();
    setLang("system");
  });

  it("validates the token through /api/user/me and lets an admin in", async () => {
    setLang("en");
    const { fetchMock } = renderLogin("admin");
    submitToken();

    expect(await screen.findByText("home page")).toBeTruthy();
    expect(getToken()).toBe("test-token");
    expect(fetchMock.mock.calls.some(([url]) => String(url) === "/api/user/me")).toBe(true);
  });

  it("signs in with a username or email identifier", async () => {
    setLang("en");
    let loginBody: Record<string, string> | undefined;
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) === "/api/auth/login") {
        loginBody = JSON.parse(String(init?.body)) as Record<string, string>;
        return jsonResponse({
          user: { id: 2, username: "alice", display_name: "Alice", email: "alice@example.com", role: "user" },
          csrf_token: "csrf-token",
        });
      }
      if (String(input) === "/api/user/me") {
        return jsonResponse({ id: 2, username: "alice", display_name: "Alice", email: "alice@example.com", role: "user", group_id: 0, group_name: "" });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);
    render(
      <MemoryRouter initialEntries={["/login"]}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/my" element={<div>personal page</div>} />
        </Routes>
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText("Username or email"), { target: { value: " alice " } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "secret123" } });
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByText("personal page")).toBeTruthy();
    expect(loginBody).toEqual({ identifier: "alice", password: "secret123" });
  });

  it("lands a group_admin on the groups page", async () => {
    setLang("en");
    renderLogin("group_admin");
    submitToken();

    expect(await screen.findByText("groups page")).toBeTruthy();
    expect(getToken()).toBe("test-token");
  });

  it("sends a plain user to the personal workspace", async () => {
    setLang("en");
    renderLogin("user");
    submitToken();

    expect(await screen.findByText("personal page")).toBeTruthy();
    expect(getToken()).toBe("test-token");
  });

  it("lands a project_admin on the personal workspace", async () => {
    setLang("en");
    renderLogin("project_admin");
    submitToken();

    expect(await screen.findByText("personal page")).toBeTruthy();
    expect(getToken()).toBe("test-token");
  });
});
