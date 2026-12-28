import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router-dom";

import type { ManagedProject } from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { Badge, EmptyState, PageHeader, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";

/** MyProjectsPage 列出当前项目管理员绑定的项目；所有请求只访问 /api/user/*。 */
export function MyProjectsPage() {
  const { t } = useI18n();
  const list = useQuery({
    queryKey: ["my-projects"],
    queryFn: () => api<{ projects: ManagedProject[] }>("/api/user/projects"),
  });

  const columns: Column<ManagedProject>[] = [
    {
      key: "name",
      header: t("project.name"),
      render: (p) => (
        <Link className="font-medium text-blue-600 dark:text-blue-300 hover:underline" to={"/my/projects/" + p.id}>
          {p.name}
        </Link>
      ),
    },
    { key: "group", header: t("project.group"), render: (p) => p.group_name || "—" },
    { key: "quota", header: t("key.quota"), render: (p) => p.token_quota_rules || "—" },
    { key: "rpm", header: t("key.rpm"), render: (p) => p.rpm_limit },
    { key: "tpm", header: t("key.tpm"), render: (p) => p.tpm_limit },
    {
      key: "maxParallel",
      header: t("project.maxParallel"),
      render: (p) => p.max_parallel_requests,
    },
    {
      key: "status",
      header: t("common.enabled"),
      render: (p) =>
        p.enabled ? (
          <Badge tone="green">{t("common.enabled")}</Badge>
        ) : (
          <Badge>{t("common.disabled")}</Badge>
        ),
    },
  ];

  return (
    <section>
      <PageHeader title={t("nav.myProjects")} />
      {list.isError ? (
        <QueryError error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <Table
          columns={columns}
          rows={list.data?.projects ?? []}
          rowKey={(p) => p.id}
          empty={<EmptyState title={t("myProjects.emptyTitle")} />}
        />
      )}
    </section>
  );
}
