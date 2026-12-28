import { useQuery } from "@tanstack/react-query";
import { useParams } from "react-router-dom";

import type { User } from "@/api/types";
import type { MessageKey } from "@/i18n/en";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { QueryError } from "@/components/ui/QueryError";
import { Badge, Spinner } from "@/components/ui/primitives";

import { EntitySummary, SummaryNotFound } from "../summary/EntitySummary";

export function SummaryPage() {
  const { t } = useI18n();
  const { userId } = useParams<{ userId: string }>();
  const parsedId = userId && /^\d+$/.test(userId) ? Number(userId) : NaN;
  const id = Number.isSafeInteger(parsedId) && parsedId > 0 ? parsedId : null;
  const usersQuery = useQuery({ queryKey: ["users"], queryFn: () => api<{ users: User[] }>("/admin/users") });
  const user = usersQuery.data?.users.find((item) => item.id === id);

  if (!id) {
    return <SummaryNotFound copy={{ notFoundTitle: t("user.summary.notFound"), notFoundHint: t("user.summary.notFoundHint"), backLabel: t("user.summary.back") }} backTo="/users" />;
  }
  if (usersQuery.isLoading) {
    return <Spinner label={t("common.loading")} />;
  }
  if (usersQuery.isError) {
    return <QueryError error={usersQuery.error} onRetry={() => void usersQuery.refetch()} />;
  }
  if (!user) {
    return <SummaryNotFound copy={{ notFoundTitle: t("user.summary.notFound"), notFoundHint: t("user.summary.notFoundHint"), backLabel: t("user.summary.back") }} backTo="/users" />;
  }

  return (
    <EntitySummary
      entity={{ id: user.id, name: user.username, enabled: user.enabled, groupId: user.group_id,
        createdAt: user.created_at, tokenQuotaRules: user.token_quota_rules,
        rpmLimit: user.rpm_limit, tpmLimit: user.tpm_limit, maxParallelRequests: user.max_parallel_requests }}
      meta={<Badge>{t(("user.role." + user.role) as MessageKey)}</Badge>}
      copy={{ backLabel: t("user.summary.back"), notFoundTitle: t("user.summary.notFound"),
        notFoundHint: t("user.summary.notFoundHint"), rateLimitsTitle: t("user.summary.userRateLimits"),
        rateHint: t("user.summary.rateHint"), entityRuleSource: t("user.summary.source.user"),
        unlimitedPolicyHint: t("user.summary.policy.unlimitedHint") }}
      saveQuota={(payload) => api("/admin/users/" + user.id, { method: "PUT", body: JSON.stringify(payload) })}
      invalidateKeys={[["users"]]}
      backTo="/users"
    />
  );
}
