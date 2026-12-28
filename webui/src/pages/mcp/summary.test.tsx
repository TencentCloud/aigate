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

import { setLang } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime, formatLatency, formatNumber, todayISO } from "@/lib/format";
import { MeContext } from "@/components/MeContext";

import { MCPSummaryPage } from "./summary";

const apiMock = vi.hoisted(() => {
  type ProbeMode = "ok" | "fail" | "reject";
  type MockState = {
    notFound: boolean;
    failDetail: boolean;
    failSummary: boolean;
    failTools: boolean;
    failCredentials: boolean;
    probe: ProbeMode;
    server: Record<string, unknown>;
    summary: Record<string, unknown>;
    tools: Record<string, unknown>[];
    credentials: Record<string, unknown>[];
  };

  function defaultState(): MockState {
    return {
      notFound: false,
      failDetail: false,
      failSummary: false,
      failTools: false,
      failCredentials: false,
      probe: "ok",
      server: {
        id: 1,
        name: "github",
        alias: "GitHub",
        prefix: "gh",
        description: "upstream repo tools",
        transport: "http",
        url: "https://mcp.example.com/mcp",
        auth_mode: "bearer",
        credential_id: 7,
        custom_headers: { "X-Custom-Secret": "super-secret-value" },
        tool_allowlist: ["create_issue"],
        tool_denylist: ["delete_repo"],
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
          tool_count: 48,
          error_kind: "",
        },
        calls: {
          total_calls: 1203,
          error_calls: 4,
          avg_latency_ms: 210,
          by_tool: [
            { tool_name: "create_issue", calls: 1000, errors: 3, avg_latency_ms: 190 },
            { tool_name: "list_repos", calls: 202, errors: 1, avg_latency_ms: 320 },
            { tool_name: "", calls: 1, errors: 0, avg_latency_ms: 12 },
          ],
          by_error_kind: [
            { error_kind: "", calls: 3 },
            { error_kind: "forbidden", calls: 1 },
          ],
          recent_failures: [
            {
              created_at: "2026-12-26T10:19:00Z",
              tool_name: "create_issue",
              namespaced_tool_name: "GitHub-create_issue",
              error_kind: "upstream_timeout",
              api_key_id: 5,
              api_key_name: "ci",
              user_id: 3,
              user_name: "alice",
              user_type: "user",
              latency_ms: 1200,
              request_id: "0123456789abcdef0123456789abcdef",
            },
            {
              created_at: "2026-12-26T10:18:00Z",
              tool_name: "list_repos",
              namespaced_tool_name: "",
              error_kind: "",
              api_key_id: 6,
              api_key_name: "",
              user_id: 4,
              user_name: "",
              user_type: "project",
              latency_ms: 350,
              request_id: "fedcba9876543210fedcba9876543210",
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
            allowed_tools: [],
          },
          {
            api_key_id: 6,
            api_key_name: "ops",
            api_key_prefix: "sk-b2",
            api_key_enabled: false,
            user_id: 4,
            user_name: "ops-owner",
            user_type: "project",
            allowed_tools: ["create_issue", "list_repos"],
          },
        ],
      },
      tools: [
        { name: "create_issue", description: "create issue", allowed: true },
        { name: "delete_repo", description: "delete repo", allowed: false },
        { name: "list_repos", description: "list repos", allowed: true },
      ],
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
    if (url.pathname === "/admin/mcp/servers/1") {
      if (state.notFound) {
        const { ApiError } = await import("@/lib/errors");
        throw new ApiError("mcp server not found", 404);
      }
      if (state.failDetail) throw new Error("detail failed");
      return state.server;
    }
    if (url.pathname === "/admin/mcp/servers/1/summary") {
      if (state.failSummary) throw new Error("summary failed");
      return state.summary;
    }
    if (url.pathname === "/admin/mcp/servers/1/tools") {
      if (state.failTools) throw new Error("tools failed");
      return { tools: state.tools };
    }
    if (url.pathname === "/admin/mcp/servers/1/test" && init?.method === "POST") {
      if (state.probe === "reject") throw new Error("probe request failed");
      if (state.probe === "fail") {
        return {
          ok: false,
          latency_ms: 0,
          server_name: "",
          server_version: "",
          tool_count: 0,
          tools_preview: [],
          error_kind: "timeout",
          message: "probe failed",
        };
      }
      return {
        ok: true,
        latency_ms: 12,
        server_name: "github",
        server_version: "1.0",
        tool_count: 3,
        tools_preview: [],
        error_kind: "",
        message: "",
      };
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

function renderPage(entry = "/mcp/1?start=2026-12-01&end=2026-12-07") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MeContext.Provider value={{ id: 1, username: "admin", role: "admin", group_id: 0, group_name: "" }}>
        <MemoryRouter initialEntries={[entry]} future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <Routes>
            <Route
              path="/mcp/:serverId"
              element={
                <>
                  <MCPSummaryPage />
                  <LocationProbe />
                </>
              }
            />
          </Routes>
        </MemoryRouter>
      </MeContext.Provider>
    </QueryClientProvider>,
  );
}

function summaryPaths(): string[] {
  return vi
    .mocked(api)
    .mock.calls.map(([path]) => String(path))
    .filter((path) => path.startsWith("/admin/mcp/servers/1/summary"));
}

describe("MCPSummaryPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    apiMock.reset();
    vi.mocked(api).mockClear();
    setLang("en");
  });

  it("renders basic info, health, KPIs, tables, authorizations and the tool catalog", async () => {
    renderPage();

    const basic = await screen.findByTestId("mcp-summary-basic");
    expect(screen.getByRole("heading", { level: 1, name: "github" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Back to MCP servers" }).getAttribute("href")).toBe("/mcp");
    expect(within(basic).getByText("GitHub")).toBeTruthy();
    expect(within(basic).getByText("gh")).toBeTruthy();
    expect(within(basic).getByText("https://mcp.example.com/mcp")).toBeTruthy();
    expect(within(basic).getByText("Bearer token")).toBeTruthy();
    expect(within(basic).getByText("Enabled")).toBeTruthy();
    expect(await within(basic).findByText("vault")).toBeTruthy();
    expect(within(basic).queryByText(/super-secret-value/)).toBeNull();
    expect(within(basic).queryByText("X-Custom-Secret")).toBeNull();
    expect(within(basic).queryByText(/credential-secret-value/)).toBeNull();

    const health = await screen.findByTestId("mcp-health-section");
    expect(within(health).getByText("Probe succeeded")).toBeTruthy();
    expect(within(health).getByText(formatDateTime("2026-12-26T10:20:00Z"))).toBeTruthy();
    expect(within(health).getByText(formatLatency(120))).toBeTruthy();
    expect(within(health).getByText(formatNumber(48))).toBeTruthy();

    const calls = screen.getByTestId("mcp-calls-section");
    expect(within(calls).getByTestId("mcp-summary-total-calls").textContent).toBe(formatNumber(1203));
    expect(within(calls).getByTestId("mcp-summary-error-calls").textContent).toBe(formatNumber(4));
    expect(within(calls).getByTestId("mcp-summary-failure-rate").textContent).toBe("0.3%");
    expect(within(calls).getByTestId("mcp-summary-avg-latency").textContent).toBe(formatLatency(210));

    const toolTab = within(calls).getByRole("tab", { name: "By tool" });
    expect(toolTab.getAttribute("aria-selected")).toBe("true");
    expect(within(calls).getByText("create_issue")).toBeTruthy();
    expect(within(calls).getByText("1,000")).toBeTruthy();
    expect(within(calls).getByText("—")).toBeTruthy();
    expect(within(calls).getByText(formatLatency(190))).toBeTruthy();

    fireEvent.click(within(calls).getByRole("tab", { name: "By error type" }));
    await waitFor(() =>
      expect(within(calls).getByRole("tab", { name: "By error type" }).getAttribute("aria-selected")).toBe("true"),
    );
    expect(within(calls).getByText("Tool returned error")).toBeTruthy();
    expect(within(calls).getByText("Forbidden")).toBeTruthy();

    fireEvent.click(within(calls).getByRole("tab", { name: "Recent failures" }));
    await waitFor(() =>
      expect(within(calls).getByRole("tab", { name: "Recent failures" }).getAttribute("aria-selected")).toBe("true"),
    );
    expect(within(calls).getByText("GitHub-create_issue")).toBeTruthy();
    expect(within(calls).getByText("list_repos")).toBeTruthy();
    expect(within(calls).getByText("ci")).toBeTruthy();
    expect(within(calls).getByText("#6")).toBeTruthy();
    expect(within(calls).getByText("alice")).toBeTruthy();
    expect(within(calls).getByText("#4")).toBeTruthy();
    expect(within(calls).getByText("project")).toBeTruthy();
    expect(within(calls).getByText("Upstream timeout")).toBeTruthy();
    expect(within(calls).getByText(formatDateTime("2026-12-26T10:19:00Z"))).toBeTruthy();
    expect(within(calls).getByText(formatLatency(1200))).toBeTruthy();
    expect(within(calls).getByText(formatLatency(350))).toBeTruthy();
    expect(within(calls).queryByText("0123456789abcdef0123456789abcdef")).toBeNull();

    const auth = screen.getByTestId("mcp-auth-section");
    expect(within(auth).getByText("All tools")).toBeTruthy();
    expect(within(auth).getByText("create_issue, list_repos")).toBeTruthy();
    expect(within(auth).getByText("ci")).toBeTruthy();
    expect(within(auth).getByText("sk-a1")).toBeTruthy();
    expect(within(auth).getByText("ops-owner")).toBeTruthy();
    expect(within(auth).getByText("project")).toBeTruthy();
    expect(within(auth).getByText("Disabled")).toBeTruthy();
    expect(within(auth).getByText("Server-level tool allow/deny lists still apply.")).toBeTruthy();

    const tools = screen.getByTestId("mcp-tools-section");
    expect(await within(tools).findByText("Total 3, allowed 2")).toBeTruthy();
    expect(within(tools).getByText("create_issue")).toBeTruthy();
    expect(within(tools).getByText("delete_repo")).toBeTruthy();
    expect(within(tools).getByText("list_repos")).toBeTruthy();
    expect(within(tools).getByText("delete repo")).toBeTruthy();
    expect(within(tools).getAllByText("Allowed")).toHaveLength(2);
    expect(within(tools).getByText("Excluded by server lists")).toBeTruthy();
  });

  it("shows the not probed state and refetches the summary after a probe returning ok=false", async () => {
    apiMock.state.summary.health = null;
    apiMock.state.probe = "fail";
    renderPage();

    await screen.findByTestId("mcp-health-section");
    expect(screen.getByText("Not probed yet")).toBeTruthy();
    expect(screen.queryByText("Latency")).toBeNull();
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));

    fireEvent.click(screen.getByRole("button", { name: "Probe again" }));

    await waitFor(() => expect(summaryPaths()).toHaveLength(2));
    expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/mcp/servers/1/test", { method: "POST" });
  });

  it("refetches the summary after a probe request rejects", async () => {
    apiMock.state.summary.health = null;
    apiMock.state.probe = "reject";
    renderPage();

    await screen.findByTestId("mcp-health-section");
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));

    fireEvent.click(screen.getByRole("button", { name: "Probe again" }));

    await waitFor(() => expect(summaryPaths()).toHaveLength(2));
    expect(vi.mocked(api)).toHaveBeenCalledWith("/admin/mcp/servers/1/test", { method: "POST" });
  });

  it("renders a failed probe with mapped errors and hides zero latency", async () => {
    apiMock.state.summary.health = {
      probed_at: "2026-12-26T10:20:00Z",
      ok: false,
      latency_ms: 0,
      tool_count: 0,
      error_kind: "timeout",
    };
    renderPage();

    const health = await screen.findByTestId("mcp-health-section");
    expect(within(health).getByText("Probe failed")).toBeTruthy();
    expect(within(health).getByText("Timed out")).toBeTruthy();
    expect(within(health).getByText(formatDateTime("2026-12-26T10:20:00Z"))).toBeTruthy();
    expect(within(health).queryByText("Latency")).toBeNull();
  });

  it("shows unknown probe errors verbatim", async () => {
    apiMock.state.summary.health = {
      probed_at: "2026-12-26T10:20:00Z",
      ok: false,
      latency_ms: 50,
      tool_count: 0,
      error_kind: "gateway_down",
    };
    renderPage();

    const health = await screen.findByTestId("mcp-health-section");
    expect(await within(health).findByText("gateway_down")).toBeTruthy();
    expect(within(health).getByText(formatLatency(50))).toBeTruthy();
  });

  it("requests the summary with the date range from the URL", async () => {
    renderPage("/mcp/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("mcp-health-section");

    expect(summaryPaths()).toContain("/admin/mcp/servers/1/summary?start=2026-12-01&end=2026-12-07");
  });

  it("defaults to the last seven days when the URL has no range", async () => {
    renderPage("/mcp/1");

    await screen.findByTestId("mcp-health-section");

    const params = new URL(summaryPaths()[0] ?? "", "http://localhost").searchParams;
    expect(params.get("start")).toBe(todayISO(-6));
    expect(params.get("end")).toBe(todayISO());
  });

  it.each([
    "start=2026-12-08&end=2026-12-01",
    "start=2026-02-30&end=2026-12-07",
  ])("cleans an invalid URL range (%s) and falls back to the default window", async (range) => {
    renderPage("/mcp/1?" + range);

    await screen.findByTestId("mcp-health-section");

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
  });

  it("rejects an invalid draft range without querying", async () => {
    renderPage("/mcp/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("mcp-health-section");
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));

    fireEvent.change(screen.getByLabelText("Start date"), { target: { value: "2026-12-08" } });

    expect(screen.getByRole("alert").textContent).toContain("Start date must not be after the end date");
    expect(summaryPaths()).toHaveLength(1);
  });

  it("updates the URL query and refetches the summary for a valid draft range", async () => {
    renderPage("/mcp/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("mcp-health-section");
    await waitFor(() => expect(summaryPaths()).toHaveLength(1));

    fireEvent.change(screen.getByLabelText("Start date"), { target: { value: "2026-12-02" } });

    await waitFor(() => {
      expect(screen.getByTestId("location-search").textContent).toContain("start=2026-12-02&end=2026-12-07");
    });
    await waitFor(() =>
      expect(summaryPaths()).toContain("/admin/mcp/servers/1/summary?start=2026-12-02&end=2026-12-07"),
    );
    expect(summaryPaths()).toHaveLength(2);
  });

  it("shows the human label for the credential auth mode", async () => {
    apiMock.state.server.auth_mode = "credential";
    renderPage();

    const basic = await screen.findByTestId("mcp-summary-basic");
    expect(await within(basic).findByText("Credential", { selector: "dd" })).toBeTruthy();
    expect(within(basic).queryByText("credential")).toBeNull();
  });

  it("switches tabs through the URL without issuing new requests", async () => {
    renderPage("/mcp/1?start=2026-12-01&end=2026-12-07");

    await screen.findByTestId("mcp-health-section");
    const totalCalls = vi.mocked(api).mock.calls.length;
    const calls = screen.getByTestId("mcp-calls-section");

    fireEvent.click(within(calls).getByRole("tab", { name: "By error type" }));

    await waitFor(() =>
      expect(within(calls).getByRole("tab", { name: "By error type" }).getAttribute("aria-selected")).toBe("true"),
    );
    expect(within(calls).getByRole("tab", { name: "By tool" }).getAttribute("aria-selected")).toBe("false");
    await waitFor(() => {
      expect(screen.getByTestId("location-search").textContent).toContain("tab=error");
    });
    expect(vi.mocked(api).mock.calls.length).toBe(totalCalls);
  });

  it("selects the recent failures tab from the URL", async () => {
    renderPage("/mcp/1?start=2026-12-01&end=2026-12-07&tab=failure");

    await screen.findByTestId("mcp-health-section");
    const calls = screen.getByTestId("mcp-calls-section");
    expect(within(calls).getByRole("tab", { name: "Recent failures" }).getAttribute("aria-selected")).toBe("true");
    expect(within(calls).getByText("GitHub-create_issue")).toBeTruthy();
  });

  it("shows zero KPIs and empty tables and authorizations when there is no data", async () => {
    apiMock.state.summary.health = null;
    apiMock.state.summary.calls = {
      total_calls: 0,
      error_calls: 0,
      avg_latency_ms: 0,
      by_tool: [],
      by_error_kind: [],
      recent_failures: [],
    };
    apiMock.state.summary.authorizations = [];
    apiMock.state.tools = [];
    renderPage();

    await screen.findByTestId("mcp-health-section");
    expect(screen.getByText("Not probed yet")).toBeTruthy();
    const calls = screen.getByTestId("mcp-calls-section");
    expect(within(calls).getByTestId("mcp-summary-total-calls").textContent).toBe("0");
    expect(within(calls).getByTestId("mcp-summary-error-calls").textContent).toBe("0");
    expect(within(calls).getByTestId("mcp-summary-failure-rate").textContent).toBe("—");
    expect(within(calls).getByTestId("mcp-summary-avg-latency").textContent).toBe("0 ms");
    expect(within(calls).getByText("No tool calls in this range")).toBeTruthy();
    fireEvent.click(within(calls).getByRole("tab", { name: "By error type" }));
    expect(await within(calls).findByText("No failed calls in this range")).toBeTruthy();
    fireEvent.click(within(calls).getByRole("tab", { name: "Recent failures" }));
    expect(await within(calls).findByText("No failures in this range")).toBeTruthy();

    const auth = screen.getByTestId("mcp-auth-section");
    expect(within(auth).getByText("No keys authorized yet")).toBeTruthy();
    const tools = screen.getByTestId("mcp-tools-section");
    expect(await within(tools).findByText("Total 0, allowed 0")).toBeTruthy();
    expect(within(tools).getByText("No tools available")).toBeTruthy();
  });

  it("isolates tool catalog failures and retries only the tool section", async () => {
    apiMock.state.failTools = true;
    renderPage();

    await screen.findByTestId("mcp-health-section");
    expect(screen.getByRole("heading", { level: 1, name: "github" })).toBeTruthy();
    expect(screen.getByText("Probe succeeded")).toBeTruthy();
    expect(screen.getByTestId("mcp-auth-section")).toBeTruthy();
    const tools = screen.getByTestId("mcp-tools-section");
    const alert = await within(tools).findByRole("alert");
    expect(alert.textContent).toContain("tools failed");
    expect(screen.queryByRole("alert")).toBe(alert);

    apiMock.state.failTools = false;
    fireEvent.click(within(tools).getByRole("button", { name: "Retry" }));

    const refreshed = screen.getByTestId("mcp-tools-section");
    expect(await within(refreshed).findByText("Total 3, allowed 2")).toBeTruthy();
  });

  it("shows a retryable error when the server lookup fails", async () => {
    apiMock.state.failDetail = true;
    renderPage("/mcp/1");

    expect(await screen.findByText("detail failed")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
    expect(summaryPaths()).toHaveLength(0);

    apiMock.state.failDetail = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByTestId("mcp-summary-basic")).toBeTruthy();
  });

  it("shows the not found state and skips the summary when the server is missing", async () => {
    apiMock.state.notFound = true;
    renderPage("/mcp/1");

    expect(await screen.findByRole("heading", { name: "MCP server not found" })).toBeTruthy();
    const back = screen.getByRole("link", { name: "Back to MCP servers" });
    expect(back.getAttribute("href")).toBe("/mcp");
    expect(summaryPaths()).toHaveLength(0);
  });

  it.each(["/mcp/abc", "/mcp/0"])("shows the not found state for invalid id %s without querying", async (entry) => {
    renderPage(entry);

    expect(await screen.findByRole("heading", { name: "MCP server not found" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "Back to MCP servers" }).getAttribute("href")).toBe("/mcp");
    expect(vi.mocked(api).mock.calls).toHaveLength(0);
  });

  it("falls back to #credential_id when the credential lookup fails", async () => {
    apiMock.state.failCredentials = true;
    renderPage();

    const basic = await screen.findByTestId("mcp-summary-basic");
    expect(await within(basic).findByText("#7")).toBeTruthy();
  });
});
