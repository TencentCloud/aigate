// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, useSearchParams } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import type { AuditLogRow } from "@/api/types";
import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api, downloadFile } from "@/lib/api";

import { AuditLogsPage } from "./index";

const apiState = vi.hoisted(() => ({
  logs: [] as AuditLogRow[],
  error: null as Error | null,
  downloadError: null as Error | null,
}));

// 只替身网络边界：页面仍走真实的 useQuery / useSearchParams / i18n。
vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path === "/admin/users") {
      return Promise.resolve({ users: [{ id: 1, username: "root" }] });
    }
    if (apiState.error) return Promise.reject(apiState.error);
    return Promise.resolve({
      logs: apiState.logs,
      total: apiState.logs.length,
      page: 1,
      page_size: 20,
    });
  }),
  downloadFile: vi.fn(() =>
    apiState.downloadError ? Promise.reject(apiState.downloadError) : Promise.resolve(),
  ),
}));

function auditRow(overrides: Partial<AuditLogRow> = {}): AuditLogRow {
  return {
    id: 7,
    created_at: "2026-12-22T10:00:00Z",
    actor_id: 1,
    actor_username: "root",
    action: "update",
    resource_type: "user",
    resource_id: 5,
    resource_name: "alice",
    changes: [{ field: "role", before: "user", after: "admin" }],
    method: "PUT",
    path: "/admin/users/5",
    status_code: 200,
    client_ip: "127.0.0.1",
    ...overrides,
  };
}

