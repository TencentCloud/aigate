import type { QuotaRule, QuotaRuleUsage, QuotaUnit } from "@/api/types";

import { formatNanos, formatNumber } from "./format";

export type { QuotaUnit };

export type QuotaPolicy = "inherit" | "custom" | "unlimited";
export type QuotaSource = "user" | "group" | "site" | "none" | "unknown";
export type QuotaRuleError = "empty" | "duplicateMode" | "mode" | "limit" | "softLimit" | "dateRange";

const MAX_COST_LIMIT = 9_223_372_036;
const VALID_MODES: readonly QuotaRule["mode"][] = ["day", "month", "year", "custom"];

/** parseQuotaRules 区分「未配置/非法」与「显式不限（[]）」。 */
export function parseQuotaRules(raw: string): QuotaRule[] | null {
  const text = raw.trim();
  if (!text) return null;
  try {
    const parsed = JSON.parse(text);
    if (parsed === null) return [];
    return Array.isArray(parsed) && parsed.every(isQuotaRule) ? parsed : null;
  } catch {
    return null;
  }
}

function isQuotaRule(value: unknown): value is QuotaRule {
  if (typeof value !== "object" || value === null) return false;
  const rule = value as Partial<QuotaRule>;
  return (
    (rule.mode === "day" || rule.mode === "month" || rule.mode === "year" || rule.mode === "custom") &&
    typeof rule.limit === "number"
  );
}

export function quotaPolicy(raw: string): QuotaPolicy {
  const rules = parseQuotaRules(raw);
  if (rules === null) return "inherit";
  return rules.length === 0 ? "unlimited" : "custom";
}

/**
 * resolveQuotaSource 按后端回退链推导来源。
 * 传入 undefined 表示该层配置不可得；回退到达未知层时返回 unknown，避免误标站点规则。
 */
export function resolveQuotaSource(
  userRaw: string,
  groupRaw: string | undefined,
  siteRaw: string | undefined,
): { source: QuotaSource; rules: QuotaRule[] } {
  const userRules = parseQuotaRules(userRaw);
  if (userRules !== null) return { source: "user", rules: userRules };
  if (groupRaw === undefined) return { source: "unknown", rules: [] };
  const groupRules = parseQuotaRules(groupRaw);
  if (groupRules !== null) return { source: "group", rules: groupRules };
  if (siteRaw === undefined) return { source: "unknown", rules: [] };
  const siteRules = parseQuotaRules(siteRaw);
  return siteRules !== null
    ? { source: "site", rules: siteRules }
    : { source: "none", rules: [] };
}

export function storedQuotaRules(policy: QuotaPolicy, rules: QuotaRule[]): string {
  if (policy === "inherit") return "";
  if (policy === "unlimited") return "[]";
  return JSON.stringify(rules);
}

export function validateQuotaRules(rules: QuotaRule[]): QuotaRuleError | null {
  if (rules.length === 0) return "empty";
  const seen = new Set<string>();
  for (const rule of rules) {
    if (!VALID_MODES.includes(rule.mode)) return "mode";
    if (seen.has(rule.mode)) return "duplicateMode";
    seen.add(rule.mode);
    if (!Number.isSafeInteger(rule.limit) || rule.limit < -1) return "limit";
    if (rule.unit === "cost" && rule.limit > MAX_COST_LIMIT) return "limit";
    if (rule.soft_limit !== undefined) {
      if (!Number.isSafeInteger(rule.soft_limit) || rule.soft_limit < 0) return "softLimit";
      if (rule.unit === "cost" && rule.soft_limit > MAX_COST_LIMIT) return "softLimit";
      if (rule.limit >= 0 && rule.soft_limit > 0 && rule.soft_limit >= rule.limit) return "softLimit";
    }
    if (
      rule.mode === "custom" &&
      rule.start !== undefined &&
      rule.end !== undefined &&
      rule.end > 0 &&
      rule.end <= rule.start
    ) {
      return "dateRange";
    }
  }
  return null;
}

/** quotaUsagePercent 返回已用占上限的整数百分比；上限为不限（<0）时返回 null。 */
export function quotaUsagePercent(used: string, limit: number, unit: QuotaUnit): number | null {
  if (limit < 0) return null;
  const usedValue = /^\d+$/.test(used.trim()) ? BigInt(used.trim()) : 0n;
  let limitValue = BigInt(limit);
  if (unit === "cost") limitValue *= 1_000_000_000n;
  if (limitValue === 0n) return usedValue > 0n ? 100 : 0;
  return Number((usedValue * 100n) / limitValue);
}

export function formatQuotaAmount(value: string, unit: QuotaUnit, currency: string): string {
  return unit === "cost" ? formatNanos(value, currency) : formatNumber(Number(value));
}

/**
 * pickMonthQuota 返回额度卡要展示的唯一月规则：只看 active && mode==="month"；
 * 有有限上限时取最小 limit（-1 不限让位给有限值）；全为不限时取第一条；没有则 null。
 */
export function pickMonthQuota(usages: QuotaRuleUsage[]): QuotaRuleUsage | null {
  let firstUnlimited: QuotaRuleUsage | null = null;
  let strictest: QuotaRuleUsage | null = null;
  for (const usage of usages) {
    if (!usage.active || usage.mode !== "month") continue;
    if (usage.limit < 0) {
      if (firstUnlimited === null) firstUnlimited = usage;
      continue;
    }
    if (strictest === null || usage.limit < strictest.limit) strictest = usage;
  }
  return strictest ?? firstUnlimited;
}
