import { useQuery } from "@tanstack/react-query";
import { useMemo, useState, type CSSProperties, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { CartesianGrid, Legend, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";

import type {
  ApiKey,
  Project,
  ProviderModel,
  ServiceModel,
  UsageDashboardResponse,
  UsageSummary,
  UsageSummaryRow,
  User,
} from "@/api/types";
import { EntityIcon } from "@/components/EntityIcon";
import { MetricIcon } from "@/components/ui/MetricIcon";
import { EmptyState, PageHeader, Spinner } from "@/components/ui/primitives";
import { Card, Select } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { resolveAgentIcon, resolveModelIcon } from "@/lib/brandIcons";
import { formatNanosCompact, formatNumber, todayISO } from "@/lib/format";
import { uniqueLabels } from "@/lib/labels";
import { useTheme } from "@/theme";

type Range = "today" | "7d" | "30d";

// SVG presentation attribute 不解析 var()，通过内联 style 应用 CSS 变量；stroke 保留合法 hex 供图例与降级使用。
const CHART_GRID = { stroke: "#e2e8f0", style: { stroke: "rgb(var(--chart-grid))" } };
const CHART_AXIS_TICK = { fill: "#64748b", style: { fill: "rgb(var(--slate-500))" } };
const CHART_SERIES: Record<
  "light" | "dark",
  Record<"requests" | "tokens", { stroke: string; style: CSSProperties }>
> = {
  light: {
    requests: { stroke: "#2563eb", style: { stroke: "rgb(var(--chart-requests))" } },
    tokens: { stroke: "#059669", style: { stroke: "rgb(var(--chart-tokens))" } },
  },
  dark: {
    requests: { stroke: "#60a5fa", style: { stroke: "rgb(var(--chart-requests))" } },
    tokens: { stroke: "#4ed17e", style: { stroke: "rgb(var(--chart-tokens))" } },
  },
};
const CHART_TOOLTIP_STYLE: CSSProperties = {
  backgroundColor: "rgb(var(--surface-overlay))",
  borderColor: "rgb(var(--border))",
  color: "rgb(var(--slate-700))",
};
const CHART_TOOLTIP_LABEL_STYLE: CSSProperties = { color: "rgb(var(--slate-500))" };

/** formatCompactNumber 把坐标轴刻度按当前语言缩写（en: 26M，zh-CN: 2.6亿）。 */
export function formatCompactNumber(value: number, locale: string): string {
  return new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(value);
}

export function DashboardPage() {
  const { t, lang } = useI18n();
  const { resolved } = useTheme();
  const [range, setRange] = useState<Range>("7d");
  // 图例图标取序列自身的 stroke，亮/暗两套图例都需与背景保持足够对比度。
  const chartSeries = CHART_SERIES[resolved];

  const days = range === "today" ? 1 : range === "7d" ? 7 : 30;
  const start = todayISO(1 - days);
  const end = todayISO();

  const summary = useQuery({
    queryKey: ["usage-summary", "date", start, end],
    queryFn: () =>
      api<UsageSummary>("/admin/usage/summary?group_by=date&start=" + start + "&end=" + end),
  });
  const byModel = useQuery({
    queryKey: ["usage-summary", "model", start, end],
    queryFn: () =>
      api<{ rows: UsageSummaryRow[] }>("/admin/usage/summary?group_by=model&start=" + start + "&end=" + end),
  });
  const byUser = useQuery({
    queryKey: ["usage-summary", "user", start, end],
    queryFn: () =>
      api<{ rows: UsageSummaryRow[] }>("/admin/usage/summary?group_by=user&start=" + start + "&end=" + end),
  });
  const byAgent = useQuery({
    queryKey: ["usage-dashboard", "agent-top", start, end],
    queryFn: () =>
      api<UsageDashboardResponse>(
        "/admin/usage/dashboard?group_by=agent&sort=tokens&order=desc&limit=5&start=" + start + "&end=" + end,
      ),
  });
  const models = useQuery({
    queryKey: ["provider-models"],
    queryFn: () => api<{ models: ProviderModel[] }>("/admin/provider-models"),
  });
  const serviceModels = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
  });
  const keys = useQuery({ queryKey: ["keys"], queryFn: () => api<{ keys: ApiKey[] }>("/admin/keys") });
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<{ users: User[] }>("/admin/users") });
  const projects = useQuery({ queryKey: ["projects"], queryFn: () => api<{ projects: Project[] }>("/admin/projects") });

  const rows = summary.data?.rows ?? [];
  const totals = useMemo(
    () =>
      rows.reduce(
        (acc, r) => ({
          requests: acc.requests + r.request_count,
          tokens: acc.tokens + r.total_tokens,
        }),
        { requests: 0, tokens: 0 },
      ),
    [rows],
  );

  const chartData = rows.map((r) => ({
    date: r.date ? new Date(r.date).toLocaleDateString(undefined, { month: "short", day: "numeric" }) : "",
    requests: r.request_count,
    tokens: r.total_tokens,
  }));

  // 热点模型按聚合行给的两个维度取名：优先下游对外名，回退上游展示名。
  const providerModelNames = useMemo(() => {
    const map = new Map<number, string>();
    (models.data?.models ?? []).forEach((m) => map.set(m.id, m.model_name || m.model_id));
    return map;
  }, [models.data]);
  const providerModelIcons = useMemo(() => {
    const map = new Map<number, ReturnType<typeof resolveModelIcon>>();
    (models.data?.models ?? []).forEach((m) =>
      map.set(m.id, resolveModelIcon({ provider: m.provider, modelId: m.model_id, modelName: m.model_name })),
    );
    return map;
  }, [models.data]);
  const serviceModelNames = useMemo(() => {
    const map = new Map<number, string>();
    (serviceModels.data?.service_models ?? []).forEach((m) => map.set(m.id, m.display_name || m.name));
    return map;
  }, [serviceModels.data]);
  const modelLabel = (row: UsageSummaryRow): string => {
    const service = serviceModelNames.get(row.service_model_id ?? 0);
    if (service) return service;
    const provider = providerModelNames.get(row.provider_model_id ?? 0);
    return provider ?? t("dashboard.unnamedModel", { id: row.provider_model_id ?? 0 });
  };
  const modelDetail = (row: UsageSummaryRow): string => {
    const service = serviceModelNames.get(row.service_model_id ?? 0);
    const provider = providerModelNames.get(row.provider_model_id ?? 0);
    return service && provider && service !== provider ? provider : "";
  };

  const userNameByID = useMemo(() => {
    const map = new Map<number, string>();
    (users.data?.users ?? []).forEach((u) => map.set(u.id, u.username));
    return map;
  }, [users.data]);
  const projectNameByID = useMemo(() => {
    const map = new Map<number, string>();
    (projects.data?.projects ?? []).forEach((p) => map.set(p.id, p.name));
    return map;
  }, [projects.data]);
  const projectIDs = useMemo(() => new Set(projectNameByID.keys()), [projectNameByID]);

  const topModels = (byModel.data?.rows ?? [])
    .slice()
    .sort((a, b) => b.total_tokens - a.total_tokens)
    .slice(0, 5);

  const topUsers = (byUser.data?.rows ?? [])
    .filter((row) => !projectIDs.has(row.user_id ?? 0))
    .slice()
    .sort((a, b) => b.total_tokens - a.total_tokens)
    .slice(0, 5);
  const topProjects = (byUser.data?.rows ?? [])
    .filter((row) => projectIDs.has(row.user_id ?? 0))
    .slice()
    .sort((a, b) => b.total_tokens - a.total_tokens)
    .slice(0, 5);
  const topAgents = byAgent.data?.rows ?? [];
  const topModelLabels = uniqueLabels(
    topModels,
    modelLabel,
    modelDetail,
    (row) => (row.provider_model_id ?? 0) + ":" + (row.service_model_id ?? 0),
  );

  const loading =
    summary.isLoading ||
    byModel.isLoading ||
    byUser.isLoading ||
    byAgent.isLoading ||
    models.isLoading ||
    serviceModels.isLoading ||
    keys.isLoading ||
    users.isLoading ||
    projects.isLoading;
  const failed =
    summary.error ??
    byModel.error ??
    byUser.error ??
    byAgent.error ??
    models.error ??
    serviceModels.error ??
    keys.error ??
    users.error ??
    projects.error;

  const providerModels = models.data?.models ?? [];
  // 只有已加载模型且全部缺少生效价目时才提示；任一模型已配价目（即使本期用量为 0）不提示。
  const costUnpriced = providerModels.length > 0 && providerModels.every((m) => !m.current_price);
  const costCard = (
    <Card
      title={t("dashboard.cost")}
      value={formatNanosCompact(summary.data?.total_cost_platform_nanos ?? "0", summary.data?.platform_currency ?? "")}
      hint={costUnpriced ? t("dashboard.costUnpricedHint") : undefined}
      valueTestId="dashboard-cost"
      icon={<MetricIcon name="spend" />}
      tone="emerald"
    />
  );

  return (
    <section>
      <PageHeader
        title={t("nav.dashboard")}
        description={t("dashboard.subtitle")}
        actions={
          <span className="w-40">
          <Select value={range} onChange={(e) => setRange(e.target.value as Range)}>
            <option value="today">{t("dashboard.range.today")}</option>
            <option value="7d">{t("dashboard.range.7d")}</option>
            <option value="30d">{t("dashboard.range.30d")}</option>
          </Select>
          </span>
        }
      />
      {failed ? <p className="text-sm text-red-600 dark:text-red-400">{failed.message}</p> : null}
      {loading ? (
        <Spinner label={t("common.loading")} />
      ) : (serviceModels.data?.service_models.length ?? 0) === 0 ? (
        <EmptyState
          title={t("dashboard.emptyTitle")}
          description={t("dashboard.emptyHint")}
          action={
            <Link className="text-sm font-medium text-blue-600 hover:underline dark:text-blue-300" to="/service-models">
              {t("serviceModels.new")}
            </Link>
          }
        />
      ) : (
        <div className="space-y-5">
          <div className="grid grid-cols-2 gap-4 md:grid-cols-3 xl:grid-cols-6">
            <Card
              title={t("dashboard.requests")}
              value={formatNumber(totals.requests)}
              icon={<MetricIcon name="requests" />}
              tone="blue"
            />
            <Card
              title={t("dashboard.tokens")}
              value={formatNumber(totals.tokens)}
              icon={<MetricIcon name="tokens" />}
              tone="violet"
            />
            <Card
              title={t("dashboard.models")}
              value={formatNumber(serviceModels.data?.service_models.length ?? 0)}
              icon={<MetricIcon name="models" />}
              tone="amber"
            />
            <Card
              title={t("dashboard.keys")}
              value={formatNumber(keys.data?.keys.length ?? 0)}
              icon={<MetricIcon name="keys" />}
              tone="slate"
            />
            <Card
              title={t("dashboard.projects")}
              value={formatNumber(projects.data?.projects.length ?? 0)}
              icon={<MetricIcon name="projects" />}
              tone="rose"
            />
            {/* 本期花费：结算币金额在记账时已统一，按日期维度聚合可直接求和。 */}
            {costUnpriced ? (
              <Link
                to="/providers"
                className="block rounded-2xl focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500"
                data-testid="dashboard-cost-config-link"
              >
                {costCard}
              </Link>
            ) : (
              costCard
            )}
          </div>

          <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
            <div className="mb-4">
              <h2 className="text-base font-semibold tracking-tight text-slate-800">{t("dashboard.trend")}</h2>
              <p className="mt-0.5 text-xs text-slate-500">{t("dashboard.trendHint")}</p>
            </div>
            <div
              className="h-64"
              data-testid="dashboard-chart"
              role="img"
              aria-label={t("dashboard.trend")}
            >
              <ResponsiveContainer width="100%" height="100%">
                <LineChart data={chartData} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
                  <CartesianGrid strokeDasharray="3 3" vertical={false} {...CHART_GRID} />
                  <XAxis dataKey="date" fontSize={12} tick={CHART_AXIS_TICK} tickLine={false} axisLine={false} />
                  <YAxis
                    yAxisId="left"
                    orientation="left"
                    width={56}
                    fontSize={12}
                    tick={CHART_AXIS_TICK}
                    tickLine={false}
                    axisLine={false}
                    tickFormatter={(value: number) => formatCompactNumber(value, lang)}
                  />
                  <YAxis
                    yAxisId="right"
                    orientation="right"
                    width={56}
                    fontSize={12}
                    tick={CHART_AXIS_TICK}
                    tickLine={false}
                    axisLine={false}
                    tickFormatter={(value: number) => formatCompactNumber(value, lang)}
                  />
                  <Tooltip
                    contentStyle={CHART_TOOLTIP_STYLE}
                    labelStyle={CHART_TOOLTIP_LABEL_STYLE}
                    formatter={(value: unknown) => formatNumber(Number(value))}
                  />
                  <Legend iconType="circle" wrapperStyle={{ fontSize: 12, paddingTop: 8 }} />
                  <Line
                    yAxisId="left"
                    type="monotone"
                    dataKey="requests"
                    name={t("dashboard.requests")}
                    dot={false}
                    strokeWidth={2.5}
                    activeDot={{ r: 4, strokeWidth: 0 }}
                    {...chartSeries.requests}
                  />
                  <Line
                    yAxisId="right"
                    type="monotone"
                    dataKey="tokens"
                    name={t("dashboard.tokens")}
                    dot={false}
                    strokeWidth={2.5}
                    activeDot={{ r: 4, strokeWidth: 0 }}
                    {...chartSeries.tokens}
                  />
                </LineChart>
              </ResponsiveContainer>
            </div>
          </div>

          <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
            <RankingPanel
              title={t("dashboard.topModels")}
              items={topModels.map((row, index) => ({
                key: (row.service_model_id ?? 0) + ":" + (row.provider_model_id ?? 0),
                label: topModelLabels[index],
                value: row.total_tokens,
                icon: (
                  <EntityIcon icon={providerModelIcons.get(row.provider_model_id ?? 0) ?? resolveModelIcon(null)} />
                ),
              }))}
            />
            <RankingPanel
              title={t("dashboard.topUsers")}
              items={topUsers.map((row) => ({
                key: String(row.user_id ?? 0),
                label: userNameByID.get(row.user_id ?? 0) ?? t("dashboard.unnamedUser", { id: row.user_id ?? 0 }),
                value: row.total_tokens,
              }))}
            />
            <RankingPanel
              title={t("dashboard.topProjects")}
              items={topProjects.map((row) => ({
                key: String(row.user_id ?? 0),
                label:
                  projectNameByID.get(row.user_id ?? 0) ?? t("dashboard.unnamedProject", { id: row.user_id ?? 0 }),
                value: row.total_tokens,
              }))}
            />
            <RankingPanel
              title={t("dashboard.topAgents")}
              items={topAgents.map((row) => ({
                key: row.agent ?? "",
                label: row.agent || "—",
                value: row.total_tokens ?? 0,
                icon: <EntityIcon icon={resolveAgentIcon(row.agent)} />,
              }))}
            />
          </div>
        </div>
      )}
    </section>
  );
}

