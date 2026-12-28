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

import { setLang } from "@/i18n";
import { api } from "@/lib/api";
import { MeContext } from "@/components/MeContext";

import { KeysPage } from "./index";

const ADMIN_ME = { id: 1, username: "admin", role: "admin" as const, group_id: 0, group_name: "" };

// 只替身网络边界：页面仍走真实的 useQuery / 抽屉 / i18n。
const serviceModels = [
  { id: 2, name: "e2e-chat", enabled: true },
  { id: 4, name: "e2e-vision", enabled: true },
  { id: 9, name: "e2e-old", enabled: false },
];

const binding = (service_model_id: number, name: string) => ({
  service_model_id,
  name,
  name_key: "",
  display_name: "",
  description: "",
  enabled: true,
  context_window: 0,
  max_output_tokens: 0,
  supports_image: false,
  effort_levels: "",
});

const key = (
  id: number,
  name: string,
  bindings: ReturnType<typeof binding>[],
  agents: { agent_id: number; name?: string }[] = [],
  userId = 1,
) => ({
  id,
  name,
  user_id: userId,
  group_id: 0,
  proxy_token_prefix: "sk-abc",
  max_tokens: 0,
  token_quota_rules: "",
  enabled: true,
  expires_at: null,
  expired_at: null,
  bindings,
  mcp_servers: [],
  agents,
});

const keys = [
  key(3, "plain-key", [binding(2, "e2e-chat")], [{ agent_id: 2, name: "planner" }]),
  // 后端把通配绑定回显成 service_model_id=0、name="*" 的一项。
  key(7, "all-key", [binding(0, "*")]),
  key(8, "project-key", [binding(2, "e2e-chat")], [], 2),
  key(
    9,
    "multi-key",
    Array.from({ length: 25 }, (_, i) => binding(100 + i, "model-" + (i + 1))),
  ),
];

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path === "/admin/keys") return Promise.resolve({ keys });
    if (path === "/admin/users") return Promise.resolve({ users: [{ id: 1, username: "admin" }] });
    if (path === "/admin/projects") return Promise.resolve({ projects: [{ id: 2, name: "Ops", group_id: 5 }] });
    if (path === "/admin/user-groups") return Promise.resolve({ user_groups: [] });
    if (path === "/admin/service-models") return Promise.resolve({ service_models: serviceModels });
    if (path === "/admin/mcp/servers") return Promise.resolve({ mcp_servers: [] });
    if (path === "/admin/agents") {
      return Promise.resolve({
        agents: [
          { id: 1, name: "weather", enabled: true },
          { id: 2, name: "planner", enabled: false },
        ],
      });
    }
    return Promise.resolve({});
  }),
}));

function renderPage(role: "admin" | "group_admin" = "admin") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ ...ADMIN_ME, role }}>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <KeysPage />
        </MemoryRouter>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

async function openEditor(keyName: string) {
  const row = (await screen.findByText(keyName)).closest("tr");
  expect(row).toBeTruthy();
  fireEvent.click(within(row as HTMLElement).getByRole("button", { name: "Edit" }));
  return screen.findByRole("dialog", { name: "Edit key" });
}

function checkbox(testId: string) {
  return screen.getByTestId(testId) as HTMLInputElement;
}

function savedBindings(method: "PUT" | "POST") {
  const call = vi.mocked(api).mock.calls.find(
    ([path, init]) => path.startsWith("/admin/keys") && init?.method === method,
  );
  return (JSON.parse(String(call?.[1]?.body)) as { bindings: { service_model_id: number }[] }).bindings;
}

