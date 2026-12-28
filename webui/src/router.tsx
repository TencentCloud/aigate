import { lazy, Suspense, type ComponentType, type ReactElement } from "react";
import { createBrowserRouter, Navigate, type RouteObject } from "react-router-dom";

import { AppLayout, GatewayFeaturesProvider, useSidebarFeatures } from "./components/AppLayout";
import { AuthGuard } from "./components/AuthGuard";
import { RequireConsoleAccess, RequirePersonalAccess } from "./components/RequireRole";
import { RouteFallback } from "./components/RouteFallback";
import { Button, EmptyState, PageHeader } from "./components/ui/primitives";
import { useDocumentTitle } from "./hooks/useDocumentTitle";
import { useI18n } from "./i18n";
import { LoginPage } from "./pages/login";

// 除登录页外，页面按路由懒加载，避免首屏把全部管理页与图表库打进主 chunk。
const DashboardPage = lazy(() =>
  import("./pages/dashboard").then((m) => ({ default: m.DashboardPage })),
);
const UsagePage = lazy(() =>
  import("./pages/usage").then((m) => ({ default: m.UsagePage })),
);
const RequestLogsPage = lazy(() =>
  import("./pages/request-logs").then((m) => ({ default: m.RequestLogsPage })),
);
const AuditLogsPage = lazy(() =>
  import("./pages/audit-logs").then((m) => ({ default: m.AuditLogsPage })),
);
const ProvidersPage = lazy(() =>
  import("./pages/providers").then((m) => ({ default: m.ProvidersPage })),
);
const CredentialsPage = lazy(() =>
  import("./pages/credentials").then((m) => ({ default: m.CredentialsPage })),
);
const MCPPage = lazy(() =>
  import("./pages/mcp").then((m) => ({ default: m.MCPPage })),
);
const MCPSummaryPage = lazy(() =>
  import("./pages/mcp/summary").then((m) => ({ default: m.MCPSummaryPage })),
);
const AgentsPage = lazy(() =>
  import("./pages/agents").then((m) => ({ default: m.AgentsPage })),
);
const AgentSummaryPage = lazy(() =>
  import("./pages/agents/summary").then((m) => ({ default: m.AgentSummaryPage })),
);
const AgentContextPage = lazy(() =>
  import("./pages/agent-context").then((m) => ({ default: m.AgentContextPage })),
);
const KeysPage = lazy(() =>
  import("./pages/keys").then((m) => ({ default: m.KeysPage })),
);
const UsersPage = lazy(() =>
  import("./pages/users").then((m) => ({ default: m.UsersPage })),
);
const SummaryPage = lazy(() =>
  import("./pages/users/SummaryPage").then((m) => ({ default: m.SummaryPage })),
);
const GroupsPage = lazy(() =>
  import("./pages/groups").then((m) => ({ default: m.GroupsPage })),
);
const GroupSummaryPage = lazy(() =>
  import("./pages/groups/SummaryPage").then((m) => ({ default: m.GroupSummaryPage })),
);
const ProjectsPage = lazy(() =>
  import("./pages/projects").then((m) => ({ default: m.ProjectsPage })),
);
const ProjectSummaryPage = lazy(() =>
  import("./pages/projects/SummaryPage").then((m) => ({ default: m.ProjectSummaryPage })),
);
const SettingsPage = lazy(() =>
  import("./pages/settings").then((m) => ({ default: m.SettingsPage })),
);
const WebhooksPage = lazy(() =>
  import("./pages/webhooks").then((m) => ({ default: m.WebhooksPage })),
);
const ServiceModelPage = lazy(() =>
  import("./pages/service-models").then((m) => ({ default: m.ServiceModelPage })),
);
const BillingCalendarPage = lazy(() =>
  import("./pages/billing/calendar").then((m) => ({ default: m.BillingCalendarPage })),
);
const CurrencyRatePage = lazy(() =>
  import("./pages/billing/rates").then((m) => ({ default: m.CurrencyRatePage })),
);
const BudgetUsagePage = lazy(() =>
  import("./pages/billing/budget").then((m) => ({ default: m.BudgetUsagePage })),
);
const FinopsPage = lazy(() =>
  import("./pages/finops").then((m) => ({ default: m.FinopsPage })),
);
const ImportPage = lazy(() =>
  import("./pages/import").then((m) => ({ default: m.ImportPage })),
);
const GuardrailsPage = lazy(() =>
  import("./pages/guardrails").then((m) => ({ default: m.GuardrailsPage })),
);
const MyKeysPage = lazy(() =>
  import("./pages/my/keys").then((m) => ({ default: m.MyKeysPage })),
);
const MyDashboardPage = lazy(() =>
  import("./pages/my/dashboard").then((m) => ({ default: m.MyDashboardPage })),
);
const MyNotificationsPage = lazy(() =>
  import("./pages/my/notifications").then((m) => ({ default: m.MyNotificationsPage })),
);
const MyUsagePage = lazy(() =>
  import("./pages/my/usage").then((m) => ({ default: m.MyUsagePage })),
);
const MyQuotaPage = lazy(() =>
  import("./pages/my/quota").then((m) => ({ default: m.MyQuotaPage })),
);
const MyProfilePage = lazy(() =>
  import("./pages/my/profile").then((m) => ({ default: m.MyProfilePage })),
);
const MyProjectsPage = lazy(() =>
  import("./pages/my/projects").then((m) => ({ default: m.MyProjectsPage })),
);
const MyProjectPage = lazy(() =>
  import("./pages/my/project").then((m) => ({ default: m.MyProjectPage })),
);
const QuotaRequestsPage = lazy(() =>
  import("./pages/quota-requests").then((m) => ({ default: m.QuotaRequestsPage })),
);

