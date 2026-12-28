import { useQuery } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import type { ReactNode } from "react";
import { useSearchParams } from "react-router-dom";

import type { AuditLogFilter, AuditLogRow, AuditLogsResponse, User } from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { CopyIconButton, JsonViewer } from "@/components/ui/JsonViewer";
import { useToast } from "@/components/ui/Toast";
import { Badge, Button, EmptyState, PageHeader, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { api, downloadFile } from "@/lib/api";
import { formatDateTime, formatNumber } from "@/lib/format";

const PAGE_SIZE = 20;

type FilterKey = Exclude<keyof AuditLogFilter, "page" | "page_size">;

// 6 个筛选参数：全部取自 URL，queryKey 也全部带上；page_size 固定 20 不进 URL。
const FILTER_KEYS: FilterKey[] = ["actor_id", "action", "resource_type", "resource_id", "start", "end"];

const ACTION_LABELS: Record<string, MessageKey> = {
  create: "auditLogs.action.create",
  update: "auditLogs.action.update",
  delete: "auditLogs.action.delete",
  rotate: "auditLogs.action.rotate",
  correct: "auditLogs.action.correct",
  instantiate: "auditLogs.action.instantiate",
  import: "auditLogs.action.import",
};

const RESOURCE_LABELS: Record<string, MessageKey> = {
  provider_model: "auditLogs.resource.provider_model",
  provider_model_price: "auditLogs.resource.provider_model_price",
  provider_model_group: "auditLogs.resource.provider_model_group",
  provider_model_group_price: "auditLogs.resource.provider_model_group_price",
  service_model: "auditLogs.resource.service_model",
  service_model_target: "auditLogs.resource.service_model_target",
  billing_calendar: "auditLogs.resource.billing_calendar",
  currency_rate: "auditLogs.resource.currency_rate",
  credential: "auditLogs.resource.credential",
  api_key: "auditLogs.resource.api_key",
  user: "auditLogs.resource.user",
  project: "auditLogs.resource.project",
  user_group: "auditLogs.resource.user_group",
  settings: "auditLogs.resource.settings",
  webhook: "auditLogs.resource.webhook",
  mcp_server: "auditLogs.resource.mcp_server",
  agent: "auditLogs.resource.agent",
  guardrail: "auditLogs.resource.guardrail",
  guardrail_binding: "auditLogs.resource.guardrail_binding",
  guardrail_template: "auditLogs.resource.guardrail_template",
  agent_context_policy: "auditLogs.resource.agent_context_policy",
  import: "auditLogs.resource.import",
  quota_request: "auditLogs.resource.quota_request",
};

// 列表接口的时间边界只认 YYYY-MM-DD 或 RFC3339；datetime-local 的值是本地墙上时间，
// 按现有页面约定转成 UTC ISO 字符串，纯日期原样透传。
function timeBound(value: string): string {
  if (!value || !value.includes("T")) return value;
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? value : d.toISOString();
}

const filterControlClass =
  "h-9 w-full min-w-0 rounded-lg border border-line bg-surface px-3 text-sm outline-none transition placeholder:text-slate-500 focus:border-blue-500 focus:ring-2 focus:ring-blue-500/20";

function FilterField({
  label,
  children,
  className = "",
}: {
  label: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <label className={"flex min-w-0 flex-col gap-1 " + className}>
      <span className="text-[11px] font-medium text-slate-500">{label}</span>
      {children}
    </label>
  );
}

function MetaCell({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <div className="text-[11px] font-medium text-slate-500">{label}</div>
      <div className="mt-0.5 break-all font-mono text-xs text-slate-700" title={value}>
        {value}
      </div>
    </div>
  );
}

// 字段差异值展示：空值显示 —，字符串原样，对象/数组按 2 空格缩进。
function changeValue(value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "string") return value;
  if (typeof value === "object") return JSON.stringify(value, null, 2);
  return String(value);
}

