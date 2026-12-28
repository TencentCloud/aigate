import { Button, Field, Input } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { nanosToInput } from "@/lib/nanos";

import { PRICE_COMPONENTS, previewTiers, type PriceComponent, type TierDraft } from "./priceTiers";

type TierColumn = "base" | "peak";

const COMPONENT_LABELS: Record<PriceComponent, MessageKey> = {
  input: "price.component.input",
  output: "price.component.output",
  cache_read: "price.component.cache_read",
  cache_write: "price.component.cache_write",
};

function emptyValues(): Record<PriceComponent, string> {
  return { input: "", output: "", cache_read: "", cache_write: "" };
}

function emptyTier(): TierDraft {
  return { threshold: "", base: emptyValues(), peak: emptyValues() };
}

export interface PriceTierEditorProps {
  tiers: TierDraft[];
  onChange: (next: TierDraft[]) => void;
  peakEnabled: boolean;
  currency: string;
}

/**
 * PriceTierEditor 按上下文档位编辑单价：首档是适用于全部上下文的默认档，
 * 后续档位只填相对上一档变化的计费项，留空表示沿用上一档（占位符显示继承值）。
 */
export function PriceTierEditor({ tiers, onChange, peakEnabled, currency }: PriceTierEditorProps) {
  const { t } = useI18n();
  // 调用方通常至少给一个默认档；缺失时按空默认档渲染，避免渲染期抛错。
  const current = tiers.length > 0 ? tiers : [{ threshold: "0", base: emptyValues(), peak: emptyValues() }];
  const preview = previewTiers(current);
  const rowCols = peakEnabled ? "grid grid-cols-2 gap-2 sm:grid-cols-3" : "grid grid-cols-2 gap-2";

  function setTier(index: number, next: TierDraft) {
    onChange(current.map((tier, i) => (i === index ? next : tier)));
  }

  function setValue(index: number, column: TierColumn, component: PriceComponent, value: string) {
    const tier = current[index];
    setTier(index, { ...tier, [column]: { ...tier[column], [component]: value } });
  }

  function setThreshold(index: number, value: string) {
    setTier(index, { ...current[index], threshold: value });
  }

  function placeholderAt(index: number, column: TierColumn, component: PriceComponent): string {
    const resolved = preview[index];
    const value = resolved ? resolved[column][component] : null;
    return value === null ? "" : nanosToInput(value);
  }

  function renderColumn(index: number, column: TierColumn, component: PriceComponent) {
    return (
      <Input
        type="text"
        inputMode="decimal"
        aria-label={t(COMPONENT_LABELS[component]) + " " + t(column === "base" ? "price.basePrice" : "price.peakPrice")}
        value={current[index][column][component]}
        placeholder={placeholderAt(index, column, component)}
        onChange={(e) => setValue(index, column, component, e.target.value)}
        data-testid={(index === 0 ? "price-" : "price-tier-" + (index - 1) + "-") + column + "-" + component}
      />
    );
  }

  return (
    <div className="space-y-3">
      <div className="rounded-lg border border-line p-3">
        <div className="mb-1 text-xs font-medium text-slate-500">{t("price.tier.title")}</div>
        <div className="mb-2 text-xs text-slate-500">{t("price.tier.none")}</div>
        <div className={rowCols}>
          <div />
          <div className="text-xs font-medium text-slate-500">{t("price.basePrice")}</div>
          {peakEnabled ? <div className="text-xs font-medium text-slate-500">{t("price.peakPrice")}</div> : null}
        </div>
        {PRICE_COMPONENTS.map((component) => (
          <div key={component} className={rowCols + " mt-2"}>
            <div className="self-center text-sm">{t(COMPONENT_LABELS[component])}</div>
            {renderColumn(0, "base", component)}
            {peakEnabled ? renderColumn(0, "peak", component) : null}
          </div>
        ))}
      </div>

      {current.slice(1).map((tier, offset) => {
        const tierIndex = offset + 1;
        const id = "price-tier-" + offset;
        return (
          <div key={tierIndex} className="space-y-2 rounded-md border border-line p-2" data-testid={id}>
            <Field label={t("price.tier.threshold")}>
              <Input
                type="text"
                inputMode="numeric"
                value={tier.threshold}
                onChange={(e) => setThreshold(tierIndex, e.target.value)}
                data-testid={id + "-threshold"}
              />
            </Field>
            {PRICE_COMPONENTS.map((component) => (
              <div key={component} className={rowCols}>
                <div className="self-center text-sm">{t(COMPONENT_LABELS[component])}</div>
                {renderColumn(tierIndex, "base", component)}
                {peakEnabled ? renderColumn(tierIndex, "peak", component) : null}
              </div>
            ))}
            <Button
              variant="danger-ghost"
              onClick={() => onChange(current.filter((_, i) => i !== tierIndex))}
              data-testid={id + "-remove"}
            >
              {t("common.delete")}
            </Button>
          </div>
        );
      })}

      <div className="flex flex-wrap items-center gap-2">
        <Button variant="secondary" onClick={() => onChange([...current, emptyTier()])} data-testid="price-tier-add">
          {t("price.tier.add")}
        </Button>
      </div>
      <p className="text-xs text-slate-500">{t("price.tier.hint")}</p>
      <p className="text-xs text-slate-500">{t("price.amountHint", { currency: currency || "—" })}</p>
    </div>
  );
}
