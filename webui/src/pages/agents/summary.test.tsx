// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { MeContext } from "@/components/MeContext";
import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime, formatLatency, formatNumber, todayISO } from "@/lib/format";

import { AgentSummaryPage } from "./summary";

const apiMock = vi.hoisted(() => {
  type RefreshMode = "ok" | "reject" | "error502" | "pending";
  type MockState = {
    notFound: boolean;
    failDetail: boolean;
    failSummary: boolean;
    failCredentials: boolean;
    refresh: RefreshMode;
    resolveRefresh: (() => void) | null;
    agent: Record<string, unknown>;
    summary: Record<string, unknown>;
    credentials: Record<string, unknown>[];
  };

  function defaultState(): MockState {
    return {
      notFound: false,
      failDetail: false,
      failSummary: false,
      failCredentials: false,
      refresh: "ok",
      resolveRefresh: null,
      agent: {
        id: 1,
        name: "weather",
        description: "Weather agent",
        card_url: "https://agents.example.test/weather",
        jsonrpc_url: "https://gateway.example.test/a2a/weather",
        protocol_version: "1.0",
        card: {
          name: "weather-card",
          instructions: "raw-card-marker",
          skills: [
            { id: "forecast", name: "Forecast", description: "Weather forecast" },
            { id: "legacy", name: "", description: "" },
          ],
        },
        card_fetched_at: "2026-12-25T08:00:00Z",
        auth_mode: "credential",
        credential_id: 7,
        timeout_seconds: 60,
        enabled: true,
        created_at: "2026-12-20T08:00:00Z",
        updated_at: "2026-12-25T09:30:00Z",
      },
      summary: {
        health: {
          probed_at: "2026-12-26T10:20:00Z",
          ok: true,
          latency_ms: 120,
          skill_count: 3,
          error_kind: "",
        },
        calls: {
          total_calls: 1203,
          error_calls: 4,
          avg_latency_ms: 210,
          by_method: [
            { method: "message/send", calls: 1000, errors: 3, avg_latency_ms: 190 },
            { method: "tasks/get", calls: 202, errors: 1, avg_latency_ms: 320 },
            { method: "", calls: 1, errors: 0, avg_latency_ms: 12 },
          ],
          by_error_kind: [
            { error_kind: "upstream_timeout", calls: 2 },
            { error_kind: "upstream_error", calls: 1 },
            { error_kind: "unknown_kind", calls: 1 },
            { error_kind: "", calls: 1 },
            { error_kind: "client_canceled", calls: 1 },
            { error_kind: "upstream_unreachable", calls: 1 },
            { error_kind: "invalid_request", calls: 1 },
          ],
          recent_failures: [
            {
              created_at: "2026-12-26T10:19:00Z",
              method: "message/send",
              error_kind: "upstream_timeout",
              status_code: 504,
              api_key_id: 5,
              api_key_name: "ci",
              user_id: 3,
              user_name: "alice",
              user_type: "user",
              latency_ms: 1200,
              request_id: "00000000000000000000000000000001",
            },
            {
              created_at: "2026-12-26T10:18:00Z",
              method: "",
              error_kind: "client_canceled",
              status_code: 0,
              api_key_id: 6,
              api_key_name: "",
              user_id: 4,
              user_name: "",
              user_type: "project",
              latency_ms: 350,
              request_id: "00000000000000000000000000000002",
            },
          ],
        },
        authorizations: [
          {
            api_key_id: 5,
            api_key_name: "ci",
            api_key_prefix: "sk-a1",
            api_key_enabled: true,
            user_id: 3,
            user_name: "alice",
            user_type: "user",
          },
          {
            api_key_id: 6,
            api_key_name: "",
            api_key_prefix: "sk-b2",
            api_key_enabled: false,
            user_id: 4,
            user_name: "",
            user_type: "project",
          },
        ],
      },
      credentials: [
        { id: 7, name: "vault", secrets: [{ key: "token", value: "credential-secret-value" }] },
      ],
    };
  }

  const state = defaultState();

  function reset() {
    Object.assign(state, defaultState());
  }

  async function call(path: string, init?: RequestInit): Promise<unknown> {
    const url = new URL(path, "http://localhost");
    if (url.pathname === "/admin/agents/1") {
      if (state.notFound) {
        const { ApiError } = await import("@/lib/errors");
        throw new ApiError("agent not found", 404);
      }
      if (state.failDetail) throw new Error("detail failed");
      return state.agent;
    }
    if (url.pathname === "/admin/agents/1/summary") {
      if (state.failSummary) throw new Error("summary failed");
      return state.summary;
    }
    if (url.pathname === "/admin/agents/1/refresh" && init?.method === "POST") {
      if (state.refresh === "pending") {
        return await new Promise((resolve) => {
          state.resolveRefresh = () => resolve(state.agent);
        });
      }
      if (state.refresh === "reject") throw new Error("probe request failed");
      if (state.refresh === "error502") {
        const { ApiError } = await import("@/lib/errors");
        throw new ApiError("upstream probe failed", 502);
      }
      return state.agent;
    }
    if (url.pathname === "/admin/credentials") {
      if (state.failCredentials) throw new Error("credential lookup failed");
      return { credentials: state.credentials };
    }
    return {};
  }

  reset();
  return { call: vi.fn(call), state, reset };
});

