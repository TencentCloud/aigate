import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import type {
  ShowbackGroupReport,
  ShowbackGroupRow,
  ShowbackProjectReport,
  ShowbackProjectRow,
} from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { Button, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { Table, type Column } from "@/components/ui/Table";
import { useToast } from "@/components/ui/Toast";
import { useI18n } from "@/i18n";
import { api, downloadFile } from "@/lib/api";

/** FinopsPage 展示月度项目/分组 showback 报表，并支持按账期导出 CSV。 */
export function FinopsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const [period, setPeriod] = useState("");

  // 月份留空时不带 period，由后端按当前业务月生成报告。
  const periodQuery = period ? "&period=" + encodeURIComponent(period) : "";

  const project = useQuery({
    queryKey: ["finops-showback", "project", period],
    queryFn: () =>
      api<ShowbackProjectReport>("/admin/finops/showback?scope=project" + periodQuery),
  });
  const group = useQuery({
    queryKey: ["finops-showback", "group", period],
    queryFn: () => api<ShowbackGroupReport>("/admin/finops/showback?scope=group" + periodQuery),
  });

  const queries = [project, group];
  const failed = queries.find((query) => query.isError);

  async function exportCsv(scope: "project" | "group", loadedPeriod: string) {
    const prefix = scope === "project" ? "showback-projects-" : "showback-groups-";
    try {
      await downloadFile(
        "/admin/finops/showback?scope=" + scope + "&format=csv" + periodQuery,
        prefix + loadedPeriod + ".csv",
      );
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <section>
      <PageHeader
        title={t("finops.title")}
        actions={
          <>
            <span className="w-40">
              <Input
                type="month"
                data-testid="finops-period"
                aria-label={t("finops.period")}
                value={period}
                onChange={(event) => setPeriod(event.target.value)}
              />
            </span>
            <Button
              type="button"
              variant="secondary"
              disabled={!project.data}
              onClick={() => {
                if (project.data) void exportCsv("project", project.data.period);
              }}
            >
              {t("finops.exportProjects")}
            </Button>
            <Button
              type="button"
              variant="secondary"
              disabled={!group.data}
              onClick={() => {
                if (group.data) void exportCsv("group", group.data.period);
              }}
            >
              {t("finops.exportGroups")}
            </Button>
          </>
        }
      />

      {failed ? (
        <QueryError
          error={failed.error}
          onRetry={() => {
            queries.forEach((query) => {
              if (query.isError) void query.refetch();
            });
          }}
        />
      ) : queries.some((query) => query.isLoading) || !project.data || !group.data ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <ShowbackTables project={project.data} group={group.data} />
      )}
    </section>
  );
}

function ShowbackTables({
  project,
  group,
}: {
  project: ShowbackProjectReport;
  group: ShowbackGroupReport;
}) {
  const { t } = useI18n();
  const projectColumns: Column<ShowbackProjectRow>[] = [
    {
      key: "name",
      header: t("project.name"),
      render: (row) => <span className="font-medium">{row.project_name}</span>,
    },
    {
      key: "cost",
      header: t("finops.cost"),
      className: "tabular-nums",
      // 金额直接显示后端字符串，不在前端做单位换算或重算。
      render: (row) => row.cost,
    },
  ];
  const groupColumns: Column<ShowbackGroupRow>[] = [
    {
      key: "name",
      header: t("group.name"),
      render: (row) => <span className="font-medium">{row.group_name}</span>,
    },
    {
      key: "direct",
      header: t("finops.directCost"),
      className: "tabular-nums",
      render: (row) => row.direct_cost,
    },
    {
      key: "subtree",
      header: t("finops.subtreeCost"),
      className: "tabular-nums",
      render: (row) => row.subtree_cost,
    },
  ];
  const empty = <p className="text-sm text-slate-500">{t("finops.empty")}</p>;

  return (
    <div className="space-y-6">
      <p className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-slate-500">
        <span>
          {t("finops.currency")}: <strong className="font-medium text-slate-700">{project.currency}</strong>
        </span>
        <span>
          {t("finops.period")}: <strong className="font-medium text-slate-700">{project.period}</strong>
        </span>
        <span>
          {t("finops.generatedAt")}:{" "}
          <strong className="font-medium text-slate-700">{project.generated_at}</strong>
        </span>
      </p>

      <div>
        <h2 className="mb-3 text-sm font-medium text-slate-700">{t("finops.projectTable")}</h2>
        <Table
          columns={projectColumns}
          rows={project.rows}
          rowKey={(row) => row.project_id}
          empty={empty}
        />
      </div>

      <div>
        <h2 className="mb-3 text-sm font-medium text-slate-700">{t("finops.groupTable")}</h2>
        <Table columns={groupColumns} rows={group.rows} rowKey={(row) => row.group_id} empty={empty} />
      </div>
    </div>
  );
}
