// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到生产构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";
import { MeContext } from "@/components/MeContext";

import { ProjectsPage } from "./index";

const ADMIN_ME = { id: 1, username: "admin", role: "admin" as const, group_id: 0, group_name: "" };

// 只替身网络边界：页面仍走真实的 useQuery / 抽屉 / i18n。
const project = {
  id: 7,
  name: "proj-a",
  group_id: 2,
  enabled: true,
  token_quota_rules: "",
  rpm_limit: 5,
  tpm_limit: 10,
  max_parallel_requests: 2,
  cost_spike_multiplier: 2.5,
  cost_spike_min_amount: 40,
  created_at: "",
  updated_at: "",
};

const groups = [{ id: 2, name: "team-b", token_quota_rules: "", global_token_quota_rules: "", created_at: "", updated_at: "" }];

const keys = [{ id: 11, name: "k1", user_id: 7 }, { id: 12, name: "k2", user_id: 7 }, { id: 13, name: "k3", user_id: 1 }];
const serviceModels = [{ id: 2, name: "chat-a", display_name: "", enabled: true }];
const settings = {
  platform_currency: "CNY",
  quota_unit: "token",
  cost_spike_multiplier: 3,
  cost_spike_min_amount: 50,
};
const users = [
  { id: 11, username: "pat", role: "project_admin", group_id: 0, enabled: true },
  { id: 12, username: "pam", role: "project_admin", group_id: 0, enabled: true },
  { id: 13, username: "regular", role: "user", group_id: 0, enabled: true },
];
const projectAdmins = [{ id: 11, username: "pat", role: "project_admin" }];
// 可在单个用例中替换，用于覆盖已绑定但角色已变更的账号。
const apiState = vi.hoisted(() => ({
  projectAdmins: [{ id: 11, username: "pat", role: "project_admin" }],
}));

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string, init?: RequestInit) => {
    if (path === "/admin/projects") return Promise.resolve({ projects: [project] });
    if (path === "/admin/user-groups") return Promise.resolve({ user_groups: groups });
    if (path === "/admin/keys") return Promise.resolve({ keys });
    if (path === "/admin/service-models") return Promise.resolve({ service_models: serviceModels });
    if (path === "/admin/settings") return Promise.resolve(settings);
    if (path === "/admin/users") return Promise.resolve({ users });
    if (path === "/admin/projects/7/admins") {
      if (init?.method === "PUT") return Promise.resolve({ admins: apiState.projectAdmins });
      return Promise.resolve({ admins: apiState.projectAdmins });
    }
    return Promise.resolve({});
  }),
}));

function renderPage(role: "admin" | "group_admin" | null = "admin") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const page = (
    <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
      <ProjectsPage />
    </MemoryRouter>
  );
  return render(
    <QueryClientProvider client={client}>
      {role === null ? page : <MeContext.Provider value={{ ...ADMIN_ME, role }}>{page}</MeContext.Provider>}
    </QueryClientProvider>,
  );
}

async function findProjectRow() {
  const row = (await screen.findByText("proj-a")).closest("tr");
  expect(row).toBeTruthy();
  return row as HTMLElement;
}

function projectCall(method: "POST" | "PUT" | "DELETE") {
  return vi.mocked(api).mock.calls.find(([path, init]) => path.startsWith("/admin/projects") && init?.method === method);
}

