// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { ToastProvider } from "@/components/ui/Toast";
import { MeContext } from "@/components/MeContext";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { GroupsPage } from "./index";

const ADMIN_ME = { id: 1, username: "admin", role: "admin" as const, group_id: 0, group_name: "" };

const state = vi.hoisted(() => ({
  deleteError: null as Error | null,
  groups: null as Array<Record<string, unknown>> | null,
  users: null as Array<Record<string, unknown>> | null,
  usageError: null as Error | null,
}));

const metrics = (total_tokens: number, cost_platform_nanos: string) => ({
  request_count: 1,
  success_count: 1,
  failure_count: 0,
  prompt_tokens: total_tokens,
  completion_tokens: 0,
  total_tokens,
  prompt_cache_read_tokens: 0,
  prompt_cache_write_tokens: 0,
  latency_sum_ms: 0,
  timed_requests: 0,
  cost_platform_nanos,
});

const groups = [
  {
    id: 1,
    name: "platform",
    parent_group_id: 0,
    token_quota_rules: "",
    global_token_quota_rules: "",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
  {
    id: 2,
    name: "team-a",
    parent_group_id: 1,
    token_quota_rules: "",
    global_token_quota_rules: "",
    rpm_limit: 5,
    tpm_limit: 10,
    max_parallel_requests: 2,
    created_at: "",
    updated_at: "",
  },
  {
    id: 3,
    name: "team-a1",
    parent_group_id: 2,
    token_quota_rules: "",
    global_token_quota_rules: "",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
  {
    id: 4,
    name: "solo",
    parent_group_id: 0,
    token_quota_rules: "",
    global_token_quota_rules: "",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
];

const groupTree = {
  platform_currency: "CNY",
  coverage_start: "2026-12-01",
  groups: [
    { id: 1, name: "platform", parent_group_id: 0, direct: metrics(100, "1000000000"), subtree: metrics(600, "5000000000") },
    { id: 2, name: "team-a", parent_group_id: 1, direct: metrics(200, "2000000000"), subtree: metrics(500, "4000000000") },
    { id: 3, name: "team-a1", parent_group_id: 2, direct: metrics(300, "3000000000"), subtree: metrics(300, "3000000000") },
    { id: 4, name: "solo", parent_group_id: 0, direct: metrics(50, "500000000"), subtree: metrics(50, "500000000") },
  ],
};

const users = [
  {
    id: 7,
    username: "alice",
    role: "user",
    group_id: 2,
    enabled: true,
    token_quota_rules: "",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
  {
    id: 9,
    username: "gina",
    role: "group_admin",
    group_id: 0,
    enabled: true,
    token_quota_rules: "",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
];

const serviceModels = [
  { id: 2, name: "chat-a", display_name: "", enabled: true },
  { id: 3, name: "chat-b", display_name: "", enabled: true },
];
const settings = {
  platform_currency: "CNY",
  quota_unit: "token",
  cost_spike_multiplier: 2,
  cost_spike_min_amount: 1,
};

const projects = [
  {
    id: 8,
    name: "proj-x",
    group_id: 3,
    enabled: true,
    token_quota_rules: "",
    rpm_limit: 0,
    tpm_limit: 0,
    max_parallel_requests: 0,
    created_at: "",
    updated_at: "",
  },
];

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string, init?: RequestInit) => {
    if (path === "/admin/user-groups" && (!init?.method || init.method === "GET")) {
      return Promise.resolve({ user_groups: state.groups ?? groups });
    }
    if (path.startsWith("/admin/usage/group-tree?")) {
      return state.usageError ? Promise.reject(state.usageError) : Promise.resolve(groupTree);
    }
    if (path.startsWith("/admin/users")) {
      return Promise.resolve({ users: state.users ?? users });
    }
    if (path === "/admin/projects") {
      return Promise.resolve({ projects });
    }
    if (path === "/admin/service-models") {
      return Promise.resolve({ service_models: serviceModels });
    }
    if (path === "/admin/settings") {
      return Promise.resolve(settings);
    }
    if (path.endsWith("/admins") && (!init?.method || init.method === "GET")) {
      return Promise.resolve({ admins: [] });
    }
    if (path.startsWith("/admin/user-groups/") && init?.method === "DELETE") {
      return state.deleteError ? Promise.reject(state.deleteError) : Promise.resolve({ ok: true });
    }
    if (path.startsWith("/admin/user-groups/") && init?.method === "PUT") {
      return Promise.resolve(groups[1]);
    }
    if (path === "/admin/user-groups" && init?.method === "POST") {
      return Promise.resolve(groups[0]);
    }
    return Promise.resolve({});
  }),
}));

