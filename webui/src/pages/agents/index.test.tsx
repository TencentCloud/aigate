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

import { AgentsPage } from "./index";

const agentRows = [
  {
    id: 1,
    name: "weather",
    description: "Weather agent",
    card_url: "https://agents.example.test/weather",
    jsonrpc_url: "https://gateway.example.test/a2a/weather",
    protocol_version: "1.0",
    card: {},
    card_fetched_at: "2026-12-14T00:00:00Z",
    auth_mode: "credential",
    credential_id: 7,
    timeout_seconds: 60,
    enabled: true,
    created_at: "2026-12-14T00:00:00Z",
    updated_at: "2026-12-14T00:00:00Z",
  },
  {
    id: 2,
    name: "planner",
    description: "",
    card_url: "https://agents.example.test/planner",
    jsonrpc_url: "https://gateway.example.test/a2a/planner",
    protocol_version: "0.3.0",
    card: {},
    card_fetched_at: "2026-12-14T00:00:00Z",
    auth_mode: "none",
    credential_id: 0,
    timeout_seconds: 30,
    enabled: false,
    created_at: "2026-12-14T00:00:00Z",
    updated_at: "2026-12-14T00:00:00Z",
  },
];

const discoverResult = {
  card: { name: "weather" },
  public_card: {
    name: "weather",
    skills: [{ id: "forecast", name: "Forecast", description: "Weather forecast" }],
    capabilities: { streaming: true },
  },
  jsonrpc_url: "https://gateway.example.test/a2a/weather",
  protocol_version: "1.0",
};

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path === "/admin/agents") return Promise.resolve({ agents: agentRows });
    if (path === "/admin/agents/discover") return Promise.resolve(discoverResult);
    if (path === "/admin/credentials") {
      return Promise.resolve({ credentials: [{ id: 7, name: "vault", secrets: [] }] });
    }
    return Promise.resolve({});
  }),
}));

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <AgentsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AgentsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
  });

  it("renders name, description, card URL, protocol version and enabled state", async () => {
    renderPage();

    expect(screen.getByRole("heading", { name: "Agents" })).toBeTruthy();
    expect(await screen.findByText("weather")).toBeTruthy();
    expect(screen.getByText("Weather agent")).toBeTruthy();
    expect(screen.getByText("https://agents.example.test/weather")).toBeTruthy();
    expect(screen.getByText("1.0")).toBeTruthy();
    expect(screen.getByText("planner")).toBeTruthy();
    expect(screen.getByText("0.3.0")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Disable" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Enable" })).toBeTruthy();
  });

  it("links each agent name to its summary page", async () => {
    renderPage();
    const link = await screen.findByRole("link", { name: "weather" });
    expect(link.getAttribute("href")).toBe("/agents/1");
  });

  it("creates an agent with the expected request body", async () => {
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "New agent" }));
    const drawer = await screen.findByRole("dialog", { name: "New agent" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "draft" } });
    fireEvent.change(within(drawer).getByLabelText("Agent card URL"), {
      target: { value: "https://draft.example.test/agent" },
    });
    fireEvent.change(within(drawer).getByLabelText("Description"), { target: { value: "Draft agent" } });
    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const call = vi
        .mocked(api)
        .mock.calls.find(([path, init]) => path === "/admin/agents" && init?.method === "POST");
      expect(call).toBeTruthy();
      expect(JSON.parse(String(call?.[1]?.body))).toEqual({
        name: "draft",
        card_url: "https://draft.example.test/agent",
        auth_mode: "none",
        credential_id: 0,
        timeout_seconds: 60,
        description: "Draft agent",
      });
    });
  });

  it("previews the discovered public card skills and capabilities", async () => {
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "New agent" }));
    const drawer = await screen.findByRole("dialog", { name: "New agent" });
    fireEvent.change(within(drawer).getByLabelText("Name"), { target: { value: "weather" } });
    fireEvent.change(within(drawer).getByLabelText("Agent card URL"), {
      target: { value: "https://agents.example.test/weather" },
    });
    fireEvent.click(within(drawer).getByRole("button", { name: "Discover card" }));

    expect(await within(drawer).findByText("Forecast · Weather forecast")).toBeTruthy();
    expect(within(drawer).getByText(/streaming: true/)).toBeTruthy();
    await waitFor(() => {
      expect(api).toHaveBeenCalledWith("/admin/agents/discover", {
        method: "POST",
        body: expect.stringContaining('"card_url":"https://agents.example.test/weather"'),
      });
    });
  });

  it("disables the name when editing and does not submit it", async () => {
    renderPage();

    const row = (await screen.findByText("weather")).closest("tr");
    expect(row).toBeTruthy();
    fireEvent.click(within(row as HTMLElement).getByRole("button", { name: "Edit" }));
    const drawer = await screen.findByRole("dialog", { name: "Edit agent" });
    // 编辑态字段带「名称不可修改」提示，label 文本包含提示，故用前缀匹配。
    const name = within(drawer).getByLabelText(/^Name/) as HTMLInputElement;
    expect(name.value).toBe("weather");
    expect(name.disabled).toBe(true);

    fireEvent.click(within(drawer).getByRole("button", { name: "Save" }));

    await waitFor(() => {
      const call = vi
        .mocked(api)
        .mock.calls.find(([path, init]) => path === "/admin/agents/1" && init?.method === "PUT");
      expect(call).toBeTruthy();
      const body = JSON.parse(String(call?.[1]?.body)) as Record<string, unknown>;
      expect(body).not.toHaveProperty("name");
      expect(body).toMatchObject({ card_url: "https://agents.example.test/weather", auth_mode: "credential", credential_id: 7 });
    });
  });

  it("toggles the enabled state with a PUT", async () => {
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Disable" }));

    await waitFor(() => {
      expect(api).toHaveBeenCalledWith("/admin/agents/1", {
        method: "PUT",
        body: JSON.stringify({ enabled: false }),
      });
    });
  });

  it("refreshes a card with POST and refetches the agent list", async () => {
    renderPage();

    const row = (await screen.findByText("weather")).closest("tr");
    expect(row).toBeTruthy();
    const listCallsBefore = vi.mocked(api).mock.calls.filter(([path]) => path === "/admin/agents").length;
    fireEvent.click(within(row as HTMLElement).getByRole("button", { name: "Refresh card" }));

    await waitFor(() => {
      expect(api).toHaveBeenCalledWith("/admin/agents/1/refresh", { method: "POST" });
    });
    await waitFor(() => {
      const listCallsAfter = vi.mocked(api).mock.calls.filter(([path]) => path === "/admin/agents").length;
      expect(listCallsAfter).toBeGreaterThan(listCallsBefore);
    });
  });
});
