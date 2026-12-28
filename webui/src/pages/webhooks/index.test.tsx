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

import { WebhooksPage } from "./index";

// 列表数据按用例切换：默认空列表，编辑用例注入一条带掩码 secret 的订阅。
const listState = vi.hoisted(() => ({ webhooks: [] as unknown[] }));

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path === "/admin/webhooks") return Promise.resolve({ webhooks: listState.webhooks });
    return Promise.resolve({});
  }),
}));

const maskedWebhook = {
  id: 7,
  name: "alerting",
  url: "https://hooks.example.com/a",
  secret: "whsec_***abcd",
  event_types: ["request.completed"],
  enabled: true,
  created_at: "",
  updated_at: "",
};

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <WebhooksPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("WebhooksPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    listState.webhooks = [];
    vi.mocked(api).mockClear();
  });

  it("keeps the header button as the only new-webhook entry in the empty state", async () => {
    renderPage();

    expect(await screen.findByText("No webhooks yet")).toBeTruthy();
    const buttons = screen.getAllByRole("button", { name: "New webhook" });
    expect(buttons).toHaveLength(1);

    fireEvent.click(buttons[0]);
    expect(await screen.findByRole("dialog", { name: "New webhook" })).toBeTruthy();
  });

  it("keeps the real secret when editing without entering a new one", async () => {
    listState.webhooks = [maskedWebhook];
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit webhook" });
    const secretInput = within(dialog).getByTestId("webhook-secret") as HTMLInputElement;
    expect(secretInput.value).toBe("");
    expect(within(dialog).getByText("Leave blank to keep the existing signing secret")).toBeTruthy();

    fireEvent.change(within(dialog).getByLabelText("Name"), { target: { value: "renamed" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(vi.mocked(api).mock.calls.some(([path, init]) => path === "/admin/webhooks/7" && init?.method === "PUT")).toBe(
        true,
      ),
    );
    const putCall = vi.mocked(api).mock.calls.find(([path, init]) => path === "/admin/webhooks/7" && init?.method === "PUT");
    expect(putCall).toBeTruthy();
    const sent = JSON.parse(String(putCall?.[1]?.body ?? "{}")) as Record<string, unknown>;
    expect(sent).toMatchObject({
      name: "renamed",
      url: maskedWebhook.url,
      event_types: ["request.completed"],
      enabled: true,
    });
    expect("secret" in sent).toBe(false);
  });

  it("sends the new secret when the user explicitly enters one", async () => {
    listState.webhooks = [maskedWebhook];
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit webhook" });
    fireEvent.change(within(dialog).getByTestId("webhook-secret"), { target: { value: "whsec_new" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(vi.mocked(api).mock.calls.some(([path, init]) => path === "/admin/webhooks/7" && init?.method === "PUT")).toBe(
        true,
      ),
    );
    const putCall = vi.mocked(api).mock.calls.find(([path, init]) => path === "/admin/webhooks/7" && init?.method === "PUT");
    const sent = JSON.parse(String(putCall?.[1]?.body ?? "{}")) as Record<string, unknown>;
    expect(sent).toMatchObject({
      name: maskedWebhook.name,
      url: maskedWebhook.url,
      event_types: ["request.completed"],
      enabled: true,
      secret: "whsec_new",
    });
  });

  it("renders every supported event type and preserves existing subscriptions", async () => {
    listState.webhooks = [
      { ...maskedWebhook, event_types: ["request.completed", "guardrail.error", "alert.triggered"] },
    ];
    renderPage();

    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit webhook" });
    const supported = [
      "request.completed",
      "quota.exceeded",
      "quota.soft_exceeded",
      "key.disabled",
      "key.expired",
      "guardrail.blocked",
      "guardrail.flagged",
      "guardrail.error",
      "alert.triggered",
      "alert.resolved",
    ];
    for (const type of supported) {
      expect(within(dialog).getByRole("checkbox", { name: type })).toBeTruthy();
    }
    expect((within(dialog).getByRole("checkbox", { name: "guardrail.error" }) as HTMLInputElement).checked).toBe(true);
    expect((within(dialog).getByRole("checkbox", { name: "alert.resolved" }) as HTMLInputElement).checked).toBe(false);

    fireEvent.click(within(dialog).getByRole("checkbox", { name: "alert.resolved" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(vi.mocked(api).mock.calls.some(([path, init]) => path === "/admin/webhooks/7" && init?.method === "PUT")).toBe(
        true,
      ),
    );
    const putCall = vi.mocked(api).mock.calls.find(([path, init]) => path === "/admin/webhooks/7" && init?.method === "PUT");
    const sent = JSON.parse(String(putCall?.[1]?.body ?? "{}")) as Record<string, unknown>;
    expect(sent.event_types).toEqual(["request.completed", "guardrail.error", "alert.triggered", "alert.resolved"]);
  });
});