interface RankingItem {
  key: string;
  label: string;
  value: number;
  icon?: ReactNode;
}

/** RankingPanel 渲染概览页的 Top 列表：名次、可选图标、数值与占比条。 */
function RankingPanel({ title, items }: { title: string; items: RankingItem[] }) {
  const { t } = useI18n();
  const max = items.reduce((peak, item) => Math.max(peak, item.value), 0);
  return (
    <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
      <h2 className="mb-4 text-sm font-semibold tracking-tight text-slate-800">{title}</h2>
      {items.length === 0 ? (
        <p className="text-sm text-slate-500">{t("common.empty")}</p>
      ) : (
        <ul className="space-y-3 text-sm">
          {items.map((item, index) => {
            const share = max > 0 ? Math.round((item.value / max) * 100) : 0;
            return (
              <li key={item.key} className="flex items-center gap-3">
                <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-slate-100 text-[11px] font-semibold text-slate-500">
                  {index + 1}
                </span>
                {item.icon}
                <div className="min-w-0 flex-1">
                  <div className="flex items-baseline justify-between gap-3">
                    <span className="truncate font-medium text-slate-700" title={item.label}>
                      {item.label}
                    </span>
                    <span className="shrink-0 text-xs tabular-nums text-slate-500">
                      {formatNumber(item.value)}
                    </span>
                  </div>
                  <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-slate-100">
                    <div
                      className="h-full rounded-full bg-blue-600 dark:bg-blue-400"
                      style={{ width: `${Math.max(share, 4)}%` }}
                    />
                  </div>
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
