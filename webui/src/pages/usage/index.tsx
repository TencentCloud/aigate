import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";

import type {
  ApiKey,
  DashboardGroupBy,
  Project,
  ProviderModel,
  ServiceModel,
  UsageDashboardResponse,
  UsageDashboardRow,
  User,
  UserGroup,
} from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { EntityIcon } from "@/components/EntityIcon";
import { MetricIcon } from "@/components/ui/MetricIcon";
import { Button, Card, EmptyState, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/Toast";
import { useI18n } from "@/i18n";
import { api, downloadFile } from "@/lib/api";
import type { BrandIcon } from "@/lib/brandIcons";
import { resolveAgentIcon, resolveModelIcon } from "@/lib/brandIcons";
import { formatNanosCompact, formatNumber, isValidDateLabel, todayISO } from "@/lib/format";
import { uniqueLabels } from "@/lib/labels";

import { cacheReadRatio, compareNanos, sharePercent, successRate } from "./aggregation";
import { RankingTable, dashboardPath, type RankingOrder, type RankingSort } from "./RankingTable";
import { TurnsTab } from "./TurnsTab";

const RANKING_PAGE_SIZE = 50;

type Tab = "overview" | "models" | "keys" | "users" | "groups" | "agents" | "endpoints" | "logs";
type EntityFilter = "provider_model_id" | "service_model_id" | "api_key_id" | "user_id" | "group_id" | "endpoint";

const TABS: readonly Tab[] = ["overview", "models", "keys", "users", "groups", "agents", "endpoints", "logs"];
const ENTITY_FILTERS: readonly EntityFilter[] = [
  "provider_model_id",
  "service_model_id",
  "api_key_id",
  "user_id",
  "group_id",
  "endpoint",
];
const LEGACY_GROUP_TABS: Record<string, Tab> = {
  date: "overview",
  model: "models",
  key: "keys",
  user: "users",
  group: "groups",
};
const RANKING_GROUP_BY: Partial<Record<Tab, DashboardGroupBy>> = {
  models: "model",
  keys: "key",
  users: "user",
  groups: "group",
  agents: "agent",
  endpoints: "endpoint",
};
const APPLICABLE_FILTERS: Record<Tab, readonly EntityFilter[]> = {
  overview: [],
  models: ["provider_model_id", "service_model_id"],
  keys: ["api_key_id"],
  users: ["user_id"],
  groups: ["group_id"],
  agents: [],
  endpoints: ["endpoint"],
  logs: ["provider_model_id", "service_model_id", "api_key_id", "user_id", "group_id"],
};
const SORTS: readonly RankingSort[] = ["cost", "requests", "tokens", "success_rate", "dimension"];

function resolveTab(params: URLSearchParams): { tab: Tab; normalize: boolean } {
  const rawTab = params.get("tab");
  const rawGroup = params.get("group_by");
  let tab: Tab = "overview";
  if (rawTab && (TABS as readonly string[]).includes(rawTab)) {
    tab = rawTab as Tab;
  } else if (rawGroup && LEGACY_GROUP_TABS[rawGroup]) {
    tab = LEGACY_GROUP_TABS[rawGroup];
  }
  const normalize = rawGroup !== null || (rawTab !== null && rawTab !== tab);
  return { tab, normalize };
}

function readFilters(params: URLSearchParams, keys: readonly EntityFilter[]): Record<string, string> {
  const filters: Record<string, string> = {};
  keys.forEach((key) => {
    if (!params.has(key)) return;
    const value = params.get(key) ?? "";
    if (value === "" && key !== "endpoint") return;
    filters[key] = value;
  });
  return filters;
}

function formatRate(value: number | null): string {
  if (value === null) return "—";
  return Number.isInteger(value) ? value.toFixed(0) + "%" : value.toFixed(1) + "%";
}

// 名称映射命中时显示名称，未命中回退 "#id"。
function nameOrId(names: Map<number, string>, id?: number | null): string {
  const key = id ?? 0;
  return names.get(key) || "#" + key;
}

type TrendMetric = "cost" | "requests" | "success_rate" | "cache_read_ratio";

const TREND_OPTIONS: readonly { key: TrendMetric; label: "usage.costSettlement" | "usage.requests" | "usage.metric.successRate" | "usage.metric.cacheReadRatio" }[] = [
  { key: "cost", label: "usage.costSettlement" },
  { key: "requests", label: "usage.requests" },
  { key: "success_rate", label: "usage.metric.successRate" },
  { key: "cache_read_ratio", label: "usage.metric.cacheReadRatio" },
];

export function UsagePage() {
  const { t } = useI18n();
  const toast = useToast();
  const [params, setParams] = useSearchParams();
  const { tab, normalize } = resolveTab(params);

  useEffect(() => {
    if (!normalize) return;
    const next = new URLSearchParams(params);
    next.delete("group_by");
    if (next.get("tab") !== tab) next.set("tab", tab);
    setParams(next, { replace: true });
  }, [normalize, params, setParams, tab]);

  const rawStart = params.get("start") ?? "";
  const rawEnd = params.get("end") ?? "";
  let start = isValidDateLabel(rawStart) ? rawStart : todayISO(-6);
  let end = isValidDateLabel(rawEnd) ? rawEnd : todayISO();
  if (start > end) {
    start = todayISO(-6);
    end = todayISO();
  }

  const rawSort = params.get("sort") ?? "";
  const sort: RankingSort = (SORTS as readonly string[]).includes(rawSort) ? (rawSort as RankingSort) : "cost";
  const order: RankingOrder = params.get("order") === "asc" ? "asc" : "desc";
  const rawPage = Number(params.get("page") ?? "1");
  const page = Number.isFinite(rawPage) && rawPage >= 1 ? Math.floor(rawPage) : 1;

  function patch(next: Record<string, string>) {
    const merged = new URLSearchParams(params);
    Object.entries(next).forEach(([key, value]) => {
      if (value === "") merged.delete(key);
      else merged.set(key, value);
    });
    setParams(merged, { replace: true });
  }

  function selectTab(next: Tab) {
    const changes: Record<string, string> = { tab: next, page: "", sort: "", order: "" };
    ENTITY_FILTERS.forEach((filter) => {
      if (!APPLICABLE_FILTERS[next].includes(filter)) changes[filter] = "";
    });
    patch(changes);
  }

  function changeDate(key: "start" | "end", value: string) {
    const changes: Record<string, string> = { [key]: value, page: "" };
    ENTITY_FILTERS.forEach((filter) => {
      if (!APPLICABLE_FILTERS[tab].includes(filter)) changes[filter] = "";
    });
    patch(changes);
  }

  function changeSort(field: RankingSort) {
    if (field === sort) {
      patch({ sort: field, order: order === "asc" ? "desc" : "asc", page: "" });
    } else {
      patch({ sort: field, order: field === "dimension" ? "asc" : "desc", page: "" });
    }
  }

  // 用量同时记上下游两个维度：上游 ID 决定计价币种，下游 ID 是请求命中的对外名。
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
  const groups = useQuery({
    queryKey: ["groups"],
    queryFn: () => api<{ user_groups: UserGroup[] }>("/admin/user-groups"),
  });

  // 明细行的模型币种金额按上游模型各自币种展示；行内的 currency 只是结算币种。
  const modelCurrencies = new Map<number, string>();
  (models.data?.models ?? []).forEach((m) => modelCurrencies.set(m.id, m.currency));
  const modelNames = new Map<number, string>();
  (models.data?.models ?? []).forEach((m) => modelNames.set(m.id, m.model_name || m.model_id));
  const modelIcons = new Map<number, BrandIcon>();
  (models.data?.models ?? []).forEach((m) =>
    modelIcons.set(m.id, resolveModelIcon({ provider: m.provider, modelId: m.model_id, modelName: m.model_name })),
  );
  const modelIconFor = (row: UsageDashboardRow): BrandIcon =>
    modelIcons.get(row.provider_model_id ?? 0) ?? resolveModelIcon(null);
  const serviceModelNames = new Map<number, string>();
  (serviceModels.data?.service_models ?? []).forEach((s) =>
    serviceModelNames.set(s.id, s.display_name || s.name),
  );
  const keyNames = new Map<number, string>();
  (keys.data?.keys ?? []).forEach((k) => keyNames.set(k.id, k.name));
  const userNames = new Map<number, string>();
  (users.data?.users ?? []).forEach((u) => userNames.set(u.id, u.username));
  (projects.data?.projects ?? []).forEach((p) => userNames.set(p.id, p.name));
  const groupNames = new Map<number, string>();
  (groups.data?.user_groups ?? []).forEach((g) => groupNames.set(g.id, g.name));

  const providerModelLabel = (row: UsageDashboardRow): string => {
    const id = row.provider_model_id ?? 0;
    return modelNames.get(id) ?? t("usage.unnamedModel", { id });
  };
  const modelLabel = (row: UsageDashboardRow): string => {
    const service = serviceModelNames.get(row.service_model_id ?? 0);
    if (service) return service;
    return providerModelLabel(row);
  };
  const modelDetail = (row: UsageDashboardRow): string => {
    const service = serviceModelNames.get(row.service_model_id ?? 0);
    const provider = providerModelLabel(row);
    return service && service !== provider ? provider : "";
  };

  const overview = tab === "overview";
  const dateQuery = useQuery({
    queryKey: ["usage-dashboard", "overview", "date", start, end],
    queryFn: () => api<UsageDashboardResponse>(dashboardPath({ groupBy: "date", start, end, limit: 500 })),
    enabled: overview,
  });
  const modelTopQuery = useQuery({
    queryKey: ["usage-dashboard", "overview", "model-top", start, end],
    queryFn: () =>
      api<UsageDashboardResponse>(
        dashboardPath({ groupBy: "model", start, end, sort: "cost", order: "desc", limit: 5 }),
      ),
    enabled: overview,
  });
  const keyTopQuery = useQuery({
    queryKey: ["usage-dashboard", "overview", "key-top", start, end],
    queryFn: () =>
      api<UsageDashboardResponse>(
        dashboardPath({ groupBy: "key", start, end, sort: "cost", order: "desc", limit: 5 }),
      ),
    enabled: overview,
  });

  const rankingGroupBy = RANKING_GROUP_BY[tab] ?? null;
  const rankingFilters = readFilters(params, APPLICABLE_FILTERS[tab]);
  const rankingQuery = useQuery({
    queryKey: [
      "usage-dashboard",
      "ranking",
      rankingGroupBy,
      start,
      end,
      sort,
      order,
      page,
      JSON.stringify(rankingFilters),
    ],
    queryFn: () =>
      api<UsageDashboardResponse>(
        dashboardPath({
          groupBy: rankingGroupBy as DashboardGroupBy,
          start,
          end,
          sort,
          order,
          limit: 50,
          offset: (page - 1) * RANKING_PAGE_SIZE,
          filters: rankingFilters,
        }),
      ),
    enabled: rankingGroupBy !== null,
  });

  const logsFilters: Record<string, string> = {};
  APPLICABLE_FILTERS.logs.forEach((filter) => {
    const value = params.get(filter);
    if (value !== null && value !== "") logsFilters[filter] = value;
  });
  if (logsFilters.group_id === "0") delete logsFilters.group_id;

  const currency =
    dateQuery.data?.platform_currency ??
    modelTopQuery.data?.platform_currency ??
    keyTopQuery.data?.platform_currency ??
    "";
  const totals = dateQuery.data?.totals;
  const totalCost = totals?.cost_platform_nanos ?? "0";
  const totalRequests = totals?.request_count ?? 0;
  const successTotal = (totals?.success_count ?? 0) + (totals?.failure_count ?? 0);
  const successRateText = formatRate(successRate(totals?.success_count ?? 0, successTotal));
  const cacheRatioText = formatRate(
    cacheReadRatio(totals?.prompt_cache_read_tokens ?? 0, totals?.prompt_tokens ?? 0),
  );
  const coverageStart = dateQuery.data?.coverage_start ?? null;

  const rankingRowLabel = (row: UsageDashboardRow): string => {
    switch (rankingGroupBy) {
      case "model":
        return modelLabel(row);
      case "key":
        return nameOrId(keyNames, row.api_key_id);
      case "user":
        return nameOrId(userNames, row.user_id);
      case "group":
        return nameOrId(groupNames, row.group_id);
      case "agent":
        return row.agent || "—";
      case "endpoint":
        return row.endpoint || "—";
      default:
        return "—";
    }
  };
  const rankingRowDetail = (row: UsageDashboardRow): string => {
    switch (rankingGroupBy) {
      case "model":
        return modelDetail(row);
      case "key":
        return "#" + (row.api_key_id ?? 0);
      case "user":
        return "#" + (row.user_id ?? 0);
      case "group":
        return "#" + (row.group_id ?? 0);
      default:
        return "";
    }
  };
  const rankingRowIdentifier = (row: UsageDashboardRow): string => {
    switch (rankingGroupBy) {
      case "model":
        return (row.provider_model_id ?? 0) + ":" + (row.service_model_id ?? 0);
      case "key":
        return String(row.api_key_id ?? 0);
      case "user":
        return String(row.user_id ?? 0);
      case "group":
        return String(row.group_id ?? 0);
      default:
        return "";
    }
  };

  function viewLogsForRow(row: UsageDashboardRow) {
    const changes: Record<string, string> = {
      tab: "logs",
      page: "",
      provider_model_id: "",
      service_model_id: "",
      api_key_id: "",
      user_id: "",
      group_id: "",
    };
    if (rankingGroupBy === "key") changes.api_key_id = String(row.api_key_id ?? 0);
    if (rankingGroupBy === "user") changes.user_id = String(row.user_id ?? 0);
    if (rankingGroupBy === "group") changes.group_id = String(row.group_id ?? 0);
    patch(changes);
  }

  function selectModel(row: UsageDashboardRow) {
    patch({
      tab: "models",
      page: "",
      api_key_id: "",
      user_id: "",
      group_id: "",
      endpoint: "",
      provider_model_id: String(row.provider_model_id ?? 0),
      service_model_id: String(row.service_model_id ?? 0),
    });
  }

  function selectKey(row: UsageDashboardRow) {
    patch({
      tab: "keys",
      page: "",
      provider_model_id: "",
      service_model_id: "",
      user_id: "",
      group_id: "",
      endpoint: "",
      api_key_id: String(row.api_key_id ?? 0),
    });
  }

  return (
    <section>
      <PageHeader
        title={t("nav.usage")}
        description={t("usage.readOnlyRange")}
        actions={
          <>
            <span className="w-36">
              <Input
                type="date"
                aria-label={t("usage.start")}
                value={start}
                onChange={(e) => changeDate("start", e.target.value)}
              />
            </span>
            <span className="w-36">
              <Input
                type="date"
                aria-label={t("usage.end")}
                value={end}
                onChange={(e) => changeDate("end", e.target.value)}
              />
            </span>
            <Button
              type="button"
              variant="secondary"
              onClick={() =>
                void downloadFile(
                  "/admin/usage/export?format=csv&start=" + start + "&end=" + end,
                  "usage-" + start + "-" + end + ".csv",
                ).catch((err) => toast(err instanceof Error ? err.message : String(err)))
              }
            >
              {t("usage.export")}
            </Button>
          </>
        }
      />

      <div
        role="tablist"
        aria-label={t("nav.usage")}
        className="mb-4 flex w-full gap-1 overflow-x-auto rounded-xl border border-line bg-surface p-1 shadow-sm sm:w-fit"
      >
        {TABS.map((key) => (
          <button
            key={key}
            type="button"
            role="tab"
            id={"usage-tab-" + key}
            aria-selected={tab === key}
            aria-controls={"usage-panel-" + key}
            className={
              "whitespace-nowrap rounded-lg px-3 py-1.5 text-sm font-medium transition-colors " +
              (tab === key
                ? "bg-blue-600 text-[rgb(var(--c-on-accent))] shadow-sm"
                : "text-slate-600 hover:bg-surface-hover hover:text-slate-900")
            }
            onClick={() => selectTab(key)}
          >
            {t(("usage.tab." + key) as "usage.tab.overview")}
          </button>
        ))}
      </div>

      <div role="tabpanel" id={"usage-panel-" + tab} aria-labelledby={"usage-tab-" + tab}>
        {tab === "overview" ? (
          <div className="space-y-4">
            {dateQuery.isError ? (
              <QueryError error={dateQuery.error} onRetry={() => void dateQuery.refetch()} />
            ) : dateQuery.isLoading ? (
              <Spinner label={t("common.loading")} />
            ) : (
              <>
                <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-4 2xl:grid-cols-7">
                  <Card
                    title={t("usage.costTotal")}
                    value={formatNanosCompact(totalCost, currency)}
                    valueTestId="usage-total-cost"
                    icon={<MetricIcon name="spend" />}
                    tone="emerald"
                  />
                  <Card
                    title={t("usage.requests")}
                    value={formatNumber(totalRequests)}
                    icon={<MetricIcon name="requests" />}
                    tone="blue"
                  />
                  <Card
                    title={t("usage.metric.successRate")}
                    value={successRateText}
                    icon={<MetricIcon name="success" />}
                    tone="emerald"
                  />
                  <Card
                    title={t("usage.metric.totalTokens")}
                    value={formatNumber(totals?.total_tokens ?? 0)}
                    icon={<MetricIcon name="tokens" />}
                    tone="violet"
                  />
                  <Card
                    title={t("usage.metric.cacheReadRatio")}
                    value={cacheRatioText}
                    icon={<MetricIcon name="cache" />}
                    tone="amber"
                  />
                  <Card
                    title={t("usage.activeModels")}
                    value={formatNumber(modelTopQuery.data?.row_count ?? 0)}
                    icon={<MetricIcon name="models" />}
                    tone="blue"
                  />
                  <Card
                    title={t("usage.activeKeys")}
                    value={formatNumber(keyTopQuery.data?.row_count ?? 0)}
                    icon={<MetricIcon name="keys" />}
                    tone="slate"
                    className="col-span-2 md:col-span-3 xl:col-span-2 2xl:col-span-1"
                  />
                </div>
                {coverageStart !== null && coverageStart > start ? (
                  <p className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800">
                    {t("usage.coverage", { date: coverageStart })}
                  </p>
                ) : null}
                <TrendPanel rows={dateQuery.data?.rows ?? []} currency={currency} />
              </>
            )}
            <div className="grid gap-4 lg:grid-cols-2">
              <TopPanel
                title={t("usage.topModels")}
                rows={modelTopQuery.data?.rows ?? []}
                totalCost={modelTopQuery.data?.totals.cost_platform_nanos ?? totalCost}
                currency={currency}
                labelFor={modelLabel}
                detailFor={modelDetail}
                identifierFor={(row) => (row.provider_model_id ?? 0) + ":" + (row.service_model_id ?? 0)}
                iconFor={(row) => modelIconFor(row)}
                loading={modelTopQuery.isLoading}
                error={modelTopQuery.isError ? modelTopQuery.error : null}
                onRetry={() => void modelTopQuery.refetch()}
                onSelect={selectModel}
              />
              <TopPanel
                title={t("usage.topKeys")}
                rows={keyTopQuery.data?.rows ?? []}
                totalCost={keyTopQuery.data?.totals.cost_platform_nanos ?? totalCost}
                currency={currency}
                labelFor={(row) => nameOrId(keyNames, row.api_key_id)}
                identifierFor={(row) => String(row.api_key_id ?? 0)}
                loading={keyTopQuery.isLoading}
                error={keyTopQuery.isError ? keyTopQuery.error : null}
                onRetry={() => void keyTopQuery.refetch()}
                onSelect={selectKey}
              />
            </div>
          </div>
        ) : tab === "logs" ? (
          <TurnsTab
            start={start}
            end={end}
            page={page}
            onPage={(next) => patch({ page: String(next) })}
            filters={logsFilters}
            onClearFilters={() =>
              patch({
                provider_model_id: "",
                service_model_id: "",
                api_key_id: "",
                user_id: "",
                group_id: "",
              })
            }
            keyNames={keyNames}
            userNames={userNames}
            groupNames={groupNames}
            modelCurrencies={modelCurrencies}
          />
        ) : (
          <>
            {rankingQuery.isError ? (
              <QueryError error={rankingQuery.error} onRetry={() => void rankingQuery.refetch()} />
            ) : rankingQuery.isLoading ? (
              <Spinner label={t("common.loading")} />
            ) : (
              (rankingQuery.data?.rows.length ?? 0) === 0 ? (
                <EmptyState title={t("usage.emptyTitle")} />
              ) : (
                <RankingTable
                  dimension={rankingGroupBy as "model" | "key" | "user" | "group" | "agent" | "endpoint"}
                  rows={rankingQuery.data?.rows ?? []}
                  rowCount={rankingQuery.data?.row_count ?? 0}
                  currency={rankingQuery.data?.platform_currency ?? currency}
                  start={start}
                  end={end}
                  sort={sort}
                  order={order}
                  page={page}
                  pageSize={RANKING_PAGE_SIZE}
                  onSort={changeSort}
                  onPage={(next) => patch({ page: String(next) })}
                  rowLabel={rankingRowLabel}
                  rowDetail={rankingRowDetail}
                  rowIdentifier={rankingRowIdentifier}
                  rowIcon={(row) => {
                    if (rankingGroupBy === "model") return modelIconFor(row);
                    if (rankingGroupBy === "agent") return resolveAgentIcon(row.agent);
                    return null;
                  }}
                  onViewLogs={rankingGroupBy === "key" || rankingGroupBy === "user" || rankingGroupBy === "group" ? viewLogsForRow : undefined}
                />
              )
            )}
          </>
        )}
      </div>
    </section>
  );
}

function TrendPanel({ rows, currency }: { rows: UsageDashboardRow[]; currency: string }) {
  const { t } = useI18n();
  const [metric, setMetric] = useState<TrendMetric>("cost");
  const sorted = rows.slice().sort((a, b) => (a.date ?? "").localeCompare(b.date ?? ""));
  const values = sorted.map((row) => {
    const success = row.success_count ?? 0;
    const failure = row.failure_count ?? 0;
    return {
      date: row.date ?? "—",
      costNanos: row.cost_platform_nanos ?? "0",
      requests: row.request_count,
      successRate: successRate(success, success + failure),
      cacheRatio: cacheReadRatio(row.prompt_cache_read_tokens ?? 0, row.prompt_tokens ?? 0),
    };
  });
  const activeOption = TREND_OPTIONS.find((option) => option.key === metric) ?? TREND_OPTIONS[0];
  const numericValue = (value: (typeof values)[number]): number | null => {
    switch (metric) {
      case "requests":
        return value.requests;
      case "success_rate":
        return value.successRate;
      case "cache_read_ratio":
        return value.cacheRatio;
      default:
        return null;
    }
  };
  const maxNumeric = values.reduce((max, value) => {
    const numeric = numericValue(value);
    return numeric !== null && numeric > max ? numeric : max;
  }, 0);
  const maxCost = values.reduce(
    (max, value) => (compareNanos(value.costNanos, max) > 0 ? value.costNanos : max),
    "0",
  );
  const widthFor = (value: (typeof values)[number]): number => {
    if (metric === "cost") {
      return sharePercent(value.costNanos, maxCost);
    }
    const numeric = numericValue(value) ?? 0;
    return maxNumeric > 0 ? Math.floor((numeric / maxNumeric) * 100) : 0;
  };
  const labelFor = (value: (typeof values)[number]): string => {
    switch (metric) {
      case "requests":
        return formatNumber(value.requests);
      case "success_rate":
        return formatRate(value.successRate);
      case "cache_read_ratio":
        return formatRate(value.cacheRatio);
      default:
        return formatNanosCompact(value.costNanos, currency);
    }
  };

  return (
    <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-base font-semibold tracking-tight text-slate-800">{t("usage.trend")}</h2>
        <div className="flex gap-1" role="group" aria-label={t("usage.trend")}>
          {TREND_OPTIONS.map((option) => (
            <button
              key={option.key}
              type="button"
              aria-pressed={metric === option.key}
              className={
                "rounded-lg px-2.5 py-1 text-xs font-medium transition-colors " +
                (metric === option.key
                  ? "bg-blue-600 text-[rgb(var(--c-on-accent))] shadow-sm"
                  : "bg-surface-muted text-slate-600 hover:bg-surface-hover hover:text-slate-900")
              }
              onClick={() => setMetric(option.key)}
            >
              {t(option.label)}
            </button>
          ))}
        </div>
      </div>
      {values.length === 0 ? (
        <p className="text-sm text-slate-500">{t("usage.emptyTitle")}</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="min-w-full text-sm">
            <thead className="text-left text-xs text-slate-500">
              <tr>
                <th scope="col" className="py-1 pr-4">{t("usage.group.date")}</th>
                <th scope="col" className="py-1">{t(activeOption.label)}</th>
              </tr>
            </thead>
            <tbody>
              {values.map((value) => (
                <tr key={value.date}>
                  <td className="whitespace-nowrap py-1 pr-4">{value.date}</td>
                  <td className="py-1">
                    <div className="flex items-center gap-2">
                      <div className="h-2 w-32 overflow-hidden rounded-full bg-surface-muted">
                        <div className="h-full rounded-full bg-blue-600 dark:bg-blue-400" style={{ width: widthFor(value) + "%" }} />
                      </div>
                      <span className="tabular-nums">{labelFor(value)}</span>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

function TopPanel({
  title,
  rows,
  totalCost,
  currency,
  labelFor,
  detailFor,
  identifierFor,
  iconFor,
  loading,
  error,
  onRetry,
  onSelect,
}: {
  title: string;
  rows: UsageDashboardRow[];
  totalCost: string;
  currency: string;
  labelFor: (row: UsageDashboardRow) => string;
  detailFor?: (row: UsageDashboardRow) => string;
  identifierFor?: (row: UsageDashboardRow) => string;
  iconFor?: (row: UsageDashboardRow) => BrandIcon | null;
  loading: boolean;
  error: unknown;
  onRetry: () => void;
  onSelect: (row: UsageDashboardRow) => void;
}) {
  const { t } = useI18n();
  const labels = uniqueLabels(rows, labelFor, detailFor, identifierFor);
  return (
    <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
      <h2 className="mb-4 text-base font-semibold tracking-tight text-slate-800">{title}</h2>
      {error ? (
        <QueryError error={error} onRetry={onRetry} />
      ) : loading ? (
        <Spinner label={t("common.loading")} />
      ) : rows.length === 0 ? (
        <p className="text-sm text-slate-500">{t("usage.emptyTitle")}</p>
      ) : (
        <ul className="space-y-2">
          {rows.map((row, index) => {
            const share = sharePercent(row.cost_platform_nanos ?? "0", totalCost);
            return (
              <li key={[labels[index], row.provider_model_id ?? "", row.service_model_id ?? "", row.api_key_id ?? "", index].join(":")}>
                <button
                  type="button"
                  className="w-full rounded-md px-2 py-1.5 text-left text-sm transition-colors hover:bg-surface-hover"
                  onClick={() => onSelect(row)}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="inline-flex min-w-0 items-center gap-2 font-medium">
                      {iconFor ? <EntityIcon icon={iconFor(row) ?? resolveModelIcon(null)} /> : null}
                      <span>{labels[index]}</span>
                    </span>
                    <span className="tabular-nums text-slate-600">
                      {formatNanosCompact(row.cost_platform_nanos ?? "0", currency)}
                    </span>
                  </div>
                  <div className="mt-1 flex items-center gap-2">
                    <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-muted">
                      <div className="h-full rounded-full bg-blue-600 dark:bg-blue-400" style={{ width: share + "%" }} />
                    </div>
                    <span className="w-12 text-right text-xs tabular-nums text-slate-500">{share}%</span>
                  </div>
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
