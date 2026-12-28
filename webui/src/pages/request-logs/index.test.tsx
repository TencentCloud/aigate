// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useSearchParams } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { RequestLogDetail, RequestLogRow } from "@/api/types";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { RequestLogsPage } from "./index";

const apiState = vi.hoisted(() => ({
  logs: [] as RequestLogRow[],
  detail: null as RequestLogDetail | null,
}));

// 只替身网络边界：页面仍走真实的 useQuery / useSearchParams / i18n。
vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path.startsWith("/admin/keys")) return Promise.resolve({ keys: [] });
    if (path === "/admin/settings") return Promise.resolve({ platform_currency: "CNY", quota_unit: "token" });
    if (path === "/admin/provider-models") {
      return Promise.resolve({
        models: [{ id: 42, model_id: "gpt-4", model_name: "GPT-4" }],
      });
    }
    if (path.startsWith("/admin/request-logs/") && apiState.detail) {
      return Promise.resolve(apiState.detail);
    }
    return Promise.resolve({
      logs: apiState.logs,
      total: apiState.logs.length,
      page: 1,
      page_size: 20,
    });
  }),
}));

function logRow(overrides: Partial<RequestLogRow> = {}): RequestLogRow {
  return {
    id: "row-1",
    created_at: "2026-12-22T10:00:00Z",
    method: "POST",
    path: "/v1/chat/completions",
    model: "gpt-4",
    api_key_hash: "hash",
    username: "alice",
    key_name: "default",
    prompt_tokens: 10,
    completion_tokens: 5,
    prompt_cache_read_tokens: 0,
    cost_platform_nanos: "0",
    provider: "openai",
    ttft_ms: 5,
    status_code: 200,
    latency_ms: 20,
    stream: true,
    error: "",
    truncated: false,
    provider_model_id: 0,
    ...overrides,
  };
}

