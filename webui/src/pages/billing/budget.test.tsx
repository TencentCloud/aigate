// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { BudgetUsagePage } from "./budget";

const state = vi.hoisted(() => ({
  budgetsError: null as Error | null,
}));

const settings = {
  default_token_quota_rules: "[]",
  global_token_quota_rules: '[{"mode":"day","limit":100}]',
  global_quota_scope: "site",
  quota_unit: "token",
  global_rpm_limit: 10,
  global_tpm_limit: 20,
  global_max_parallel_requests: 3,
  user_key_limit: 5,
  platform_currency: "CNY",
};

const usage = (used: string, limit: number, mode: "day" | "month") => ({
  rule_index: 0,
  mode,
  limit,
  unit: "token" as const,
  used,
  active: true,
  period_start: 1775088000,
  period_end: 1775174400,
});

const budgets = {
  global: [usage("40", 100, "day")],
  groups: [{ group_id: 7, usages: [usage("10", 50, "month")] }],
  users: [{ user_id: 7, usages: [usage("6", 10, "day")] }],
  keys: [{ api_key_id: 9, usages: [usage("2", 30, "day")] }],
};

const groups = [
  {
    id: 7,
    name: "team-a",
    parent_group_id: 0,
    token_quota_rules: '[{"mode":"day","limit":20}]',
    global_token_quota_rules: '[{"mode":"month","limit":50}]',
    rpm_limit: 5,
    tpm_limit: 10,
    max_parallel_requests: 3,
    created_at: "",
    updated_at: "",
  },
];

const users = [
  {
    id: 7,
    username: "alice",
    role: "user",
    group_id: 7,
    enabled: true,
    token_quota_rules: '[{"mode":"day","limit":10}]',
    rpm_limit: 8,
    tpm_limit: 16,
    max_parallel_requests: 4,
    created_at: "",
    updated_at: "",
  },
];

const projects = [
  {
    id: 8,
    name: "proj-x",
    group_id: 7,
    enabled: true,
    token_quota_rules: "[]",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
];

const keys = [
  {
    id: 9,
    name: "key-one",
    user_id: 8,
    group_id: 7,
    proxy_token_prefix: "sk-ag",
    max_tokens: 100,
    token_quota_rules: '[{"mode":"day","limit":30}]',
    rpm_limit: 7,
    max_parallel_requests: 2,
    tpm_limit: 14,
    model_rpm_limit: {},
    model_tpm_limit: {},
    enabled: true,
    expires_at: null,
    expired_at: null,
    created_at: "",
    updated_at: "",
    bindings: [],
  },
];

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string, init?: RequestInit) => {
    if (path === "/admin/settings" && init?.method === "PUT") return Promise.resolve(settings);
    if (path === "/admin/settings") return Promise.resolve(settings);
    if (path === "/admin/usage/budgets") {
      return state.budgetsError ? Promise.reject(state.budgetsError) : Promise.resolve(budgets);
    }
    if (path === "/admin/user-groups") return Promise.resolve({ user_groups: groups });
    if (path === "/admin/users") return Promise.resolve({ users });
    if (path === "/admin/projects") return Promise.resolve({ projects });
    if (path === "/admin/keys") return Promise.resolve({ keys });
    if (path.startsWith("/admin/user-groups/") && init?.method === "PUT") return Promise.resolve(groups[0]);
    if (path.startsWith("/admin/users/") && init?.method === "PUT") return Promise.resolve(users[0]);
    if (path.startsWith("/admin/keys/") && init?.method === "PUT") return Promise.resolve(keys[0]);
    return Promise.resolve({});
  }),
}));

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter future={{ v7_relativeSplatPath: true, v7_startTransition: true }}>
          <BudgetUsagePage />
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

function putCall(path: string) {
  return vi.mocked(api).mock.calls.find(([callPath, init]) => callPath === path && init?.method === "PUT");
}

