// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import "@testing-library/jest-dom/vitest";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { Settings } from "@/api/types";
import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { SettingsPage } from "./index";

vi.mock("@/lib/api", () => ({ api: vi.fn() }));

const baseSettings: Settings = {
  default_token_quota_rules: "",
  global_token_quota_rules: "",
  global_quota_scope: "site",
  quota_unit: "token",
  global_rpm_limit: 10,
  global_tpm_limit: 20,
  global_max_parallel_requests: 3,
  user_key_limit: 5,
  platform_currency: "CNY",
  agent_ua_rules: [],
  smtp_host: "",
  smtp_port: 587,
  smtp_username: "",
  smtp_password_set: false,
  smtp_from: "",
  smtp_security: "starttls",
  public_base_url: "",
  cost_alert_enabled: true,
  cost_burn_threshold_percent: 90,
  cost_spike_multiplier: 2,
  cost_spike_min_amount: 1,
};

let storedSettings: Settings;
let testEmailFailure: string | null = null;

// expectedBody 对齐保存 payload：写接口不接受也不应回传 smtp_password_set。
function expectedBody(overrides: Record<string, unknown> = {}) {
  const body: Record<string, unknown> = { ...baseSettings };
  delete body.smtp_password_set;
  return { ...body, ...overrides };
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <SettingsPage />
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe("SettingsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    storedSettings = { ...baseSettings };
    testEmailFailure = null;
    vi.mocked(api).mockReset();
    vi.mocked(api).mockImplementation((path: string, init?: RequestInit) => {
      if (path === "/admin/settings" && init?.method === "PUT") {
        const body = JSON.parse(String(init.body)) as Partial<Settings> & { smtp_password?: string };
        const next: Settings & { smtp_password?: string } = {
          ...storedSettings,
          ...body,
          smtp_password_set: body.smtp_password ? true : storedSettings.smtp_password_set,
        };
        delete next.smtp_password;
        storedSettings = next;
      }
      if (path === "/admin/settings/agent-ua-samples") {
        return Promise.resolve({ samples: [], rule_count: 0, limit: 2000 });
      }
      if (path === "/admin/settings/test-email" && init?.method === "POST") {
        if (testEmailFailure) return Promise.reject(new Error(testEmailFailure));
        return Promise.resolve({ ok: true });
      }
      return Promise.resolve({ ...storedSettings });
    });
  });

  it("keeps the save and cancel actions in a sticky footer below the fields", async () => {
    renderPage();
    const save = await screen.findByRole("button", { name: "Save" });
    const cancel = screen.getByRole("button", { name: "Cancel" });
    const actions = screen.getByTestId("settings-actions");

    expect(actions.className).toContain("sticky");
    expect(actions.className).toContain("bottom-0");
    expect(actions.contains(save)).toBe(true);
    expect(actions.contains(cancel)).toBe(true);
    expect(screen.getAllByRole("button", { name: "Save" })).toHaveLength(1);
    expect(save.closest("section")?.className).not.toContain("max-w-3xl");
  });

  it("saves edited settings through the existing PUT endpoint", async () => {
    renderPage();
    const currency = (await screen.findByTestId("settings-platform-currency")) as HTMLSelectElement;
    fireEvent.change(currency, { target: { value: "USD" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings", {
        method: "PUT",
        body: JSON.stringify(expectedBody({ platform_currency: "USD" })),
      });
    });
    const put = vi.mocked(api).mock.calls.find(
      ([path, init]) => path === "/admin/settings" && init?.method === "PUT",
    );
    const sent = JSON.parse(String(put?.[1]?.body)) as Record<string, unknown>;
    expect(sent).not.toHaveProperty("smtp_password_set");
    expect(sent).not.toHaveProperty("smtp_password");
    expect(await screen.findByRole("status")).toHaveTextContent("Saved");
  });

  it("saves a changed quota unit with the hint and keeps the GET fixture value", async () => {
    renderPage();
    const unit = (await screen.findByTestId("settings-quota-unit")) as HTMLSelectElement;
    expect(unit.value).toBe("token");
    expect(
      screen.getByText("All budget rules must use this unit; clear all budget rules before switching"),
    ).toBeTruthy();

    fireEvent.change(unit, { target: { value: "cost" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings", {
        method: "PUT",
        body: JSON.stringify(expectedBody({ quota_unit: "cost" })),
      });
    });
  });

  it("loads and saves cost alert settings through the whole-form PUT", async () => {
    renderPage();
    const enabled = (await screen.findByTestId("settings-cost-alert-enabled")) as HTMLInputElement;
    expect(enabled.checked).toBe(true);
    const threshold = screen.getByTestId("settings-cost-burn-threshold-percent") as HTMLInputElement;
    const multiplier = screen.getByTestId("settings-cost-spike-multiplier") as HTMLInputElement;
    const minAmount = screen.getByTestId("settings-cost-spike-min-amount") as HTMLInputElement;
    expect(threshold.value).toBe("90");
    expect(multiplier.value).toBe("2");
    expect(minAmount.value).toBe("1");
    expect(screen.getByText("Cost alerts")).toBeTruthy();

    fireEvent.click(enabled);
    fireEvent.change(threshold, { target: { value: "80" } });
    fireEvent.change(multiplier, { target: { value: "3.5" } });
    fireEvent.change(minAmount, { target: { value: "500" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings", {
        method: "PUT",
        body: JSON.stringify(
          expectedBody({
            cost_alert_enabled: false,
            cost_burn_threshold_percent: 80,
            cost_spike_multiplier: 3.5,
            cost_spike_min_amount: 500,
          }),
        ),
      });
    });
  });

  it("renders the email settings section and the stored-password hint", async () => {
    storedSettings = { ...baseSettings, smtp_password_set: true };
    renderPage();

    expect(await screen.findByTestId("settings-smtp-host")).toBeTruthy();
    expect(screen.getByTestId("settings-smtp-username")).toBeTruthy();
    expect(screen.getByTestId("settings-smtp-from")).toBeTruthy();
    expect(screen.getByTestId("settings-public-base-url")).toBeTruthy();
    expect(screen.getByTestId("settings-smtp-password")).toHaveAttribute(
      "placeholder",
      "Leave blank to keep the current password",
    );
    expect(screen.getByTestId("settings-smtp-password")).toHaveValue("");
    expect((screen.getByTestId("settings-smtp-port") as HTMLInputElement).value).toBe("587");
    const security = screen.getByTestId("settings-smtp-security") as HTMLSelectElement;
    expect(security.value).toBe("starttls");
    expect([...security.options].map((option) => option.value)).toEqual(["starttls", "tls", "none"]);
    expect(screen.getByText("Leave blank to keep the current password")).toBeTruthy();
  });

  it("does not show the stored-password hint when no password is configured", async () => {
    renderPage();
    await screen.findByTestId("settings-smtp-password");

    expect(screen.queryByText("Leave blank to keep the current password")).toBeNull();
  });

  it("sends a typed smtp password without smtp_password_set and clears the field afterwards", async () => {
    renderPage();
    const password = (await screen.findByTestId("settings-smtp-password")) as HTMLInputElement;
    const host = screen.getByTestId("settings-smtp-host") as HTMLInputElement;
    fireEvent.change(host, { target: { value: "smtp.example.com" } });
    fireEvent.change(password, { target: { value: "s3cret" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings", {
        method: "PUT",
        body: JSON.stringify(
          expectedBody({ smtp_host: "smtp.example.com", smtp_password: "s3cret" }),
        ),
      });
    });
    await waitFor(() => expect(password.value).toBe(""));
    expect(await screen.findByRole("status")).toHaveTextContent("Saved");
  });

  it("omits smtp_password when the password input is left blank", async () => {
    renderPage();
    await screen.findByTestId("settings-smtp-password");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings", {
        method: "PUT",
        body: JSON.stringify(expectedBody()),
      });
    });
    const put = vi.mocked(api).mock.calls.find(
      ([path, init]) => path === "/admin/settings" && init?.method === "PUT",
    );
    const sent = JSON.parse(String(put?.[1]?.body)) as Record<string, unknown>;
    expect(sent).not.toHaveProperty("smtp_password");
    expect(sent).not.toHaveProperty("smtp_password_set");
  });

  it("sends a test email to the given address and reports success", async () => {
    renderPage();
    const to = (await screen.findByTestId("settings-test-email-to")) as HTMLInputElement;
    fireEvent.change(to, { target: { value: "admin@example.com" } });
    fireEvent.click(screen.getByTestId("settings-send-test-email"));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings/test-email", {
        method: "POST",
        body: JSON.stringify({ to: "admin@example.com" }),
      });
    });
    expect(await screen.findByRole("status")).toHaveTextContent("Test email sent");
  });

  it("reports a failed test email", async () => {
    testEmailFailure = "smtp is not configured";
    renderPage();
    const to = (await screen.findByTestId("settings-test-email-to")) as HTMLInputElement;
    fireEvent.change(to, { target: { value: "admin@example.com" } });
    fireEvent.click(screen.getByTestId("settings-send-test-email"));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Test email failed");
    expect(alert).toHaveTextContent("smtp is not configured");
  });

  it("saves user-agent rules in order", async () => {
    renderPage();
    fireEvent.click(await screen.findByTestId("agent-ua-add"));
    fireEvent.click(screen.getByTestId("agent-ua-add"));
    const patterns = screen.getAllByTestId("agent-ua-pattern");
    const names = screen.getAllByTestId("agent-ua-name");
    fireEvent.change(patterns[0], { target: { value: "^a" } });
    fireEvent.change(patterns[1], { target: { value: "^b" } });
    fireEvent.change(names[1], { target: { value: "bee" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/settings", {
        method: "PUT",
        body: JSON.stringify(
          expectedBody({
            agent_ua_rules: [{ pattern: "^a" }, { pattern: "^b", name: "bee" }],
          }),
        ),
      });
    });
  });

  it("invalidates the observed samples query after saving rules", async () => {
    renderPage();
    await screen.findByTestId("agent-ua-samples-refresh");
    const sampleCalls = () =>
      vi.mocked(api).mock.calls.filter(([path]) => path === "/admin/settings/agent-ua-samples");
    await waitFor(() => expect(sampleCalls().length).toBe(1));

    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(sampleCalls().length).toBeGreaterThan(1));
  });

  it("discards added user-agent rules when cancel is clicked", async () => {
    renderPage();
    fireEvent.click(await screen.findByTestId("agent-ua-add"));
    expect(screen.getAllByTestId("agent-ua-rule-row")).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    await waitFor(() => {
      expect(screen.queryAllByTestId("agent-ua-rule-row")).toHaveLength(0);
    });
    expect(vi.mocked(api)).not.toHaveBeenCalledWith(
      "/admin/settings",
      expect.objectContaining({ method: "PUT" }),
    );
  });

  it("discards unsaved edits when cancel is clicked", async () => {
    renderPage();
    const currency = (await screen.findByTestId("settings-platform-currency")) as HTMLSelectElement;
    fireEvent.change(currency, { target: { value: "USD" } });
    expect(currency.value).toBe("USD");

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect((screen.getByTestId("settings-platform-currency") as HTMLSelectElement).value).toBe("CNY");
    });
    expect(vi.mocked(api)).not.toHaveBeenCalledWith(
      "/admin/settings",
      expect.objectContaining({ method: "PUT" }),
    );
  });
});
