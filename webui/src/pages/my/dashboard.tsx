import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router-dom";
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";

import type {
  ApiKey,
  QuotaUsageResponse,
  UsageSummary,
  UsageSummaryRow,
  UserUsageDashboardResponse,
  UserUsageDashboardRow,
  UserUsageLogRow,
  UserUsageLogsResponse,
} from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { Button, EmptyState, PageHeader, Select, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { isValidDashboardRange, presetRange, type DateRange, type RangePreset } from "@/lib/dashboardRange";
import { formatDateTime, formatNanosCompact, formatNumber } from "@/lib/format";
import { formatQuotaAmount, pickMonthQuota, quotaUsagePercent } from "@/lib/quotaRules";

import { ActivityHeatmap } from "./ActivityHeatmap";

const PRESET_BUTTONS = [
  { preset: "today", label: "my.dashboard.range.today" },
  { preset: "yesterday", label: "my.dashboard.range.yesterday" },
  { preset: "week", label: "my.dashboard.range.week" },
  { preset: "month", label: "my.dashboard.range.month" },
  { preset: "30d", label: "my.dashboard.range.last30" },
] as const;

const TABS = [
  { key: "agent", label: "my.dashboard.tab.agent" },
  { key: "key", label: "my.dashboard.tab.key" },
  { key: "service_model", label: "my.dashboard.tab.serviceModel" },
  { key: "trend", label: "my.dashboard.tab.trend" },
] as const;

type DashboardTab = (typeof TABS)[number]["key"];
type BreakdownGroup = "agent" | "key" | "service_model";
type SortKey = "requests" | "input" | "output" | "total" | "cost";
type SortDir = "asc" | "desc";
type TrendMetric = "cost" | "tokens";

const PAGE_SIZES = [10, 25, 50, 100];

function sumDailyRows(rows: UsageSummaryRow[]): {
  prompt_tokens: number;
  completion_tokens: number;
  cost_platform_nanos: string;
} {
  let promptTokens = 0;
  let completionTokens = 0;
  let cost = 0n;
  for (const row of rows) {
    promptTokens += row.prompt_tokens;
    completionTokens += row.completion_tokens;
    const nanos = row.cost_platform_nanos ?? "0";
    if (/^\d+$/.test(nanos)) cost += BigInt(nanos);
  }
  return {
    prompt_tokens: promptTokens,
    completion_tokens: completionTokens,
    cost_platform_nanos: cost.toString(),
  };
}

function sortValue(row: UserUsageDashboardRow, key: SortKey): bigint {
  switch (key) {
    case "requests":
      return BigInt(row.request_count);
    case "input":
      return BigInt(row.prompt_tokens);
    case "output":
      return BigInt(row.completion_tokens);
    case "total":
      return BigInt(row.total_tokens);
    case "cost":
      return BigInt(/^\d+$/.test(row.cost_platform_nanos) ? row.cost_platform_nanos : "0");
  }
}

function sortRows(
  rows: UserUsageDashboardRow[],
  sort: { key: SortKey; dir: SortDir },
): UserUsageDashboardRow[] {
  return [...rows].sort((a, b) => {
    const left = sortValue(a, sort.key);
    const right = sortValue(b, sort.key);
    if (left === right) return 0;
    if (sort.dir === "desc") return left > right ? -1 : 1;
    return left < right ? -1 : 1;
  });
}

/** MyDashboardPage 是登录后的个人首页：额度、活动图、汇总页签与请求明细共用同一时间范围。 */
export function MyDashboardPage() {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const [range, setRange] = useState<DateRange>(() => presetRange("month", new Date()));
  const [preset, setPreset] = useState<RangePreset | "custom">("month");
  const [customStart, setCustomStart] = useState(range.start);
  const [customEnd, setCustomEnd] = useState(range.end);
  const [tab, setTab] = useState<DashboardTab>("agent");
  const [trendMetric, setTrendMetric] = useState<TrendMetric>("cost");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const [sort, setSort] = useState<{ key: SortKey; dir: SortDir }>({ key: "cost", dir: "desc" });

  const rangeValid = isValidDashboardRange(range.start, range.end);
  const customValid = isValidDashboardRange(customStart, customEnd);
  const breakdownGroup: BreakdownGroup = tab === "trend" ? "agent" : tab;

  const quota = useQuery({
    queryKey: ["my-dashboard", "quota"],
    queryFn: () => api<QuotaUsageResponse>("/api/user/quota"),
  });
  const keys = useQuery({
    queryKey: ["my-dashboard", "keys"],
    queryFn: () => api<{ keys: ApiKey[] }>("/api/user/keys"),
  });
  const breakdown = useQuery({
    queryKey: ["my-dashboard", "breakdown", range.start, range.end, breakdownGroup],
    queryFn: () =>
      api<UserUsageDashboardResponse>(
        "/api/user/usage/dashboard?group_by=" +
          breakdownGroup +
          "&start=" +
          range.start +
          "&end=" +
          range.end,
      ),
    enabled: tab !== "trend" && rangeValid,
  });
  const daily = useQuery({
    queryKey: ["my-dashboard", "daily", range.start, range.end],
    queryFn: () =>
      api<UsageSummary>(
        "/api/user/usage/summary?group_by=date&start=" + range.start + "&end=" + range.end,
      ),
    enabled: rangeValid,
  });
  const logs = useQuery({
    queryKey: ["my-dashboard", "logs", range.start, range.end, page, pageSize],
    queryFn: () =>
      api<UserUsageLogsResponse>(
        "/api/user/usage/logs?start=" +
          range.start +
          "&end=" +
          range.end +
          "&page=" +
          page +
          "&page_size=" +
          pageSize,
      ),
    enabled: rangeValid,
  });

  const currency =
    breakdown.data?.platform_currency || daily.data?.platform_currency || "";
  const monthRule = pickMonthQuota(quota.data?.usages ?? []);
  const usedText = monthRule ? formatQuotaAmount(monthRule.used, monthRule.unit, currency) : "";
  const limitText = monthRule
    ? monthRule.limit < 0
      ? t("my.dashboard.quotaUnlimited")
      : monthRule.unit === "cost"
        ? formatQuotaAmount(
            (BigInt(monthRule.limit) * 1_000_000_000n).toString(),
            monthRule.unit,
            currency,
          )
        : formatQuotaAmount(String(monthRule.limit), monthRule.unit, "")
    : "";
  const percent = monthRule
    ? quotaUsagePercent(monthRule.used, monthRule.limit, monthRule.unit)
    : null;

  const keyLabel = (id: number | undefined): string => {
    if (id === undefined) return "—";
    return keys.data?.keys.find((item) => item.id === id)?.name ?? "#" + id;
  };
  const dimensionLabel = (row: UserUsageDashboardRow): string => {
    if (tab === "agent") return row.agent || t("my.dashboard.unknownAgent");
    if (tab === "key") return keyLabel(row.api_key_id);
    return row.service_model_name ||
      ((row.service_model_id ?? 0) > 0 ? "#" + row.service_model_id : "—");
  };

  const toggleSort = (key: SortKey) => {
    setSort((current) =>
      current.key === key
        ? { key, dir: current.dir === "desc" ? "asc" : "desc" }
        : { key, dir: "desc" },
    );
  };
  const sortHeader = (label: string, key: SortKey) => (
    <button
      type="button"
      onClick={() => toggleSort(key)}
      className="inline-flex items-center gap-1 text-[11px] font-semibold uppercase tracking-wide hover:text-slate-900"
    >
      {label}
    </button>
  );
  const dimensionHeader =
    tab === "agent"
      ? t("my.dashboard.col.agent")
      : tab === "key"
        ? t("my.dashboard.col.key")
        : t("my.dashboard.col.model");

  const groupRows = breakdown.data?.rows ?? [];
  const sortedGroupRows = sortRows(groupRows, sort);
  const groupColumns: Column<UserUsageDashboardRow>[] = [
    { key: "dimension", header: dimensionHeader, render: dimensionLabel },
    {
      key: "requests",
      header: sortHeader(t("my.dashboard.col.requests"), "requests"),
      render: (row) => formatNumber(row.request_count),
      className: "tabular-nums",
    },
    {
      key: "input",
      header: sortHeader(t("my.dashboard.col.input"), "input"),
      render: (row) => formatNumber(row.prompt_tokens),
      className: "tabular-nums",
    },
    {
      key: "output",
      header: sortHeader(t("my.dashboard.col.output"), "output"),
      render: (row) => formatNumber(row.completion_tokens),
      className: "tabular-nums",
    },
    {
      key: "total",
      header: sortHeader(t("my.dashboard.col.total"), "total"),
      render: (row) => formatNumber(row.total_tokens),
      className: "tabular-nums",
    },
    {
      key: "cost",
      header: sortHeader(t("my.dashboard.col.cost"), "cost"),
      render: (row) => formatNanosCompact(row.cost_platform_nanos, currency),
      className: "tabular-nums",
    },
  ];
  const groupRowKey = (row: UserUsageDashboardRow): string => {
    if (tab === "agent") return "agent:" + (row.agent ?? "");
    if (tab === "key") return "key:" + (row.api_key_id ?? 0);
    return "model:" + (row.service_model_id ?? 0);
  };

  const trends = (daily.data?.rows ?? []).map((row) => ({
    date: row.date?.slice(0, 10) ?? "",
    cost: Number(row.cost_platform_nanos ?? "0") / 1e9,
    tokens: row.total_tokens,
  }));
  const totals =
    tab === "trend"
      ? daily.data
        ? sumDailyRows(daily.data.rows ?? [])
        : null
      : breakdown.data?.totals ?? null;

  const logColumns: Column<UserUsageLogRow>[] = [
    {
      key: "time",
      header: t("my.dashboard.col.time"),
      render: (row) => formatDateTime(row.created_at),
    },
    {
      key: "agent",
      header: t("my.dashboard.col.agent"),
      render: (row) => row.agent || t("my.dashboard.unknownAgent"),
    },
    {
      key: "model",
      header: t("my.dashboard.col.model"),
      render: (row) =>
        row.service_model_name ||
        ((row.service_model_id ?? 0) > 0 ? "#" + row.service_model_id : "—"),
    },
    {
      key: "key",
      header: t("my.dashboard.col.key"),
      render: (row) => keyLabel(row.api_key_id),
    },
    {
      key: "status",
      header: t("my.dashboard.col.status"),
      render: (row) => row.status_code,
      className: "tabular-nums",
    },
    {
      key: "tokens",
      header: t("my.dashboard.col.total"),
      render: (row) => formatNumber(row.total_tokens),
      className: "tabular-nums",
    },
    {
      key: "cost",
      header: t("my.dashboard.col.cost"),
      render: (row) =>
        formatNanosCompact(row.cost_platform_nanos ?? "0", row.currency || currency),
      className: "tabular-nums",
    },
  ];

  const applyPreset = (next: RangePreset) => {
    const nextRange = presetRange(next, new Date());
    setPreset(next);
    setRange(nextRange);
    setCustomStart(nextRange.start);
    setCustomEnd(nextRange.end);
    setPage(1);
  };
  const applyCustom = () => {
    if (!customValid) return;
    setRange({ start: customStart, end: customEnd });
    setPage(1);
  };
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["my-dashboard"] });
  };

  return (
    <section className="space-y-5">
      <PageHeader
        title={t("my.dashboard.title")}
        actions={
          <Button variant="secondary" size="sm" onClick={refresh}>
            {t("my.dashboard.refresh")}
          </Button>
        }
      />

      <div className="space-y-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {PRESET_BUTTONS.map((item) => (
            <Button
              key={item.preset}
              variant={preset === item.preset ? "primary" : "secondary"}
              size="sm"
              onClick={() => applyPreset(item.preset)}
            >
              {t(item.label)}
            </Button>
          ))}
          <Button
            variant={preset === "custom" ? "primary" : "secondary"}
            size="sm"
            onClick={() => setPreset("custom")}
          >
            {t("my.dashboard.range.custom")}
          </Button>
        </div>
        {preset === "custom" ? (
          <div className="flex flex-wrap items-end gap-2">
            <label className="block">
              <span className="mb-1 block text-xs font-medium text-slate-600">
                {t("my.dashboard.range.start")}
              </span>
              <input
                type="date"
                aria-label={t("my.dashboard.range.start")}
                value={customStart}
                onChange={(event) => setCustomStart(event.target.value)}
                className="h-9 rounded-lg border border-line bg-surface px-3 text-sm text-slate-900 shadow-sm"
              />
            </label>
            <label className="block">
              <span className="mb-1 block text-xs font-medium text-slate-600">
                {t("my.dashboard.range.end")}
              </span>
              <input
                type="date"
                aria-label={t("my.dashboard.range.end")}
                value={customEnd}
                onChange={(event) => setCustomEnd(event.target.value)}
                className="h-9 rounded-lg border border-line bg-surface px-3 text-sm text-slate-900 shadow-sm"
              />
            </label>
            <Button size="sm" disabled={!customValid} onClick={applyCustom}>
              {t("my.dashboard.range.apply")}
            </Button>
            {!customValid ? (
              <p role="alert" className="text-xs text-red-600 dark:text-red-400">
                {t("my.dashboard.invalidRange")}
              </p>
            ) : null}
          </div>
        ) : null}
      </div>

      <section
        data-testid="quota-card"
        className="rounded-2xl border border-line bg-surface p-4 shadow-card sm:p-5"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-slate-900">
            {t("my.dashboard.quotaTitle")}
          </h2>
          <Link
            to="/my/quota"
            className="text-xs font-medium text-blue-600 hover:underline dark:text-blue-400"
          >
            {t("my.dashboard.viewAllQuota")}
          </Link>
        </div>
        <div className="mt-3">
          {quota.isError ? (
            <QueryError error={quota.error} onRetry={() => void quota.refetch()} />
          ) : quota.isLoading ? (
            <Spinner label={t("common.loading")} />
          ) : monthRule ? (
            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm text-slate-700">
                    {t("my.dashboard.quotaUsed") + " " + usedText + " / " + limitText}
                  </span>
                  <span
                    data-testid="quota-rule-unit"
                    className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] font-medium text-slate-600"
                  >
                    {t(
                      monthRule.unit === "cost"
                        ? "my.dashboard.quotaUnitCost"
                        : "my.dashboard.quotaUnitToken",
                    )}
                  </span>
                </div>
                {percent !== null ? (
                  <span className="text-sm font-medium text-slate-700">
                    {t("my.dashboard.quotaUsedPercent", { percent })}
                  </span>
                ) : null}
              </div>
              {percent !== null ? (
                <div className="h-2 w-full overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800">
                  <div
                    className={
                      "h-full rounded-full " +
                      (percent >= 100 ? "bg-red-600" : "bg-blue-600 dark:bg-blue-400")
                    }
                    style={{ width: Math.min(100, percent) + "%" }}
                  />
                </div>
              ) : null}
            </div>
          ) : (
            <p className="text-sm text-slate-500">{t("my.dashboard.quotaEmpty")}</p>
          )}
        </div>
      </section>

      <div>
        {daily.isError ? (
          <QueryError error={daily.error} onRetry={() => void daily.refetch()} />
        ) : daily.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : !rangeValid ? (
          <QueryError error={new Error(t("my.dashboard.invalidRange"))} />
        ) : (
          <ActivityHeatmap
            start={range.start}
            end={range.end}
            rows={daily.data?.rows ?? []}
            currency={daily.data?.platform_currency ?? ""}
          />
        )}
      </div>

      <section
        data-testid="summary-card"
        className="space-y-3 rounded-2xl border border-line bg-surface p-4 shadow-card sm:p-5"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-slate-900">
            {t("my.dashboard.summaryTitle")}
          </h2>
          <div className="flex flex-wrap gap-1.5">
            {TABS.map((item) => (
              <Button
                key={item.key}
                variant={tab === item.key ? "primary" : "secondary"}
                size="sm"
                onClick={() => setTab(item.key)}
              >
                {t(item.label)}
              </Button>
            ))}
          </div>
        </div>
        {totals ? (
          <dl className="flex flex-wrap gap-x-6 gap-y-1 text-xs text-slate-500">
            <div className="flex items-baseline gap-1.5">
              <dt>{t("my.dashboard.totals.input")}</dt>
              <dd className="font-semibold tabular-nums text-slate-900">
                {formatNumber(totals.prompt_tokens)}
              </dd>
            </div>
            <div className="flex items-baseline gap-1.5">
              <dt>{t("my.dashboard.totals.output")}</dt>
              <dd className="font-semibold tabular-nums text-slate-900">
                {formatNumber(totals.completion_tokens)}
              </dd>
            </div>
            <div className="flex items-baseline gap-1.5">
              <dt>{t("my.dashboard.totals.cost")}</dt>
              <dd className="font-semibold tabular-nums text-slate-900">
                {formatNanosCompact(totals.cost_platform_nanos, currency)}
              </dd>
            </div>
          </dl>
        ) : null}
        {tab === "trend" ? (
          daily.isError ? (
            <QueryError error={daily.error} onRetry={() => void daily.refetch()} />
          ) : daily.isLoading ? (
            <Spinner label={t("common.loading")} />
          ) : trends.length === 0 ? (
            <EmptyState title={t("my.dashboard.empty")} />
          ) : (
            <div className="space-y-3">
              <div className="flex justify-end gap-1.5">
                <Button
                  size="sm"
                  variant={trendMetric === "cost" ? "primary" : "secondary"}
                  onClick={() => setTrendMetric("cost")}
                >
                  {t("my.dashboard.metric.cost")}
                </Button>
                <Button
                  size="sm"
                  variant={trendMetric === "tokens" ? "primary" : "secondary"}
                  onClick={() => setTrendMetric("tokens")}
                >
                  {t("my.dashboard.metric.token")}
                </Button>
              </div>
              <div className="h-64">
                <ResponsiveContainer width="100%" height="100%">
                  <BarChart data={trends}>
                    <CartesianGrid strokeDasharray="3 3" />
                    <XAxis dataKey="date" />
                    <YAxis />
                    <Tooltip />
                    <Bar dataKey={trendMetric} fill="#3b82f6" />
                  </BarChart>
                </ResponsiveContainer>
              </div>
            </div>
          )
        ) : breakdown.isError ? (
          <QueryError error={breakdown.error} onRetry={() => void breakdown.refetch()} />
        ) : breakdown.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : (
          <Table
            columns={groupColumns}
            rows={sortedGroupRows}
            rowKey={groupRowKey}
            empty={<EmptyState title={t("my.dashboard.empty")} />}
          />
        )}
      </section>

      <section
        data-testid="logs-card"
        className="space-y-3 rounded-2xl border border-line bg-surface p-4 shadow-card sm:p-5"
      >
        <h2 className="text-sm font-semibold text-slate-900">
          {t("my.dashboard.logsTitle")}
        </h2>
        {logs.isError ? (
          <QueryError error={logs.error} onRetry={() => void logs.refetch()} />
        ) : logs.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : (
          <>
            <Table
              columns={logColumns}
              rows={logs.data?.logs ?? []}
              rowKey={(row) => row.id}
              empty={<EmptyState title={t("my.dashboard.logsEmpty")} />}
            />
            {logs.data ? (
              <div className="flex flex-wrap items-center justify-between gap-3">
                <span className="text-xs text-slate-500">
                  {t("my.dashboard.totalItems", { total: logs.data.total })}
                </span>
                <div className="flex flex-wrap items-center gap-2">
                  <div className="flex items-center gap-1.5 text-xs text-slate-500">
                    <span>{t("my.dashboard.perPage")}</span>
                    <Select
                      aria-label={t("my.dashboard.perPage")}
                      className="h-8 w-20"
                      value={pageSize}
                      onChange={(event) => {
                        setPageSize(Number(event.target.value));
                        setPage(1);
                      }}
                    >
                      {PAGE_SIZES.map((size) => (
                        <option key={size} value={size}>
                          {size}
                        </option>
                      ))}
                    </Select>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={page <= 1}
                    onClick={() => setPage((current) => Math.max(1, current - 1))}
                  >
                    {t("my.dashboard.prevPage")}
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={page * pageSize >= logs.data.total}
                    onClick={() => setPage((current) => current + 1)}
                  >
                    {t("my.dashboard.nextPage")}
                  </Button>
                </div>
              </div>
            ) : null}
          </>
        )}
      </section>
    </section>
  );
}
