// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 在全部 import 前执行，把 React 切到 development 构建；用例结束后还原。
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

import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api, downloadFile } from "@/lib/api";

import { FinopsPage } from "./index";

// mockApi 按 scope 返回项目/分组报告；period 缺省时返回当前业务月 2026-12。
const mockApi = vi.hoisted(() => {
  const fn = vi.fn((path: string) => {
    const params = new URL(path, "http://localhost").searchParams;
    const period = params.get("period") ?? "2026-12";
    return Promise.resolve({
      scope: params.get("scope"),
      period,
      period_start: period + "-01T00:00:00Z",
      period_end: period + "-28T00:00:00Z",
      generated_at: "2026-12-27T03:00:00Z",
      currency: "CNY",
      rows:
        params.get("scope") === "project"
          ? [{ project_id: 1, project_name: "Alpha", cost: "5.000000000" }]
          : [
              {
                group_id: 0,
                group_name: "未归属",
                parent_group_id: 0,
                direct_cost: "1.000000000",
                subtree_cost: "1.000000000",
              },
            ],
    });
  });
  return { fn };
});

vi.mock("@/lib/api", () => ({
  api: mockApi.fn,
  downloadFile: vi.fn(() => Promise.resolve()),
}));

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <FinopsPage />
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe("FinopsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    mockApi.fn.mockClear();
    vi.mocked(downloadFile).mockClear();
  });

  it("renders project and group showback rows with backend amount strings", async () => {
    renderPage();

    expect(screen.getByRole("heading", { name: "Cost showback" })).toBeTruthy();
    expect(await screen.findByText("Alpha")).toBeTruthy();
    expect(screen.getByText("5.000000000")).toBeTruthy();
    expect(screen.getByText("未归属")).toBeTruthy();
    expect(screen.getAllByText("1.000000000").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("CNY")).toBeTruthy();
    expect(screen.getAllByText("2026-12").length).toBeGreaterThanOrEqual(1);

    const paths = vi.mocked(api).mock.calls.map(([path]) => String(path));
    expect(paths).toContain("/admin/finops/showback?scope=project");
    expect(paths).toContain("/admin/finops/showback?scope=group");
    expect(paths.some((path) => path.includes("period="))).toBe(false);
  });

  it("downloads project and group CSV with the loaded report period", async () => {
    renderPage();
    await screen.findByText("Alpha");

    fireEvent.click(screen.getByRole("button", { name: "Export projects CSV" }));
    await waitFor(() => expect(downloadFile).toHaveBeenCalledTimes(1));
    const [projectPath, projectName] = vi.mocked(downloadFile).mock.calls[0];
    expect(projectName).toBe("showback-projects-2026-12.csv");
    const projectQuery = new URL(projectPath, "http://localhost").searchParams;
    expect(projectQuery.get("scope")).toBe("project");
    expect(projectQuery.get("format")).toBe("csv");

    fireEvent.click(screen.getByRole("button", { name: "Export groups CSV" }));
    await waitFor(() => expect(downloadFile).toHaveBeenCalledTimes(2));
    const [groupPath, groupName] = vi.mocked(downloadFile).mock.calls[1];
    expect(groupName).toBe("showback-groups-2026-12.csv");
    const groupQuery = new URL(groupPath, "http://localhost").searchParams;
    expect(groupQuery.get("scope")).toBe("group");
    expect(groupQuery.get("format")).toBe("csv");
  });

  it("requests and exports the picked month once it changes", async () => {
    renderPage();
    await screen.findByText("Alpha");

    fireEvent.change(screen.getByTestId("finops-period"), { target: { value: "2026-11" } });

    await waitFor(() => {
      const paths = vi.mocked(api).mock.calls.map(([path]) => String(path));
      expect(paths).toContain("/admin/finops/showback?scope=project&period=2026-11");
      expect(paths).toContain("/admin/finops/showback?scope=group&period=2026-11");
    });

    await waitFor(() => {
      expect(screen.getAllByText("2026-11").length).toBeGreaterThanOrEqual(1);
    });

    fireEvent.click(screen.getByRole("button", { name: "Export projects CSV" }));
    await waitFor(() => expect(downloadFile).toHaveBeenCalled());
    const [path, filename] = vi.mocked(downloadFile).mock.calls[0];
    expect(filename).toBe("showback-projects-2026-11.csv");
    const query = new URL(path, "http://localhost").searchParams;
    expect(query.get("period")).toBe("2026-11");
    expect(query.get("format")).toBe("csv");
  });
});
