import { useQuery } from "@tanstack/react-query";
import { useParams } from "react-router-dom";

import type { Project } from "@/api/types";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { QueryError } from "@/components/ui/QueryError";
import { Spinner } from "@/components/ui/primitives";

import { EntitySummary, SummaryNotFound } from "../summary/EntitySummary";

export function ProjectSummaryPage(): JSX.Element {
  const { t } = useI18n();
  const { projectId } = useParams<{ projectId: string }>();
  const parsedId = projectId && /^\d+$/.test(projectId) ? Number(projectId) : NaN;
  const id = Number.isSafeInteger(parsedId) && parsedId > 0 ? parsedId : null;
  const projectsQuery = useQuery({ queryKey: ["projects"], queryFn: () => api<{ projects: Project[] }>("/admin/projects") });
  const project = projectsQuery.data?.projects.find((item) => item.id === id);

  const notFound = {
    notFoundTitle: t("project.summary.notFound"),
    notFoundHint: t("project.summary.notFoundHint"),
    backLabel: t("project.summary.back"),
  };

  if (!id) {
    return <SummaryNotFound copy={notFound} backTo="/projects" />;
  }
  if (projectsQuery.isLoading) {
    return <Spinner label={t("common.loading")} />;
  }
  if (projectsQuery.isError) {
    return <QueryError error={projectsQuery.error} onRetry={() => void projectsQuery.refetch()} />;
  }
  if (!project) {
    return <SummaryNotFound copy={notFound} backTo="/projects" />;
  }

  return (
    <EntitySummary
      entity={{ id: project.id, name: project.name, enabled: project.enabled, groupId: project.group_id,
        createdAt: project.created_at, tokenQuotaRules: project.token_quota_rules,
        rpmLimit: project.rpm_limit, tpmLimit: project.tpm_limit, maxParallelRequests: project.max_parallel_requests }}
      copy={{ backLabel: t("project.summary.back"), notFoundTitle: t("project.summary.notFound"),
        notFoundHint: t("project.summary.notFoundHint"), rateLimitsTitle: t("project.summary.rateLimits"),
        rateHint: t("project.summary.rateHint"), entityRuleSource: t("project.summary.source.entity"),
        unlimitedPolicyHint: t("project.summary.policyUnlimitedHint") }}
      saveQuota={(payload) => api<Project>("/admin/projects/" + project.id, { method: "PUT", body: JSON.stringify(payload) })}
      invalidateKeys={[["projects"]]}
      backTo="/projects"
    />
  );
}