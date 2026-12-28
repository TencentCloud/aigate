import type { QuotaRule, QuotaRuleUsage } from "@/api/types";
import type { MessageKey } from "@/i18n/en";
import { useI18n } from "@/i18n";
import type { QuotaSource } from "@/lib/quotaRules";

import type { SummaryCopy, SummaryEntity } from "./types";
import { RuleUsageList } from "./RuleUsageList";

const SOURCE_KEYS: Record<QuotaSource, MessageKey> = {
  user: "user.summary.source.user",
  group: "user.summary.source.group",
  site: "user.summary.source.site",
  none: "user.summary.source.none",
  unknown: "user.summary.source.unknown",
};

export function QuotaSummary({
  entity,
  rules,
  usages,
  source,
  currency,
  copy,
  onEdit,
}: {
  entity: SummaryEntity;
  rules: QuotaRule[];
  usages: QuotaRuleUsage[];
  source: QuotaSource;
  currency: string;
  copy: Pick<SummaryCopy, "rateLimitsTitle" | "rateHint" | "entityRuleSource">;
  onEdit: () => void;
}) {
  const { t } = useI18n();
  const sourceLabel = source === "user" ? copy.entityRuleSource : t(SOURCE_KEYS[source]);
  const showSource = usages.length > 0 || source === "user" || source === "group" || source === "site";

  return (
    <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-sm font-medium text-slate-700">{t("user.summary.quotaTitle")}</h2>
          {showSource ? (
            <p className="mt-0.5 text-xs text-slate-500">
              {t("user.summary.quotaSource")}: {sourceLabel}
            </p>
          ) : null}
        </div>
        <button
          type="button"
          className="rounded-md border border-line-strong bg-surface px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-surface-hover"
          onClick={onEdit}
        >
          {t("user.summary.editQuota")}
        </button>
      </div>

      {usages.length === 0 ? (
        <p className="text-sm text-slate-500">
          {source === "unknown"
            ? t("user.summary.source.unknown")
            : source !== "none" && rules.length === 0
              ? t("user.summary.unlimited")
              : t("user.summary.noPeriodicQuota")}
        </p>
      ) : (
        <RuleUsageList rules={rules} usages={usages} currency={currency} />
      )}

      <div className="mt-4 border-t border-line pt-3">
        <div className="text-xs font-medium text-slate-500">
          {copy.rateLimitsTitle}
        </div>
        <div className="mt-1 flex flex-wrap gap-x-4 gap-y-1 text-sm text-slate-700">
          <span>{t("user.summary.rpm")}: {rateText(entity.rpmLimit, t)}</span>
          <span>{t("user.summary.tpm")}: {rateText(entity.tpmLimit, t)}</span>
          <span>{t("user.summary.maxParallel")}: {rateText(entity.maxParallelRequests, t)}</span>
        </div>
        <p className="mt-1 text-xs text-slate-500">{copy.rateHint}</p>
      </div>
    </div>
  );
}

function rateText(value: number, t: ReturnType<typeof useI18n>["t"]): string {
  return value === 0 ? t("user.summary.unlimited") : String(value);
}
