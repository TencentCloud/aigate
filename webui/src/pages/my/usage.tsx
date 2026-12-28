import { useQuery } from "@tanstack/react-query";

import type {
  UsageSummary,
  UsageSummaryRow,
  UserUsageLogRow,
  UserUsageLogsResponse,
} from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { EmptyState, PageHeader, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime, formatNanosCompact, formatNumber } from "@/lib/format";

/** MyUsagePage 是普通用户的自助用量页：只访问 /api/user/*；项目管理员传 projectId 查看项目用量。 */
export function MyUsagePage({ projectId }: { projectId?: number }) {
  const { t } = useI18n();
  const projectQuery = projectId === undefined ? "" : "&project_id=" + projectId;
  const summary = useQuery({
    queryKey: projectId === undefined ? ["my-usage", "summary"] : ["my-usage", "summary", projectId],
    queryFn: () => api<UsageSummary>("/api/user/usage/summary?group_by=date" + projectQuery),
  });
  const logs = useQuery({
    queryKey: projectId === undefined ? ["my-usage", "logs"] : ["my-usage", "logs", projectId],
    queryFn: () => api<UserUsageLogsResponse>("/api/user/usage/logs?page=1&page_size=20" + projectQuery),
  });

  const currency = summary.data?.platform_currency ?? "";
  const summaryColumns: Column<UsageSummaryRow>[] = [
    {
      key: "date",
      header: t("user.summary.col.date"),
      render: (row) => row.date?.slice(0, 10) ?? "—",
    },
    {
      key: "requests",
      header: t("user.summary.requests"),
      render: (row) => formatNumber(row.request_count),
      className: "tabular-nums",
    },
    {
      key: "tokens",
      header: t("user.summary.tokens"),
      render: (row) => formatNumber(row.total_tokens),
      className: "tabular-nums",
    },
    {
      key: "cost",
      header: t("user.summary.spend"),
      render: (row) => formatNanosCompact(row.cost_platform_nanos ?? "0", currency),
      className: "tabular-nums",
    },
  ];
  const logColumns: Column<UserUsageLogRow>[] = [
    { key: "time", header: t("usage.time"), render: (row) => formatDateTime(row.created_at) },
    {
      key: "agent",
      header: t("usage.agent"),
      render: (row) => row.agent || t("my.dashboard.unknownAgent"),
    },
    {
      key: "model",
      header: t("my.dashboard.col.model"),
      render: (row) =>
        row.service_model_name || (row.service_model_id > 0 ? "#" + row.service_model_id : "—"),
    },
    {
      key: "status",
      header: t("usage.status"),
      render: (row) => row.status_code,
      className: "tabular-nums",
    },
    {
      key: "tokens",
      header: t("usage.total"),
      render: (row) => formatNumber(row.total_tokens),
      className: "tabular-nums",
    },
    {
      key: "cost",
      header: t("usage.costSettlement"),
      render: (row) => formatNanosCompact(row.cost_platform_nanos ?? "0", row.currency || currency),
      className: "tabular-nums",
    },
  ];

  return (
    <section className="space-y-6">
      <PageHeader title={t("nav.myUsage")} />

      <div>
        <h2 className="mb-3 text-sm font-medium text-slate-700">{t("my.usage.daily")}</h2>
        {summary.isError ? (
          <QueryError error={summary.error} onRetry={() => void summary.refetch()} />
        ) : summary.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : (
          <Table
            columns={summaryColumns}
            rows={summary.data?.rows ?? []}
            rowKey={(row) => row.date ?? `${row.user_id ?? ""}-${row.service_model_id ?? ""}`}
            empty={<EmptyState title={t("my.usage.empty")} />}
          />
        )}
      </div>

      <div>
        <h2 className="mb-3 text-sm font-medium text-slate-700">{t("my.usage.logs")}</h2>
        {logs.isError ? (
          <QueryError error={logs.error} onRetry={() => void logs.refetch()} />
        ) : logs.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : (
          <Table
            columns={logColumns}
            rows={logs.data?.logs ?? []}
            rowKey={(row) => row.id}
            empty={<EmptyState title={t("my.usage.logsEmpty")} />}
          />
        )}
      </div>
    </section>
  );
}
