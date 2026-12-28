import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router-dom";

import type { UsageTurn, UsageTurnCall, UsageTurnsResponse } from "@/api/types";
import { EntityIcon } from "@/components/EntityIcon";
import { QueryError } from "@/components/ui/QueryError";
import { Badge, Button, Spinner } from "@/components/ui/primitives";
import type { Column } from "@/components/ui/Table";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { resolveAgentIcon, resolveModelIcon } from "@/lib/brandIcons";
import { formatDateTime, formatLatency, formatNanos, formatNumber } from "@/lib/format";

const PAGE_SIZE = 20;

interface TurnsTabProps {
  start: string;
  end: string;
  page: number;
  onPage: (next: number) => void;
  filters: Record<string, string>;
  onClearFilters: () => void;
  keyNames: Map<number, string>;
  userNames: Map<number, string>;
  groupNames: Map<number, string>;
  modelCurrencies: Map<number, string>;
}

/** TurnsTab 是轮次标签：一行一轮，筛选与分页参数沿用用量页规则，展开看轮内调用。 */
export function TurnsTab({
  start,
  end,
  page,
  onPage,
  filters,
  onClearFilters,
  keyNames,
  userNames,
  groupNames,
  modelCurrencies,
}: TurnsTabProps) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState<string | null>(null);
  const filterEntries = Object.entries(filters).filter(([, value]) => value !== "");
  const params = new URLSearchParams();
  params.set("start", start);
  params.set("end", end);
  params.set("page", String(page));
  params.set("page_size", String(PAGE_SIZE));
  filterEntries.forEach(([key, value]) => params.set(key, value));

  const query = useQuery({
    queryKey: ["usage-turns", start, end, page, JSON.stringify(filterEntries)],
    queryFn: () => api<UsageTurnsResponse>("/admin/usage/turns?" + params.toString()),
  });

  // 轮次金额合计与调用行结算费用都按响应给的结算币种展示。
  const currency = query.data?.currency ?? "";
  const columns: Column<UsageTurn>[] = [
    { key: "time", header: t("usage.time"), render: (r) => formatDateTime(r.started_at) },
    {
      key: "source",
      header: t("usage.turn.source"),
      render: (r) => (
        <Badge tone={r.source === "header" ? "green" : "slate"}>
          {r.source === "header"
            ? t("usage.turn.sourceHeader")
            : r.source === "inferred"
              ? t("usage.turn.sourceInferred")
              : t("usage.turn.sourceSingle")}
        </Badge>
      ),
    },
    {
      key: "agent",
      header: t("usage.agent"),
      render: (r) => {
        const agents = uniqueCallValues(r.calls, (call) => call.agent);
        return agents.length ? (
          <span className="inline-flex items-center gap-2">
            {agents.map((agent) => (
              <span key={agent} className="inline-flex items-center gap-1">
                <EntityIcon icon={resolveAgentIcon(agent)} />
                <span>{agent}</span>
              </span>
            ))}
          </span>
        ) : (
          "—"
        );
      },
    },
    {
      key: "calls",
      header: t("usage.turn.calls"),
      render: (r) => formatNumber(r.call_count),
      className: "tabular-nums",
    },
    {
      key: "model",
      header: t("usage.model"),
      render: (r) => {
        const calls = uniqueCallsByModel(r.calls);
        if (calls.length === 0) return "—";
        if (calls.length > 1) return t("usage.turn.models", { count: calls.length });
        const call = calls[0];
        return (
          <span className="inline-flex items-center gap-2">
            <EntityIcon
              icon={resolveModelIcon({ provider: call.provider, modelId: call.model, modelName: call.model })}
            />
            <span>{call.model}</span>
          </span>
        );
      },
    },
    {
      key: "status",
      header: t("usage.status"),
      render: (r) =>
        r.failure_count === 0 ? (
          <Badge tone="green">{t("usage.turn.allSucceeded", { count: r.success_count })}</Badge>
        ) : (
          <Badge tone="red">{t("usage.turn.partialFailed", { success: r.success_count, failure: r.failure_count })}</Badge>
        ),
    },
    {
      key: "duration",
      header: t("usage.turn.duration"),
      render: (r) => formatLatency(r.duration_ms),
      className: "tabular-nums",
    },
    { key: "prompt", header: t("usage.prompt"), render: (r) => formatNumber(r.prompt_tokens), className: "tabular-nums" },
    {
      key: "completion",
      header: t("usage.completion"),
      render: (r) => formatNumber(r.completion_tokens),
      className: "tabular-nums",
    },
    { key: "total", header: t("usage.total"), render: (r) => formatNumber(r.total_tokens), className: "tabular-nums" },
    {
      key: "cost_settlement",
      header: t("usage.costSettlement"),
      render: (r) => formatNanos(r.cost_platform_nanos, currency),
      className: "tabular-nums",
    },
  ];

  const rows = query.data?.turns ?? [];
  const total = query.data?.total ?? 0;

  return (
    <div>
      <p className="mb-3 text-xs text-slate-500">{t("usage.logsNote")}</p>
      {filterEntries.length > 0 ? (
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-surface-raised px-3 py-2 text-xs text-slate-600">
          <span>{t("usage.logsFiltered")}</span>
          <Button type="button" variant="secondary" onClick={onClearFilters}>
            {t("usage.clearFilters")}
          </Button>
        </div>
      ) : null}
      {query.isError ? (
        <QueryError error={query.error} onRetry={() => void query.refetch()} />
      ) : query.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <>
          {rows.length === 0 ? (
            <EmptyTurns />
          ) : (
            <div className="overflow-x-auto rounded-2xl border border-line bg-surface shadow-card">
              {/* 列多时横向滚动是预期行为；单元格不换行，数据行固定为单行高度。 */}
              <table className="min-w-full divide-y divide-line text-sm">
                <thead className="bg-surface-muted text-left text-xs text-slate-500">
                  <tr>
                    {columns.map((c) => (
                      <th key={c.key} scope="col" className={"whitespace-nowrap px-4 py-2.5 " + (c.className ?? "")}>
                        {c.header}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {rows.map((row) => {
                    const isExpanded = expanded === row.key;
                    return (
                      <FragmentTurnRow
                        key={row.key}
                        row={row}
                        columns={columns}
                        expanded={isExpanded}
                        onToggle={() => setExpanded(isExpanded ? null : row.key)}
                        currency={currency}
                        keyNames={keyNames}
                        userNames={userNames}
                        groupNames={groupNames}
                        modelCurrencies={modelCurrencies}
                      />
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
          {rows.length > 0 ? (
            <div className="mt-3 flex items-center justify-between text-sm text-slate-600">
              <span>
                {formatNumber(total)} · {page}/{Math.max(1, Math.ceil(total / PAGE_SIZE))}
              </span>
              <div className="flex gap-2">
                <Button type="button" variant="secondary" disabled={page <= 1} onClick={() => onPage(page - 1)}>
                  {t("usage.prev")}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  disabled={page * PAGE_SIZE >= total}
                  onClick={() => onPage(page + 1)}
                >
                  {t("usage.next")}
                </Button>
              </div>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}

function EmptyTurns() {
  const { t } = useI18n();
  return (
    <div className="rounded-xl border border-dashed border-line-strong bg-surface px-6 py-10 text-center">
      <p className="text-sm font-medium text-slate-700">{t("usage.emptyTitle")}</p>
    </div>
  );
}

// 轮内调用按出现顺序去重取非空值（内部路由调用的 agent 为空，忽略）。
function uniqueCallValues(calls: UsageTurnCall[], pick: (call: UsageTurnCall) => string | undefined): string[] {
  const seen = new Set<string>();
  const result: string[] = [];
  calls.forEach((call) => {
    const value = pick(call);
    if (!value || seen.has(value)) return;
    seen.add(value);
    result.push(value);
  });
  return result;
}

// 模型列只关心去重后的模型名；保留首次出现的调用以取厂商供图标解析。
function uniqueCallsByModel(calls: UsageTurnCall[]): UsageTurnCall[] {
  const seen = new Set<string>();
  const result: UsageTurnCall[] = [];
  calls.forEach((call) => {
    if (!call.model || seen.has(call.model)) return;
    seen.add(call.model);
    result.push(call);
  });
  return result;
}

function FragmentTurnRow({
  row,
  columns,
  expanded,
  onToggle,
  currency,
  keyNames,
  userNames,
  groupNames,
  modelCurrencies,
}: {
  row: UsageTurn;
  columns: Column<UsageTurn>[];
  expanded: boolean;
  onToggle: () => void;
  currency: string;
  keyNames: Map<number, string>;
  userNames: Map<number, string>;
  groupNames: Map<number, string>;
  modelCurrencies: Map<number, string>;
}) {
  const { t } = useI18n();
  return (
    <>
      <tr onClick={onToggle}>
        {columns.map((c, index) => (
          <td key={c.key} className={"h-10 whitespace-nowrap px-4 py-2.5 align-middle " + (c.className ?? "")}>
            {index === 0 ? (
              <button
                type="button"
                aria-expanded={expanded}
                aria-label={expanded ? t("usage.collapse") : t("usage.expand")}
                className="mr-2 rounded px-1 text-slate-500 transition-colors hover:bg-surface-hover hover:text-slate-800"
                onClick={(event) => {
                  event.stopPropagation();
                  onToggle();
                }}
              >
                <span aria-hidden="true">{expanded ? "▾" : "▸"}</span>
              </button>
            ) : null}
            {c.render(row)}
          </td>
        ))}
      </tr>
      {expanded ? (
        <tr>
          <td colSpan={columns.length} className="bg-surface-muted px-4 py-3">
            <TurnDetail
              row={row}
              currency={currency}
              keyNames={keyNames}
              userNames={userNames}
              groupNames={groupNames}
              modelCurrencies={modelCurrencies}
            />
          </td>
        </tr>
      ) : null}
    </>
  );
}

function idText(id: number, name: string | undefined): string {
  return name ? name + " (#" + id + ")" : "#" + id;
}

function TurnDetail({
  row,
  currency,
  keyNames,
  userNames,
  groupNames,
  modelCurrencies,
}: {
  row: UsageTurn;
  currency: string;
  keyNames: Map<number, string>;
  userNames: Map<number, string>;
  groupNames: Map<number, string>;
  modelCurrencies: Map<number, string>;
}) {
  const { t } = useI18n();
  return (
    <div className="text-sm">
      <div className="mb-2 font-medium text-slate-700">{t("usage.details")}</div>
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
        <div>
          <div className="text-xs text-slate-500">{t("usage.group.key")}</div>
          {idText(row.api_key_id, keyNames.get(row.api_key_id))}
        </div>
        <div>
          <div className="text-xs text-slate-500">{t("usage.group.user")}</div>
          {idText(row.user_id, userNames.get(row.user_id))}
        </div>
        <div>
          <div className="text-xs text-slate-500">{t("usage.group.group")}</div>
          {idText(row.group_id, groupNames.get(row.group_id))}
        </div>
        {row.source === "header" && row.turn_id ? (
          <div>
            <div className="text-xs text-slate-500">{t("usage.turn.roundId")}</div>
            {row.turn_id}
          </div>
        ) : null}
      </div>
      <div className="mt-3 overflow-x-auto">
        <table className="min-w-full divide-y divide-line text-sm">
          <thead className="text-left text-xs text-slate-500">
            <tr>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.time")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.model")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.status")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.latency")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.prompt")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.completion")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.cacheRead")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.costVendor")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.costSettlement")}</th>
              <th scope="col" className="whitespace-nowrap px-2 py-1.5">{t("usage.turn.request")}</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {row.calls.map((call) => (
              <tr key={call.id}>
                <td className="whitespace-nowrap px-2 py-2">{formatDateTime(call.created_at)}</td>
                <td className="whitespace-nowrap px-2 py-2">
                  <span className="inline-flex items-center gap-2">
                    <EntityIcon
                      icon={resolveModelIcon({ provider: call.provider, modelId: call.model, modelName: call.model })}
                    />
                    <span>
                      <span className="block">{call.model || "—"}</span>
                      {call.provider ? <span className="block text-xs text-slate-500">{call.provider}</span> : null}
                    </span>
                  </span>
                </td>
                <td className="whitespace-nowrap px-2 py-2">
                  <span className="inline-flex items-center gap-1">
                    <Badge tone={call.status_code >= 200 && call.status_code < 300 ? "green" : "red"}>
                      {call.status_code}
                    </Badge>
                    {call.count_toward_quota === false ? <Badge>{t("usage.turn.internal")}</Badge> : null}
                  </span>
                </td>
                <td className="whitespace-nowrap px-2 py-2 tabular-nums">{formatLatency(call.latency)}</td>
                <td className="whitespace-nowrap px-2 py-2 tabular-nums">{formatNumber(call.prompt_tokens)}</td>
                <td className="whitespace-nowrap px-2 py-2 tabular-nums">{formatNumber(call.completion_tokens)}</td>
                <td className="whitespace-nowrap px-2 py-2 tabular-nums">{formatNumber(call.prompt_cache_read_tokens)}</td>
                <td className="whitespace-nowrap px-2 py-2 tabular-nums">
                  {formatNanos(call.cost_vendor_nanos, modelCurrencies.get(call.provider_model_id) ?? currency)}
                </td>
                <td className="whitespace-nowrap px-2 py-2 tabular-nums">
                  {formatNanos(call.cost_platform_nanos, currency)}
                </td>
                <td className="whitespace-nowrap px-2 py-2">
                  {call.request_id ? (
                    <Link
                      to={`/request-logs?request_log_id=${encodeURIComponent(call.request_id)}`}
                      target="_blank"
                      rel="noreferrer"
                      className="text-blue-600 hover:underline dark:text-blue-400"
                    >
                      {t("usage.turn.viewRequest")}
                    </Link>
                  ) : (
                    "—"
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
