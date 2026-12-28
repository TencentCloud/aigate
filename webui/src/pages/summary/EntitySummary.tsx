import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { Link } from "react-router-dom";

import type { QuotaUsageResponse, Settings, UserGroup } from "@/api/types";
import { useMe } from "@/components/MeContext";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDate } from "@/lib/format";
import { resolveQuotaSource } from "@/lib/quotaRules";
import { QueryError } from "@/components/ui/QueryError";
import { Badge, PageHeader, Spinner } from "@/components/ui/primitives";

import { QuotaDrawer } from "./QuotaDrawer";
import { QuotaSummary } from "./QuotaSummary";
import type { SaveSummaryQuota, SummaryCopy, SummaryEntity } from "./types";
import { UsageSection, type UsageTab } from "./UsageSection";

function usagePath(groupBy: UsageTab, entityId: number, start: string, end: string): string {
  const params = new URLSearchParams();
  params.set("group_by", groupBy);
  params.set("start", start);
  params.set("end", end);
  params.set("user_id", String(entityId));
  return "/api/user/usage/summary?" + params.toString();
}

export function EntitySummary({
  entity,
  meta,
  copy,
  saveQuota,
  invalidateKeys,
  backTo,
}: {
  entity: SummaryEntity;
  meta?: ReactNode;
  copy: SummaryCopy;
  saveQuota: SaveSummaryQuota;
  invalidateKeys: readonly (readonly unknown[])[];
  backTo: string;
}) {
  const { t } = useI18n();
  const me = useMe();
  const isAdmin = me?.role === "admin";
  const [quotaOpen, setQuotaOpen] = useState(false);
  const queryClient = useQueryClient();

  // 区块请求默认在挂载后才发出；这里在渲染期预取首屏配额，避免包装层加载完再多渲染一轮才发请求。
  const quotaOptions = {
    queryKey: ["summary-quota", entity.id] as const,
    queryFn: () => api<QuotaUsageResponse>("/api/user/quota?user_id=" + entity.id),
    enabled: isAdmin,
  };

  const groupsQuery = useQuery({ queryKey: ["groups"], queryFn: () => api<{ user_groups: UserGroup[] }>("/admin/user-groups") });
  const settingsQuery = useQuery({
    queryKey: ["settings"],
    queryFn: () => api<Settings>("/admin/settings"),
    enabled: isAdmin,
  });

  const quotaQuery = useQuery(quotaOptions);
  const currency = settingsQuery.data?.platform_currency ?? "";

  const groupRaw = entity.groupId === 0
    ? ""
    : groupsQuery.isLoading || groupsQuery.isError
      ? undefined
      : groupsQuery.data?.user_groups.find((group) => group.id === entity.groupId)?.token_quota_rules ?? "";
  const siteRaw = settingsQuery.isLoading || settingsQuery.isError
    ? undefined
    : settingsQuery.data?.default_token_quota_rules ?? "";
  const quotaSource = resolveQuotaSource(entity.tokenQuotaRules, groupRaw, siteRaw);
  const groupName = groupsQuery.data?.user_groups.find((group) => group.id === entity.groupId)?.name;

  return (
    <section className="space-y-4">
      <PageHeader
        title={entity.name}
        actions={
          <Link className="text-sm font-medium text-blue-600 dark:text-blue-300 hover:underline" to={backTo}>
            ← {copy.backLabel}
          </Link>
        }
      />
      <div className="flex flex-wrap items-center gap-2 text-sm text-slate-600">
        <Badge tone={entity.enabled ? "green" : undefined}>{entity.enabled ? t("common.enabled") : t("common.disabled")}</Badge>
        {meta}
        <span>{t("user.group")}: {entity.groupId === 0 ? "—" : groupName ?? "#" + entity.groupId}</span>
        <span>{t("user.summary.created")}: {entity.createdAt ? formatDate(entity.createdAt) : "—"}</span>
      </div>

      {isAdmin ? (
        quotaQuery.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : quotaQuery.isError ? (
          <QueryError error={quotaQuery.error} onRetry={() => void quotaQuery.refetch()} />
        ) : (
          <QuotaSummary
            entity={entity}
            rules={quotaSource.rules}
            usages={quotaQuery.data?.usages ?? []}
            source={quotaSource.source}
            currency={currency}
            copy={{ rateLimitsTitle: copy.rateLimitsTitle, rateHint: copy.rateHint, entityRuleSource: copy.entityRuleSource }}
            onEdit={() => setQuotaOpen(true)}
          />
        )
      ) : (
        <p className="text-sm text-slate-500">{t("summary.adminOnly")}</p>
      )}

      {isAdmin ? (
        <UsageSection
          queryKey={["summary-usage", entity.id]}
          buildPath={(tab, start, end) => usagePath(tab, entity.id, start, end)}
          fallbackCurrency={currency}
        />
      ) : null}

      {quotaOpen && isAdmin ? (
        <QuotaDrawer
          entity={entity}
          inheritedRules={quotaSource.rules}
          source={quotaSource.source}
          copy={{ unlimitedPolicyHint: copy.unlimitedPolicyHint }}
          saveQuota={saveQuota}
          onClose={() => setQuotaOpen(false)}
          onSaved={() => {
            setQuotaOpen(false);
            void queryClient.invalidateQueries({ queryKey: ["summary-quota", entity.id] });
            for (const queryKey of invalidateKeys) {
              void queryClient.invalidateQueries({ queryKey });
            }
          }}
        />
      ) : null}
    </section>
  );
}

export function SummaryNotFound({
  copy,
  backTo,
}: {
  copy: Pick<SummaryCopy, "notFoundTitle" | "notFoundHint" | "backLabel">;
  backTo: string;
}) {
  return (
    <section className="space-y-4">
      <PageHeader title={copy.notFoundTitle} />
      <p className="text-sm text-slate-600">{copy.notFoundHint}</p>
      <Link className="text-sm font-medium text-blue-600 dark:text-blue-300 hover:underline" to={backTo}>
        ← {copy.backLabel}
      </Link>
    </section>
  );
}
