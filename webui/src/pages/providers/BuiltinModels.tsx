import { useState } from "react";

import type { PeakWindow, ProviderCatalogModel } from "@/api/types";
import { PriceTierSummary } from "@/components/PriceTierSummary";
import { draftFromPrice } from "@/components/priceTiers";
import { Input } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";

import { catalogPriceSnapshot } from "./builtin";

const DAY_KEYS: Record<number, MessageKey> = {
  0: "weekday.sun",
  1: "weekday.mon",
  2: "weekday.tue",
  3: "weekday.wed",
  4: "weekday.thu",
  5: "weekday.fri",
  6: "weekday.sat",
};

// 展示顺序按周一至周日；days 的取值仍是 Go time.Weekday（0=周日）。
const DAY_ORDER = [1, 2, 3, 4, 5, 6, 0];

function PricePreview({ model }: { model: ProviderCatalogModel }) {
  const { t } = useI18n();
  const pricing = model.pricing;
  if (!pricing) {
    return (
      <div className="mt-3 rounded-lg border border-line bg-surface-muted/60 p-3" data-testid="builtin-price-preview">
        <div className="text-xs font-medium text-slate-700">
          {t("provider.builtinPreview")}
          <span className="ml-2 font-mono font-normal text-slate-500">{model.id}</span>
        </div>
        <p className="mt-1 text-xs text-slate-500" data-testid="builtin-price-preview-no-price">
          {t("provider.builtinPreviewNoPrice")}
        </p>
      </div>
    );
  }
  const snapshot = catalogPriceSnapshot(model);
  if (!snapshot) return null;
  const showPeak = Boolean(pricing.peak_hours);
  const windowLabel = (window: PeakWindow) => {
    const days = window.workdays
      ? t("provider.builtinPeakWorkdays")
      : DAY_ORDER.filter((day) => window.days?.includes(day))
          .map((day) => t(DAY_KEYS[day]))
          .join(", ");
    return `${days} ${window.start}–${window.end}`;
  };
  return (
    <div className="mt-3 rounded-lg border border-line bg-surface-muted/60 p-3" data-testid="builtin-price-preview">
      <div className="text-xs font-medium text-slate-700">
        {t("provider.builtinPreviewCurrency", { currency: pricing.currency })}
        <span className="ml-2 font-mono font-normal text-slate-500">{model.id}</span>
      </div>
      <div className="mt-2">
        <PriceTierSummary
          tiers={draftFromPrice(snapshot, showPeak)}
          showPeak={showPeak}
          labels={{ base: t("price.basePrice"), peak: t("price.peakPrice") }}
        />
      </div>
      {pricing.peak_hours ? (
        <p className="mt-2 text-xs text-slate-600" data-testid="builtin-price-preview-peak-hours">
          {t("provider.builtinPeakHours")}: {pricing.peak_hours.timezone} ·{" "}
          {pricing.peak_hours.windows.map(windowLabel).join(" · ")}
        </p>
      ) : null}
    </div>
  );
}

// BuiltinModels 是新建/编辑供应商抽屉里的内置模型清单：搜索过滤、勾选待创建，并决定是否同时导入参考价。
export function BuiltinModels({
  models,
  selected,
  disabledIDs,
  onToggle,
  importPrices,
  onImportPricesChange,
  priceImportAvailable,
}: {
  models: ProviderCatalogModel[];
  selected: Set<string>;
  disabledIDs: Set<string>;
  onToggle: (id: string) => void;
  importPrices: boolean;
  onImportPricesChange: (on: boolean) => void;
  priceImportAvailable: boolean;
}) {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  // 记录勾选顺序，预览最近一次勾选且仍在选中集合中的模型。
  const [checkedOrder, setCheckedOrder] = useState<string[]>([]);
  const needle = search.trim().toLowerCase();
  const visible =
    needle === ""
      ? models
      : models.filter((m) => m.id.toLowerCase().includes(needle) || m.name.toLowerCase().includes(needle));
  let previewModel: ProviderCatalogModel | undefined;
  for (let i = checkedOrder.length - 1; i >= 0; i--) {
    const candidate = models.find((model) => model.id === checkedOrder[i]);
    if (candidate && selected.has(candidate.id) && !disabledIDs.has(candidate.id)) {
      previewModel = candidate;
      break;
    }
  }
  const selectedCurrencies = new Set<string>();
  for (const model of models) {
    if (!selected.has(model.id) || disabledIDs.has(model.id) || !model.pricing) continue;
    selectedCurrencies.add(model.pricing.currency);
  }
  const priceImportLabel =
    selectedCurrencies.size === 1
      ? t("provider.builtinPriceCurrency", { currency: [...selectedCurrencies][0] })
      : t("provider.builtinPrice");

  function toggle(model: ProviderCatalogModel) {
    const checking = !selected.has(model.id);
    onToggle(model.id);
    setCheckedOrder((previous) => {
      const next = previous.filter((id) => id !== model.id);
      return checking ? [...next, model.id] : next;
    });
  }

  return (
    <div className="rounded-lg border border-line p-3">
      <div className="mb-2 flex items-center justify-between gap-2">
        <div className="text-sm font-medium text-slate-700">{t("provider.builtinModels")}</div>
        {priceImportAvailable ? (
          <label className="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              checked={importPrices}
              onChange={(e) => onImportPricesChange(e.target.checked)}
              data-testid="builtin-price-import"
            />
            {priceImportLabel}
          </label>
        ) : null}
      </div>
      <Input
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        placeholder={t("provider.builtinSearch")}
        aria-label={t("provider.builtinSearch")}
        data-testid="builtin-search"
      />
      <div className="mt-2 max-h-56 space-y-1 overflow-y-auto">
        {visible.map((model) => {
          const disabled = disabledIDs.has(model.id);
          return (
            <label key={model.id} className="flex items-start gap-2 text-sm">
              <input
                type="checkbox"
                className="mt-0.5"
                checked={disabled || selected.has(model.id)}
                disabled={disabled}
                onChange={() => toggle(model)}
                data-testid={"builtin-model-" + model.id}
              />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-mono text-xs">{model.id}</span>
                <span className="block truncate text-xs text-slate-500">
                  {t("provider.capabilitiesSummary", {
                    context: model.context_window > 0 ? model.context_window : "—",
                    output: model.max_output_tokens > 0 ? model.max_output_tokens : "—",
                    efforts: model.effort_levels.join(",") || "—",
                  })}
                  {model.supports_image ? " · " + t("provider.imageSupported") : ""}
                  {model.pricing
                    ? " · " +
                      t("provider.builtinPriceSummary", {
                        currency: model.pricing.currency,
                        input: model.pricing.input_per_million || "0",
                        output: model.pricing.output_per_million || "0",
                      })
                    : ""}
                </span>
              </span>
            </label>
          );
        })}
        {visible.length === 0 ? <p className="text-xs text-slate-500">{t("provider.builtinEmpty")}</p> : null}
      </div>
      {previewModel ? <PricePreview model={previewModel} /> : null}
    </div>
  );
}
