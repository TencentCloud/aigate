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

import type { NotificationItem, NotificationList } from "@/api/types";
import { ToastProvider } from "@/components/ui/Toast";
import { setLang } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";

import { MyNotificationsPage } from "./notifications";

vi.mock("@/lib/api", () => ({ api: vi.fn() }));

const unreadItem: NotificationItem = {
  id: 7,
  type: "alert",
  title: "Quota exceeded",
  body: "line one\nline two <b>bold</b>",
  link: "/my/notifications-link",
  read_at: null,
  created_at: "2026-01-02T03:04:05Z",
};

const readItem: NotificationItem = {
  id: 8,
  type: "info",
  title: "Already read",
  body: "done",
  link: "/my/notifications-link",
  read_at: "2026-01-02T04:00:00Z",
  created_at: "2026-01-01T00:00:00Z",
};

let notifications: NotificationItem[] = [];
let total = 0;
let unreadCount = 0;

const LIST_PATH = "/api/user/notifications?status=all&page=1&page_size=20";

function LocationProbe() {
  const location = useLocation();
  return <div data-testid="location">{location.pathname}</div>;
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ToastProvider>
        <MemoryRouter
          initialEntries={["/my/notifications"]}
          future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
        >
          <LocationProbe />
          <Routes>
            <Route path="/my/notifications" element={<MyNotificationsPage />} />
            <Route path="/my/notifications-link" element={<div>link destination</div>} />
          </Routes>
        </MemoryRouter>
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe("MyNotificationsPage", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  beforeEach(() => {
    setLang("en");
    notifications = [];
    total = 0;
    unreadCount = 0;
    vi.mocked(api).mockReset();
    vi.mocked(api).mockImplementation((path: string, init?: RequestInit) => {
      if (init?.method === "POST") return Promise.resolve({});
      const url = new URL(path, "http://localhost");
      if (url.pathname === "/api/user/notifications") {
        const page = Number(url.searchParams.get("page") ?? "1");
        const data: NotificationList = {
          notifications,
          total,
          unread_count: unreadCount,
          page,
          page_size: 20,
        };
        return Promise.resolve(data);
      }
      return Promise.resolve({});
    });
  });

  it("shows the empty state and requests the first page of all notifications", async () => {
    renderPage();

    expect(await screen.findByText("No notifications yet")).toBeTruthy();
    expect(vi.mocked(api)).toHaveBeenCalledWith(LIST_PATH);
  });

  it("renders titles, plain-text bodies, timestamps and unread dots", async () => {
    notifications = [unreadItem, readItem];
    total = 2;
    unreadCount = 1;
    const { container } = renderPage();

    const unreadRow = await screen.findByTestId("notification-7");
    const readRow = screen.getByTestId("notification-8");

    expect(within(unreadRow).getByText("Quota exceeded").className).toContain("font-semibold");
    expect(within(readRow).getByText("Already read").className).not.toContain("font-semibold");
    expect(within(unreadRow).getAllByTestId("notification-unread-dot")).toHaveLength(1);
    expect(within(readRow).queryByTestId("notification-unread-dot")).toBeNull();

    const body = within(unreadRow).getByText(/line one/);
    expect(body.className).toContain("whitespace-pre-wrap");
    expect(body.textContent).toBe("line one\nline two <b>bold</b>");
    expect(container.querySelector("b")).toBeNull();
    expect(within(unreadRow).getByText(formatDateTime(unreadItem.created_at))).toBeTruthy();
  });

  it("requests unread notifications when switching to the unread tab", async () => {
    renderPage();
    await screen.findByText("No notifications yet");

    fireEvent.click(screen.getByRole("button", { name: "Unread" }));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith(
        "/api/user/notifications?status=unread&page=1&page_size=20",
      );
    });
    expect(await screen.findByText("No unread notifications")).toBeTruthy();
  });

  it("marks an unread item as read and opens its internal link", async () => {
    notifications = [unreadItem];
    total = 1;
    unreadCount = 1;
    renderPage();

    fireEvent.click(await screen.findByTestId("notification-7"));

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/api/user/notifications/7/read", {
        method: "POST",
      });
    });
    expect(await screen.findByText("link destination")).toBeTruthy();
    expect(screen.getByTestId("location").textContent).toBe("/my/notifications-link");
  });

  it("opens an already-read item from its action button without marking it again", async () => {
    notifications = [readItem];
    total = 1;
    unreadCount = 0;
    renderPage();

    const row = await screen.findByTestId("notification-8");
    fireEvent.click(within(row).getByRole("button", { name: "Open" }));

    expect(await screen.findByText("link destination")).toBeTruthy();
    expect(vi.mocked(api)).not.toHaveBeenCalledWith("/api/user/notifications/8/read", {
      method: "POST",
    });
  });

  it("renders bodies as text and refuses to follow links that could leave the app", async () => {
    notifications = [
      {
        id: 9,
        type: "info",
        title: "Sneaky",
        body: "<script>alert(1)</script>",
        link: "//evil.example/x",
        read_at: "2026-01-01T00:00:00Z",
        created_at: "2026-01-01T00:00:00Z",
      },
    ];
    total = 1;
    unreadCount = 0;
    const { container } = renderPage();

    const row = await screen.findByTestId("notification-9");
    expect(row.textContent).toContain("<script>alert(1)</script>");
    expect(container.querySelector("script")).toBeNull();

    fireEvent.click(row);
    expect(screen.getByTestId("location").textContent).toBe("/my/notifications");
  });

  it("marks every notification read and disables the action when nothing is unread", async () => {
    notifications = [unreadItem];
    total = 1;
    unreadCount = 1;
    renderPage();
    await screen.findByTestId("notification-7");

    const markAll = screen.getByRole("button", { name: "Mark all as read" }) as HTMLButtonElement;
    expect(markAll.disabled).toBe(false);
    fireEvent.click(markAll);

    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith("/api/user/notifications/read-all", {
        method: "POST",
      });
    });
  });

  it("keeps mark-all disabled when there are no unread notifications", async () => {
    renderPage();
    await screen.findByText("No notifications yet");

    const markAll = screen.getByRole("button", { name: "Mark all as read" }) as HTMLButtonElement;
    expect(markAll.disabled).toBe(true);
  });

  it("pages forward and back through the notification list", async () => {
    notifications = [readItem];
    total = 41;
    unreadCount = 0;
    renderPage();
    await screen.findByTestId("notification-8");

    const prev = () => screen.getByRole("button", { name: "Previous" }) as HTMLButtonElement;
    const next = () => screen.getByRole("button", { name: "Next" }) as HTMLButtonElement;
    expect(prev().disabled).toBe(true);
    expect(next().disabled).toBe(false);

    fireEvent.click(next());
    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith(
        "/api/user/notifications?status=all&page=2&page_size=20",
      );
    });
    await screen.findByTestId("notification-8");
    expect(prev().disabled).toBe(false);
    expect(next().disabled).toBe(false);

    fireEvent.click(prev());
    await waitFor(() => {
      expect(vi.mocked(api)).toHaveBeenCalledWith(LIST_PATH);
    });
    await screen.findByTestId("notification-8");
    expect(prev().disabled).toBe(true);
  });
});