import type { QuotaRuleUsage, UserGroup } from "@/api/types";
import { useI18n } from "@/i18n";
import { parseQuotaRules } from "@/lib/quotaRules";

import { RuleUsageList } from "../summary/RuleUsageList";

export function GroupQuotaCard({
  group,
  usages,
  currency,
  onEdit,
}: {
  group: UserGroup;
  usages: QuotaRuleUsage[];
  currency: string;
  onEdit: () => void;
}) {
  const { t } = useI18n();
  const rules = parseQuotaRules(group.global_token_quota_rules);

  return (
    <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-sm font-medium text-slate-700">{t("group.summary.quotaTitle")}</h2>
        <button
          type="button"
          className="rounded-md border border-line-strong bg-surface px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-surface-hover"
          onClick={onEdit}
        >
          {t("group.summary.editQuota")}
        </button>
      </div>

      {usages.length > 0 ? (
        <RuleUsageList rules={rules ?? []} usages={usages} currency={currency} />
      ) : (
        <p className="text-sm text-slate-500">
          {rules === null ? t("group.summary.noQuota") : t("user.summary.unlimited")}
        </p>
      )}

      <div className="mt-4 border-t border-line pt-3">
        <div className="text-xs font-medium text-slate-500">{t("group.summary.defaultPolicy")}</div>
        <div className="mt-1 break-all text-sm text-slate-700">
          {group.token_quota_rules.trim() ? group.token_quota_rules : "—"}
        </div>
        <p className="mt-1 text-xs text-slate-500">{t("group.summary.defaultPolicyHint")}</p>
        <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm text-slate-700">
          <span>{t("user.summary.rpm")}: {rateText(group.rpm_limit, t)}</span>
          <span>{t("user.summary.tpm")}: {rateText(group.tpm_limit, t)}</span>
          <span>{t("user.summary.maxParallel")}: {rateText(group.max_parallel_requests, t)}</span>
        </div>
        <p className="mt-1 text-xs text-slate-500">{t("group.summary.rateHint")}</p>
        <p className="mt-1 text-xs text-slate-500">{t("group.summary.inheritHint")}</p>
      </div>
    </div>
  );
}

function rateText(value: number, t: ReturnType<typeof useI18n>["t"]): string {
  return value === 0 ? t("user.summary.unlimited") : String(value);
}