describe("BudgetUsagePage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    state.budgetsError = null;
    vi.mocked(api).mockClear();
  });

  it("shows four tabs and global budget usage", async () => {
    renderPage();

    expect(await screen.findByText("40 / 100")).toBeTruthy();
    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual([
      "Global",
      "User groups",
      "Users",
      "Keys",
    ]);
    expect(screen.getByLabelText("RPM")).toHaveValue(10);
    expect(screen.getByLabelText("TPM")).toHaveValue(20);
    expect(screen.getByLabelText("Concurrency")).toHaveValue(3);

    fireEvent.click(screen.getByRole("tab", { name: "User groups" }));
    const groupRow = (await screen.findByText("team-a")).closest("tr");
    expect(groupRow).toBeTruthy();
    expect(within(groupRow as HTMLElement).getByText("10 / 50")).toBeTruthy();
    expect(within(groupRow as HTMLElement).getByText('[{"mode":"day","limit":20}]')).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Users" }));
    const userRow = (await screen.findByText("alice")).closest("tr");
    expect(userRow).toBeTruthy();
    expect(within(userRow as HTMLElement).getByText("6 / 10")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Keys" }));
    const keyRow = (await screen.findByText("key-one")).closest("tr");
    expect(keyRow).toBeTruthy();
    expect(within(keyRow as HTMLElement).getByText("proj-x (project)")).toBeTruthy();
    expect(within(keyRow as HTMLElement).getByText("2 / 30")).toBeTruthy();
  });

  it("saves global settings with four budget fields only", async () => {
    renderPage();

    const rpm = await screen.findByLabelText("RPM");
    fireEvent.change(rpm, { target: { value: "15" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(putCall("/admin/settings")).toBeTruthy();
    });
    expect(putCall("/admin/settings")?.[1]).toEqual({
      method: "PUT",
      body: JSON.stringify({
        global_token_quota_rules: '[{"mode":"day","limit":100}]',
        global_rpm_limit: 15,
        global_tpm_limit: 20,
        global_max_parallel_requests: 3,
      }),
    });
    expect(await screen.findByRole("status")).toHaveTextContent("Saved");
  });

  it("edits group budget and limits", async () => {
    renderPage();
    await screen.findByText("40 / 100");

    fireEvent.click(screen.getByRole("tab", { name: "User groups" }));
    const row = (await screen.findByText("team-a")).closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));

    const drawer = await screen.findByRole("dialog", { name: "Edit budget" });
    fireEvent.change(within(drawer).getByLabelText("Concurrency"), { target: { value: "9" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(putCall("/admin/user-groups/7")).toBeTruthy();
    });
    const body = JSON.parse(String(putCall("/admin/user-groups/7")?.[1]?.body));
    expect(body).toEqual({
      global_token_quota_rules: '[{"mode":"month","limit":50}]',
      token_quota_rules: '[{"mode":"day","limit":20}]',
      rpm_limit: 5,
      tpm_limit: 10,
      max_parallel_requests: 9,
    });
  });

  it("edits user and key budget fields", async () => {
    renderPage();
    await screen.findByText("40 / 100");

    fireEvent.click(screen.getByRole("tab", { name: "Users" }));
    expect(screen.queryByText("proj-x (project)")).toBeNull();
    const userRow = (await screen.findByText("alice")).closest("tr") as HTMLElement;
    fireEvent.click(within(userRow).getByRole("button", { name: "Edit" }));

    let drawer = await screen.findByRole("dialog", { name: "Edit budget" });
    fireEvent.change(within(drawer).getByLabelText("Concurrency"), { target: { value: "6" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(putCall("/admin/users/7")).toBeTruthy();
    });
    expect(JSON.parse(String(putCall("/admin/users/7")?.[1]?.body))).toEqual({
      token_quota_rules: '[{"mode":"day","limit":10}]',
      rpm_limit: 8,
      tpm_limit: 16,
      max_parallel_requests: 6,
    });

    fireEvent.click(screen.getByRole("tab", { name: "Keys" }));
    const keyRow = (await screen.findByText("key-one")).closest("tr") as HTMLElement;
    expect(within(keyRow).getByText("proj-x (project)")).toBeTruthy();
    fireEvent.click(within(keyRow).getByRole("button", { name: "Edit" }));

    drawer = await screen.findByRole("dialog", { name: "Edit budget" });
    fireEvent.change(within(drawer).getByLabelText("RPM"), { target: { value: "11" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(putCall("/admin/keys/9")).toBeTruthy();
    });
    expect(JSON.parse(String(putCall("/admin/keys/9")?.[1]?.body))).toEqual({
      token_quota_rules: '[{"mode":"day","limit":30}]',
      rpm_limit: 11,
      tpm_limit: 14,
      max_parallel_requests: 2,
    });
  });

  it("shows error state", async () => {
    state.budgetsError = new Error("budgets unavailable");
    renderPage();

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("budgets unavailable");
    expect(within(alert).getByRole("button", { name: "Retry" })).toBeTruthy();

    state.budgetsError = null;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("40 / 100")).toBeTruthy();
  });
});
