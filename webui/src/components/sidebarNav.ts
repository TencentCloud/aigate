import type { ConsoleRole } from "@/api/types";
import type { MessageKey } from "@/i18n/en";

import type { NavIconName } from "./NavIcon";

/** SidebarItem 描述侧栏单个导航项：菜单文字键、路由与图标名。 */
export type SidebarItem = { key: MessageKey; to: string; icon: NavIconName };

/** SidebarGroup 描述侧栏一个分组：分组标题键与导航项列表。 */
export type SidebarGroup = { title: MessageKey; items: SidebarItem[] };

/** SidebarFeatures 是控制可选功能入口是否显示的后端能力开关。 */
export type SidebarFeatures = { requestLogs: boolean };

/** GROUP_ADMIN_PATHS 是 group_admin 唯一可见/可访问的一级控制台路径。 */
export const GROUP_ADMIN_PATHS = [
  "/groups",
  "/users",
  "/projects",
  "/keys",
  "/quota-requests",
] as const;

// 单独渲染侧栏且没有能力上下文（如组件测试）时展示全部入口；应用内由布局按 /version 结果注入。
export const DEFAULT_SIDEBAR_FEATURES: SidebarFeatures = { requestLogs: true };

/** isConsoleRole 判断角色是否允许登录控制台。 */
export function isConsoleRole(role: string | undefined): role is ConsoleRole {
  return role === "admin" || role === "group_admin";
}

/** consoleHome 给出角色登录后的首页；group_admin 只能进入访问管理下的页面。 */
export function consoleHome(role: string | undefined): string {
  return role === "group_admin" ? "/groups" : "/";
}

/** canAccessPath 判断角色能否访问某个控制台路径（允许其下的详情页）。 */
export function canAccessPath(role: string | undefined, pathname: string): boolean {
  if (!isConsoleRole(role)) return false;
  if (role === "admin") return true;
  const segment = pathname.split("/").filter(Boolean)[0];
  return segment !== undefined && (GROUP_ADMIN_PATHS as readonly string[]).includes("/" + segment);
}

/** buildSidebarGroups 按能力开关生成菜单配置：可选功能未开启时不暴露入口。 */
export function buildSidebarGroups(
  { requestLogs }: SidebarFeatures,
  role: string | undefined = "admin",
): SidebarGroup[] {
  if (!isConsoleRole(role)) return [];
  const monitorItems: SidebarItem[] = [
    { key: "nav.dashboard", to: "/", icon: "dashboard" },
    { key: "nav.usage", to: "/usage", icon: "usage" },
  ];
  if (requestLogs) {
    monitorItems.push({ key: "nav.requestLogs", to: "/request-logs", icon: "requestLogs" });
  }
  monitorItems.push({ key: "nav.auditLogs", to: "/audit-logs", icon: "auditLogs" });
  const groups: SidebarGroup[] = [
    {
      title: "nav.monitor",
      items: monitorItems,
    },
    {
      title: "nav.resources",
      items: [
        { key: "nav.providers", to: "/providers", icon: "providers" },
        { key: "nav.credentials", to: "/credentials", icon: "credentials" },
        { key: "nav.serviceModels", to: "/service-models", icon: "serviceModels" },
        { key: "nav.mcp", to: "/mcp", icon: "mcp" },
        { key: "nav.agents", to: "/agents", icon: "agents" },
      ],
    },
    {
      title: "nav.access",
      items: [
        { key: "nav.keys", to: "/keys", icon: "keys" },
        { key: "nav.users", to: "/users", icon: "users" },
        { key: "nav.projects", to: "/projects", icon: "projects" },
        { key: "nav.groups", to: "/groups", icon: "groups" },
        { key: "nav.quotaRequests", to: "/quota-requests", icon: "budgetUsage" },
      ],
    },
    {
      title: "nav.security",
      items: [
        { key: "nav.guardrails", to: "/guardrails", icon: "guardrails" },
        { key: "nav.agentContext", to: "/agent-context", icon: "context" },
      ],
    },
    {
      title: "nav.billing",
      items: [
        { key: "nav.billingCalendar", to: "/billing-calendar", icon: "billingCalendar" },
        { key: "nav.currencyRates", to: "/currency-rates", icon: "currencyRates" },
        { key: "nav.budgetUsage", to: "/budget-usage", icon: "budgetUsage" },
        { key: "nav.finops", to: "/finops", icon: "budgetUsage" },
      ],
    },
    {
      title: "nav.system",
      items: [
        { key: "nav.settings", to: "/settings", icon: "settings" },
        { key: "nav.webhooks", to: "/webhooks", icon: "webhooks" },
        { key: "nav.import", to: "/import", icon: "import" },
      ],
    },
  ];
  if (role === "admin") return groups;
  return groups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => canAccessPath(role, item.to)),
    }))
    .filter((group) => group.items.length > 0);
}

/** buildPersonalNavGroups 生成个人工作区菜单；项目管理员额外看到「我管理的项目」入口。 */
export function buildPersonalNavGroups(role?: string): SidebarGroup[] {
  const items: SidebarItem[] = [
    { key: "nav.myDashboard", to: "/my", icon: "dashboard" },
    { key: "nav.myKeys", to: "/my/keys", icon: "keys" },
    { key: "nav.myUsage", to: "/my/usage", icon: "usage" },
    { key: "nav.myQuota", to: "/my/quota", icon: "budgetUsage" },
    { key: "nav.myNotifications", to: "/my/notifications", icon: "notifications" },
  ];
  if (role === "project_admin") {
    items.push({ key: "nav.myProjects", to: "/my/projects", icon: "projects" });
  }
  items.push({ key: "nav.myProfile", to: "/my/profile", icon: "users" });
  return [
    {
      title: "nav.myGroup",
      items,
    },
  ];
}
