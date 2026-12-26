// 本环境 NODE_ENV=production 会加载 React 生产构建，@testing-library/react 的 act 不可用。
// vi.hoisted 先于所有 import 执行，把 React 切到 development 构建；用例结束后还原。
const ORIGINAL_NODE_ENV = vi.hoisted(() => {
  const original = process.env.NODE_ENV;
  process.env.NODE_ENV = "development";
  return original;
});

import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, afterEach, describe, expect, it } from "vitest";

import { setLang, translate } from "@/i18n";

import { SidebarFeaturesContext, SidebarNavLinks } from "./AppLayout";
import { NavIcon, type NavIconName } from "./NavIcon";
import { buildPersonalNavGroups, buildSidebarGroups } from "./sidebarNav";

// 23 个菜单路由的固定集合，顺序与侧栏展示顺序一致。
const EXPECTED_ROUTES = [
  "/",
  "/usage",
  "/request-logs",
  "/audit-logs",
  "/providers",
  "/credentials",
  "/service-models",
  "/mcp",
  "/agents",
  "/keys",
  "/users",
  "/projects",
  "/groups",
  "/quota-requests",
  "/guardrails",
  "/agent-context",
  "/billing-calendar",
  "/currency-rates",
  "/budget-usage",
  "/finops",
  "/settings",
  "/webhooks",
  "/import",
];

// 全部合法图标名；每个名称都必须渲染出符合约定的 inline SVG。
const VALID_ICON_NAMES: NavIconName[] = [
  "dashboard",
  "usage",
  "requestLogs",
  "auditLogs",
  "providers",
  "credentials",
  "serviceModels",
  "mcp",
  "agents",
  "context",
  "keys",
  "users",
  "projects",
  "groups",
  "guardrails",
  "billingCalendar",
  "currencyRates",
  "budgetUsage",
  "notifications",
  "settings",
  "webhooks",
  "import",
];

const allItems = () => buildSidebarGroups({ requestLogs: true }).flatMap((group) => group.items);

describe("sidebarNav", () => {
  afterAll(() => {
    process.env.NODE_ENV = ORIGINAL_NODE_ENV;
  });

  it("defines six groups and twenty-three unique routes matching the menu table", () => {
    expect(buildSidebarGroups({ requestLogs: true })).toHaveLength(6);
    const items = allItems();
    expect(items).toHaveLength(23);

    const routes = items.map((item) => item.to);
    expect(new Set(routes).size).toBe(routes.length);
    expect([...routes].sort()).toEqual([...EXPECTED_ROUTES].sort());
    const quotaItem = items.find((item) => item.to === "/quota-requests");
    expect(quotaItem?.key).toBe("nav.quotaRequests");
    expect(quotaItem?.icon).toBe("budgetUsage");
    const finopsItem = items.find((item) => item.to === "/finops");
    expect(finopsItem?.key).toBe("nav.finops");
    expect(finopsItem?.icon).toBe("budgetUsage");
  });

  it("hides the request-logs entry when the backend disables the plugin", () => {
    const groups = buildSidebarGroups({ requestLogs: false });
    expect(groups).toHaveLength(6);
    const routes = groups.flatMap((group) => group.items).map((item) => item.to);
    expect(routes).not.toContain("/request-logs");
    expect(routes).toEqual(EXPECTED_ROUTES.filter((route) => route !== "/request-logs"));
  });

  it("assigns a non-empty valid icon name to every item", () => {
    for (const item of allItems()) {
      expect(item.icon).toBeTruthy();
      expect(VALID_ICON_NAMES).toContain(item.icon);
    }
  });

  it("keeps only the access routes for a group_admin", () => {
    const groups = buildSidebarGroups({ requestLogs: true }, "group_admin");
    expect(groups.map((group) => group.title)).toEqual(["nav.access"]);
    expect(groups.flatMap((group) => group.items).map((item) => item.to).sort()).toEqual([
      "/groups",
      "/keys",
      "/projects",
      "/quota-requests",
      "/users",
    ]);
    expect(groups.flatMap((group) => group.items).some((item) => item.to === "/finops")).toBe(false);
  });

  it("keeps the full menu for an admin", () => {
    const groups = buildSidebarGroups({ requestLogs: true }, "admin");
    expect(groups).toHaveLength(6);
    const routes = groups.flatMap((group) => group.items).map((item) => item.to);
    expect(routes).toContain("/finops");
  });

  it("defines the personal navigation routes", () => {
    const groups = buildPersonalNavGroups();
    expect(groups).toHaveLength(1);
    expect(groups[0].title).toBe("nav.myGroup");
    expect(groups[0].items.map((item) => item.to)).toEqual([
      "/my",
      "/my/keys",
      "/my/usage",
      "/my/quota",
      "/my/notifications",
      "/my/profile",
    ]);
    const dashboardItem = groups[0].items[0];
    expect(dashboardItem.key).toBe("nav.myDashboard");
    expect(dashboardItem.icon).toBe("dashboard");
    const notificationsItem = groups[0].items.find((item) => item.to === "/my/notifications");
    expect(notificationsItem?.key).toBe("nav.myNotifications");
    expect(notificationsItem?.icon).toBe("notifications");
    for (const item of groups[0].items) {
      expect(VALID_ICON_NAMES).toContain(item.icon);
    }
  });

  it("adds the managed projects entry only for a project_admin", () => {
    expect(buildPersonalNavGroups("user")[0].items.map((item) => item.to)).toEqual([
      "/my",
      "/my/keys",
      "/my/usage",
      "/my/quota",
      "/my/notifications",
      "/my/profile",
    ]);

    const groups = buildPersonalNavGroups("project_admin");
    expect(groups).toHaveLength(1);
    expect(groups[0].items.map((item) => item.to)).toEqual([
      "/my",
      "/my/keys",
      "/my/usage",
      "/my/quota",
      "/my/notifications",
      "/my/projects",
      "/my/profile",
    ]);
    const projectItem = groups[0].items.find((item) => item.to === "/my/projects");
    expect(projectItem?.key).toBe("nav.myProjects");
    expect(projectItem?.icon).toBe("projects");
  });

  it("renders a decorative inline svg for every icon name", () => {
    for (const name of VALID_ICON_NAMES) {
      const { container, unmount } = render(<NavIcon name={name} />);
      const svg = container.querySelector("svg");
      expect(svg).not.toBeNull();
      expect(svg?.getAttribute("aria-hidden")).toBe("true");
      expect(svg?.getAttribute("data-nav-icon")).toBe(name);
      expect(svg?.getAttribute("stroke")).toBe("currentColor");
      expect(svg?.getAttribute("viewBox")).toBe("0 0 20 20");
      unmount();
    }
  });
});

