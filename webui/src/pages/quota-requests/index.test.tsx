// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { QuotaRequestsPage } from "./index";

const quotaState = vi.hoisted(() => ({
  requests: [] as Array<Record<string, unknown>>,
  platformCurrency: "USD",
  listError: "",
  decideError: "",
}));

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string) => {
    if (path === "/admin/quota-requests") {
      if (quotaState.listError) return Promise.reject(new Error(quotaState.listError));
      return Promise.resolve({
        requests: quotaState.requests,
        platform_currency: quotaState.platformCurrency,
      });
    }
    if (path.startsWith("/admin/quota-requests/")) {
      if (quotaState.decideError) return Promise.reject(new Error(quotaState.decideError));
      return Promise.resolve({ id: 1, status: "approved" });
    }
    return Promise.resolve({});
  }),
}));

const pendingRequest = {
  id: 1,
  target_user_id: 1,
  target_type: "user",
  target_name: "alice",
  requester_user_id: 2,
  requester_name: "bob",
  month: "2026-12",
  unit: "token",
  amount: 500,
  reason: "Launch week traffic",
  status: "pending",
  routed_group_id: 1,
  routed_group_name: "team",
  approver_user_id: 0,
  approver_name: "",
  approver_note: "",
  created_at: "2026-12-20T10:00:00Z",
  decided_at: null,
};

const approvedRequest = {
  ...pendingRequest,
  id: 2,
  target_type: "group",
  target_name: "team api",
  unit: "cost",
  amount: 5,
  reason: "Big launch",
  status: "approved",
  approver_user_id: 1,
  approver_name: "root",
  approver_note: "Looks good",
  decided_at: "2026-12-21T10:00:00Z",
};

const expiredRequest = {
  ...pendingRequest,
  id: 3,
  target_name: "carol",
  status: "expired",
  amount: 200,
  reason: "Old request",
};

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <QuotaRequestsPage />
    </QueryClientProvider>,
  );
}

function apiCalls(path: string, method: string) {
  return vi.mocked(api).mock.calls.filter(([p, init]) => p === path && init?.method === method);
}

describe("QuotaRequestsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    quotaState.requests = [pendingRequest, approvedRequest, expiredRequest];
    quotaState.platformCurrency = "USD";
    quotaState.listError = "";
    quotaState.decideError = "";
  });

  it("defaults to the pending tab and shows only pending requests with decision actions", async () => {
    renderPage();

    expect(await screen.findByText("Launch week traffic")).toBeTruthy();
    expect(screen.getByRole("columnheader", { name: "Applicant" })).toBeTruthy();
    expect(screen.getByRole("columnheader", { name: "Target" })).toBeTruthy();
    expect(screen.getByText("alice")).toBeTruthy();
    expect(screen.getByText("bob")).toBeTruthy();
    expect(screen.getByText("500")).toBeTruthy();
    expect(screen.queryByText("Big launch")).toBeNull();
    expect(screen.queryByText("Old request")).toBeNull();
    expect(screen.getByRole("tab", { name: "Pending" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("tab", { name: "Processed" }).getAttribute("aria-selected")).toBe("false");
    expect(screen.getByRole("button", { name: "Approve" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reject" })).toBeTruthy();
    expect(vi.mocked(api).mock.calls.map(([path]) => String(path))).toContain("/admin/quota-requests");
  });

  it("approves a pending request with an empty note and refreshes the list", async () => {
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Approve" }));

    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Approve" }));

    await waitFor(() =>
      expect(apiCalls("/admin/quota-requests/1/approve", "POST")).toHaveLength(1),
    );
    expect(JSON.parse(String(apiCalls("/admin/quota-requests/1/approve", "POST")[0][1]?.body))).toEqual(
      {},
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => {
      const fetches = vi
        .mocked(api)
        .mock.calls.filter(([path]) => path === "/admin/quota-requests");
      expect(fetches.length).toBeGreaterThanOrEqual(2);
    });
  });

  it("rejects a pending request with the entered note", async () => {
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Reject" }));

    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Note (optional)"), {
      target: { value: "Too expensive" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Reject" }));

    await waitFor(() =>
      expect(apiCalls("/admin/quota-requests/1/reject", "POST")).toHaveLength(1),
    );
    expect(JSON.parse(String(apiCalls("/admin/quota-requests/1/reject", "POST")[0][1]?.body))).toEqual(
      { note: "Too expensive" },
    );
  });

  it("shows processed rows with decision details and no action buttons", async () => {
    quotaState.platformCurrency = "CNY";
    renderPage();
    fireEvent.click(await screen.findByRole("tab", { name: "Processed" }));

    expect(await screen.findByText("Big launch")).toBeTruthy();
    expect(screen.getByText("Old request")).toBeTruthy();
    expect(screen.queryByText("Launch week traffic")).toBeNull();
    expect(screen.getByText("Approved")).toBeTruthy();
    expect(screen.getByText("Expired")).toBeTruthy();
    expect(screen.getByText("root")).toBeTruthy();
    expect(screen.getByText("Looks good")).toBeTruthy();
    expect(screen.getByText("¥5.00")).toBeTruthy();
    expect(screen.getByRole("columnheader", { name: "Approver" })).toBeTruthy();
    expect(screen.getByRole("columnheader", { name: "Decided at" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Reject" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Withdraw" })).toBeNull();
  });

  it("shows an empty state for each tab when there is no matching request", async () => {
    quotaState.requests = [];
    renderPage();

    expect(await screen.findByText("No pending requests")).toBeTruthy();
    fireEvent.click(screen.getByRole("tab", { name: "Processed" }));
    expect(await screen.findByText("No processed requests")).toBeTruthy();
  });

  it("shows the list error with a retry action", async () => {
    quotaState.listError = "admin endpoints unavailable";
    renderPage();

    expect(await screen.findByText("admin endpoints unavailable")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
  });
});