function AuditLogDetail({ row }: { row: AuditLogRow }) {
  const { t } = useI18n();
  const changes = row.changes ?? [];
  const changesJson = JSON.stringify(changes, null, 2);
  return (
    <div className="space-y-3 bg-surface p-3">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <MetaCell label={t("auditLogs.method")} value={row.method || "—"} />
        <MetaCell label={t("auditLogs.path")} value={row.path || "—"} />
        <MetaCell label={t("auditLogs.clientIp")} value={row.client_ip || "—"} />
        <MetaCell label={t("auditLogs.statusCode")} value={String(row.status_code)} />
      </div>
      {changes.length === 0 ? (
        <p className="text-sm text-slate-500">{t("auditLogs.emptyChanges")}</p>
      ) : (
        <div className="overflow-x-auto rounded-lg border border-line">
          <table className="min-w-full text-left text-xs">
            <thead className="bg-surface-muted text-slate-500">
              <tr>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t("auditLogs.field")}
                </th>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t("auditLogs.before")}
                </th>
                <th scope="col" className="px-3 py-2 font-medium">
                  {t("auditLogs.after")}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {changes.map((change, index) => (
                <tr key={change.field + "-" + index}>
                  <td className="whitespace-nowrap px-3 py-2 align-top font-mono">{change.field || "—"}</td>
                  <td className="px-3 py-2 align-top">
                    <pre className="whitespace-pre-wrap break-all font-mono">{changeValue(change.before)}</pre>
                  </td>
                  <td className="px-3 py-2 align-top">
                    <pre className="whitespace-pre-wrap break-all font-mono">{changeValue(change.after)}</pre>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div>
        <div className="mb-1.5 flex items-center gap-1.5">
          <span className="text-xs font-semibold text-slate-700">{t("auditLogs.changesJson")}</span>
          <CopyIconButton text={changesJson} />
        </div>
        <JsonViewer text={changesJson} className="h-40" />
      </div>
    </div>
  );
}

export function AuditLogsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const [params, setParams] = useSearchParams();
  const rawPage = Number(params.get("page") ?? "1");
  const page = Number.isInteger(rawPage) && rawPage >= 1 ? rawPage : 1;
  const expanded = params.get("audit_log_id") || null;
  const [exporting, setExporting] = useState(false);

  // 筛选值与页码都以 URL search params 为唯一来源。
  const filter: Required<AuditLogFilter> = {
    actor_id: params.get("actor_id") ?? "",
    action: params.get("action") ?? "",
    resource_type: params.get("resource_type") ?? "",
    resource_id: params.get("resource_id") ?? "",
    start: params.get("start") ?? "",
    end: params.get("end") ?? "",
    page: String(page),
    page_size: String(PAGE_SIZE),
  };

  // 导出与列表共用 6 个筛选键（时间经 timeBound 转换）；列表再追加 page/page_size。
  function filterQuery(): URLSearchParams {
    const search = new URLSearchParams();
    FILTER_KEYS.forEach((key) => {
      const raw = filter[key];
      if (!raw) return;
      search.set(key, key === "start" || key === "end" ? timeBound(raw) : raw);
    });
    return search;
  }

  const search = filterQuery();
  search.set("page", String(page));
  search.set("page_size", String(PAGE_SIZE));
  const queryString = search.toString();

  const logs = useQuery({
    queryKey: ["audit-logs", filter],
    queryFn: () => api<AuditLogsResponse>("/admin/audit-logs?" + queryString),
  });
  const users = useQuery({
    queryKey: ["users"],
    queryFn: () => api<{ users: User[] }>("/admin/users"),
  });

  function patch(next: Record<string, string>) {
    const merged = new URLSearchParams(params);
    Object.entries(next).forEach(([k, v]) => (v === "" ? merged.delete(k) : merged.set(k, v)));
    setParams(merged, { replace: true });
  }

  // 改任一筛选都把页码重置回第一页。
  function setFilter(key: FilterKey, value: string) {
    patch({ [key]: value, page: "1" });
  }

  function resetFilters() {
    const next = new URLSearchParams(params);
    FILTER_KEYS.forEach((key) => next.delete(key));
    next.delete("audit_log_id");
    next.set("page", "1");
    setParams(next, { replace: true });
  }

  function toggleRow(id: number) {
    patch({ audit_log_id: expanded === String(id) ? "" : String(id) });
  }

  function labelOf(map: Record<string, MessageKey>, value: string): string {
    if (!value) return "";
    if (!Object.hasOwn(map, value)) return value;
    return t(map[value]);
  }

  async function exportCsv() {
    const q = filterQuery().toString();
    setExporting(true);
    try {
      await downloadFile("/admin/audit-logs/export" + (q ? "?" + q : ""), "audit-logs.csv");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    } finally {
      setExporting(false);
    }
  }

  const rows = logs.data?.logs ?? [];
  const total = logs.data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const userList = users.data?.users ?? [];
  const unknownActor =
    filter.actor_id !== "" && !userList.some((u) => String(u.id) === filter.actor_id);
  const unknownAction = filter.action !== "" && !Object.hasOwn(ACTION_LABELS, filter.action);
  const unknownResourceType =
    filter.resource_type !== "" && !Object.hasOwn(RESOURCE_LABELS, filter.resource_type);

  const columns: {
    key: string;
    header: string;
    render: (r: AuditLogRow) => ReactNode;
    className?: string;
  }[] = [
    {
      key: "time",
      header: t("auditLogs.time"),
      render: (r) => (
        <span className="flex items-center gap-1.5 font-mono text-xs text-slate-600">
          <span className="text-slate-500">{expanded === String(r.id) ? "▾" : "▸"}</span>
          {formatDateTime(r.created_at)}
        </span>
      ),
    },
    {
      key: "actor",
      header: t("auditLogs.actor"),
      render: (r) => <span className="truncate">{r.actor_username || "—"}</span>,
    },
    {
      key: "action",
      header: t("auditLogs.action"),
      render: (r) => {
        const label = labelOf(ACTION_LABELS, r.action);
        return label ? <Badge>{label}</Badge> : "—";
      },
    },
    {
      key: "resource",
      header: t("auditLogs.resource"),
      render: (r) => (
        <div className="flex min-w-0 flex-col">
          <span className="truncate font-medium">
            {labelOf(RESOURCE_LABELS, r.resource_type) || "—"}{" "}
            <span className="font-mono text-xs text-slate-500">#{r.resource_id}</span>
          </span>
          {r.resource_name ? (
            <span className="truncate text-xs text-slate-500">{r.resource_name}</span>
          ) : null}
        </div>
      ),
    },
    {
      key: "status",
      header: t("auditLogs.statusCode"),
      render: (r) => {
        const ok = r.status_code >= 200 && r.status_code < 300;
        return (
          <Badge tone={ok ? "green" : r.status_code >= 500 ? "red" : "amber"}>
            {String(r.status_code)}
          </Badge>
        );
      },
    },
    {
      key: "changes",
      header: t("auditLogs.changes"),
      className: "tabular-nums",
      render: (r) => <span>{(r.changes ?? []).length}</span>,
    },
  ];

  return (
    <section>
      <PageHeader
        title={t("nav.auditLogs")}
        actions={
          <>
            <Button
              variant="secondary"
              disabled={exporting}
              onClick={() => void exportCsv()}
            >
              {t("auditLogs.export")}
            </Button>
            <Button variant="secondary" onClick={() => void logs.refetch()}>
              {t("auditLogs.refresh")}
            </Button>
          </>
        }
      />

      <div className="mb-4 rounded-2xl border border-line bg-surface-muted/40 p-3 sm:p-4">
        <div className="grid grid-cols-2 gap-2.5 md:grid-cols-3 xl:grid-cols-6">
          <FilterField label={t("auditLogs.actor")}>
            <select
              className={filterControlClass}
              value={filter.actor_id}
              onChange={(e) => setFilter("actor_id", e.target.value)}
            >
              <option value="">{t("auditLogs.allActors")}</option>
              {userList.map((u) => (
                <option key={u.id} value={u.id}>
                  {u.username} (#{u.id})
                </option>
              ))}
              {unknownActor ? (
                <option value={filter.actor_id}>
                  {t("auditLogs.actorIdOption", { id: filter.actor_id })}
                </option>
              ) : null}
            </select>
          </FilterField>
          <FilterField label={t("auditLogs.action")}>
            <select
              className={filterControlClass}
              value={filter.action}
              onChange={(e) => setFilter("action", e.target.value)}
            >
              <option value="">{t("auditLogs.allActions")}</option>
              {Object.entries(ACTION_LABELS).map(([value, key]) => (
                <option key={value} value={value}>
                  {t(key)}
                </option>
              ))}
              {unknownAction ? <option value={filter.action}>{filter.action}</option> : null}
            </select>
          </FilterField>
          <FilterField label={t("auditLogs.resourceType")}>
            <select
              className={filterControlClass}
              value={filter.resource_type}
              onChange={(e) => setFilter("resource_type", e.target.value)}
            >
              <option value="">{t("auditLogs.allResourceTypes")}</option>
              {Object.entries(RESOURCE_LABELS).map(([value, key]) => (
                <option key={value} value={value}>
                  {t(key)}
                </option>
              ))}
              {unknownResourceType ? (
                <option value={filter.resource_type}>{filter.resource_type}</option>
              ) : null}
            </select>
          </FilterField>
          <FilterField label={t("auditLogs.resourceId")}>
            <input
              inputMode="numeric"
              className={filterControlClass}
              value={filter.resource_id}
              onChange={(e) => setFilter("resource_id", e.target.value)}
            />
          </FilterField>
          <FilterField label={t("auditLogs.start")}>
            <input
              type="datetime-local"
              className={filterControlClass}
              value={filter.start}
              onChange={(e) => setFilter("start", e.target.value)}
            />
          </FilterField>
          <FilterField label={t("auditLogs.end")}>
            <input
              type="datetime-local"
              className={filterControlClass}
              value={filter.end}
              onChange={(e) => setFilter("end", e.target.value)}
            />
          </FilterField>
        </div>
        <div className="mt-2.5 flex justify-end">
          <Button variant="secondary" size="sm" className="h-9" onClick={resetFilters}>
            {t("auditLogs.resetFilters")}
          </Button>
        </div>
      </div>

      {logs.isError ? (
        <QueryError error={logs.error} onRetry={() => void logs.refetch()} />
      ) : logs.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : rows.length === 0 ? (
        <EmptyState title={t("auditLogs.emptyTitle")} />
      ) : (
        <div className="overflow-hidden rounded-2xl border border-line bg-surface shadow-card">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-surface-muted px-4 py-2">
            <div className="flex items-center gap-2 text-xs text-slate-500">
              <span className="font-medium text-slate-700">{t("auditLogs.listTitle")}</span>
              <Badge>{formatNumber(total)}</Badge>
            </div>
            <div className="flex items-center gap-1.5 text-xs text-slate-500">
              <Button
                variant="secondary"
                size="xs"
                disabled={page <= 1}
                onClick={() => patch({ page: String(page - 1) })}
              >
                {t("auditLogs.prev")}
              </Button>
              <span className="px-1 tabular-nums">
                {page}/{totalPages}
              </span>
              <Button
                variant="secondary"
                size="xs"
                disabled={page * PAGE_SIZE >= total}
                onClick={() => patch({ page: String(page + 1) })}
              >
                {t("auditLogs.next")}
              </Button>
            </div>
          </div>
          <div className="overflow-x-auto">
            <table className="min-w-full text-sm">
              <thead className="bg-surface-muted text-left text-xs font-medium text-slate-500">
                <tr>
                  {columns.map((c) => (
                    <th scope="col" key={c.key} className={"whitespace-nowrap px-3 py-2.5 " + (c.className ?? "")}>
                      {c.header}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {rows.map((row) => {
                  const selected = expanded === String(row.id);
                  return (
                    <Fragment key={row.id}>
                      <tr
                        tabIndex={0}
                        aria-expanded={selected}
                        onClick={() => toggleRow(row.id)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            toggleRow(row.id);
                          }
                        }}
                        className={
                          "cursor-pointer transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-blue-500 " +
                          (selected ? "bg-blue-50" : "hover:bg-surface-hover")
                        }
                      >
                        {columns.map((c) => (
                          <td
                            key={c.key}
                            className={"whitespace-nowrap px-3 py-2.5 align-middle " + (c.className ?? "")}
                          >
                            {c.render(row)}
                          </td>
                        ))}
                      </tr>
                      {selected ? (
                        <tr>
                          <td colSpan={columns.length} className="whitespace-normal bg-surface p-0">
                            <AuditLogDetail row={row} />
                          </td>
                        </tr>
                      ) : null}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </section>
  );
}