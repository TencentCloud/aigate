// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { MyProjectsPage } from "./projects";

const state = vi.hoisted(() => ({
  projects: [] as Array<Record<string, unknown>>,
}));

const project = {
  id: 7,
  name: "proj-a",
  group_id: 2,
  group_name: "team-b",
  enabled: true,
  token_quota_rules: "[]",
  rpm_limit: 5,
  tpm_limit: 10,
  max_parallel_requests: 2,
  allowed_model_ids: [11],
  created_at: "",
  updated_at: "",
};

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path === "/api/user/projects") return Promise.resolve({ projects: state.projects });
    return Promise.resolve({});
  }),
}));

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <MyProjectsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("MyProjectsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    state.projects = [project];
  });

  it("lists managed projects with group, quota, limits and link to the project workspace", async () => {
    renderPage();

    const row = (await screen.findByText("proj-a")).closest("tr") as HTMLElement;
    const cells = within(row).getAllByRole("cell");
    expect(cells[0].textContent).toBe("proj-a");
    expect(cells[1].textContent).toBe("team-b");
    expect(cells[2].textContent).toBe("[]");
    expect(cells[3].textContent).toBe("5");
    expect(cells[4].textContent).toBe("10");
    expect(cells[5].textContent).toBe("2");
    expect(cells[6].textContent).toBe("Enabled");
    expect(within(row).getByRole("link", { name: "proj-a" }).getAttribute("href")).toBe(
      "/my/projects/7",
    );
  });

  it("only calls the personal projects endpoint", async () => {
    renderPage();

    await screen.findByText("proj-a");
    const paths = vi.mocked(api).mock.calls.map(([path]) => String(path));
    expect(paths).toEqual(["/api/user/projects"]);
  });

  it("shows an empty state when no project is assigned", async () => {
    state.projects = [];
    renderPage();

    expect(await screen.findByText("No projects assigned to you")).toBeTruthy();
  });
});