describe("KeysPage model bindings", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
  });

  it("disables and clears other models while all models is checked", async () => {
    renderPage();
    await openEditor("plain-key");

    expect((await screen.findByTestId("binding-model-2")) as HTMLInputElement).toBeTruthy();
    expect(checkbox("binding-model-2").checked).toBe(true);
    fireEvent.click(checkbox("binding-all-models"));

    expect(checkbox("binding-all-models").checked).toBe(true);
    for (const m of serviceModels) {
      expect(checkbox("binding-model-" + m.id).disabled).toBe(true);
      expect(checkbox("binding-model-" + m.id).checked).toBe(false);
    }

    fireEvent.click(checkbox("binding-all-models"));
    expect(checkbox("binding-all-models").checked).toBe(false);
    for (const m of serviceModels) {
      expect(checkbox("binding-model-" + m.id).disabled).toBe(false);
      expect(checkbox("binding-model-" + m.id).checked).toBe(false);
    }
    // 空集合仍表示「不可调用任何模型」。
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(savedBindings("PUT")).toEqual([]);
    });
  });

  it("submits exactly the wildcard binding when all models is checked", async () => {
    renderPage();
    await openEditor("plain-key");

    fireEvent.click(await screen.findByTestId("binding-all-models"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(savedBindings("PUT")).toEqual([{ service_model_id: 0 }]);
    });
  });

  it("submits the checked model ids", async () => {
    renderPage();
    await openEditor("plain-key");

    fireEvent.click(await screen.findByTestId("binding-model-4"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(savedBindings("PUT")).toEqual([{ service_model_id: 2 }, { service_model_id: 4 }]);
    });
  });

  it("checks all models when editing a wildcard key", async () => {
    renderPage();
    const drawer = await openEditor("all-key");

    expect((await within(drawer).findByLabelText("All models")) as HTMLInputElement).toBeTruthy();
    expect(checkbox("binding-all-models").checked).toBe(true);
    for (const m of serviceModels) {
      expect(checkbox("binding-model-" + m.id).checked).toBe(false);
      expect(checkbox("binding-model-" + m.id).disabled).toBe(true);
    }
  });

  it("shows all models in the list column for a wildcard key", async () => {
    renderPage();

    const row = (await screen.findByText("all-key")).closest("tr");
    expect(within(row as HTMLElement).getByText("All models")).toBeTruthy();
  });

  it("shows a compact binding count and lists every name in a drawer", async () => {
    renderPage();

    const singleRow = (await screen.findByText("plain-key")).closest("tr");
    expect(within(singleRow as HTMLElement).getByText("e2e-chat")).toBeTruthy();

    const row = (await screen.findByText("multi-key")).closest("tr");
    const rowEl = row as HTMLElement;
    expect(within(rowEl).queryByText("model-1")).toBeNull();
    const trigger = within(rowEl).getByRole("button", { name: "25 models" });
    expect(trigger.getAttribute("aria-haspopup")).toBe("dialog");

    fireEvent.click(trigger);
    const drawer = await screen.findByRole("dialog", { name: "Model bindings" });
    expect(within(drawer).getByText(/25 models/)).toBeTruthy();
    for (const model of ["model-1", "model-13", "model-25"]) {
      expect(within(drawer).getByText(model)).toBeTruthy();
    }

    fireEvent.click(within(drawer).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Model bindings" })).toBeNull());
  });

  it("shows projects as key owners and offers them in the owner select", async () => {
    renderPage();

    const row = (await screen.findByText("project-key")).closest("tr");
    expect(await within(row as HTMLElement).findByText("Ops (project)")).toBeTruthy();

    fireEvent.click(within(row as HTMLElement).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit key" });
    expect(within(drawer).getByRole("option", { name: "Ops (project)" })).toBeTruthy();
  });

  it("scopes group admin key editing to projects and skips MCP/agent admin queries", async () => {
    renderPage("group_admin");
    const drawer = await openEditor("project-key");

    expect(within(drawer).queryByText("Agents")).toBeNull();
    expect(within(drawer).queryByText("MCP servers")).toBeNull();
    expect(within(drawer).queryByLabelText("Group")).toBeNull();
    const ownerOptions = within(within(drawer).getByLabelText("User"))
      .getAllByRole("option")
      .map((option) => option.textContent);
    expect(ownerOptions).toContain("Ops (project)");
    expect(ownerOptions).not.toContain("admin");
    const paths = vi.mocked(api).mock.calls.map(([path]) => String(path));
    expect(paths).not.toContain("/admin/mcp/servers");
    expect(paths).not.toContain("/admin/agents");

    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(vi.mocked(api).mock.calls.some(([path, init]) => path === "/admin/keys/8" && init?.method === "PUT")).toBe(true);
    });
    const saveCall = vi.mocked(api).mock.calls.find(
      ([path, init]) => String(path).startsWith("/admin/keys/") && init?.method === "PUT",
    );
    const body = JSON.parse(String(saveCall?.[1]?.body));
    expect(body).not.toHaveProperty("agents");
    expect(body).not.toHaveProperty("mcp_servers");
  });

  it("derives the key group from the selected project for group admins", async () => {
    renderPage("group_admin");
    fireEvent.click(await screen.findByRole("button", { name: "New key" }));
    const drawer = await screen.findByRole("dialog", { name: "New key" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "scoped-key" } });
    fireEvent.change(within(drawer).getByLabelText("User"), { target: { value: "2" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api).mock.calls.some(([path, init]) => path === "/admin/keys" && init?.method === "POST")).toBe(true);
    });
    const call = vi.mocked(api).mock.calls.find(([path, init]) => path === "/admin/keys" && init?.method === "POST");
    expect(JSON.parse(String(call?.[1]?.body))).toMatchObject({ name: "scoped-key", group_id: 5 });
  });
});

describe("KeysPage Agent grants", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
  });

  it("loads granted agents and submits a full replacement on save", async () => {
    renderPage();
    const drawer = await openEditor("plain-key");
    expect(within(drawer).getByText("Agents")).toBeTruthy();
    const weather = (await within(drawer).findByLabelText("weather")) as HTMLInputElement;
    expect(weather.checked).toBe(false);
    // 既有授权默认勾选。
    expect((within(drawer).getByLabelText("planner") as HTMLInputElement).checked).toBe(true);

    fireEvent.click(weather);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const call = vi
        .mocked(api)
        .mock.calls.find(([path, init]) => path === "/admin/keys/3" && init?.method === "PUT");
      expect(call).toBeTruthy();
      const body = JSON.parse(String(call?.[1]?.body)) as { agents: { agent_id: number }[] };
      // 全量替换：保留既有授权并追加新勾选的 Agent。
      expect(body.agents).toEqual([{ agent_id: 2 }, { agent_id: 1 }]);
    });
  });

  it("does not send agents when creating a key", async () => {
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "New key" }));
    const drawer = await screen.findByRole("dialog", { name: "New key" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "fresh" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const call = vi
        .mocked(api)
        .mock.calls.find(([path, init]) => path === "/admin/keys" && init?.method === "POST");
      expect(call).toBeTruthy();
      expect(JSON.parse(String(call?.[1]?.body))).not.toHaveProperty("agents");
    });
  });
});
