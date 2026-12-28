import type { PriceBase, PriceRate, ProviderModelPrice } from "@/api/types";
import { inputToNanos, nanosToInput } from "@/lib/nanos";

export type PriceComponent = "input" | "output" | "cache_read" | "cache_write";

export const PRICE_COMPONENTS: readonly PriceComponent[] = [
  "input",
  "output",
  "cache_read",
  "cache_write",
];

export interface TierValues {
  base: Record<PriceComponent, string>;
  peak: Record<PriceComponent, string>;
}

export interface TierDraft extends TierValues {
  threshold: string;
}

export interface ResolvedTier {
  threshold: number;
  base: Record<PriceComponent, string>;
  peak: Record<PriceComponent, string>;
}

export interface TierField {
  column: "base" | "peak";
  component: PriceComponent;
}

export type TierCompileError =
  | { kind: "threshold"; tierIndex: number }
  | { kind: "amount"; tierIndex: number; field: TierField };

export type CompileResult =
  | { ok: true; tiers: ResolvedTier[]; base: PriceBase; rates: PriceRate[] }
  | { ok: false; errors: TierCompileError[] };

const BASE_FIELD: Record<PriceComponent, keyof PriceBase> = {
  input: "input_nanos",
  output: "output_nanos",
  cache_read: "cache_read_nanos",
  cache_write: "cache_write_nanos",
};

const MAX_SAFE_INTEGER = BigInt(Number.MAX_SAFE_INTEGER);

function zeroValues(): Record<PriceComponent, string> {
  return { input: "0", output: "0", cache_read: "0", cache_write: "0" };
}

function sameNanos(a: string, b: string): boolean {
  return BigInt(a) === BigInt(b);
}

/** resolveNanos 按计费引擎口径取生效单价：最大 context_min_tokens<=threshold 的档位，同档精确 period 优先于空串，无候选回退基础价。 */
function resolveNanos(
  price: ProviderModelPrice,
  component: PriceComponent,
  period: "" | "peak" | "offpeak",
  threshold: number,
  baseNanos: string,
): string {
  const rates = price.rates ?? [];
  let bestTier = -1;
  let bestIdx = -1;
  for (let i = 0; i < rates.length; i++) {
    const rate = rates[i];
    if (rate.component !== component || rate.context_min_tokens > threshold) continue;
    if (period === "") {
      if (rate.period !== "") continue;
    } else if (rate.period !== period && rate.period !== "") {
      continue;
    }
    if (rate.context_min_tokens > bestTier) {
      bestTier = rate.context_min_tokens;
      bestIdx = i;
    } else if (
      rate.context_min_tokens === bestTier &&
      bestIdx >= 0 &&
      rate.period === period &&
      rates[bestIdx].period === ""
    ) {
      bestIdx = i;
    }
  }
  return bestIdx >= 0 ? rates[bestIdx].amount_nanos : baseNanos;
}

/** draftFromPrice 把价目快照回显成档位草稿；继承上一档的值留空，全为继承值的档位省略。 */
export function draftFromPrice(price: ProviderModelPrice | null, peakEnabled: boolean): TierDraft[] {
  if (!price) {
    return [{ threshold: "0", base: zeroValues(), peak: { input: "", output: "", cache_read: "", cache_write: "" } }];
  }
  const rates = price.rates ?? [];
  const thresholdSet = new Set<number>([0]);
  for (const rate of rates) {
    if (Number.isFinite(rate.context_min_tokens) && rate.context_min_tokens >= 0) {
      thresholdSet.add(rate.context_min_tokens);
    }
  }
  const thresholds = [...thresholdSet].sort((a, b) => a - b);
  const basePeriod = peakEnabled ? "offpeak" : "";
  const baseNanosAt = (component: PriceComponent, threshold: number) =>
    resolveNanos(price, component, basePeriod, threshold, price.base[BASE_FIELD[component]]);
  const peakNanosAt = (component: PriceComponent, threshold: number) =>
    resolveNanos(price, component, "peak", threshold, price.base[BASE_FIELD[component]]);

  const drafts: TierDraft[] = [];
  thresholds.forEach((threshold, index) => {
    const base = zeroValues();
    const peak = zeroValues();
    let inheritedOnly = index > 0;
    for (const component of PRICE_COMPONENTS) {
      const baseNanos = baseNanosAt(component, threshold);
      const peakNanos = peakNanosAt(component, threshold);
      if (index === 0) {
        base[component] = nanosToInput(baseNanos);
        peak[component] = sameNanos(peakNanos, baseNanos) ? "" : nanosToInput(peakNanos);
        inheritedOnly = false;
        continue;
      }
      const previous = thresholds[index - 1];
      const baseChanged = !sameNanos(baseNanos, baseNanosAt(component, previous));
      const peakChanged = !sameNanos(peakNanos, peakNanosAt(component, previous));
      base[component] = baseChanged ? nanosToInput(baseNanos) : "";
      peak[component] = peakChanged ? nanosToInput(peakNanos) : "";
      if (baseChanged || peakChanged) inheritedOnly = false;
    }
    if (!inheritedOnly) {
      drafts.push({ threshold: String(threshold), base, peak });
    }
  });
  return drafts;
}