// 用 Suspense 只包住页面内容，侧边栏等布局在切换时保持可见。
function page(Component: ComponentType): ReactElement {
  return (
    <Suspense fallback={<RouteFallback />}>
      <Component />
    </Suspense>
  );
}

function RequestLogsUnavailable({ onRetry }: { onRetry: () => void }) {
  const { t } = useI18n();
  return (
    <section>
      <PageHeader title={t("nav.requestLogs")} />
      <EmptyState
        title={t("requestLogs.disabledTitle")}
        description={t("requestLogs.disabledHint")}
        action={
          <Button variant="secondary" onClick={onRetry}>
            {t("common.retry")}
          </Button>
        }
      />
    </section>
  );
}

function RequestLogsRoute() {
  const { features, reload } = useSidebarFeatures();
  if (!features) return <RouteFallback />;
  return features.requestLogs ? page(RequestLogsPage) : <RequestLogsUnavailable onRetry={reload} />;
}

function LoginRoute() {
  useDocumentTitle();
  return <LoginPage />;
}

// 导出路由表便于测试；应用侧统一挂 /ui basename。
export const routes: RouteObject[] = [
  { path: "/login", element: <LoginRoute /> },
  {
    element: <AuthGuard />,
    children: [
      {
        element: (
          <GatewayFeaturesProvider>
            <AppLayout />
          </GatewayFeaturesProvider>
        ),
        children: [
          {
            element: <RequireConsoleAccess />,
            children: [
              { index: true, element: page(DashboardPage) },
              { path: "usage", element: page(UsagePage) },
              { path: "request-logs", element: <RequestLogsRoute /> },
              { path: "audit-logs", element: page(AuditLogsPage) },
              { path: "providers", element: page(ProvidersPage) },
              { path: "credentials", element: page(CredentialsPage) },
              { path: "mcp", element: page(MCPPage) },
              { path: "mcp/:serverId", element: page(MCPSummaryPage) },
              { path: "agents", element: page(AgentsPage) },
              { path: "agents/:agentId", element: page(AgentSummaryPage) },
              { path: "agent-context", element: page(AgentContextPage) },
              { path: "service-models", element: page(ServiceModelPage) },
              { path: "billing-calendar", element: page(BillingCalendarPage) },
              { path: "currency-rates", element: page(CurrencyRatePage) },
              { path: "budget-usage", element: page(BudgetUsagePage) },
              { path: "finops", element: page(FinopsPage) },
              { path: "models", element: <Navigate to="/providers" replace /> },
              { path: "keys", element: page(KeysPage) },
              { path: "users", element: page(UsersPage) },
              { path: "users/:userId", element: page(SummaryPage) },
              { path: "groups", element: page(GroupsPage) },
              { path: "groups/:groupId", element: page(GroupSummaryPage) },
              { path: "projects", element: page(ProjectsPage) },
              { path: "projects/:projectId", element: page(ProjectSummaryPage) },
              { path: "quota-requests", element: page(QuotaRequestsPage) },
              { path: "settings", element: page(SettingsPage) },
              { path: "webhooks", element: page(WebhooksPage) },
              { path: "import", element: page(ImportPage) },
              { path: "guardrails", element: page(GuardrailsPage) },
            ],
          },
          {
            path: "my",
            element: <RequirePersonalAccess />,
            children: [
              { index: true, element: page(MyDashboardPage) },
              { path: "keys", element: page(MyKeysPage) },
              { path: "usage", element: page(MyUsagePage) },
              { path: "quota", element: page(MyQuotaPage) },
              { path: "profile", element: page(MyProfilePage) },
              { path: "projects", element: page(MyProjectsPage) },
              { path: "projects/:projectId", element: page(MyProjectPage) },
            ],
          },
          { path: "my/notifications", element: page(MyNotificationsPage) },
        ],
      },
    ],
  },
  { path: "*", element: <Navigate to="/" replace /> },
];

export const router = createBrowserRouter(routes, { basename: "/ui" });
