// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { MyProfilePage } from "./profile";

const tokenState = vi.hoisted(() => ({
  hasToken: false,
  tokenReadError: null as string | null,
  passwordError: null as string | null,
}));

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string, init?: RequestInit) => {
    if (path === "/api/user/token" && init?.method === "POST") {
      tokenState.hasToken = true;
      return Promise.resolve({ token: "gk-fresh-token" });
    }
    if (path === "/api/user/token") {
      if (tokenState.tokenReadError) return Promise.reject(new Error(tokenState.tokenReadError));
      return Promise.resolve({ has_token: tokenState.hasToken });
    }
    if (path === "/api/user/password" && tokenState.passwordError) {
      return Promise.reject(new Error(tokenState.passwordError));
    }
    return Promise.resolve({});
  }),
}));

vi.mock("@/lib/auth", () => ({
  useAuth: () => ({ id: 1, username: "alice", email: "alice@example.com", role: "user" }),
}));

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MyProfilePage />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

function apiCalls(path: string, method?: string) {
  return vi.mocked(api).mock.calls.filter(([p, init]) => p === path && init?.method === method);
}

describe("MyProfilePage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    tokenState.hasToken = false;
    tokenState.tokenReadError = null;
    tokenState.passwordError = null;
    vi.mocked(api).mockClear();
  });

  it("shows the signed-in email and changes the password", async () => {
    renderPage();

    expect(await screen.findByText("alice@example.com")).toBeTruthy();
    fireEvent.change(screen.getByLabelText("Current password"), { target: { value: "old-password" } });
    fireEvent.change(screen.getByLabelText(/^New password/), { target: { value: "new-password" } });
    fireEvent.click(screen.getByRole("button", { name: "Change password" }));

    await waitFor(() => expect(apiCalls("/api/user/password", "PUT")).toHaveLength(1));
    const call = apiCalls("/api/user/password", "PUT")[0];
    const body = JSON.parse(String(call[1]?.body)) as Record<string, string>;
    expect(body).toEqual({ current_password: "old-password", new_password: "new-password" });

    expect(await screen.findByText("Password changed")).toBeTruthy();
    expect((screen.getByLabelText("Current password") as HTMLInputElement).value).toBe("");
    expect((screen.getByLabelText(/^New password/) as HTMLInputElement).value).toBe("");
  });

  it("shows the gateway error message when the change is rejected", async () => {
    tokenState.passwordError = "invalid current password";
    renderPage();

    fireEvent.change(await screen.findByLabelText("Current password"), { target: { value: "wrong-password" } });
    fireEvent.change(screen.getByLabelText(/^New password/), { target: { value: "new-password" } });
    fireEvent.click(screen.getByRole("button", { name: "Change password" }));

    expect(await screen.findByText("invalid current password")).toBeTruthy();
  });

  it("shows that no token exists and generates one-time plaintext", async () => {
    renderPage();

    expect(await screen.findByText("Not generated")).toBeTruthy();
    expect(apiCalls("/api/user/token")).toHaveLength(1);

    const generateButton = screen.getByRole("button", { name: "Generate token" }) as HTMLButtonElement;
    await waitFor(() => expect(generateButton.disabled).toBe(false));
    fireEvent.click(generateButton);

    const dialog = await screen.findByRole("dialog", { name: "Access token" });
    expect(within(dialog).getByTestId("token-value").textContent).toBe("gk-fresh-token");
    // 生成成功后查询失效重取，状态变为已生成。
    await waitFor(() => expect(apiCalls("/api/user/token")).toHaveLength(2));
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(await screen.findByText("Generated")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Regenerate token" })).toBeTruthy();
  });

  it("asks for confirmation before regenerating an existing token", async () => {
    tokenState.hasToken = true;
    renderPage();

    const regenerate = await screen.findByRole("button", { name: "Regenerate token" });
    fireEvent.click(regenerate);

    const confirm = await screen.findByRole("alertdialog");
    expect(apiCalls("/api/user/token", "POST")).toHaveLength(0);
    fireEvent.click(within(confirm).getByRole("button", { name: "Regenerate token" }));

    const dialog = await screen.findByRole("dialog", { name: "Access token" });
    expect(within(dialog).getByTestId("token-value").textContent).toBe("gk-fresh-token");
    expect(apiCalls("/api/user/token", "POST")).toHaveLength(1);
  });

  it("blocks generation when the token status query fails and recovers on retry", async () => {
    tokenState.tokenReadError = "gateway unavailable";
    renderPage();

    expect(await screen.findByText("Could not load data")).toBeTruthy();
    expect(screen.getByText("gateway unavailable")).toBeTruthy();
    const generateButton = screen.getByRole("button", { name: "Generate token" }) as HTMLButtonElement;
    expect(generateButton.disabled).toBe(true);
    fireEvent.click(generateButton);
    expect(apiCalls("/api/user/token", "POST")).toHaveLength(0);

    tokenState.tokenReadError = null;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(apiCalls("/api/user/token")).toHaveLength(2));
    expect(await screen.findByText("Not generated")).toBeTruthy();
    await waitFor(() =>
      expect((screen.getByRole("button", { name: "Generate token" }) as HTMLButtonElement).disabled).toBe(false),
    );
  });
});
