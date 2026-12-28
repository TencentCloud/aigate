import type { QuotaRule, QuotaRuleUsage } from "@/api/types";
import { useI18n } from "@/i18n";
import { formatQuotaAmount, quotaUsagePercent } from "@/lib/quotaRules";

export function RuleUsageList({
  rules,
  usages,
  currency,
}: {
  rules: QuotaRule[];
  usages: QuotaRuleUsage[];
  currency: string;
}) {
  const { t, lang } = useI18n();
  return (
    <ul className="space-y-2">
      {usages.map((usage) => {
        const rule = rules[usage.rule_index];
        const percent = usage.active ? quotaUsagePercent(usage.used, usage.limit, usage.unit) : null;
        const usedText = formatQuotaAmount(usage.used, usage.unit, currency);
        const limitText =
          usage.limit < 0
            ? t("user.summary.unlimited")
            : formatQuotaAmount(
                usage.unit === "cost" ? (BigInt(usage.limit) * 1_000_000_000n).toString() : String(usage.limit),
                usage.unit,
                currency,
              );
        const period = periodLabel(usage, lang);
        return (
          <li key={`${usage.rule_index}-${usage.mode}`} className="rounded-lg border border-line px-3 py-2">
            <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
              <span className="font-medium text-slate-700">{t(modeKey(usage.mode))}</span>
              <span className="tabular-nums text-slate-700">
                {usedText} / {limitText}
              </span>
            </div>
            {percent !== null ? (
              <div className="mt-2 flex items-center gap-2">
                <div className="h-1.5 flex-1 overflow-hidden rounded bg-surface-muted">
                  <div className="h-1.5 rounded bg-blue-600 dark:bg-blue-400" style={{ width: `${Math.min(100, percent)}%` }} />
                </div>
                <span className="text-xs tabular-nums text-slate-500">{percent}%</span>
              </div>
            ) : null}
            <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-slate-500">
              {!usage.active ? <span>{t("user.summary.notActive")}</span> : null}
              {period ? <span>{period}</span> : null}
              {rule?.soft_limit ? (
                <span>
                  {t("quota.softLimit")}:{" "}
                  {formatQuotaAmount(
                    usage.unit === "cost"
                      ? (BigInt(rule.soft_limit) * 1_000_000_000n).toString()
                      : String(rule.soft_limit),
                    usage.unit,
                    currency,
                  )}
                </span>
              ) : null}
            </div>
          </li>
        );
      })}
    </ul>
  );
}

function modeKey(mode: QuotaRule["mode"]) {
  return `quota.mode.${mode}` as const;
}

function periodLabel(usage: QuotaRuleUsage, lang: ReturnType<typeof useI18n>["lang"]): string {
  if (!usage.period_start && !usage.period_end) return "";
  const formatter = new Intl.DateTimeFormat(lang, { year: "numeric", month: "short", day: "numeric" });
  const start = usage.period_start ? formatter.format(new Date(usage.period_start * 1000)) : "";
  const end = usage.period_end ? formatter.format(new Date(usage.period_end * 1000)) : "";
  return `${start}${start && end ? " – " : ""}${end}`;
}
