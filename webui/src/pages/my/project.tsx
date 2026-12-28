import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "react-router-dom";

import type { ManagedProject } from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { Badge, PageHeader, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";

import { MyKeysPage, type UserServiceModel } from "./keys";
import { MyQuotaPage } from "./quota";
import { MyUsagePage } from "./usage";

/** MyProjectPage 展示项目管理员被绑定项目的只读信息，并复用个人密钥/用量/配额视图管理项目。 */
export function MyProjectPage() {
  const { t } = useI18n();
  const { projectId } = useParams<{ projectId: string }>();
  const parsedId = projectId && /^\d+$/.test(projectId) ? Number(projectId) : NaN;
  const id = Number.isSafeInteger(parsedId) && parsedId > 0 ? parsedId : null;
  const projectsQuery = useQuery({
    queryKey: ["my-projects"],
    queryFn: () => api<{ projects: ManagedProject[] }>("/api/user/projects"),
  });
  const project = projectsQuery.data?.projects.find((item) => item.id === id);
  const modelsQuery = useQuery({
    queryKey: ["my-models", id],
    queryFn: () =>
      api<{ service_models: UserServiceModel[] }>("/api/user/models?project_id=" + id),
    enabled: project !== undefined,
  });

  if (!id) {
    return <ProjectNotFound />;
  }
  if (projectsQuery.isLoading) {
    return <Spinner label={t("common.loading")} />;
  }
  if (projectsQuery.isError) {
    return <QueryError error={projectsQuery.error} onRetry={() => void projectsQuery.refetch()} />;
  }
  if (!project) {
    return <ProjectNotFound />;
  }

  const modelNames = (modelsQuery.data?.service_models ?? []).map((model) => model.name).join(", ");

  return (
    <section className="space-y-8">
      <PageHeader title={project.name} description={t("myProject.readonlyHint")} />

      <div
        data-testid="my-project-info"
        className="rounded-2xl border border-line bg-surface p-5 shadow-card"
      >
        <h2 className="mb-3 text-sm font-medium text-slate-700">{t("myProject.infoTitle")}</h2>
        <dl className="grid gap-2 text-sm sm:grid-cols-2">
          <div>
            <dt className="text-slate-500">{t("project.group")}</dt>
            <dd className="font-medium text-slate-900">{project.group_name || "—"}</dd>
          </div>
          <div>
            <dt className="text-slate-500">{t("common.status")}</dt>
            <dd>
              {project.enabled ? (
                <Badge tone="green">{t("common.enabled")}</Badge>
              ) : (
                <Badge>{t("common.disabled")}</Badge>
              )}
            </dd>
          </div>
          <div>
            <dt className="text-slate-500">{t("key.quota")}</dt>
            <dd className="font-medium text-slate-900">{project.token_quota_rules || "—"}</dd>
          </div>
          <div>
            <dt className="text-slate-500">{t("key.rpm")}</dt>
            <dd className="font-medium tabular-nums text-slate-900">{project.rpm_limit}</dd>
          </div>
          <div>
            <dt className="text-slate-500">{t("key.tpm")}</dt>
            <dd className="font-medium tabular-nums text-slate-900">{project.tpm_limit}</dd>
          </div>
          <div>
            <dt className="text-slate-500">{t("project.maxParallel")}</dt>
            <dd className="font-medium tabular-nums text-slate-900">
              {project.max_parallel_requests}
            </dd>
          </div>
          <div>
            <dt className="text-slate-500">{t("user.allowedModels")}</dt>
            <dd className="font-medium text-slate-900">{modelNames || "—"}</dd>
          </div>
        </dl>
      </div>

      <MyKeysPage projectId={project.id} />
      <MyUsagePage projectId={project.id} />
      <MyQuotaPage projectId={project.id} />
    </section>
  );
}

function ProjectNotFound() {
  const { t } = useI18n();
  return (
    <section className="space-y-4">
      <PageHeader title={t("myProject.notFound")} />
      <p className="text-sm text-slate-600">{t("myProject.notFoundHint")}</p>
      <Link className="text-sm font-medium text-blue-600 dark:text-blue-300 hover:underline" to="/my/projects">
        ← {t("myProject.back")}
      </Link>
    </section>
  );
}
