import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";

import type { GroupQuotaUsageResponse, Settings, UserGroup } from "@/api/types";
import { useMe } from "@/components/MeContext";
import { QuotaRuleEditor } from "@/components/QuotaRuleEditor";
import { Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Button, Field, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDate } from "@/lib/format";

import { SummaryNotFound } from "../summary/EntitySummary";
import { UsageSection, type UsageTab } from "../summary/UsageSection";
import { GroupQuotaCard } from "./GroupQuotaCard";

type GroupUsageScope = "direct" | "subtree";

/** groupUsagePath 构造分组用量汇总路径；仅含子组口径携带 include_descendants。 */
function groupUsagePath(
  groupId: number,
  scope: GroupUsageScope,
  tab: UsageTab,
  start: string,
  end: string,
): string {
  const params = new URLSearchParams();
  params.set("group_by", tab);
  params.set("start", start);
  params.set("end", end);
  params.set("group_id", String(groupId));
  if (scope === "subtree") params.set("include_descendants", "true");
  return "/admin/usage/summary?" + params.toString();
}

export function GroupSummaryPage(): JSX.Element {
  const { t } = useI18n();
  const me = useMe();
  const isAdmin = me?.role === "admin";
  const { groupId } = useParams<{ groupId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const [quotaOpen, setQuotaOpen] = useState(false);

  const parsedId = groupId && /^\d+$/.test(groupId) ? Number(groupId) : NaN;
  const id = Number.isSafeInteger(parsedId) && parsedId > 0 ? parsedId : null;
  const scope: GroupUsageScope = searchParams.get("scope") === "direct" ? "direct" : "subtree";

  const groupsQuery = useQuery({
    queryKey: ["groups"],
    queryFn: () => api<{ user_groups: UserGroup[] }>("/admin/user-groups"),
  });
  const settingsQuery = useQuery({
    queryKey: ["settings"],
    queryFn: () => api<Settings>("/admin/settings"),
    enabled: isAdmin,
  });
  const group = groupsQuery.data?.user_groups.find((item) => item.id === id);
  const quotaQuery = useQuery({
    queryKey: ["group-quota", id],
    queryFn: () => api<GroupQuotaUsageResponse>("/admin/user-groups/" + id + "/quota"),
    enabled: Boolean(group),
  });

  const currency = settingsQuery.data?.platform_currency ?? "";
  const notFound = {
    notFoundTitle: t("group.summary.notFound"),
    notFoundHint: t("group.summary.notFoundHint"),
    backLabel: t("group.summary.back"),
  };

  if (!id) {
    return <SummaryNotFound copy={notFound} backTo="/groups" />;
  }
  if (groupsQuery.isLoading) {
    return <Spinner label={t("common.loading")} />;
  }
  if (groupsQuery.isError) {
    return <QueryError error={groupsQuery.error} onRetry={() => void groupsQuery.refetch()} />;
  }
  if (!group) {
    return <SummaryNotFound copy={notFound} backTo="/groups" />;
  }

  // 父分组不存在（悬空或自引用）时不渲染坏链接。
  const parent =
    group.parent_group_id && group.parent_group_id !== group.id
      ? groupsQuery.data?.user_groups.find((item) => item.id === group.parent_group_id)
      : undefined;

  function changeScope(next: GroupUsageScope) {
    setSearchParams(
      (previous) => {
        const params = new URLSearchParams(previous);
        params.set("scope", next);
        return params;
      },
      { replace: true },
    );
  }

  return (
    <section className="space-y-4">
      <PageHeader
        title={group.name}
        actions={
          <Link className="text-sm font-medium text-blue-600 dark:text-blue-300 hover:underline" to="/groups">
            ← {t("group.summary.back")}
          </Link>
        }
      />
      <div className="flex flex-wrap items-center gap-2 text-sm text-slate-600">
        {parent ? (
          <span>
            {t("group.parent")}:{" "}
            <Link className="text-blue-600 dark:text-blue-300 hover:underline" to={`/groups/${parent.id}`}>
              {parent.name}
            </Link>
          </span>
        ) : null}
        <span>
          {t("user.summary.created")}: {group.created_at ? formatDate(group.created_at) : "—"}
        </span>
      </div>

      {isAdmin ? (
        <UsageSection
          queryKey={["group-usage", group.id, scope]}
          buildPath={(tab, start, end) => groupUsagePath(group.id, scope, tab, start, end)}
          fallbackCurrency={currency}
          toolbar={
            <div className="flex gap-1" role="group" aria-label={t("scope.label")}>
              <button
                type="button"
                aria-pressed={scope === "direct"}
                className={
                  "rounded-md px-2 py-1 text-xs font-medium " +
                  (scope === "direct" ? "bg-blue-600 text-[rgb(var(--c-on-accent))]" : "bg-surface-raised text-slate-600")
                }
                onClick={() => changeScope("direct")}
              >
                {t("group.summary.scopeSelf")}
              </button>
              <button
                type="button"
                aria-pressed={scope === "subtree"}
                className={
                  "rounded-md px-2 py-1 text-xs font-medium " +
                  (scope === "subtree" ? "bg-blue-600 text-[rgb(var(--c-on-accent))]" : "bg-surface-raised text-slate-600")
                }
                onClick={() => changeScope("subtree")}
              >
                {t("group.summary.scopeSubtree")}
              </button>
            </div>
          }
        />
      ) : (
        <p className="text-sm text-slate-500">{t("group.summary.usageAdminOnly")}</p>
      )}

      {quotaQuery.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : quotaQuery.isError ? (
        <QueryError error={quotaQuery.error} onRetry={() => void quotaQuery.refetch()} />
      ) : (
        <GroupQuotaCard
          group={group}
          usages={quotaQuery.data?.usages ?? []}
          currency={currency}
          onEdit={() => setQuotaOpen(true)}
        />
      )}

      {quotaOpen ? <GroupQuotaDrawer group={group} onClose={() => setQuotaOpen(false)} /> : null}
    </section>
  );
}

/** GroupQuotaDrawer 编辑分组共享预算、成员默认预算与成员默认上限，仅提交五个字段。 */
function GroupQuotaDrawer({ group, onClose }: { group: UserGroup; onClose: () => void }) {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const [globalQuota, setGlobalQuota] = useState(group.global_token_quota_rules);
  const [memberQuota, setMemberQuota] = useState(group.token_quota_rules);
  const [rpm, setRpm] = useState(group.rpm_limit);
  const [tpm, setTpm] = useState(group.tpm_limit);
  const [maxParallel, setMaxParallel] = useState(group.max_parallel_requests);

  const save = useMutation<unknown, Error>({
    mutationFn: () =>
      api("/admin/user-groups/" + group.id, {
        method: "PUT",
        body: JSON.stringify({
          global_token_quota_rules: globalQuota,
          token_quota_rules: memberQuota,
          rpm_limit: rpm,
          tpm_limit: tpm,
          max_parallel_requests: maxParallel,
        }),
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["groups"] });
      void queryClient.invalidateQueries({ queryKey: ["group-tree"] });
      void queryClient.invalidateQueries({ queryKey: ["group-quota", group.id] });
      onClose();
    },
  });

  return (
    <Drawer
      open
      title={t("group.summary.editQuota")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("group.summary.quotaTitle")}</div>
          <QuotaRuleEditor detailed value={globalQuota} onChange={setGlobalQuota} />
        </div>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("group.summary.defaultPolicy")}</div>
          <QuotaRuleEditor detailed value={memberQuota} onChange={setMemberQuota} />
        </div>
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label={t("user.summary.rpm")}>
            <Input type="number" min={0} step={1} value={rpm} onChange={(e) => setRpm(Number(e.target.value))} />
          </Field>
          <Field label={t("user.summary.tpm")}>
            <Input type="number" min={0} step={1} value={tpm} onChange={(e) => setTpm(Number(e.target.value))} />
          </Field>
          <Field label={t("user.summary.maxParallel")}>
            <Input
              type="number"
              min={0}
              step={1}
              value={maxParallel}
              onChange={(e) => setMaxParallel(Number(e.target.value))}
            />
          </Field>
        </div>
        {save.error ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {save.error.message}
          </p>
        ) : null}
      </div>
    </Drawer>
  );
}