describe("SidebarNavLinks", () => {
  afterEach(() => {
    setLang("system");
  });

  it.each(["en", "zh-CN"] as const)(
    "keeps an svg and localized accessible name for every link when collapsed (%s)",
    (lang) => {
      setLang(lang);

      const collapsed = render(
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <SidebarNavLinks collapsed role="admin" />
        </MemoryRouter>,
      );
      for (const item of allItems()) {
        const name = translate(lang, item.key);
        const link = collapsed.getByRole("link", { name });
        expect(link.querySelector("svg")).not.toBeNull();
        expect(link.getAttribute("aria-label")).toBe(name);
      }
      collapsed.unmount();

      const expanded = render(
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <SidebarNavLinks role="admin" />
        </MemoryRouter>,
      );
      for (const item of allItems()) {
        const link = expanded.getByRole("link", { name: translate(lang, item.key) });
        expect(link.querySelector("svg")).not.toBeNull();
      }
      expanded.unmount();
    },
  );

  it("does not render the request-logs link when disabled", () => {
    setLang("en");
    const view = render(
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <SidebarFeaturesContext.Provider
          value={{ features: { requestLogs: false }, reload: () => {} }}
        >
          <SidebarNavLinks role="admin" />
        </SidebarFeaturesContext.Provider>
      </MemoryRouter>,
    );
    expect(view.queryByRole("link", { name: translate("en", "nav.requestLogs") })).toBeNull();
    expect(view.getByRole("link", { name: translate("en", "nav.dashboard") })).not.toBeNull();
    view.unmount();
  });

  it("waits for the feature context before rendering menu entries", () => {
    setLang("en");
    const view = render(
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <SidebarFeaturesContext.Provider value={{ features: null, reload: () => {} }}>
          <SidebarNavLinks role="admin" />
        </SidebarFeaturesContext.Provider>
      </MemoryRouter>,
    );
    expect(view.queryByRole("link")).toBeNull();
    expect(view.getByText(translate("en", "common.loading"))).not.toBeNull();
    view.unmount();
  });

  it("renders the quota requests link for an admin", () => {
    setLang("en");
    const view = render(
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <SidebarNavLinks role="admin" />
      </MemoryRouter>,
    );
    const link = view.getByRole("link", { name: translate("en", "nav.quotaRequests") });
    expect(link.getAttribute("href")).toBe("/quota-requests");
    expect(translate("en", "nav.quotaRequests")).toBe("Quota requests");
    view.unmount();
  });

  it("renders only the access links for a group_admin", () => {
    setLang("en");
    const view = render(
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <SidebarNavLinks role="group_admin" />
      </MemoryRouter>,
    );
    const links = view.getAllByRole("link");
    expect(links).toHaveLength(5);
    expect(links.map((link) => link.getAttribute("href")).sort()).toEqual([
      "/groups",
      "/keys",
      "/projects",
      "/quota-requests",
      "/users",
    ]);
    view.unmount();
  });

  it("renders the personal links plus managed projects for a project_admin", () => {
    setLang("en");
    const view = render(
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <SidebarNavLinks role="project_admin" />
      </MemoryRouter>,
    );
    const links = view.getAllByRole("link");
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      "/my",
      "/my/keys",
      "/my/usage",
      "/my/quota",
      "/my/notifications",
      "/my/projects",
      "/my/profile",
    ]);
    expect(view.getByRole("link", { name: translate("en", "nav.myProjects") })).toBeTruthy();
    expect(view.getByRole("link", { name: translate("en", "nav.myNotifications") })).toBeTruthy();
    view.unmount();
  });

  it.each([
    ["/my", "page", null],
    ["/my/keys", null, "page"],
  ] as const)(
    "marks the personal overview active only at /my (%s)",
    (path, overviewCurrent, keysCurrent) => {
      setLang("en");
      const view = render(
        <MemoryRouter
          initialEntries={[path]}
          future={{ v7_startTransition: true, v7_relativeSplatPath: true }}
        >
          <SidebarNavLinks role="user" />
        </MemoryRouter>,
      );
      expect(
        view.getByRole("link", { name: translate("en", "nav.myDashboard") }).getAttribute("aria-current"),
      ).toBe(overviewCurrent);
      expect(
        view.getByRole("link", { name: translate("en", "nav.myKeys") }).getAttribute("aria-current"),
      ).toBe(keysCurrent);
      view.unmount();
    },
  );
});