function renderPage(role: "admin" | "group_admin" = "admin") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ ...ADMIN_ME, role }}>
        <ToastProvider>
          <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
            <GroupsPage />
          </MemoryRouter>
        </ToastProvider>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

function rowOf(name: string) {
  const row = screen.getByText(name).closest("tr");
  expect(row).toBeTruthy();
  return row as HTMLElement;
}

function groupCall(method: "POST" | "PUT" | "DELETE") {
  return vi.mocked(api).mock.calls.find(([path, init]) => path.startsWith("/admin/user-groups") && init?.method === method);
}

describe("GroupsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    state.deleteError = null;
    state.groups = null;
    state.users = null;
    state.usageError = null;
    vi.mocked(api).mockClear();
  });

  it("renders root groups collapsed and expands children and direct members", async () => {
    renderPage();
    await screen.findByText("platform");
    expect(screen.getByText("solo")).toBeTruthy();
    expect(screen.queryByText("team-a")).toBeNull();

    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Expand" }));
    expect(await screen.findByText("team-a")).toBeTruthy();
    expect(screen.queryByText("team-a1")).toBeNull();
    expect(screen.queryByText("alice")).toBeNull();

    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Expand" }));
    expect(await screen.findByText("team-a1")).toBeTruthy();
    expect(screen.getByText("alice")).toBeTruthy();

    fireEvent.click(within(rowOf("team-a1")).getByRole("button", { name: "Expand" }));
    expect(await screen.findByText("proj-x")).toBeTruthy();

    fireEvent.click(within(rowOf("team-a1")).getByRole("button", { name: "Collapse" }));
    expect(screen.queryByText("proj-x")).toBeNull();
  });

  it("links group names to the group summary page", async () => {
    renderPage();
    await screen.findByText("platform");

    expect(screen.getByRole("link", { name: "platform" }).getAttribute("href")).toBe("/groups/1");
  });

  it("shows subtree tokens and formatted cost for each group", async () => {
    renderPage();
    await screen.findByText("platform");
    const root = rowOf("platform");
    await waitFor(() => expect(within(root).getByText("600")).toBeTruthy());
    expect(within(root).getByText("¥5.00")).toBeTruthy();
    expect(within(rowOf("solo")).getByText("50")).toBeTruthy();
    expect(within(rowOf("solo")).getByText("¥0.50")).toBeTruthy();
  });

  it("shows an error and retries when group usage fails", async () => {
    state.usageError = new Error("usage unavailable");
    renderPage();
    await screen.findByText("platform");
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("usage unavailable");
    state.usageError = null;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(within(rowOf("platform")).getByText("600")).toBeTruthy());
  });

  it("excludes the edited group and its descendants from the parent selector", async () => {
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit group" });
    const select = within(drawer).getByLabelText("Parent group");
    expect(within(select).queryByRole("option", { name: "platform" })).toBeNull();
    expect(within(select).queryByRole("option", { name: "team-a" })).toBeNull();
    expect(within(select).queryByRole("option", { name: "team-a1" })).toBeNull();
    expect(within(select).getByRole("option", { name: "solo" })).toBeTruthy();

    fireEvent.click(within(drawer).getByRole("button", { name: "Cancel" }));
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Expand" }));
    await screen.findByText("team-a");
    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Expand" }));
    await screen.findByText("team-a1");
    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Edit" }));
    const second = await screen.findByRole("dialog", { name: "Edit group" });
    const secondSelect = within(second).getByLabelText("Parent group");
    expect(within(secondSelect).getByRole("option", { name: "platform" })).toBeTruthy();
    expect(within(secondSelect).queryByRole("option", { name: "team-a" })).toBeNull();
    expect(within(secondSelect).queryByRole("option", { name: "team-a1" })).toBeNull();
    expect(within(secondSelect).getByRole("option", { name: "solo" })).toBeTruthy();
  });

  it("saves the parent and rate limit fields when editing", async () => {
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Expand" }));
    await screen.findByText("team-a");
    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit group" });
    fireEvent.change(within(drawer).getByLabelText("Parent group"), { target: { value: "4" } });
    fireEvent.change(within(drawer).getByLabelText("RPM"), { target: { value: "9" } });
    fireEvent.change(within(drawer).getByLabelText("TPM"), { target: { value: "20" } });
    fireEvent.change(within(drawer).getByLabelText("Max parallel requests"), { target: { value: "3" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(groupCall("PUT")).toBeTruthy());
    const call = groupCall("PUT");
    expect(call?.[0]).toBe("/admin/user-groups/2");
    const body = JSON.parse(String(call?.[1]?.body));
    expect(Object.keys(body).sort()).toEqual([
      "allowed_model_ids",
      "allowed_model_ids_cap",
      "cost_spike_min_amount",
      "cost_spike_multiplier",
      "global_token_quota_rules",
      "max_parallel_requests",
      "max_parallel_requests_cap",
      "member_token_quota_cap",
      "name",
      "parent_group_id",
      "rpm_limit",
      "rpm_limit_cap",
      "shared_token_quota_cap",
      "token_quota_rules",
      "tpm_limit",
      "tpm_limit_cap",
    ]);
    expect(body).toMatchObject({
      name: "team-a",
      parent_group_id: 4,
      rpm_limit: 9,
      tpm_limit: 20,
      max_parallel_requests: 3,
      cost_spike_multiplier: null,
      cost_spike_min_amount: null,
    });
  });

  it("shows and saves numeric cost spike overrides on a group", async () => {
    state.groups = groups.map((g) =>
      g.id === 2 ? { ...g, cost_spike_multiplier: 4, cost_spike_min_amount: 25 } : g,
    );
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Expand" }));
    await screen.findByText("team-a");
    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit group" });
    const multiplier = within(drawer).getByTestId("group-cost-spike-multiplier") as HTMLInputElement;
    const minAmount = within(drawer).getByTestId("group-cost-spike-min-amount") as HTMLInputElement;
    expect(multiplier.value).toBe("4");
    expect(minAmount.value).toBe("25");

    fireEvent.change(multiplier, { target: { value: "6.5" } });
    fireEvent.change(minAmount, { target: { value: "100" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(groupCall("PUT")).toBeTruthy());
    const body = JSON.parse(String(groupCall("PUT")?.[1]?.body));
    expect(body).toMatchObject({ cost_spike_multiplier: 6.5, cost_spike_min_amount: 100 });
  });

  it("shows inherited global cost spike values while group overrides are blank", async () => {
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Expand" }));
    await screen.findByText("team-a");
    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit group" });

    expect(await within(drawer).findByText("Blank inherits global multiplier: 2")).toBeTruthy();
    expect(within(drawer).getByText("Blank inherits global minimum amount: 1")).toBeTruthy();
    expect(vi.mocked(api).mock.calls.some(([path]) => path === "/admin/settings")).toBe(true);

    fireEvent.change(within(drawer).getByTestId("group-cost-spike-multiplier"), { target: { value: "5" } });
    expect(within(drawer).queryByText("Blank inherits global multiplier: 2")).toBeNull();
    expect(within(drawer).getByText("Blank inherits global minimum amount: 1")).toBeTruthy();
  });

  it("clears group cost spike overrides to null when both inputs are emptied", async () => {
    state.groups = groups.map((g) =>
      g.id === 2 ? { ...g, cost_spike_multiplier: 4, cost_spike_min_amount: 25 } : g,
    );
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Expand" }));
    await screen.findByText("team-a");
    fireEvent.click(within(rowOf("team-a")).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit group" });
    const multiplier = within(drawer).getByTestId("group-cost-spike-multiplier") as HTMLInputElement;
    const minAmount = within(drawer).getByTestId("group-cost-spike-min-amount") as HTMLInputElement;

    fireEvent.change(multiplier, { target: { value: "" } });
    fireEvent.change(minAmount, { target: { value: "" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(groupCall("PUT")).toBeTruthy());
    const body = JSON.parse(String(groupCall("PUT")?.[1]?.body));
    expect(body).toMatchObject({ cost_spike_multiplier: null, cost_spike_min_amount: null });
  });

  it("creates a group with the new fields", async () => {
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(screen.getByRole("button", { name: "New group" }));
    const drawer = await screen.findByRole("dialog", { name: "New group" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "child-new" } });
    fireEvent.change(within(drawer).getByLabelText("Parent group"), { target: { value: "1" } });
    fireEvent.change(within(drawer).getByLabelText("RPM"), { target: { value: "4" } });
    fireEvent.change(within(drawer).getByLabelText("TPM"), { target: { value: "8" } });
    fireEvent.change(within(drawer).getByLabelText("Max parallel requests"), { target: { value: "1" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(groupCall("POST")).toBeTruthy());
    const body = JSON.parse(String(groupCall("POST")?.[1]?.body));
    expect(body).toMatchObject({
      name: "child-new",
      parent_group_id: 1,
      rpm_limit: 4,
      tpm_limit: 8,
      max_parallel_requests: 1,
    });
  });

  it("shows the server error when deleting a group with children", async () => {
    state.deleteError = new Error("group has child groups");
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Delete" }));
    const confirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(confirm).getByRole("button", { name: "Confirm" }));
    expect(await screen.findByTestId("group-delete-error")).toHaveProperty(
      "textContent",
      expect.stringContaining("group has child groups"),
    );
    expect(within(screen.getByRole("table")).getByText("platform")).toBeTruthy();
  });

  it("renders dangling parents and parent cycles without dropping groups", async () => {
    const row = (id: number, name: string, parent: number) => ({
      id,
      name,
      parent_group_id: parent,
      token_quota_rules: "",
      global_token_quota_rules: "",
      rpm_limit: 0,
      tpm_limit: 0,
      max_parallel_requests: 0,
      created_at: "",
      updated_at: "",
    });
    state.groups = [row(10, "dangling", 999), row(11, "cycle-a", 12), row(12, "cycle-b", 11)];

    renderPage();
    expect(await screen.findByText("dangling")).toBeTruthy();
    fireEvent.click(within(rowOf("cycle-a")).getByRole("button", { name: "Expand" }));
    expect(screen.getByText("cycle-b")).toBeTruthy();
  });

  it("hides admin-only group actions and skips the group tree for group admins", async () => {
    renderPage("group_admin");
    await screen.findByText("platform");

    expect(screen.queryByRole("button", { name: "New group" })).toBeNull();
    expect(within(rowOf("platform")).queryByRole("button", { name: "Delete" })).toBeNull();
    expect(within(rowOf("platform")).queryByRole("button", { name: "Admins" })).toBeNull();
    expect(within(rowOf("platform")).getByRole("button", { name: "Members" })).toBeTruthy();
    expect(screen.queryByRole("columnheader", { name: "Subtree tokens" })).toBeNull();
    expect(
      vi.mocked(api).mock.calls.some(([path]) => String(path).startsWith("/admin/usage/group-tree")),
    ).toBe(false);
  });

  it("lets a group admin edit allowed models without sending admin-only fields", async () => {
    renderPage("group_admin");
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit group" });

    expect(within(drawer).queryByLabelText("Parent group")).toBeNull();
    expect(within(drawer).queryByTestId("group-cost-spike-multiplier")).toBeNull();
    expect(within(drawer).queryByTestId("group-cost-spike-min-amount")).toBeNull();
    fireEvent.click(await within(drawer).findByTestId("model-scope-2"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(groupCall("PUT")).toBeTruthy());
    const call = groupCall("PUT");
    expect(call?.[0]).toBe("/admin/user-groups/1");
    const body = JSON.parse(String(call?.[1]?.body));
    expect(Object.keys(body).sort()).toEqual([
      "allowed_model_ids",
      "global_token_quota_rules",
      "max_parallel_requests",
      "name",
      "rpm_limit",
      "token_quota_rules",
      "tpm_limit",
    ]);
    expect(body.allowed_model_ids).toEqual([2]);
    expect(vi.mocked(api).mock.calls.some(([path]) => path === "/admin/settings")).toBe(false);
  });

  it("lets an admin assign group admins from the group row", async () => {
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Admins" }));
    const dialog = await screen.findByRole("dialog", { name: "Group admins · platform" });

    fireEvent.click(await within(dialog).findByLabelText("gina"));
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(
        vi.mocked(api).mock.calls.some(
          ([path, init]) => path === "/admin/user-groups/1/admins" && init?.method === "PUT",
        ),
      ).toBe(true);
    });
    const call = vi
      .mocked(api)
      .mock.calls.find(([path, init]) => path === "/admin/user-groups/1/admins" && init?.method === "PUT");
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ user_ids: [9] });
  });

  it("adds an unassigned regular user to a group from its members dialog", async () => {
    state.users = [
      ...users,
      { id: 10, username: "zoe", role: "user", group_id: 0, enabled: true },
    ];
    renderPage();
    await screen.findByText("platform");
    fireEvent.click(within(rowOf("platform")).getByRole("button", { name: "Members" }));
    const dialog = await screen.findByRole("dialog", { name: "Members · platform" });

    fireEvent.click(await within(dialog).findByRole("button", { name: "Add" }));

    await waitFor(() => {
      expect(
        vi.mocked(api).mock.calls.some(
          ([path, init]) => path === "/admin/user-groups/1/members" && init?.method === "POST",
        ),
      ).toBe(true);
    });
  });

  it("keeps the header button as the only new-group entry in the empty state", async () => {
    state.groups = [];
    renderPage();

    expect(await screen.findByText("No groups yet")).toBeTruthy();
    const buttons = screen.getAllByRole("button", { name: "New group" });
    expect(buttons).toHaveLength(1);

    fireEvent.click(buttons[0]);
    expect(await screen.findByRole("dialog", { name: "New group" })).toBeTruthy();
  });
});