/** previewTiers 按输入顺序求每档生效值，不校验阈值也不抛错；显式合法值优先，否则按继承规则取上一档，无法继承时为 null。 */
export function previewTiers(tiers: TierDraft[]): Array<{
  base: Record<PriceComponent, string | null>;
  peak: Record<PriceComponent, string | null>;
}> {
  const previews: Array<{
    base: Record<PriceComponent, string | null>;
    peak: Record<PriceComponent, string | null>;
  }> = [];
  tiers.forEach((tier, index) => {
    const base = {} as Record<PriceComponent, string | null>;
    const peak = {} as Record<PriceComponent, string | null>;
    const previous = index > 0 ? previews[index - 1] : null;
    for (const component of PRICE_COMPONENTS) {
      const explicitBase = inputToNanos(tier.base[component]);
      if (explicitBase !== null) base[component] = explicitBase;
      else base[component] = previous ? previous.base[component] : null;
      const explicitPeak = inputToNanos(tier.peak[component]);
      if (explicitPeak !== null) peak[component] = explicitPeak;
      else peak[component] = previous ? previous.peak[component] : base[component];
    }
    previews.push({ base, peak });
  });
  return previews;
}

function parseThreshold(raw: string): bigint | null {
  const text = raw.trim();
  if (!/^\d+$/.test(text)) return null;
  return BigInt(text);
}

/** compileDraft 校验档位并求生效值，生成价目快照的 base 与 rates（按 component 顺序先基础价变化行、再高峰价行）。 */
export function compileDraft(tiers: TierDraft[]): CompileResult {
  if (tiers.length === 0) {
    return {
      ok: true,
      tiers: [],
      base: {
        input_nanos: "0",
        output_nanos: "0",
        cache_read_nanos: "0",
        cache_write_nanos: "0",
      },
      rates: [],
    };
  }
  const errors: TierCompileError[] = [];
  const thresholds: number[] = [];
  let previousThreshold = 0n;
  tiers.forEach((tier, tierIndex) => {
    if (tierIndex === 0) {
      thresholds.push(0);
    } else {
      const parsed = parseThreshold(tier.threshold);
      if (
        parsed === null ||
        parsed <= 0n ||
        parsed > MAX_SAFE_INTEGER ||
        parsed <= previousThreshold
      ) {
        errors.push({ kind: "threshold", tierIndex });
        thresholds.push(0);
      } else {
        previousThreshold = parsed;
        thresholds.push(Number(parsed));
      }
    }
    for (const component of PRICE_COMPONENTS) {
      const rawBase = tier.base[component].trim();
      if (rawBase === "") {
        if (tierIndex === 0) {
          errors.push({ kind: "amount", tierIndex, field: { column: "base", component } });
        }
      } else if (inputToNanos(rawBase) === null) {
        errors.push({ kind: "amount", tierIndex, field: { column: "base", component } });
      }
      const rawPeak = tier.peak[component].trim();
      if (rawPeak !== "" && inputToNanos(rawPeak) === null) {
        errors.push({ kind: "amount", tierIndex, field: { column: "peak", component } });
      }
    }
  });
  if (errors.length > 0) return { ok: false, errors };

  const resolved: ResolvedTier[] = [];
  tiers.forEach((tier, tierIndex) => {
    const base = {} as Record<PriceComponent, string>;
    const peak = {} as Record<PriceComponent, string>;
    const previous = tierIndex > 0 ? resolved[tierIndex - 1] : null;
    for (const component of PRICE_COMPONENTS) {
      const explicitBase = inputToNanos(tier.base[component].trim());
      base[component] = explicitBase ?? (previous ? previous.base[component] : "0");
      const explicitPeak = inputToNanos(tier.peak[component].trim());
      peak[component] = explicitPeak ?? (previous ? previous.peak[component] : base[component]);
    }
    resolved.push({ threshold: thresholds[tierIndex], base, peak });
  });

  const baseTier = resolved[0];
  const basePrice: PriceBase = {
    input_nanos: baseTier.base.input,
    output_nanos: baseTier.base.output,
    cache_read_nanos: baseTier.base.cache_read,
    cache_write_nanos: baseTier.base.cache_write,
  };
  const rates: PriceRate[] = [];
  for (const component of PRICE_COMPONENTS) {
    for (let i = 1; i < resolved.length; i++) {
      const current = resolved[i];
      if (!sameNanos(current.base[component], resolved[i - 1].base[component])) {
        rates.push({
          component,
          period: "",
          context_min_tokens: current.threshold,
          amount_nanos: current.base[component],
        });
      }
    }
    for (let i = 0; i < resolved.length; i++) {
      const current = resolved[i];
      const differsFromBase = !sameNanos(current.peak[component], current.base[component]);
      const differsFromPrevious = i > 0 && !sameNanos(current.peak[component], resolved[i - 1].peak[component]);
      if (differsFromBase || differsFromPrevious) {
        rates.push({
          component,
          period: "peak",
          context_min_tokens: current.threshold,
          amount_nanos: current.peak[component],
        });
      }
    }
  }
  return { ok: true, tiers: resolved, base: basePrice, rates };
}