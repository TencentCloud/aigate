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

import { MyKeysPage } from "./keys";

const models = [
  { id: 11, name: "chat-model" },
  { id: 12, name: "vision-model" },
];

const keyRow = {
  id: 5,
  name: "studio-key",
  user_id: 3,
  group_id: 1,
  proxy_token_prefix: "sk-ag-abc",
  max_tokens: 1000,
  token_quota_rules: "",
  enabled: true,
  expires_at: null,
  expired_at: null,
  bindings: [{ service_model_id: 11, name: "chat-model" }],
};

const allModelsKeyRow = {
  ...keyRow,
  id: 5,
  name: "admin-granted-key",
  bindings: [{ service_model_id: 0, name: "" }],
};

let listedKeys: (typeof keyRow)[] = [keyRow];

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string, init?: RequestInit) => {
    const endpoint = new URL(path, "http://localhost").pathname;
    if (endpoint === "/api/user/keys" && init?.method === "POST") {
      return Promise.resolve({ ...keyRow, id: 6, name: "fresh-key", token: "sk-ag-onetime" });
    }
    if (endpoint === "/api/user/keys/5" && init?.method === "PUT") {
      return Promise.resolve({ ...keyRow, enabled: false });
    }
    if (endpoint === "/api/user/keys/5/rotate" && init?.method === "POST") {
      return Promise.resolve({ ...keyRow, proxy_token_prefix: "sk-ag-new", token: "sk-ag-rotated" });
    }
    if (endpoint === "/api/user/keys/5" && init?.method === "DELETE") return Promise.resolve({});
    if (endpoint === "/api/user/keys") return Promise.resolve({ keys: listedKeys });
    if (endpoint === "/api/user/models") return Promise.resolve({ service_models: models });
    return Promise.resolve({});
  }),
}));

function renderPage(projectId?: number) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <MyKeysPage projectId={projectId} />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function apiCalls(path: string, method: string) {
  return vi.mocked(api).mock.calls.filter(([p, init]) => p === path && init?.method === method);
}

function requestPaths() {
  return vi.mocked(api).mock.calls.map(([path]) => String(path));
}

