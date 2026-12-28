import { usePrefetchQuery, useQuery } from "@tanstack/react-query";
import { useEffect, useState, type CSSProperties, type ReactNode } from "react";
import { CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { useSearchParams } from "react-router-dom";

import type { ApiKey, ProviderModel, ServiceModel, UsageSummary, UsageSummaryRow } from "@/api/types";
import type { MessageKey } from "@/i18n/en";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatNanosCompact, formatNumber, isValidDateLabel, todayISO } from "@/lib/format";
import { uniqueLabels } from "@/lib/labels";
import { QueryError } from "@/components/ui/QueryError";
import { Card, Field, Input, Spinner } from "@/components/ui/primitives";
import { Table, type Column } from "@/components/ui/Table";

import { cacheReadRatio, compareNanos } from "../usage/aggregation";

export type UsageTab = "model" | "key" | "date";

const TABS: readonly UsageTab[] = ["model", "key", "date"];
const TAB_KEYS: Record<UsageTab, MessageKey> = {
  model: "user.summary.tab.model",
  key: "user.summary.tab.key",
  date: "user.summary.tab.date",
};

// SVG presentation attribute 不解析 var()，通过内联 style 应用 CSS 变量；stroke/fill 保留合法 hex 供降级使用。
const CHART_GRID = { stroke: "#e2e8f0", style: { stroke: "rgb(var(--chart-grid))" } };
const CHART_AXIS_TICK = { fill: "#64748b", style: { fill: "rgb(var(--slate-500))" } };
const CHART_LINE = { stroke: "#2563eb", style: { stroke: "rgb(var(--chart-requests))" } };
const CHART_TOOLTIP_STYLE: CSSProperties = {
  backgroundColor: "rgb(var(--surface))",
  borderColor: "rgb(var(--line))",
  color: "rgb(var(--slate-700))",
};
const CHART_TOOLTIP_LABEL_STYLE: CSSProperties = { color: "rgb(var(--slate-500))" };

function rateText(rate: number | null): string {
  if (rate === null) return "—";
  return `${Number.isInteger(rate) ? rate.toFixed(0) : rate.toFixed(1)}%`;
}