function renderPage(initialEntries: string[] = ["/request-logs"]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  function SearchProbe() {
    const [params] = useSearchParams();
    return <div data-testid="search">{params.toString()}</div>;
  }
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter
        initialEntries={initialEntries}
        future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
      >
        <RequestLogsPage />
        <SearchProbe />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("RequestLogsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    apiState.logs = [];
    apiState.detail = null;
  });

  it("renders and requests the first page of logs", async () => {
    renderPage();

    expect(screen.getByRole("heading", { name: "LLM request logs" })).toBeTruthy();
    await waitFor(() => {
      expect(api).toHaveBeenCalledWith(expect.stringContaining("page=1&page_size=20"));
    });
  });

  it("writes a changed filter into the URL and resets page to 1", async () => {
    renderPage(["/request-logs?page=3"]);

    fireEvent.change(screen.getByLabelText("Model"), { target: { value: "gpt-4" } });

    await waitFor(() => {
      expect(api).toHaveBeenCalledWith(expect.stringContaining("model=gpt-4&page=1"));
    });
  });

  it("converts a datetime-local bound to RFC3339 for the list API", async () => {
    renderPage();

    fireEvent.change(screen.getByLabelText("Start"), { target: { value: "2026-11-25T10:30" } });

    await waitFor(() => {
      const listUrls = vi
        .mocked(api)
        .mock.calls.map(([path]) => String(path))
        .filter((path) => path.startsWith("/admin/request-logs?"));
      expect(
        listUrls.some((path) =>
          /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/.test(new URLSearchParams(path.split("?")[1]).get("start") ?? ""),
        ),
      ).toBe(true);
    });
  });

  it("defaults the initial range to the last 7 days when the URL has no start/end", async () => {
    renderPage();

    await waitFor(() => {
      expect(api).toHaveBeenCalledWith(expect.stringContaining("page=1&page_size=20"));
    });

    const listUrl = vi
      .mocked(api)
      .mock.calls.map(([path]) => String(path))
      .filter((path) => path.startsWith("/admin/request-logs?"))
      .at(-1);
    const params = new URLSearchParams((listUrl ?? "").split("?")[1] ?? "");
    const start = params.get("start") ?? "";
    const end = params.get("end") ?? "";
    // 默认值必须经 timeBound 变成 RFC3339（带秒），不是裸 datetime-local。
    expect(start).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/);
    expect(end).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/);
    const delta = Date.parse(end) - Date.parse(start);
    expect(Math.abs(delta - 7 * 86400000)).toBeLessThan(2 * 3600000);
  });

  it("filters request logs by upstream model id and resets the page", async () => {
    renderPage(["/request-logs?page=3"]);

    fireEvent.click(screen.getByRole("button", { name: "More filters" }));
    fireEvent.change(screen.getByLabelText("Upstream model ID"), { target: { value: "42" } });

    await waitFor(() => {
      expect(api).toHaveBeenCalledWith(expect.stringContaining("provider_model_id=42&page=1"));
    });
  });

  it("shows the resolved upstream model name and a dash when there is none", async () => {
    apiState.logs = [
      logRow({ id: "row-1", provider_model_id: 42 }),
      logRow({ id: "row-2", provider_model_id: 0 }),
    ];
    renderPage();

    expect(await screen.findByText("GPT-4 (#42)")).toBeTruthy();
    expect(screen.getByText("—")).toBeTruthy();
  });

  it("renders a dash when the upstream model id field is absent", async () => {
    const row = logRow({ id: "row-missing" });
    delete (row as Partial<RequestLogRow>).provider_model_id;
    apiState.logs = [row];
    renderPage();

    expect(await screen.findByText("—")).toBeTruthy();
    expect(screen.queryByText(/#undefined/)).toBeNull();
  });

  it("shows the full response JSON by default and switches to the raw body", async () => {
    apiState.logs = [logRow({ id: "row-stream", stream: true })];
    apiState.detail = {
      ...logRow({ id: "row-stream", stream: true }),
      request_body: "{}",
      request_headers: "",
      response_headers: "",
      response_body:
        'data: {"choices":[{"index":0,"delta":{"reasoning_content":"hindsight_search_p"}}]}\n\n' +
        'data: {"choices":[{"index":0,"delta":{"reasoning_content":"lan"}}]}\n\n',
    };
    renderPage();

    fireEvent.click(await screen.findByText("gpt-4"));
    expect(screen.getByTestId("search").textContent).toBe("request_log_id=row-stream");

    expect((await screen.findAllByText('"reasoning_content"')).length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText('"hindsight_search_plan"')).toBeTruthy();
    expect(screen.getByRole("tab", { name: "JSON" }).getAttribute("aria-selected")).toBe("true");

    fireEvent.click(screen.getByRole("tab", { name: "Raw" }));
    expect(screen.getByText(/data: \{"choices"/)).toBeTruthy();
  });

  it("renders the markdown tab after text content and formats markdown", async () => {
    apiState.logs = [logRow({ id: "row-md", stream: true })];
    apiState.detail = {
      ...logRow({ id: "row-md", stream: true }),
      request_body: "{}",
      request_headers: "",
      response_headers: "",
      response_body:
        "data: " +
        JSON.stringify({ choices: [{ index: 0, delta: { content: "# 标题\n\n**加粗**" } }] }) +
        "\n\n",
    };
    renderPage();

    fireEvent.click(await screen.findByText("gpt-4"));
    await screen.findAllByText(/# 标题/);

    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["JSON", "Markdown", "Raw"]);

    fireEvent.click(screen.getByRole("tab", { name: "Markdown" }));
    expect(await screen.findByRole("heading", { name: "标题" })).toBeTruthy();
    expect(screen.getByText("加粗").tagName).toBe("STRONG");
    expect(screen.queryByText("# 标题")).toBeNull();
  });

  it("writes the opened log to the URL and restores it from a shared link", async () => {
    apiState.logs = [logRow({ id: "row-shared" })];
    apiState.detail = {
      ...logRow({ id: "row-shared" }),
      request_body: '{"model":"gpt-4"}',
      request_headers: "",
      response_headers: "",
      response_body: '{"ok":true}',
    };
    renderPage(["/request-logs?request_log_id=row-shared"]);

    expect(screen.getByTestId("search").textContent).toBe("request_log_id=row-shared");
    expect(await screen.findByText("Request")).toBeTruthy();
    expect(await screen.findByText('"model"')).toBeTruthy();
  });
});
