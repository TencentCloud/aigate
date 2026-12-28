import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { nanosToInput } from "@/lib/nanos";

import { PRICE_COMPONENTS, previewTiers, type PriceComponent, type TierDraft } from "./priceTiers";

const COMPONENT_LABELS: Record<PriceComponent, MessageKey> = {
  input: "price.component.input",
  output: "price.component.output",
  cache_read: "price.component.cache_read",
  cache_write: "price.component.cache_write",
};

function Values({
  values,
  t,
  testId,
}: {
  values: Record<PriceComponent, string | null>;
  t: (key: MessageKey) => string;
  testId?: string;
}) {
  return (
    <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-slate-600" data-testid={testId}>
      {PRICE_COMPONENTS.map((component) => {
        const value = values[component];
        if (value === null) return null;
        return (
          <span key={component}>
            {t(COMPONENT_LABELS[component])} {nanosToInput(value)}
          </span>
        );
      })}
    </div>
  );
}

/**
 * PriceTierSummary 展示价目快照解析出的档位生效价；tiers 由调用方用
 * draftFromPrice 解析，showPeak 只控制是否展示峰值价行；labels 可选，用于只读预览标注平时价/峰值价。
 */
export function PriceTierSummary({
  tiers,
  showPeak,
  labels,
}: {
  tiers: TierDraft[];
  showPeak: boolean;
  labels?: { base: string; peak: string };
}) {
  const { t } = useI18n();
  if (tiers.length === 0) return null;
  const preview = previewTiers(tiers);
  return (
    <div className="space-y-2">
      <div className="space-y-1">
        {labels ? <div className="text-xs font-medium text-slate-500">{labels.base}</div> : null}
        <Values values={preview[0].base} t={t} testId="price-row-base" />
        {showPeak ? (
          <>
            {labels ? <div className="text-xs font-medium text-slate-500">{labels.peak}</div> : null}
            <Values values={preview[0].peak} t={t} testId="price-row-peak" />
          </>
        ) : null}
      </div>
      {tiers.slice(1).map((tier, offset) => {
        const resolved = preview[offset + 1];
        return (
          <div key={offset} className="space-y-1 rounded-md border border-line p-2" data-testid="price-row-tier">
            <div className="text-xs font-medium text-slate-500">
              {t("price.tier.atLeast", { tokens: tier.threshold })}
            </div>
            {labels ? <div className="text-xs font-medium text-slate-500">{labels.base}</div> : null}
            <Values values={resolved.base} t={t} />
            {showPeak ? (
              <>
                {labels ? <div className="text-xs font-medium text-slate-500">{labels.peak}</div> : null}
                <Values values={resolved.peak} t={t} />
              </>
            ) : null}
          </div>
        );
      })}
    </div>
  );
}
