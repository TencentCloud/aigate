import type { RouterTier } from "@/api/types";

/** 层级草稿；与后端决策路由的 tiers 项同形。 */
export type TierDraft = RouterTier;

/** 内置三级默认层级（simple / medium / complex），说明文案透传给决策模型。 */
export const DEFAULT_TIERS: TierDraft[] = [
  {
    id: "simple",
    name: "SIMPLE",
    description: "Straightforward requests a small, fast model can answer well.",
  },
  {
    id: "medium",
    name: "MEDIUM",
    description: "Everyday requests that need moderate reasoning or multi-step work.",
  },
  {
    id: "complex",
    name: "COMPLEX",
    description: "Demanding requests that need deep reasoning, long context, or careful coding.",
  },
];

/** 默认回退层级 id；未显式配置时使用。 */
export const DEFAULT_FALLBACK_TIER_ID = "medium";

/** 与后端一致：层级数量上限 32。 */
export const MAX_TIERS = 32;

/** 与后端一致：层级 id 上限 64 字符。 */
export const MAX_TIER_ID_LENGTH = 64;

/** 与后端一致：层级名称上限 64 字符。 */
export const MAX_TIER_NAME_LENGTH = 64;

/** 与后端一致：层级说明上限 500 字符。 */
export const MAX_TIER_DESCRIPTION_LENGTH = 500;

/** TierValidationError 是层级草稿校验失败时的文案 key（空串表示通过）。 */
export type TierValidationError =
  | ""
  | "serviceModels.tier.minOne"
  | "serviceModels.tier.nameRequired"
  | "serviceModels.tier.nameTooLong"
  | "serviceModels.tier.nameDuplicate"
  | "serviceModels.tier.descriptionTooLong"
  | "serviceModels.tier.tooMany";

/**
 * tierNameError 校验单个层级的名称：去空白后非空、限长，且忽略大小写唯一。
 * TierEditor 的字段提示与保存前整体校验共用这一份规则，避免两处口径漂移。
 */
export function tierNameError(tiers: TierDraft[], id: string): TierValidationError {
  const tier = tiers.find((item) => item.id === id);
  if (!tier) return "";
  const name = tier.name.trim();
  if (name === "") return "serviceModels.tier.nameRequired";
  if (name.length > MAX_TIER_NAME_LENGTH) return "serviceModels.tier.nameTooLong";
  const lowered = name.toLowerCase();
  const duplicated = tiers.some(
    (item) => item.id !== id && item.name.trim().toLowerCase() === lowered,
  );
  return duplicated ? "serviceModels.tier.nameDuplicate" : "";
}

/**
 * validateTiers 在保存决策路由前校验层级草稿：1–32 层、名称非空且唯一、
 * 名称与说明不超过后端上限。返回第一个错误文案 key，空串表示通过。
 */
export function validateTiers(tiers: TierDraft[]): TierValidationError {
  if (tiers.length === 0) return "serviceModels.tier.minOne";
  if (tiers.length > MAX_TIERS) return "serviceModels.tier.tooMany";
  for (const tier of tiers) {
    const nameError = tierNameError(tiers, tier.id);
    if (nameError !== "") return nameError;
    if ((tier.description ?? "").trim().length > MAX_TIER_DESCRIPTION_LENGTH) {
      return "serviceModels.tier.descriptionTooLong";
    }
  }
  return "";
}

/** defaultTiers 返回默认层级的浅拷贝，避免调用方改动共享常量。 */
export function defaultTiers(): TierDraft[] {
  return DEFAULT_TIERS.map((tier) => ({ ...tier }));
}

/**
 * normalizeTiers 把后端下发的未知结构收敛成可编辑的层级草稿：
 * - 非数组或没有任何有效项时回退默认三级；
 * - 逐项要求对象，id 去空白后需为 1–64 字符，id 重复时保留首次出现；
 * - name/description 去首尾空白并按后端上限截断（64 / 500），description 允许为空串；
 * - 最多保留前 32 项。
 */
export function normalizeTiers(raw: unknown): TierDraft[] {
  if (!Array.isArray(raw)) return defaultTiers();
  const tiers: TierDraft[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (tiers.length >= MAX_TIERS) break;
    if (typeof item !== "object" || item === null || Array.isArray(item)) continue;
    const record = item as Record<string, unknown>;
    const id = typeof record.id === "string" ? record.id.trim() : "";
    if (id === "" || id.length > MAX_TIER_ID_LENGTH || seen.has(id)) continue;
    const name = typeof record.name === "string"
      ? record.name.trim().slice(0, MAX_TIER_NAME_LENGTH)
      : "";
    const description = typeof record.description === "string"
      ? record.description.trim().slice(0, MAX_TIER_DESCRIPTION_LENGTH)
      : "";
    seen.add(id);
    tiers.push({ id, name, description });
  }
  return tiers.length > 0 ? tiers : defaultTiers();
}

/** nextTierId 返回未被占用的最小 tN 形式的层级 id（t1、t2…）。 */
export function nextTierId(tiers: TierDraft[]): string {
  const used = new Set(tiers.map((tier) => tier.id));
  for (let n = 1; ; n += 1) {
    const id = "t" + n;
    if (!used.has(id)) return id;
  }
}
