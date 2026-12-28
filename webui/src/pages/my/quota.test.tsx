const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, beforeEach, describe, expect, it, vi } from "vitest";

import { setLang } from "@/i18n";
import { api } from "@/lib/api";

import { MyQuotaPage } from "./quota";

const quotaState = vi.hoisted(() => ({
  usages: [] as Array<Record<string, unknown>>,
  requests: [] as Array<Record<string, unknown>>,
  monthlyIncrease: {
    eligible: true,
    unit: "token",
    limit: 1000,
    approved_amount: 0,
  },
  platformCurrency: "USD",
  submitError: "",
}));

vi.mock("@/lib/api", () => ({
  api: vi.fn((path: string, init?: RequestInit) => {
    const url = new URL(path, "http://localhost");
    if (url.pathname === "/api/user/quota-requests") {
      if (init?.method === "POST") {
        if (quotaState.submitError) return Promise.reject(new Error(quotaState.submitError));
        return Promise.resolve({ id: 100, status: "pending" });
      }
      return Promise.resolve({
        requests: quotaState.requests,
        monthly_increase: quotaState.monthlyIncrease,
        platform_currency: quotaState.platformCurrency,
      });
    }
    if (url.pathname === "/api/user/quota-requests/1/withdraw") {
      return Promise.resolve({ id: 1, status: "withdrawn" });
    }
    if (url.pathname === "/api/user/quota") {
      return Promise.resolve({
        user_id: url.searchParams.get("project_id") === "7" ? 7 : 1,
        usages: quotaState.usages,
      });
    }
    return Promise.resolve({});
  }),
}));

const pendingRequest = {
  id: 1,
  target_user_id: 1,
  target_type: "user",
  target_name: "alice",
  requester_user_id: 1,
  requester_name: "alice",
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
  status: "expired",
  amount: 200,
  reason: "Old request",
};

function renderPage(projectId?: number) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MyQuotaPage projectId={projectId} />
    </QueryClientProvider>,
  );
}

function apiCalls(path: string, method: string) {
  return vi.mocked(api).mock.calls.filter(([p, init]) => p === path && init?.method === method);
}

describe("MyQuotaPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    vi.mocked(api).mockClear();
    quotaState.usages = [
      {
        rule_index: 0,
        mode: "day",
        limit: 1000,
        unit: "token",
        used: "250",
        active: true,
        period_start: 1766505600,
        period_end: 1766592000,
      },
    ];
    quotaState.requests = [];
    quotaState.monthlyIncrease = {
      eligible: true,
      unit: "token",
      limit: 1000,
      approved_amount: 0,
    };
    quotaState.platformCurrency = "USD";
    quotaState.submitError = "";
  });

  it("shows quota usage returned by the signed-in user's endpoint", async () => {
    renderPage();

    expect(await screen.findByText("250 / 1,000")).toBeTruthy();
    expect(screen.getByText("Daily")).toBeTruthy();
    expect(vi.mocked(api).mock.calls.map(([path]) => String(path))).toContain("/api/user/quota");
  });

  it("shows an empty state when no periodic quota is configured", async () => {
    quotaState.usages = [];
    renderPage();

    expect(await screen.findByText("No periodic quota configured")).toBeTruthy();
  });

  it("adds project_id to the quota request when projectId is set", async () => {
    renderPage(7);

    expect(await screen.findByText("250 / 1,000")).toBeTruthy();
    expect(vi.mocked(api).mock.calls.map(([path]) => String(path))).toContain(
      "/api/user/quota?project_id=7",
    );
  });

  it("submits an increase request for the project context", async () => {
    renderPage(7);
    fireEvent.click(await screen.findByRole("button", { name: "Request increase" }));
    fireEvent.change(screen.getByLabelText("Additional quota"), { target: { value: "50" } });
    fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Launch week traffic" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit request" }));

    await waitFor(() =>
      expect(apiCalls("/api/user/quota-requests?project_id=7", "POST")).toHaveLength(1),
    );
    const [, init] = apiCalls("/api/user/quota-requests?project_id=7", "POST")[0];
    expect(JSON.parse(String(init?.body))).toEqual({ amount: 50, reason: "Launch week traffic" });
  });

  it("requires a reason before submitting", async () => {
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Request increase" }));
    fireEvent.change(screen.getByLabelText("Additional quota"), { target: { value: "50" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit request" }));

    expect(await screen.findByText("Required")).toBeTruthy();
    expect(apiCalls("/api/user/quota-requests", "POST")).toHaveLength(0);
  });

  it("rejects a non-positive amount", async () => {
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Request increase" }));
    fireEvent.change(screen.getByLabelText("Additional quota"), { target: { value: "0" } });
    fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Launch week traffic" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit request" }));

    expect(await screen.findByText("Enter a positive whole number")).toBeTruthy();
    expect(apiCalls("/api/user/quota-requests", "POST")).toHaveLength(0);
  });

  it("shows server errors inside the request dialog", async () => {
    quotaState.submitError = "a pending quota request already exists for this target this month";
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Request increase" }));
    fireEvent.change(screen.getByLabelText("Additional quota"), { target: { value: "50" } });
    fireEvent.change(screen.getByLabelText("Reason"), { target: { value: "Launch week traffic" } });
    fireEvent.click(screen.getByRole("button", { name: "Submit request" }));

    expect(
      await screen.findByText("a pending quota request already exists for this target this month"),
    ).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });

  it("hides the request button and explains ineligibility", async () => {
    quotaState.monthlyIncrease = { eligible: false, unit: "token", limit: 0, approved_amount: 0 };
    renderPage();

    expect(await screen.findByText("No monthly quota available to increase")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Request increase" })).toBeNull();
    expect(screen.getByText("No quota increase requests yet")).toBeTruthy();
  });

  it("lists requests with status labels, formats cost, and withdraws only pending ones", async () => {
    quotaState.requests = [pendingRequest, approvedRequest, expiredRequest];
    renderPage();

    expect(await screen.findByText("Pending")).toBeTruthy();
    expect(screen.getByText("Approved")).toBeTruthy();
    expect(screen.getByText("Expired")).toBeTruthy();
    expect(screen.getByText("500")).toBeTruthy();
    expect(screen.getByText("$5.00")).toBeTruthy();

    const withdrawButtons = screen.getAllByRole("button", { name: "Withdraw" });
    expect(withdrawButtons).toHaveLength(1);
    fireEvent.click(withdrawButtons[0]);
    await waitFor(() =>
      expect(apiCalls("/api/user/quota-requests/1/withdraw", "POST")).toHaveLength(1),
    );
  });
});