vi.mock("@/lib/api", () => ({ api: apiMock.call }));

function LocationProbe() {
  const location = useLocation();
  return <output data-testid="location-search">{location.search}</output>;
}

function renderPage(entry = "/agents/1?start=2026-12-01&end=2026-12-07") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  // 列表查询未挂载：预置缓存以便断言刷新后 ["agents"] 被标记失效。
  client.setQueryData(["agents"], { agents: [] });
  render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ id: 1, username: "admin", role: "admin", group_id: 0, group_name: "" }}>
        <ToastProvider>
          <MemoryRouter initialEntries={[entry]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
            <Routes>
              <Route
                path="/agents/:agentId"
                element={
                  <>
                    <AgentSummaryPage />
                    <LocationProbe />
                  </>
                }
              />
            </Routes>
          </MemoryRouter>
        </ToastProvider>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
  return { client };
}

function summaryPaths(): string[] {
  return vi
    .mocked(api)
    .mock.calls.map(([path]) => String(path))
    .filter((path) => path.startsWith("/admin/agents/1/summary"));
}

function detailPaths(): string[] {
  return vi
    .mocked(api)
    .mock.calls.map(([path]) => String(path))
    .filter((path) => path === "/admin/agents/1");
}

describe("AgentSummaryPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    apiMock.reset();
    vi.mocked(api).mockClear();
    setLang("en");
  });

  it("renders basic info, skills, health, KPIs, tables and authorizations", async () => {
    renderPage();

    const basic = await screen.findByTestId("agent-summary-basic");
    expect(screen.getByRole("heading", { level: 1, name: "weather" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Back to agents" }).getAttribute("href")).toBe("/agents");
    expect(within(basic).getByText("Enabled")).toBeTruthy();
    expect(within(basic).getByText("Weather agent")).toBeTruthy();
    expect(within(basic).getByText("https://agents.example.test/weather")).toBeTruthy();
    expect(within(basic).getByText("https://gateway.example.test/a2a/weather")).toBeTruthy();
    expect(within(basic).getByText("1.0")).toBeTruthy();
    expect(await within(basic).findByText("Credential", { selector: "dd" })).toBeTruthy();
    expect(await within(basic).findByText("vault")).toBeTruthy();
    expect(within(basic).getByText("60")).toBeTruthy();
    expect(within(basic).getByText(formatDateTime("2026-12-25T08:00:00Z"))).toBeTruthy();
    expect(within(basic).getByText(formatDateTime("2026-12-20T08:00:00Z"))).toBeTruthy();
    expect(within(basic).getByText(formatDateTime("2026-12-25T09:30:00Z"))).toBeTruthy();
    expect(within(basic).getByText("Forecast · Weather forecast")).toBeTruthy();
    expect(within(basic).getByText("legacy")).toBeTruthy();
    expect(within(basic).queryByText("raw-card-marker")).toBeNull();
    expect(within(basic).queryByText("weather-card")).toBeNull();
    expect(within(basic).queryByText(/credential-secret-value/)).toBeNull();
    expect(within(basic).queryByText("credential")).toBeNull();
    expect(within(basic).queryByText("#0")).toBeNull();

    const health = await screen.findByTestId("agent-health-section");
    expect(within(health).getByText("Probe succeeded")).toBeTruthy();
    expect(within(health).getByText("Probed at")).toBeTruthy();
    expect(within(health).getByText(formatDateTime("2026-12-26T10:20:00Z"))).toBeTruthy();
    expect(within(health).getByText("Latency")).toBeTruthy();
    expect(within(health).getByText(formatLatency(120))).toBeTruthy();
    expect(within(health).getByText("Skills")).toBeTruthy();
    expect(within(health).getByText(formatNumber(3))).toBeTruthy();

    const calls = screen.getByTestId("agent-calls-section");
    expect(within(calls).getByTestId("agent-summary-total-calls").textContent).toBe(formatNumber(1203));
    expect(within(calls).getByTestId("agent-summary-error-calls").textContent).toBe(formatNumber(4));
    expect(within(calls).getByTestId("agent-summary-failure-rate").textContent).toBe("0.3%");
    expect(within(calls).getByTestId("agent-summary-avg-latency").textContent).toBe(formatLatency(210));

    const methodTab = within(calls).getByRole("tab", { name: "By method" });
    expect(methodTab.getAttribute("aria-selected")).toBe("true");
    expect(within(calls).getAllByRole("columnheader").map((header) => header.textContent)).toEqual([
      "Method",
      "Calls",
      "Failures",
      "Average latency",
    ]);
    expect(within(calls).getByText("message/send")).toBeTruthy();
    expect(within(calls).getByText(formatNumber(1000))).toBeTruthy();
    expect(within(calls).getByText("—")).toBeTruthy();
    expect(within(calls).getByText(formatLatency(190))).toBeTruthy();

    fireEvent.click(within(calls).getByRole("tab", { name: "By error type" }));
    await waitFor(() =>
      expect(within(calls).getByRole("tab", { name: "By error type" }).getAttribute("aria-selected")).toBe("true"),
    );
    expect(within(calls).getAllByRole("columnheader").map((header) => header.textContent)).toEqual([
      "Error type",
      "Count",
    ]);
    expect(within(calls).getByText("Invalid request")).toBeTruthy();
    expect(within(calls).getByText("Client canceled")).toBeTruthy();
    expect(within(calls).getByText("Upstream timeout")).toBeTruthy();
    expect(within(calls).getByText("Upstream unreachable")).toBeTruthy();
    expect(within(calls).getByText("Upstream error")).toBeTruthy();
    expect(within(calls).getByText("Unknown error")).toBeTruthy();
    expect(within(calls).getByText("unknown_kind")).toBeTruthy();

    fireEvent.click(within(calls).getByRole("tab", { name: "Recent failures" }));
    await waitFor(() =>
      expect(within(calls).getByRole("tab", { name: "Recent failures" }).getAttribute("aria-selected")).toBe(
        "true",
      ),
    );
    expect(within(calls).getAllByRole("columnheader").map((header) => header.textContent)).toEqual([
      "Time",
      "Method",
      "Key",
      "Owner",
      "Error type",
      "Status code",
      "Latency",
    ]);
    expect(within(calls).getByText(formatDateTime("2026-12-26T10:19:00Z"))).toBeTruthy();
    expect(within(calls).getByText("message/send")).toBeTruthy();
    expect(within(calls).getByText("ci")).toBeTruthy();
    expect(within(calls).getByText("#6")).toBeTruthy();
    expect(within(calls).getByText("alice")).toBeTruthy();
    expect(within(calls).getByText("#4")).toBeTruthy();
    expect(within(calls).getByText("project")).toBeTruthy();
    expect(within(calls).getByText("Upstream timeout")).toBeTruthy();
    expect(within(calls).getByText("Client canceled")).toBeTruthy();
    expect(within(calls).getByText("504")).toBeTruthy();
    expect(within(calls).getAllByText("—")).toHaveLength(2);
    expect(within(calls).getByText(formatLatency(1200))).toBeTruthy();
    expect(within(calls).getByText(formatLatency(350))).toBeTruthy();
    expect(within(calls).queryByText("00000000000000000000000000000001")).toBeNull();

    const auth = screen.getByTestId("agent-auth-section");
    expect(within(auth).getByRole("columnheader", { name: "Key" })).toBeTruthy();
    expect(within(auth).getByRole("columnheader", { name: "Owner" })).toBeTruthy();
    expect(within(auth).getByRole("columnheader", { name: "Key status" })).toBeTruthy();
    expect(within(auth).getByText("ci")).toBeTruthy();
    expect(within(auth).getByText("sk-a1")).toBeTruthy();
    expect(within(auth).getByText("#6")).toBeTruthy();
    expect(within(auth).getByText("sk-b2")).toBeTruthy();
    expect(within(auth).getByText("alice")).toBeTruthy();
    expect(within(auth).getByText("#4")).toBeTruthy();
    expect(within(auth).getByText("project")).toBeTruthy();
    expect(within(auth).getByText("Enabled")).toBeTruthy();
    expect(within(auth).getByText("Disabled")).toBeTruthy();
    expect(
      within(auth).getByText("Authorization applies to the whole agent and is configured on the key."),
    ).toBeTruthy();
  });

  it("shows the not probed state without latency or skill count", async () => {
    apiMock.state.summary.health = null;
    renderPage();

    const health = await screen.findByTestId("agent-health-section");
    expect(within(health).getByText("Not probed yet")).toBeTruthy();
    expect(within(health).queryByText("Probed at")).toBeNull();
    expect(within(health).queryByText("Latency")).toBeNull();
    expect(within(health).queryByText("Skills")).toBeNull();
  });

  it("renders a failed probe with a mapped error and hides zero latency", async () => {
    apiMock.state.summary.health = {
      probed_at: "2026-12-26T10:20:00Z",
      ok: false,
      latency_ms: 0,
      skill_count: 0,
      error_kind: "invalid_card",
    };
    renderPage();

    const health = await screen.findByTestId("agent-health-section");
    expect(within(health).getByText("Probe failed")).toBeTruthy();
    expect(within(health).getByText("Invalid card")).toBeTruthy();
    expect(within(health).getByText(formatDateTime("2026-12-26T10:20:00Z"))).toBeTruthy();
    expect(within(health).queryByText("Latency")).toBeNull();
    expect(within(health).queryByText("Skills")).toBeNull();
  });

  it.each([
    ["timeout", "Timed out"],
    ["unauthorized", "Unauthorized"],
    ["unreachable", "Upstream unreachable"],
    ["invalid_card", "Invalid card"],
    ["invalid_config", "Invalid configuration"],
    ["gateway_down", "gateway_down"],
  ])("maps the probe error kind %s", async (kind, label) => {
    apiMock.state.summary.health = {
      probed_at: "2026-12-26T10:20:00Z",
      ok: false,
      latency_ms: 50,
      skill_count: 0,
      error_kind: kind,
    };
    renderPage();

    const health = await screen.findByTestId("agent-health-section");
    expect(within(health).getByText(label)).toBeTruthy();
    expect(within(health).getByText(formatLatency(50))).toBeTruthy();
  });

  it("posts a refresh, disables the button while pending, and invalidates detail, summary and list after success", async () => {
    setLang("zh-CN");
    apiMock.state.refresh = "pending";
    const { client } = renderPage();
    await screen.findByTestId("agent-health-section");
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));
    await waitFor(() => expect(detailPaths()).toHaveLength(1));
    expect(client.getQueryState(["agents"])?.isInvalidated).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "重新探测" }));
    await waitFor(() => expect(api).toHaveBeenCalledWith("/admin/agents/1/refresh", { method: "POST" }));
    await waitFor(() =>
      expect((screen.getByRole("button", { name: "重新探测" }) as HTMLButtonElement).disabled).toBe(true),
    );
    apiMock.state.resolveRefresh?.();

    await waitFor(() => expect(detailPaths().length).toBeGreaterThan(1));
    await waitFor(() => expect(summaryPaths().length).toBeGreaterThan(1));
    await waitFor(() => expect(client.getQueryState(["agents"])?.isInvalidated).toBe(true));
    await waitFor(() =>
      expect((screen.getByRole("button", { name: "重新探测" }) as HTMLButtonElement).disabled).toBe(false),
    );
  });

  it.each([
    ["reject", "probe request failed"],
    ["error502", "upstream probe failed"],
  ] as const)(
    "refetches detail and summary and invalidates the list when the refresh fails (%s)",
    async (mode, message) => {
      setLang("zh-CN");
      apiMock.state.refresh = mode;
      const { client } = renderPage();
      await screen.findByTestId("agent-health-section");
      await waitFor(() => expect(summaryPaths()).toHaveLength(1));
      await waitFor(() => expect(detailPaths()).toHaveLength(1));

      fireEvent.click(screen.getByRole("button", { name: "重新探测" }));

      expect(await screen.findByText(message)).toBeTruthy();
      await waitFor(() => expect(detailPaths().length).toBeGreaterThan(1));
      await waitFor(() => expect(summaryPaths().length).toBeGreaterThan(1));
      await waitFor(() => expect(client.getQueryState(["agent", 1])?.isInvalidated).toBe(false));
      await waitFor(() => expect(client.getQueryState(["agents"])?.isInvalidated).toBe(true));
    },
  );

  it("switches tabs through the URL without issuing new requests", async () => {
    renderPage();
    await screen.findByTestId("agent-health-section");
    const totalCalls = vi.mocked(api).mock.calls.length;
    const calls = screen.getByTestId("agent-calls-section");

    fireEvent.click(within(calls).getByRole("tab", { name: "By error type" }));

    await waitFor(() =>
      expect(within(calls).getByRole("tab", { name: "By error type" }).getAttribute("aria-selected")).toBe("true"),
    );
    expect(within(calls).getByRole("tab", { name: "By method" }).getAttribute("aria-selected")).toBe("false");
    await waitFor(() => {
      expect(screen.getByTestId("location-search").textContent).toContain("tab=error");
    });
    expect(vi.mocked(api).mock.calls.length).toBe(totalCalls);
  });

  it("restores the recent failures tab from the URL", async () => {
    renderPage("/agents/1?start=2026-12-01&end=2026-12-07&tab=failure");
    await screen.findByTestId("agent-health-section");
    const calls = screen.getByTestId("agent-calls-section");
    expect(within(calls).getByRole("tab", { name: "Recent failures" }).getAttribute("aria-selected")).toBe("true");
    expect(within(calls).getByText("alice")).toBeTruthy();
  });

  it("falls back to the method tab for an unknown tab value", async () => {
    renderPage("/agents/1?start=2026-12-01&end=2026-12-07&tab=bogus");
    await screen.findByTestId("agent-health-section");
    const calls = screen.getByTestId("agent-calls-section");
    expect(within(calls).getByRole("tab", { name: "By method" }).getAttribute("aria-selected")).toBe("true");
    expect(within(calls).getByText("message/send")).toBeTruthy();
  });

  it("shows zero KPIs, empty tables and empty authorizations when there is no data", async () => {
    apiMock.state.summary.health = null;
    apiMock.state.summary.calls = {
      total_calls: 0,
      error_calls: 0,
      avg_latency_ms: 0,
      by_method: [],
      by_error_kind: [],
      recent_failures: [],
    };
    apiMock.state.summary.authorizations = [];
    renderPage();

    const health = await screen.findByTestId("agent-health-section");
    expect(within(health).getByText("Not probed yet")).toBeTruthy();
    const calls = screen.getByTestId("agent-calls-section");
    expect(within(calls).getByTestId("agent-summary-total-calls").textContent).toBe("0");
    expect(within(calls).getByTestId("agent-summary-error-calls").textContent).toBe("0");
    expect(within(calls).getByTestId("agent-summary-failure-rate").textContent).toBe("—");
    expect(within(calls).getByTestId("agent-summary-avg-latency").textContent).toBe("0 ms");
    expect(within(calls).getByText("No calls in this range")).toBeTruthy();
    fireEvent.click(within(calls).getByRole("tab", { name: "By error type" }));
    expect(await within(calls).findByText("No failed calls in this range")).toBeTruthy();
    fireEvent.click(within(calls).getByRole("tab", { name: "Recent failures" }));
    expect(await within(calls).findByText("No failures in this range")).toBeTruthy();

    const auth = screen.getByTestId("agent-auth-section");
    expect(within(auth).getByText("No keys authorized yet")).toBeTruthy();
    expect(within(auth).queryByRole("table")).toBeNull();
  });

  it("rounds the failure rate to one decimal and trims trailing zeros", async () => {
    apiMock.state.summary.calls = {
      total_calls: 200,
      error_calls: 2,
      avg_latency_ms: 210,
      by_method: [],
      by_error_kind: [],
      recent_failures: [],
    };
    renderPage();

    await screen.findByTestId("agent-calls-section");
    expect(screen.getByTestId("agent-summary-failure-rate").textContent).toBe("1%");
  });

  it("requests the summary with the date range from the URL", async () => {
    renderPage("/agents/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("agent-health-section");

    expect(summaryPaths()).toContain("/admin/agents/1/summary?start=2026-12-01&end=2026-12-07");
  });

  it("defaults to the last seven days when the URL has no range", async () => {
    renderPage("/agents/1");

    await screen.findByTestId("agent-health-section");

    const params = new URL(summaryPaths()[0] ?? "", "http://localhost").searchParams;
    expect(params.get("start")).toBe(todayISO(-6));
    expect(params.get("end")).toBe(todayISO());
  });

  it.each(["start=2026-12-08&end=2026-12-01", "start=2026-02-30&end=2026-12-07"])(
    "cleans an invalid URL range (%s) and falls back to the default window",
    async (range) => {
      renderPage("/agents/1?" + range);

      await screen.findByTestId("agent-health-section");

      const requested = summaryPaths().join(" ");
      expect(requested).not.toContain("start=2026-12-08");
      expect(requested).not.toContain("start=2026-02-30");
      const params = new URL(summaryPaths()[0] ?? "", "http://localhost").searchParams;
      expect(params.get("start")).toBe(todayISO(-6));
      expect(params.get("end")).toBe(todayISO());
      await waitFor(() => {
        const search = screen.getByTestId("location-search").textContent ?? "";
        expect(search).not.toContain("start=");
        expect(search).not.toContain("end=");
      });
    },
  );

  it("rejects an invalid draft range without querying", async () => {
    renderPage("/agents/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("agent-health-section");
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));

    fireEvent.change(screen.getByLabelText("Start date"), { target: { value: "2026-12-08" } });

    expect(screen.getByRole("alert").textContent).toContain("Start date must not be after the end date.");
    expect(summaryPaths()).toHaveLength(1);
  });

  it("updates the URL query and refetches the summary for a valid draft range", async () => {
    renderPage("/agents/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("agent-health-section");
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));

    fireEvent.change(screen.getByLabelText("Start date"), { target: { value: "2026-12-02" } });

    await waitFor(() => {
      expect(screen.getByTestId("location-search").textContent).toContain("start=2026-12-02&end=2026-12-07");
    });
    await waitFor(() =>
      expect(summaryPaths()).toContain("/admin/agents/1/summary?start=2026-12-02&end=2026-12-07"),
    );
    expect(summaryPaths()).toHaveLength(2);
  });

  it("falls back to #credential_id when the credential lookup fails without blocking other sections", async () => {
    apiMock.state.failCredentials = true;
    renderPage();

    const basic = await screen.findByTestId("agent-summary-basic");
    expect(await within(basic).findByText("#7")).toBeTruthy();
    expect(await screen.findByTestId("agent-health-section")).toBeTruthy();
    expect(await screen.findByTestId("agent-calls-section")).toBeTruthy();
    expect(await screen.findByTestId("agent-auth-section")).toBeTruthy();
  });

  it("falls back to #credential_id when the referenced credential is missing", async () => {
    apiMock.state.agent.credential_id = 9;
    renderPage();

    const basic = await screen.findByTestId("agent-summary-basic");
    expect(await within(basic).findByText("#9")).toBeTruthy();
  });

  it("shows a dash for credential_id 0 and maps auth mode none through i18n", async () => {
    apiMock.state.agent.auth_mode = "none";
    apiMock.state.agent.credential_id = 0;
    renderPage();

    const basic = await screen.findByTestId("agent-summary-basic");
    expect(within(basic).getByText("None", { selector: "dd" })).toBeTruthy();
    expect(within(basic).getByText("—", { selector: "dd" })).toBeTruthy();
    expect(within(basic).queryByText("#0")).toBeNull();
    expect(within(basic).queryByText("none")).toBeNull();
  });

  it("shows the empty skills placeholder when the card has no skills", async () => {
    apiMock.state.agent.card = { name: "weather-card" };
    renderPage();

    const basic = await screen.findByTestId("agent-summary-basic");
    expect(within(basic).getByText("No skills in the card snapshot")).toBeTruthy();
    expect(within(basic).queryByText("Forecast · Weather forecast")).toBeNull();
  });

  it("shows the not found state when the agent is missing", async () => {
    apiMock.state.notFound = true;
    renderPage("/agents/1");

    expect(await screen.findByRole("heading", { name: "Agent not found" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Back to agents" }).getAttribute("href")).toBe("/agents");
    expect(screen.queryByTestId("agent-summary-basic")).toBeNull();
    expect(screen.queryByTestId("agent-health-section")).toBeNull();
    expect(screen.queryByTestId("agent-calls-section")).toBeNull();
    expect(screen.queryByTestId("agent-auth-section")).toBeNull();
    expect(summaryPaths()).toHaveLength(0);
  });

  it.each(["/agents/abc", "/agents/0"])(
    "shows the not found state for invalid id %s without querying",
    async (entry) => {
      renderPage(entry);

      expect(await screen.findByRole("heading", { name: "Agent not found" })).toBeTruthy();
      expect(screen.getByRole("link", { name: "Back to agents" }).getAttribute("href")).toBe("/agents");
      expect(vi.mocked(api).mock.calls).toHaveLength(0);
    },
  );

  it("shows a retryable error when the agent lookup fails and recovers after retry", async () => {
    apiMock.state.failDetail = true;
    renderPage("/agents/1");

    expect(await screen.findByText("detail failed")).toBeTruthy();
    const retry = screen.getByRole("button", { name: "Retry" });
    expect(screen.queryByTestId("agent-summary-basic")).toBeNull();

    apiMock.state.failDetail = false;
    fireEvent.click(retry);

    expect(await screen.findByTestId("agent-summary-basic")).toBeTruthy();
    expect(await screen.findByTestId("agent-health-section")).toBeTruthy();
  });

  it("isolates summary failures and retries only the summary section", async () => {
    apiMock.state.failSummary = true;
    renderPage("/agents/1");

    expect(await screen.findByTestId("agent-summary-basic")).toBeTruthy();
    expect(screen.queryByTestId("agent-health-section")).toBeNull();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("summary failed");
    expect(screen.queryByTestId("agent-calls-section")).toBeNull();
    expect(screen.queryByTestId("agent-auth-section")).toBeNull();
    const detailCallsBefore = detailPaths().length;

    apiMock.state.failSummary = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));

    expect(await screen.findByTestId("agent-health-section")).toBeTruthy();
    expect(detailPaths().length).toBe(detailCallsBefore);
  });
});