export function UsageSection({
  queryKey,
  buildPath,
  fallbackCurrency,
  toolbar,
}: {
  queryKey: readonly unknown[];
  buildPath: (tab: UsageTab, start: string, end: string) => string;
  fallbackCurrency: string;
  toolbar?: ReactNode;
}): JSX.Element {
  const { t } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();

  const rawStart = searchParams.get("start") ?? "";
  const rawEnd = searchParams.get("end") ?? "";
  const hasRangeParams = rawStart !== "" || rawEnd !== "";
  const rangesValid = isValidDateLabel(rawStart) && isValidDateLabel(rawEnd) && rawStart <= rawEnd;
  const appliedStart = rangesValid ? rawStart : todayISO(-6);
  const appliedEnd = rangesValid ? rawEnd : todayISO();
  const [draftStart, setDraftStart] = useState(appliedStart);
  const [draftEnd, setDraftEnd] = useState(appliedEnd);
  const [metric, setMetric] = useState<"cost" | "requests" | "tokens">("cost");
  const rawTab = searchParams.get("tab");
  const tab: UsageTab = rawTab === "key" || rawTab === "date" ? rawTab : "model";

  useEffect(() => {
    setDraftStart(appliedStart);
    setDraftEnd(appliedEnd);
  }, [appliedStart, appliedEnd]);

  useEffect(() => {
    if (!hasRangeParams || rangesValid) return;
    setSearchParams(
      (previous) => {
        const next = new URLSearchParams(previous);
        next.delete("start");
        next.delete("end");
        return next;
      },
      { replace: true },
    );
  }, [hasRangeParams, rangesValid, setSearchParams]);

  // 区块请求默认在挂载后才发出；这里在渲染期预取按日用量，避免包装层加载完再多渲染一轮才发请求。
  const dateOptions = {
    queryKey: [...queryKey, "date", appliedStart, appliedEnd],
    queryFn: () => api<UsageSummary>(buildPath("date", appliedStart, appliedEnd)),
  };
  usePrefetchQuery(dateOptions);

  const dateQuery = useQuery(dateOptions);
  const breakdownQuery = useQuery({
    queryKey: [...queryKey, tab, appliedStart, appliedEnd],
    queryFn: () => api<UsageSummary>(buildPath(tab, appliedStart, appliedEnd)),
    enabled: tab !== "date",
  });
  const modelsQuery = useQuery({
    queryKey: ["provider-models"],
    queryFn: () => api<{ models: ProviderModel[] }>("/admin/provider-models"),
    enabled: tab === "model",
  });
  const serviceModelsQuery = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
    enabled: tab === "model",
  });
  const keysQuery = useQuery({
    queryKey: ["keys"],
    queryFn: () => api<{ keys: ApiKey[] }>("/admin/keys"),
    enabled: tab === "key",
  });

  const dateRows = dateQuery.data?.rows ?? [];
  const rangeInvalid = !isValidDateLabel(draftStart) || !isValidDateLabel(draftEnd) || draftStart > draftEnd;
  const totals = dateRows.reduce(
    (acc, row) => ({
      requests: acc.requests + row.request_count,
      tokens: acc.tokens + row.total_tokens,
      promptTokens: acc.promptTokens + row.prompt_tokens,
      cacheReadTokens: acc.cacheReadTokens + row.prompt_cache_read_tokens,
    }),
    { requests: 0, tokens: 0, promptTokens: 0, cacheReadTokens: 0 },
  );
  const currency = dateQuery.data?.platform_currency ?? fallbackCurrency;
  const chartRows = dateRows
    .slice()
    .sort((a, b) => (a.date ?? "").localeCompare(b.date ?? ""))
    .map((row) => ({
      date: (row.date ?? "").slice(0, 10),
      cost: Number(row.cost_platform_nanos ?? "0") / 1e9,
      requests: row.request_count,
      tokens: row.total_tokens,
    }));

  function changeDate(nextStart: string, nextEnd: string) {
    setDraftStart(nextStart);
    setDraftEnd(nextEnd);
    if (isValidDateLabel(nextStart) && isValidDateLabel(nextEnd) && nextStart <= nextEnd) {
      setSearchParams(
        (previous) => {
          const next = new URLSearchParams(previous);
          next.set("start", nextStart);
          next.set("end", nextEnd);
          return next;
        },
        { replace: true },
      );
    }
  }

  function selectTab(next: UsageTab) {
    setSearchParams(
      (previous) => {
        const nextParams = new URLSearchParams(previous);
        nextParams.set("tab", next);
        return nextParams;
      },
      { replace: true },
    );
  }

  const breakdownRows = tab === "date" ? dateRows.slice() : (breakdownQuery.data?.rows ?? []).slice();
  if (tab === "date") {
    breakdownRows.sort((a, b) => (b.date ?? "").localeCompare(a.date ?? ""));
  } else {
    breakdownRows.sort((a, b) => compareNanos(b.cost_platform_nanos ?? "0", a.cost_platform_nanos ?? "0"));
  }

  const serviceName = new Map<number, string>();
  (serviceModelsQuery.data?.service_models ?? []).forEach((model) =>
    serviceName.set(model.id, model.display_name || model.name),
  );
  const providerName = new Map<number, string>();
  (modelsQuery.data?.models ?? []).forEach((model) => providerName.set(model.id, model.model_name || model.model_id));
  const keyName = new Map<number, string>();
  (keysQuery.data?.keys ?? []).forEach((key) => keyName.set(key.id, key.name));
  const rowName = (row: UsageSummaryRow): string => {
    if (tab === "date") return row.date?.slice(0, 10) ?? "—";
    if (tab === "key") return keyName.get(row.api_key_id ?? 0) ?? "#" + (row.api_key_id ?? 0);
    const service = serviceName.get(row.service_model_id ?? 0);
    if (service) return service;
    return providerName.get(row.provider_model_id ?? 0) ?? "#" + (row.service_model_id ?? row.provider_model_id ?? 0);
  };
  const rowDetail = (row: UsageSummaryRow): string => {
    if (tab !== "model") return "";
    const service = serviceName.get(row.service_model_id ?? 0);
    const provider = providerName.get(row.provider_model_id ?? 0);
    return service && provider && service !== provider ? provider : "";
  };
  const labels = uniqueLabels(
    breakdownRows,
    rowName,
    rowDetail,
    (row) =>
      tab === "key"
        ? `${row.api_key_id ?? 0}`
        : tab === "date"
          ? `${row.date ?? ""}`
      : `model-${row.provider_model_id ?? 0}-${row.service_model_id ?? 0}`,
  );
  const labelByRow = new Map<UsageSummaryRow, string>();
  breakdownRows.forEach((row, index) => labelByRow.set(row, labels[index] ?? ""));
  const columns: Column<UsageSummaryRow>[] = [
    {
      key: "name",
      header: tab === "date" ? t("user.summary.col.date") : t("user.summary.col.name"),
      render: (row) => labelByRow.get(row) ?? "",
    },
    { key: "requests", header: t("user.summary.requests"), render: (row) => formatNumber(row.request_count) },
    { key: "tokens", header: t("user.summary.tokens"), render: (row) => formatNumber(row.total_tokens) },
    {
      key: "cost",
      header: t("user.summary.spend"),
      render: (row) => formatNanosCompact(row.cost_platform_nanos ?? "0", currency),
    },
  ];

  return (
    <>
      <div className="space-y-3 rounded-2xl border border-line bg-surface p-5 shadow-card">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="text-sm font-medium text-slate-700">{t("user.summary.consumption")}</h2>
            {toolbar}
          </div>
          <div className="flex flex-wrap items-end gap-2">
            <Field label={t("usage.start")}>
              <Input type="date" value={draftStart} onChange={(e) => changeDate(e.target.value, draftEnd)} />
            </Field>
            <Field label={t("usage.end")}>
              <Input type="date" value={draftEnd} onChange={(e) => changeDate(draftStart, e.target.value)} />
            </Field>
          </div>
        </div>
        {rangeInvalid ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {t("user.summary.rangeInvalid")}
          </p>
        ) : null}
        {dateQuery.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : dateQuery.isError ? (
          <QueryError error={dateQuery.error} onRetry={() => void dateQuery.refetch()} />
        ) : (
          <>
            <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
              <Card
                title={t("user.summary.spend")}
                value={formatNanosCompact(dateQuery.data?.total_cost_platform_nanos ?? "0", currency)}
                valueTestId="summary-cost"
              />
              <Card title={t("user.summary.requests")} value={formatNumber(totals.requests)} valueTestId="summary-requests" />
              <Card title={t("user.summary.tokens")} value={formatNumber(totals.tokens)} valueTestId="summary-tokens" />
              <Card
                title={t("user.summary.cacheHit")}
                value={rateText(cacheReadRatio(totals.cacheReadTokens, totals.promptTokens))}
                valueTestId="summary-cache"
              />
            </div>
            <div className="rounded-lg border border-line p-3">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium text-slate-700">{t("user.summary.trend")}</h3>
                <div className="flex gap-1" role="group" aria-label={t("user.summary.trend")}>
                  {(["cost", "requests", "tokens"] as const).map((key) => (
                    <button
                      key={key}
                      type="button"
                      aria-pressed={metric === key}
                      className={
                        "rounded-md px-2 py-1 text-xs font-medium " +
                        (metric === key ? "bg-blue-600 text-[rgb(var(--c-on-accent))]" : "bg-surface-raised text-slate-600")
                      }
                      onClick={() => setMetric(key)}
                    >
                      {t(
                        key === "cost"
                          ? "user.summary.spend"
                          : key === "requests"
                            ? "user.summary.requests"
                            : "user.summary.tokens",
                      )}
                    </button>
                  ))}
                </div>
              </div>
              {chartRows.length === 0 ? (
                <p className="text-sm text-slate-500">{t("user.summary.empty")}</p>
              ) : (
                <div
                  className="h-64"
                  data-testid="summary-chart"
                  role="img"
                  aria-label={t("user.summary.trend")}
                >
                  <ResponsiveContainer width="100%" height="100%">
                    <LineChart data={chartRows}>
                      <CartesianGrid strokeDasharray="3 3" {...CHART_GRID} />
                      <XAxis dataKey="date" fontSize={12} tick={CHART_AXIS_TICK} />
                      <YAxis fontSize={12} tick={CHART_AXIS_TICK} />
                      <Tooltip contentStyle={CHART_TOOLTIP_STYLE} labelStyle={CHART_TOOLTIP_LABEL_STYLE} />
                      <Line type="monotone" dataKey={metric} dot={false} {...CHART_LINE} />
                    </LineChart>
                  </ResponsiveContainer>
                </div>
              )}
            </div>
          </>
        )}
      </div>

      <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
        <div className="mb-3 flex w-fit gap-1 rounded-xl border border-line bg-surface-muted/60 p-1" role="tablist">
          {TABS.map((key) => (
            <button
              key={key}
              type="button"
              role="tab"
              id={`summary-tab-${key}`}
              aria-controls="summary-tabpanel"
              aria-selected={tab === key}
              className={
                "whitespace-nowrap rounded-lg px-3 py-1.5 text-sm font-medium transition-colors " +
                (tab === key
                  ? "bg-surface text-blue-700 shadow-sm dark:text-blue-300"
                  : "text-slate-500 hover:text-slate-900")
              }
              onClick={() => selectTab(key)}
            >
              {t(TAB_KEYS[key])}
            </button>
          ))}
        </div>
        <div role="tabpanel" id="summary-tabpanel" aria-labelledby={`summary-tab-${tab}`}>
          {(tab === "date" ? dateQuery.isError : breakdownQuery.isError) ? (
            <QueryError
              error={tab === "date" ? dateQuery.error : breakdownQuery.error}
              onRetry={() => void (tab === "date" ? dateQuery.refetch() : breakdownQuery.refetch())}
            />
          ) : (tab === "date" ? dateQuery.isLoading : breakdownQuery.isLoading) ? (
            <Spinner label={t("common.loading")} />
          ) : (
            <Table
              columns={columns}
              rows={breakdownRows}
              rowKey={(row) =>
                `${row.date ?? ""}-${row.api_key_id ?? ""}-${row.provider_model_id ?? ""}-${row.service_model_id ?? ""}`
              }
              empty={<p className="text-sm text-slate-500">{t("user.summary.empty")}</p>}
            />
          )}
        </div>
      </div>
    </>
  );
}