describe("ProjectsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    apiState.projectAdmins = projectAdmins;
  });

  it("renders project name, group, key count and limits", async () => {
    renderPage();
    const row = await findProjectRow();
    const cells = within(row).getAllByRole("cell");
    expect(cells[0].textContent).toBe("proj-a");
    expect(cells[1].textContent).toBe("team-b");
    expect(cells[2].textContent).toBe("—");
    expect(cells[3].textContent).toBe("5");
    expect(cells[4].textContent).toBe("10");
    expect(cells[5].textContent).toBe("2");
    expect(cells[6].textContent).toBe("2");
    expect(cells[7].textContent).toBe("Enabled");
  });

  it("links each project name to its summary page", async () => {
    renderPage();
    const row = await findProjectRow();
    const link = within(row).getByRole("link", { name: "proj-a" });
    expect(link.getAttribute("href")).toBe("/projects/7");
  });

  it("creates a project with the exact request body", async () => {
    renderPage();
    await findProjectRow();
    fireEvent.click(screen.getByRole("button", { name: "New project" }));
    const drawer = await screen.findByRole("dialog", { name: "New project" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "proj-new" } });
    fireEvent.click(await within(drawer).findByTestId("model-scope-" + serviceModels[0].id));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(projectCall("POST")).toBeTruthy();
    });
    const body = JSON.parse(String(projectCall("POST")?.[1]?.body));
    expect(Object.keys(body).sort()).toEqual([
      "allowed_model_ids",
      "enabled",
      "group_id",
      "max_parallel_requests",
      "name",
      "rpm_limit",
      "token_quota_rules",
      "tpm_limit",
    ]);
    expect(body).toMatchObject({
      name: "proj-new",
      group_id: 0,
      enabled: true,
      token_quota_rules: "",
      rpm_limit: 0,
      tpm_limit: 0,
      max_parallel_requests: 0,
      allowed_model_ids: [serviceModels[0].id],
    });
  });

  it("lets group admins manage scoped projects with only scoped group options", async () => {
    renderPage("group_admin");
    const row = await findProjectRow();
    expect(within(row).getByRole("button", { name: "Delete" })).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    const groupSelect = within(drawer).getByLabelText("Group");
    expect(within(groupSelect).getByRole("option", { name: "team-b" })).toBeTruthy();
    expect(within(groupSelect).getAllByRole("option")).toHaveLength(2);
    expect(within(drawer).queryByTestId("project-cost-spike-multiplier")).toBeNull();
    expect(within(drawer).queryByTestId("project-cost-spike-min-amount")).toBeNull();
  });

  it("hides project cost spike overrides from group admins and omits them from the update body", async () => {
    renderPage("group_admin");
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    expect(within(drawer).queryByTestId("project-cost-spike-multiplier")).toBeNull();
    expect(within(drawer).queryByText("Blank inherits global multiplier: 3")).toBeNull();
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(projectCall("PUT")).toBeTruthy());
    const body = JSON.parse(String(projectCall("PUT")?.[1]?.body));
    expect(body).not.toHaveProperty("cost_spike_multiplier");
    expect(body).not.toHaveProperty("cost_spike_min_amount");
    expect(vi.mocked(api).mock.calls.some(([path]) => path === "/admin/settings")).toBe(false);
  });

  it("shows project cost spike overrides when the role is unavailable", async () => {
    renderPage(null);
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    expect((within(drawer).getByTestId("project-cost-spike-multiplier") as HTMLInputElement).value).toBe("2.5");
    expect((within(drawer).getByTestId("project-cost-spike-min-amount") as HTMLInputElement).value).toBe("40");
  });

  it("updates an existing project", async () => {
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    const nameInput = within(drawer).getByLabelText("Name");
    fireEvent.change(nameInput, { target: { value: "proj-b" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(projectCall("PUT")).toBeTruthy();
    });
    const call = projectCall("PUT");
    expect(call?.[0]).toBe("/admin/projects/7");
    expect(JSON.parse(String(call?.[1]?.body))).toMatchObject({ name: "proj-b", group_id: 2, rpm_limit: 5 });
  });

  it("saves numeric project cost spike overrides on update", async () => {
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    const multiplier = within(drawer).getByTestId("project-cost-spike-multiplier") as HTMLInputElement;
    const minAmount = within(drawer).getByTestId("project-cost-spike-min-amount") as HTMLInputElement;
    fireEvent.change(multiplier, { target: { value: "6.5" } });
    fireEvent.change(minAmount, { target: { value: "120" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(projectCall("PUT")).toBeTruthy());
    const body = JSON.parse(String(projectCall("PUT")?.[1]?.body));
    expect(body).toMatchObject({ cost_spike_multiplier: 6.5, cost_spike_min_amount: 120 });
  });

  it("shows inherited global cost spike values while project overrides are blank", async () => {
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    expect(within(drawer).queryByText("Blank inherits global multiplier: 3")).toBeNull();

    fireEvent.change(within(drawer).getByTestId("project-cost-spike-multiplier"), { target: { value: "" } });
    expect(await within(drawer).findByText("Blank inherits global multiplier: 3")).toBeTruthy();
    expect(within(drawer).queryByText("Blank inherits global minimum amount: 50")).toBeNull();
    fireEvent.change(within(drawer).getByTestId("project-cost-spike-min-amount"), { target: { value: "" } });
    expect(await within(drawer).findByText("Blank inherits global minimum amount: 50")).toBeTruthy();
    expect(vi.mocked(api).mock.calls.some(([path]) => path === "/admin/settings")).toBe(true);
  });

  it("clears project cost spike overrides to null when both inputs are emptied", async () => {
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit project" });
    const multiplier = within(drawer).getByTestId("project-cost-spike-multiplier") as HTMLInputElement;
    const minAmount = within(drawer).getByTestId("project-cost-spike-min-amount") as HTMLInputElement;
    fireEvent.change(multiplier, { target: { value: "" } });
    fireEvent.change(minAmount, { target: { value: "" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(projectCall("PUT")).toBeTruthy());
    const body = JSON.parse(String(projectCall("PUT")?.[1]?.body));
    expect(body).toMatchObject({ cost_spike_multiplier: null, cost_spike_min_amount: null });
  });

  it("deletes a project after confirmation", async () => {
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));

    await waitFor(() => {
      expect(projectCall("DELETE")).toBeTruthy();
    });
    expect(projectCall("DELETE")?.[0]).toBe("/admin/projects/7");
  });

  it("lets admins assign project admins from the project row", async () => {
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Admins" }));
    const dialog = await screen.findByRole("dialog", { name: "Project admins · proj-a" });

    expect(vi.mocked(api).mock.calls.some(([path]) => path === "/admin/projects/7/admins")).toBe(true);
    const pat = await within(dialog).findByLabelText("pat");
    expect((pat as HTMLInputElement).checked).toBe(true);
    fireEvent.click(within(dialog).getByLabelText("pam"));
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(
        vi.mocked(api).mock.calls.some(
          ([path, init]) => path === "/admin/projects/7/admins" && init?.method === "PUT",
        ),
      ).toBe(true);
    });
    const call = vi
      .mocked(api)
      .mock.calls.find(
        ([path, init]) => path === "/admin/projects/7/admins" && init?.method === "PUT",
      );
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ user_ids: [11, 12] });
  });

  it("hides the project admins entry from group admins", async () => {
    renderPage("group_admin");
    const row = await findProjectRow();
    expect(within(row).queryByRole("button", { name: "Admins" })).toBeNull();
    expect(vi.mocked(api).mock.calls.some(([path]) => path === "/admin/users")).toBe(false);
  });

  it("lets admins remove a bound admin demoted out of role project_admin", async () => {
    apiState.projectAdmins = [
      { id: 11, username: "pat", role: "project_admin" },
      { id: 13, username: "regular", role: "user" },
    ];
    renderPage();
    const row = await findProjectRow();
    fireEvent.click(within(row).getByRole("button", { name: "Admins" }));
    const dialog = await screen.findByRole("dialog", { name: "Project admins · proj-a" });

    const regular = await within(dialog).findByLabelText("regular");
    expect((regular as HTMLInputElement).checked).toBe(true);
    expect(within(dialog).getByText("user")).toBeTruthy();
    fireEvent.click(regular);
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(
        vi.mocked(api).mock.calls.some(
          ([path, init]) => path === "/admin/projects/7/admins" && init?.method === "PUT",
        ),
      ).toBe(true);
    });
    const call = vi
      .mocked(api)
      .mock.calls.find(
        ([path, init]) => path === "/admin/projects/7/admins" && init?.method === "PUT",
      );
    expect(JSON.parse(String(call?.[1]?.body))).toEqual({ user_ids: [11] });
  });
});