function renderPage(initialEntries: string[] = ["/audit-logs"]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  function SearchProbe() {
    const [params] = useSearchParams();
    return <div data-testid="search">{params.toString()}</div>;
  }
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter
          initialEntries={initialEntries}
          future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
        >
          <AuditLogsPage />
          <SearchProbe />
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

function listCalls() {
  return vi
    .mocked(api)
    .mock.calls.map(([path]) => String(path))
    .filter((path) => path.startsWith("/admin/audit-logs?"));
}

function searchParamsOf(path: string) {
  return new URLSearchParams(path.split("?")[1] ?? "");
}

describe("AuditLogsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    vi.mocked(downloadFile).mockClear();
    apiState.logs = [];
    apiState.error = null;
    apiState.downloadError = null;
  });

  it("renders and requests the first page of audit logs", async () => {
    apiState.logs = [auditRow()];
    renderPage();

    expect(screen.getByRole("heading", { name: "Audit logs" })).toBeTruthy();
    await waitFor(() => {
      const path = listCalls().at(-1) ?? "";
      expect(path.startsWith("/admin/audit-logs?")).toBe(true);
      const params = searchParamsOf(path);
      expect(params.get("page")).toBe("1");
      expect(params.get("page_size")).toBe("20");
    });

    const table = await screen.findByRole("table");
    expect(within(table).getByText("root")).toBeTruthy();
    expect(within(table).getByText("alice")).toBeTruthy();
    expect(within(table).getByText("Update")).toBeTruthy();
    expect(within(table).getByText("200")).toBeTruthy();
    expect(within(table).getByText("User")).toBeTruthy();
    expect(within(table).getByText("#5")).toBeTruthy();
  });

  it("writes a changed action filter into the URL and resets the page to 1", async () => {
    renderPage(["/audit-logs?page=3"]);
    await waitFor(() => expect(listCalls().length).toBeGreaterThan(0));

    fireEvent.change(screen.getByLabelText("Action"), { target: { value: "update" } });

    await waitFor(() => {
      expect(listCalls().some((path) => path.includes("action=update&page=1"))).toBe(true);
    });
    expect(screen.getByTestId("search").textContent).toContain("action=update");
    expect(screen.getByTestId("search").textContent).toContain("page=1");
  });

  it("converts a datetime-local bound to RFC3339 for the list API", async () => {
    renderPage(["/audit-logs?page=3"]);
    await waitFor(() => expect(listCalls().length).toBeGreaterThan(0));

    fireEvent.change(screen.getByLabelText("Start"), { target: { value: "2026-11-25T10:30" } });

    await waitFor(() => {
      const params = searchParamsOf(listCalls().at(-1) ?? "");
      expect(params.get("start") ?? "").toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/);
      expect(params.get("page")).toBe("1");
    });
  });

  it("writes the expanded row to the URL and shows changes and request metadata", async () => {
    apiState.logs = [
      auditRow({
        changes: [
          { field: "role", before: "user", after: "admin" },
          { field: "note", before: null, after: "created" },
        ],
      }),
    ];
    renderPage();

    const table = await screen.findByRole("table");
    fireEvent.click(within(table).getByText("root"));

    expect(screen.getByTestId("search").textContent).toContain("audit_log_id=7");
    expect(await screen.findByText("role")).toBeTruthy();
    expect(screen.getByText("user")).toBeTruthy();
    expect(screen.getByText("admin")).toBeTruthy();
    expect(screen.getByText("PUT")).toBeTruthy();
    expect(screen.getByText("/admin/users/5")).toBeTruthy();
    expect(screen.getByText("127.0.0.1")).toBeTruthy();
    expect(screen.getByText("—")).toBeTruthy();
  });

  it("shows the fallback note when a row has no field-level changes", async () => {
    apiState.logs = [auditRow({ changes: [] })];
    renderPage();

    const table = await screen.findByRole("table");
    fireEvent.click(within(table).getByText("root"));

    expect(
      await screen.findByText("No field-level detail (request-level fallback record)"),
    ).toBeTruthy();
    expect(screen.getByText("PUT")).toBeTruthy();
  });

  it("renders nested before/after values as indented JSON", async () => {
    apiState.logs = [
      auditRow({
        changes: [{ field: "config", before: { mode: "a" }, after: { mode: "b", nested: [1] } }],
      }),
    ];
    renderPage();

    const table = await screen.findByRole("table");
    fireEvent.click(within(table).getByText("root"));

    await screen.findByText("config");
    const pres = Array.from(document.querySelectorAll("pre")).map((el) => el.textContent ?? "");
    expect(pres).toContain('{\n  "mode": "a"\n}');
    expect(pres).toContain('{\n  "mode": "b",\n  "nested": [\n    1\n  ]\n}');
  });

  it("keeps unknown filter values and deleted actors selectable", async () => {
    renderPage(["/audit-logs?action=foo&resource_type=bar&actor_id=99"]);
    await waitFor(() => expect(listCalls().length).toBeGreaterThan(0));

    const actionSelect = screen.getByLabelText("Action") as HTMLSelectElement;
    expect(actionSelect.value).toBe("foo");
    expect(within(actionSelect).getByRole("option", { name: "foo" })).toBeTruthy();

    const resourceSelect = screen.getByLabelText("Resource type") as HTMLSelectElement;
    expect(resourceSelect.value).toBe("bar");
    expect(within(resourceSelect).getByRole("option", { name: "bar" })).toBeTruthy();

    const actorSelect = screen.getByLabelText("Actor") as HTMLSelectElement;
    expect(actorSelect.value).toBe("99");
    expect(within(actorSelect).getByRole("option", { name: "ID 99" })).toBeTruthy();

    const params = searchParamsOf(listCalls().at(-1) ?? "");
    expect(params.get("action")).toBe("foo");
    expect(params.get("resource_type")).toBe("bar");
    expect(params.get("actor_id")).toBe("99");
  });

  it.each([
    "/audit-logs?page=abc",
    "/audit-logs?page=0",
    "/audit-logs?page=-2",
    "/audit-logs?page=2.5",
  ])("normalizes an invalid page in %s to 1", async (initial) => {
    renderPage([initial]);

    await waitFor(() => {
      expect(searchParamsOf(listCalls().at(-1) ?? "").get("page")).toBe("1");
    });
  });

  it("exports the current filters without pagination or the expanded row", async () => {
    apiState.logs = [auditRow()];
    renderPage(["/audit-logs?action=update&actor_id=1&page=3&audit_log_id=7"]);

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));

    await waitFor(() => expect(downloadFile).toHaveBeenCalled());
    const [url, filename] = vi.mocked(downloadFile).mock.calls[0];
    expect(filename).toBe("audit-logs.csv");
    expect(url.startsWith("/admin/audit-logs/export?")).toBe(true);
    const params = new URLSearchParams(url.split("?")[1]);
    expect(params.get("action")).toBe("update");
    expect(params.get("actor_id")).toBe("1");
    expect(params.has("page")).toBe(false);
    expect(params.has("page_size")).toBe(false);
    expect(params.has("audit_log_id")).toBe(false);
  });

  it("exports without a query string when no filters are set", async () => {
    renderPage(["/audit-logs?page=3"]);

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));

    await waitFor(() => {
      expect(downloadFile).toHaveBeenCalledWith("/admin/audit-logs/export", "audit-logs.csv");
    });
  });

  it("disables export while downloading and toasts the failure", async () => {
    apiState.logs = [auditRow()];
    renderPage();
    const button = (await screen.findByRole("button", { name: "Export CSV" })) as HTMLButtonElement;
    vi.mocked(downloadFile).mockImplementationOnce(
      () =>
        new Promise((_resolve, reject) => {
          window.setTimeout(() => reject(new Error("export failed")), 0);
        }),
    );

    fireEvent.click(button);

    expect(button.disabled).toBe(true);
    expect(await screen.findByText("export failed")).toBeTruthy();
    await waitFor(() => expect(button.disabled).toBe(false));
  });

  it("refreshes the list and resets filters together with the expanded row", async () => {
    apiState.logs = [auditRow()];
    renderPage(["/audit-logs?action=update&page=3&audit_log_id=7"]);

    await screen.findByText("root");
    const before = listCalls().length;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(listCalls().length).toBeGreaterThan(before));

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(() => {
      expect(screen.getByTestId("search").textContent).toBe("page=1");
      expect(listCalls().at(-1)).toBe("/admin/audit-logs?page=1&page_size=20");
    });
  });

  it("shows the empty state when there are no audit logs", async () => {
    renderPage();

    expect(await screen.findByText("No audit logs")).toBeTruthy();
  });

  it("shows the API error message and recovers on retry", async () => {
    apiState.error = new Error("invalid actor_id");
    renderPage();

    expect(await screen.findByText("invalid actor_id")).toBeTruthy();

    apiState.error = null;
    apiState.logs = [auditRow()];
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByText("root")).toBeTruthy();
  });
});