describe("MyKeysPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    listedKeys = [keyRow];
  });

  it("lists the user's keys with their bindings and never calls admin APIs", async () => {
    renderPage();

    const row = (await screen.findByText("studio-key")).closest("tr") as HTMLElement;
    expect(within(row).getByText("chat-model")).toBeTruthy();
    expect(await screen.findByText("sk-ag-abc…")).toBeTruthy();

    for (const [path] of vi.mocked(api).mock.calls) {
      expect(String(path).startsWith("/admin/")).toBe(false);
    }
  });

  it("creates a key with the selected bindings and shows the one-time token", async () => {
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "New key" }));
    const drawer = await screen.findByRole("dialog", { name: "New key" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "fresh-key" } });
    fireEvent.change(within(drawer).getByLabelText("Max tokens"), { target: { value: "2000" } });
    fireEvent.click(await within(drawer).findByLabelText("chat-model"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys", "POST")).toHaveLength(1);
    });
    const call = apiCalls("/api/user/keys", "POST")[0];
    const payload = JSON.parse(String(call[1]?.body)) as Record<string, unknown>;
    expect(payload).toEqual({
      name: "fresh-key",
      max_tokens: 2000,
      bindings: [{ service_model_id: 11 }],
    });
    expect(payload).not.toHaveProperty("enabled");

    const tokenDialog = await screen.findByRole("dialog", { name: "Copy the key now" });
    expect(within(tokenDialog).getByTestId("token-value").textContent).toBe("sk-ag-onetime");

    for (const [path] of vi.mocked(api).mock.calls) {
      expect(String(path).startsWith("/admin/")).toBe(false);
    }
  });

  it("sends enabled when updating a key", async () => {
    renderPage();

    const row = (await screen.findByText("studio-key")).closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit key" });
    const enabled = within(drawer).getByLabelText("Enabled") as HTMLInputElement;
    expect(enabled.checked).toBe(true);
    fireEvent.click(enabled);
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys/5", "PUT")).toHaveLength(1);
    });
    const call = apiCalls("/api/user/keys/5", "PUT")[0];
    const payload = JSON.parse(String(call[1]?.body)) as Record<string, unknown>;
    expect(payload).toEqual({
      name: "studio-key",
      max_tokens: 1000,
      enabled: false,
      bindings: [{ service_model_id: 11 }],
    });
  });

  it("edits a key with an all-models binding without resubmitting bindings", async () => {
    listedKeys = [allModelsKeyRow];
    renderPage();

    const row = (await screen.findByText("admin-granted-key")).closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit key" });
    const allModels = within(drawer).getByLabelText("All models") as HTMLInputElement;
    expect(allModels.checked).toBe(true);
    expect(allModels.disabled).toBe(true);
    expect((within(drawer).getByLabelText("chat-model") as HTMLInputElement).disabled).toBe(true);

    fireEvent.click(within(drawer).getByLabelText("Enabled"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys/5", "PUT")).toHaveLength(1);
    });
    const call = apiCalls("/api/user/keys/5", "PUT")[0];
    const payload = JSON.parse(String(call[1]?.body)) as Record<string, unknown>;
    expect(payload).toEqual({
      name: "admin-granted-key",
      max_tokens: 1000,
      enabled: false,
    });
    expect(payload).not.toHaveProperty("bindings");
  });

  it("rotates a key and shows the new one-time token", async () => {
    renderPage();

    const row = (await screen.findByText("studio-key")).closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Rotate" }));
    const confirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(confirm).getByRole("button", { name: "Rotate" }));

    const tokenDialog = await screen.findByRole("dialog", { name: "Copy the key now" });
    expect(within(tokenDialog).getByTestId("token-value").textContent).toBe("sk-ag-rotated");
  });

  it("keeps requests unscoped when no projectId is given", async () => {
    renderPage();

    await screen.findByText("studio-key");
    const paths = requestPaths();
    expect(paths).toContain("/api/user/keys");
    expect(paths).toContain("/api/user/models");
    expect(paths.some((path) => path.includes("project_id"))).toBe(false);
  });

  it("scopes list, models, create and update requests to the project", async () => {
    renderPage(7);

    await screen.findByText("studio-key");
    expect(requestPaths()).toContain("/api/user/keys?project_id=7");
    expect(requestPaths()).toContain("/api/user/models?project_id=7");

    fireEvent.click(screen.getByRole("button", { name: "New key" }));
    const drawer = await screen.findByRole("dialog", { name: "New key" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "fresh-key" } });
    fireEvent.click(await within(drawer).findByLabelText("chat-model"));
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys?project_id=7", "POST")).toHaveLength(1);
    });
    fireEvent.click(await screen.findByRole("button", { name: "Close" }));

    const row = (await screen.findByText("studio-key")).closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Edit" }));
    const editDrawer = await screen.findByRole("dialog", { name: "Edit key" });
    fireEvent.click(within(editDrawer).getByLabelText("Enabled"));
    fireEvent.click(within(editDrawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys/5?project_id=7", "PUT")).toHaveLength(1);
    });
  });

  it("scopes rotate and delete requests to the project", async () => {
    renderPage(7);

    const row = (await screen.findByText("studio-key")).closest("tr") as HTMLElement;
    fireEvent.click(within(row).getByRole("button", { name: "Rotate" }));
    const rotateConfirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(rotateConfirm).getByRole("button", { name: "Rotate" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys/5/rotate?project_id=7", "POST")).toHaveLength(1);
    });
    fireEvent.click(await screen.findByRole("button", { name: "Close" }));

    fireEvent.click(within(row).getByRole("button", { name: "Delete" }));
    const deleteConfirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(deleteConfirm).getByRole("button", { name: "Confirm" }));

    await waitFor(() => {
      expect(apiCalls("/api/user/keys/5?project_id=7", "DELETE")).toHaveLength(1);
    });
  });
});
