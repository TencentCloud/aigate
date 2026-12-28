import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";

import type {
  Credential,
  ProviderModel,
  RouterStrategy,
  RouterStrategyField,
  ServiceModel,
  ServiceModelInput,
  ServiceModelTarget,
  ServiceModelTargetInput,
  StrategyCategory,
} from "@/api/types";
import { ConfirmDialog, Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { useToast } from "@/components/ui/Toast";
import { Badge, Button, EmptyState, ErrorText, Field, Input, PageHeader, Select, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { api } from "@/lib/api";
import { modeLabelKey } from "@/lib/modelMode";
import { parseTokenCount } from "@/lib/tokens";
import {
  type Translate,
  strategyDescription,
  strategyFieldDescription,
  strategyFieldTitle,
  strategyTitle,
} from "./strategyI18n";
import { TierEditor } from "./TierEditor";
import {
  DEFAULT_FALLBACK_TIER_ID,
  defaultTiers,
  normalizeTiers,
  validateTiers,
  type TierDraft,
} from "./tierConfig";

// EFFORT_OPTIONS 是 reasoning_effort 的可选等级（升序）；与后端 model.effortLevelLadder 同口径。
const EFFORT_OPTIONS = ["none", "minimal", "low", "medium", "high", "xhigh", "max"];

// CLASSIFICATION_FREQUENCIES 与后端 model.ClassificationFrequency* 对齐，顺序即下拉顺序。
const CLASSIFICATION_FREQUENCIES = ["every_request", "per_message", "per_session"] as const;

// CLASSIFICATION_FREQUENCY_LABEL 是频率到文案 key 的显式映射：t() 只接受字面量 key。
const CLASSIFICATION_FREQUENCY_LABEL = {
  every_request: "serviceModels.classificationFrequency.every_request",
  per_message: "serviceModels.classificationFrequency.per_message",
  per_session: "serviceModels.classificationFrequency.per_session",
} as const;

// TAB_ORDER 是模型服务页 Tab 的固定顺序与取值（默认简单路由）。
const TAB_ORDER: StrategyCategory[] = ["simple", "auto"];

// TAB_LABEL 是 Tab 的显式文案 key 映射：t() 只接受字面量 key，漏译在编译期发现。
const TAB_LABEL = {
  simple: "serviceModels.tab.simple",
  auto: "serviceModels.tab.auto",
} as const;

// TAB_HINT_LABEL 与 TAB_EMPTY_LABEL 分别是 Tab 说明与空态（标题 + 描述）的文案 key。
const TAB_HINT_LABEL = {
  simple: "serviceModels.tabHint.simple",
  auto: "serviceModels.tabHint.auto",
} as const;

const TAB_EMPTY_LABEL: Record<StrategyCategory, { title: MessageKey; description: MessageKey }> = {
  simple: { title: "serviceModels.emptySimple", description: "serviceModels.emptySimpleHint" },
  auto: { title: "serviceModels.emptyAuto", description: "serviceModels.emptyAutoHint" },
};

// DEFAULT_STRATEGY 是新建时各分类的首选策略名。策略目录按名字排序下发，
// 不能无脑取数组第一项，否则新增策略名排在前面就会悄悄改掉默认值。
const DEFAULT_STRATEGY: Record<StrategyCategory, string> = {
  simple: "simple-shuffle",
  auto: "decision",
};

// STRATEGY_GROUPS 是策略下拉的分组顺序与组名文案 key（路由设置抽屉按类分组展示）。
const STRATEGY_GROUPS: { category: StrategyCategory; label: MessageKey }[] = [
  { category: "simple", label: "serviceModels.tab.simple" },
  { category: "auto", label: "serviceModels.tab.auto" },
];

/** defaultStrategy 在给定策略里按分类挑默认策略：优先该类的首选策略名，找不到时取该列表首个。 */
function defaultStrategy(strategies: RouterStrategy[], category: StrategyCategory): RouterStrategy | undefined {
  return strategies.find((s) => s.name === DEFAULT_STRATEGY[category]) ?? strategies[0];
}

/** categoryOf 按策略目录归类模型服务；策略不在目录里时归简单路由，保证模型不消失。 */
function categoryOf(model: ServiceModel, strategies: RouterStrategy[]): StrategyCategory {
  return strategies.find((s) => s.name === model.routing_strategy)?.category ?? "simple";
}

/**
 * WEIGHTS_FIELD 是唯一有可视化行编辑器的 json 字段（simple-shuffle 的 weights）。
 * 其余 json 字段仍用 JSON 文本承接，未知复合配置不丢编辑能力。
 */
const WEIGHTS_FIELD = "weights";

// DECISION_STRATEGY 是决策路由策略名：层级、回退层级与默认模型由专用区域编辑。
const DECISION_STRATEGY = "decision";

// DECISION_TIER_FIELDS 由外层专用区域渲染，通用参数表单不再重复渲染。
const DECISION_TIER_FIELDS = new Set(["tiers", "fallback_tier", "default_model_id"]);

/** isDecisionTierField 判断字段是否属于 decision 策略的层级专用配置。 */
function isDecisionTierField(strategyName: string | undefined, key: string): boolean {
  return strategyName === DECISION_STRATEGY && DECISION_TIER_FIELDS.has(key);
}

/** isWeightsField 判断策略字段是不是权重行编辑器。 */
function isWeightsField(field: RouterStrategyField): boolean {
  return field.type === "json" && field.key === WEIGHTS_FIELD;
}

/**
 * keyword_rules 字段是配置数组（规则列表），不转 JSON 文本。
 * 行草稿由 KeywordRulesEditor 维护，配置数组只在提交/校验时使用。
 */
function isKeywordRulesField(field: RouterStrategyField): boolean {
  return field.type === "keyword_rules";
}

/** weightObject 把任意 JSON 值收敛成 weights 对象：只保留正整数的条目。 */
function weightObject(raw: unknown): Record<string, number> {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) return {};
  const out: Record<string, number> = {};
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    const n = Number(value);
    if (!Number.isInteger(n) || n < 1 || n > 10000) continue;
    out[key] = n;
  }
  return out;
}

/**
 * defaultConfig 用策略下发的字段默认值拼出一个初始配置。
 * json 字段默认为 JSON 文本（文本域是受控输入）；weights 用对象承接行编辑器；
 * keyword_rules 用配置数组承接行编辑器（不转 JSON 文本）。
 */
function defaultConfig(strategy?: RouterStrategy): Record<string, unknown> {
  const cfg: Record<string, unknown> = {};
  for (const f of strategy?.fields ?? []) {
    if (isDecisionTierField(strategy?.name, f.key)) continue;
    if (isWeightsField(f)) cfg[f.key] = weightObject(f.default);
    else if (isKeywordRulesField(f)) cfg[f.key] = [];
    else if (f.type === "json") cfg[f.key] = JSON.stringify(f.default ?? {});
    else if (f.default !== undefined) cfg[f.key] = f.default;
    else if (f.type === "bool") cfg[f.key] = false;
    else if (f.type === "int") cfg[f.key] = 0;
    else cfg[f.key] = "";
  }
  if (strategy?.name === DECISION_STRATEGY) {
    cfg.tiers = defaultTiers();
    cfg.fallback_tier = DEFAULT_FALLBACK_TIER_ID;
    cfg.default_model_id = 0;
  }
  return cfg;
}

// parseConfig 容错解析策略配置：坏 JSON 时回落到空对象，避免整页崩掉。
function parseConfig(raw: string): Record<string, unknown> {
  try {
    const v = JSON.parse(raw);
    return typeof v === "object" && v !== null ? (v as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

/** resolveFallbackTier 将回退层级收敛到已定义层级；坏数据回落到默认层级或首个层级。 */
function resolveFallbackTier(raw: unknown, tiers: TierDraft[]): string {
  const value = typeof raw === "string" ? raw.trim() : "";
  if (value !== "" && tiers.some((tier) => tier.id === value)) return value;
  if (tiers.some((tier) => tier.id === DEFAULT_FALLBACK_TIER_ID)) {
    return DEFAULT_FALLBACK_TIER_ID;
  }
  return tiers[0]?.id ?? "";
}

/** parseDefaultModelID 把默认模型 ID 收敛成非负安全整数；坏数据视为未设置。 */
function parseDefaultModelID(raw: unknown): number {
  const value = Number(raw);
  return Number.isSafeInteger(value) && value > 0 ? value : 0;
}

/** decisionTierState 从表单配置读取 decision 专用层级状态，避免组件内重复解析。 */
function decisionTierState(config: Record<string, unknown>): {
  tiers: TierDraft[];
  fallbackTier: string;
  defaultModelID: number;
} {
  const tiers = Array.isArray(config.tiers) ? (config.tiers as TierDraft[]) : defaultTiers();
  return {
    tiers,
    fallbackTier: resolveFallbackTier(config.fallback_tier, tiers),
    defaultModelID: parseDefaultModelID(config.default_model_id),
  };
}

/**
 * formConfig 把库里的策略参数整理成表单态：weights 转对象，keyword_rules 保持数组，
 * 其余 json 字段转成 JSON 文本。
 */
function formConfig(raw: string, strategy?: RouterStrategy): Record<string, unknown> {
  const cfg = parseConfig(raw);
  for (const f of strategy?.fields ?? []) {
    if (isDecisionTierField(strategy?.name, f.key)) continue;
    if (isWeightsField(f)) cfg[f.key] = weightObject(cfg[f.key] ?? f.default);
    else if (isKeywordRulesField(f)) {
      // 规则列表保持数组（不 stringify）：行编辑器按数组解析；坏数据回落到字段默认值或空数组。
      cfg[f.key] = Array.isArray(cfg[f.key]) ? cfg[f.key] : Array.isArray(f.default) ? f.default : [];
    }
    else if (f.type === "json") cfg[f.key] = JSON.stringify(cfg[f.key] ?? f.default ?? {});
  }
  if (strategy?.name === DECISION_STRATEGY) {
    const tiers = normalizeTiers(cfg.tiers);
    cfg.tiers = tiers;
    cfg.fallback_tier = resolveFallbackTier(cfg.fallback_tier, tiers);
    cfg.default_model_id = parseDefaultModelID(cfg.default_model_id);
  }
  return cfg;
}

/**
 * strategyArgs 把表单态策略参数序列化回请求体。
 * json 字段必须是合法 JSON 对象（null / 数组 / 标量都拒绝），非法时抛错交给调用方提示。
 */
function strategyArgs(strategy: RouterStrategy | undefined, config: Record<string, unknown>): Record<string, unknown> {
  const out = { ...config };
  const isDecision = strategy?.name === DECISION_STRATEGY;
  for (const f of strategy?.fields ?? []) {
    if (isDecision && DECISION_TIER_FIELDS.has(f.key)) continue;
    if (f.type === "model") {
      // model 类型是上游 provider model ID：下拉给的是字符串，请求体必须是数字。
      out[f.key] = Number(config[f.key] ?? 0) || 0;
      continue;
    }
    if (isKeywordRulesField(f)) {
      // 行编辑器提交的已是配置数组：原样透传，不做 JSON.parse。
      out[f.key] = Array.isArray(config[f.key]) ? config[f.key] : [];
      continue;
    }
    if (f.type !== "json") continue;
    if (isWeightsField(f)) {
      // 行编辑器已经把值收成对象：只保留正整数权重的条目，脏数据不提交。
      out[f.key] = weightObject(config[f.key]);
      continue;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(String(config[f.key] ?? ""));
    } catch {
      throw new Error("invalid json strategy field");
    }
    if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
      throw new Error("invalid json strategy field");
    }
    out[f.key] = parsed;
  }
  if (isDecision) {
    const tiers = normalizeTiers(config.tiers);
    out.tiers = tiers.map((tier) => ({
      id: tier.id,
      name: tier.name,
      description: tier.description,
    }));
    out.fallback_tier = resolveFallbackTier(config.fallback_tier, tiers);
    out.default_model_id = parseDefaultModelID(config.default_model_id);
    // 旧决策配置可能带早已下线的 max_candidates；后端不再接受该字段。
    delete out.max_candidates;
  }
  return out;
}

/** parsePriority 解析优先级输入：空串视为「未改动」，返回 null 表示不发请求。 */
function parsePriority(raw: string): number | null {
  const text = raw.trim();
  if (text === "") return null;
  const value = Number(text);
  return Number.isSafeInteger(value) ? value : null;
}

/** parseAliases 把逗号分隔文本拆成别名数组：去空白、丢空项，保留顺序不去重（重复项由后端校验）。 */
function parseAliases(raw: string): string[] {
  return raw
    .split(",")
    .map((alias) => alias.trim())
    .filter((alias) => alias !== "");
}

function emptyForm(strategies: RouterStrategy[], category: StrategyCategory): ServiceModelInput {
  const strategy = defaultStrategy(strategies, category);
  return {
    name: "",
    display_name: "",
    description: "",
    enabled: true,
    aliases: [],
    routing_strategy: strategy?.name ?? "",
    routing_strategy_args: JSON.stringify(defaultConfig(strategy)),
    classification_frequency: "every_request",
    context_window: 0,
    max_output_tokens: 0,
    supports_image: false,
    effort_levels: [],
  };
}

function formFrom(model: ServiceModel): ServiceModelInput {
  return {
    name: model.name,
    display_name: model.display_name,
    description: model.description,
    enabled: model.enabled,
    aliases: model.aliases ?? [],
    routing_strategy: model.routing_strategy,
    routing_strategy_args: model.routing_strategy_args,
    classification_frequency: model.classification_frequency,
    context_window: model.context_window,
    max_output_tokens: model.max_output_tokens,
    supports_image: model.supports_image,
    effort_levels: model.effort_levels,
  };
}

/**
 * ServiceModelPage 是「模型服务」页：下游对外名清单 + 新建/路由设置/编辑/预览抽屉。
 *
 * 行操作按语义拆开：路由设置整合策略、参数与候选边；编辑只管模型自身信息与能力；
 * 新建一次配齐全部内容。表单不硬编码任何策略：策略与字段由
 * GET /admin/service-models/strategies 下发。
 */
export function ServiceModelPage() {
  const { t } = useI18n();
  const toast = useToast();
  const client = useQueryClient();
  const [editing, setEditing] = useState<ServiceModel | null>(null);
  const [creating, setCreating] = useState(false);
  const [deleting, setDeleting] = useState<ServiceModel | null>(null);
  const [routing, setRouting] = useState<ServiceModel | null>(null);
  const [previewing, setPreviewing] = useState<ServiceModel | null>(null);
  const [busy, setBusy] = useState(false);
  // tab 是当前分类 Tab（默认简单路由）；模型按策略 category 归类，策略切换即换 Tab。
  const [tab, setTab] = useState<StrategyCategory>("simple");

  const listQuery = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
  });
  const strategiesQuery = useQuery({
    queryKey: ["service-model-strategies"],
    queryFn: () => api<{ strategies: RouterStrategy[] }>("/admin/service-models/strategies"),
  });

  const serviceModels = listQuery.data?.service_models ?? [];
  const strategies = strategiesQuery.data?.strategies ?? [];
  const tabModels = serviceModels.filter((m) => categoryOf(m, strategies) === tab);
  // 新建抽屉的策略下拉只列当前 Tab 的策略类。
  const tabStrategies = strategies.filter((s) => s.category === tab);
  // 策略目录未到前不能归类（否则自动策略模型会先落到简单 Tab 造成闪烁），与列表加载同口径显示 Spinner。
  const loading = listQuery.isLoading || strategiesQuery.isLoading;

  function tabCount(category: StrategyCategory): number {
    return serviceModels.filter((m) => categoryOf(m, strategies) === category).length;
  }

  async function remove(model: ServiceModel) {
    setBusy(true);
    try {
      await api("/admin/service-models/" + model.id, { method: "DELETE" });
      await client.invalidateQueries({ queryKey: ["service-models"] });
      toast(t("common.saved"), "success");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
      setDeleting(null);
    }
  }

  async function toggle(model: ServiceModel, enabled: boolean) {
    try {
      await api("/admin/service-models/" + model.id, {
        method: "PUT",
        body: JSON.stringify({ enabled }),
      });
      await client.invalidateQueries({ queryKey: ["service-models"] });
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    }
  }

  const columns: Column<ServiceModel>[] = [
    {
      key: "name",
      header: t("serviceModels.name"),
      render: (m) => (
        <div className="min-w-0">
          <div className="truncate font-medium text-slate-800">{m.display_name || m.name}</div>
          <div className="truncate font-mono text-xs text-slate-500" data-testid={"service-model-key-" + m.id}>
            {m.name}
          </div>
        </div>
      ),
    },
    {
      key: "mode",
      header: t("model.mode"),
      className: "whitespace-nowrap",
      render: (m) => {
        const key = modeLabelKey(m.mode);
        return (
          <span data-testid={"service-model-mode-" + m.id}>
            {key ? <Badge>{t(key)}</Badge> : <span className="text-xs text-slate-500">—</span>}
          </span>
        );
      },
    },
    {
      key: "strategy",
      header: t("serviceModels.strategy"),
      className: "whitespace-nowrap",
      render: (m) => (
        <span className="rounded bg-slate-100 px-2 py-0.5 text-xs text-slate-700">
          {strategyTitle(t, m.routing_strategy)}
        </span>
      ),
    },
    {
      key: "capabilities",
      header: t("serviceModels.capabilities"),
      render: (m) => (
        <span className="text-xs text-slate-600">
          {t("provider.capabilitiesSummary", {
            context: m.context_window > 0 ? m.context_window : "—",
            output: m.max_output_tokens > 0 ? m.max_output_tokens : "—",
            efforts: m.effort_levels.join(",") || "—",
          })}
        </span>
      ),
    },
    {
      key: "enabled",
      header: t("serviceModels.enabled"),
      render: (m) => (
        <label className="inline-flex items-center gap-2">
          <input
            type="checkbox"
            checked={m.enabled}
            onChange={(e) => void toggle(m, e.target.checked)}
            data-testid={"service-model-enabled-" + m.id}
          />
          <span className={m.enabled ? "text-emerald-700" : "text-slate-500"}>
            {m.enabled ? t("common.on") : t("common.off")}
          </span>
        </label>
      ),
    },
    {
      key: "actions",
      header: "",
      className: "whitespace-nowrap text-right",
      render: (m) => (
        <div className="flex justify-end gap-1">
          <Button variant="ghost" onClick={() => setRouting(m)} data-testid={"service-model-routing-" + m.id}>
            {t("serviceModels.targets")}
          </Button>
          <Button variant="ghost" onClick={() => setPreviewing(m)} data-testid={"service-model-preview-" + m.id}>
            {t("serviceModels.preview")}
          </Button>
          <Button variant="ghost" onClick={() => setEditing(m)} data-testid={"service-model-edit-" + m.id}>
            {t("common.edit")}
          </Button>
          <Button
            variant="danger-ghost"
            onClick={() => setDeleting(m)}
            data-testid={"service-model-delete-" + m.id}
          >
            {t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  if (listQuery.isError) {
    return <QueryError error={listQuery.error} onRetry={() => void listQuery.refetch()} />;
  }

  return (
    <section>
      <PageHeader
        title={t("serviceModels.title")}
        actions={
          <Button
            onClick={() => setCreating(true)}
            disabled={tabStrategies.length === 0}
            data-testid="service-model-new"
          >
            {t("serviceModels.new")}
          </Button>
        }
      />

      <p className="mb-3 text-xs text-slate-500">{t("serviceModels.hint")}</p>

      {loading ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <>
          <div
            role="tablist"
            aria-label={t("serviceModels.title")}
            className="mb-2 flex w-fit gap-1 rounded-xl border border-line bg-surface p-1 shadow-sm"
          >
            {TAB_ORDER.map((category) => (
              <button
                key={category}
                type="button"
                role="tab"
                aria-selected={tab === category}
                onClick={() => setTab(category)}
                data-testid={"service-model-tab-" + category}
                className={
                  "rounded-lg px-3 py-1.5 text-sm font-medium transition-colors " +
                  (tab === category
                    ? "bg-blue-600 text-[rgb(var(--c-on-accent))] shadow-sm"
                    : "text-slate-600 hover:bg-surface-hover hover:text-slate-900")
                }
              >
                {t(TAB_LABEL[category])}
                {" "}
                <span className={"ml-1 text-xs " + (tab === category ? "text-blue-100" : "text-slate-500")}>
                  ({tabCount(category)})
                </span>
              </button>
            ))}
          </div>
          <p className="mb-3 text-xs text-slate-500" data-testid="service-model-tab-hint">
            {t(TAB_HINT_LABEL[tab])}
          </p>

          <Table
            columns={columns}
            rows={tabModels}
            rowKey={(m) => m.id}
            empty={
              <EmptyState
                title={t(TAB_EMPTY_LABEL[tab].title)}
                description={t(TAB_EMPTY_LABEL[tab].description)}
                action={
                  <Button
                    onClick={() => setCreating(true)}
                    disabled={tabStrategies.length === 0}
                    data-testid="service-model-empty-new"
                  >
                    {t("serviceModels.new")}
                  </Button>
                }
              />
            }
          />
        </>
      )}

      {creating ? (
        <NewServiceDrawer
          strategies={tabStrategies}
          category={tab}
          onClose={() => setCreating(false)}
          onSaved={async () => {
            await client.invalidateQueries({ queryKey: ["service-models"] });
            setCreating(false);
          }}
        />
      ) : null}

      {editing ? (
        <EditDrawer
          model={editing}
          onClose={() => setEditing(null)}
          onSaved={async () => {
            await client.invalidateQueries({ queryKey: ["service-models"] });
            setEditing(null);
          }}
        />
      ) : null}

      {routing ? (
        <RoutingDrawer
          key={routing.id}
          model={routing}
          strategies={strategies}
          onClose={() => setRouting(null)}
          onSaved={async () => {
            await client.invalidateQueries({ queryKey: ["service-models"] });
          }}
        />
      ) : null}

      <PreviewDrawer model={previewing} strategies={strategies} serviceModels={serviceModels} onClose={() => setPreviewing(null)} />

      <ConfirmDialog
        open={deleting !== null}
        title={t("serviceModels.deleteTitle")}
        description={t("serviceModels.deleteMessage", { name: deleting?.name ?? "" })}
        danger
        busy={busy}
        onCancel={() => setDeleting(null)}
        onConfirm={() => (deleting ? void remove(deleting) : undefined)}
      />
    </section>
  );
}

/** useCapabilityInputs 承载能力声明的两个 token 上限草稿与本地校验。 */
function useCapabilityInputs(model: ServiceModel | null) {
  const { t } = useI18n();
  // 两个 token 上限用字符串草稿承接：受控输入不能直接回写解析结果，
  // 否则输入 "128K" 会在敲到 "K" 之前就被改写成 "128"，简写根本打不进去。
  const [tokenDraft, setTokenDraft] = useState({
    contextWindow: model && model.context_window > 0 ? String(model.context_window) : "",
    maxOutputTokens: model && model.max_output_tokens > 0 ? String(model.max_output_tokens) : "",
  });
  const [tokenError, setTokenError] = useState<string | null>(null);

  /** setTokens 更新草稿并在可解析时同步到表单；非法值只报错、保留草稿原文。 */
  function setTokens(field: "contextWindow" | "maxOutputTokens", raw: string): number | null {
    setTokenDraft((draft) => ({ ...draft, [field]: raw }));
    const parsed = parseTokenCount(raw);
    if (parsed === null) {
      setTokenError(t("model.positiveIntegerRequired"));
      return null;
    }
    setTokenError(null);
    return parsed;
  }

  return { tokenDraft, tokenError, setTokens };
}

/**
 * StrategyEditor 渲染策略下拉 + 按策略 schema 动态生成的参数表单。
 *
 * 新建抽屉与路由设置抽屉共用一个块；策略字段来自 Describe().Fields，不写死策略。
 */
function StrategyEditor({
  strategies,
  strategyName,
  config,
  frequency,
  onStrategyChange,
  onConfigChange,
  onFrequencyChange,
  excludeServiceModelID,
}: {
  strategies: RouterStrategy[];
  strategyName: string;
  config: Record<string, unknown>;
  /** frequency 是路由决策频率（every_request / per_message / per_session）。 */
  frequency: string;
  onStrategyChange: (name: string) => void;
  onConfigChange: (next: Record<string, unknown>) => void;
  onFrequencyChange: (name: string) => void;
  excludeServiceModelID?: number | null;
}) {
  const { t } = useI18n();
  const activeStrategy = strategies.find((s) => s.name === strategyName);
  const fields = (activeStrategy?.fields ?? []).filter(
    (field) => !isDecisionTierField(activeStrategy?.name, field.key),
  );
  // 策略下拉按 category 分组（新建抽屉只有单一分类，只会渲染一个 optgroup）。
  const groups = STRATEGY_GROUPS.map((group) => ({
    category: group.category,
    label: t(group.label),
    items: strategies.filter((s) => s.category === group.category),
  })).filter((group) => group.items.length > 0);
  // 策略分组之外（理论不会发生）的策略仍作为普通 option 列出，不丢选择。
  const ungrouped = strategies.filter((s) => s.category !== "simple" && s.category !== "auto");

  return (
    <>
      <Field
        label={t("serviceModels.strategy")}
        hint={
          activeStrategy
            ? strategyDescription(t, activeStrategy.name, activeStrategy.description)
            : undefined
        }
      >
        <Select
          value={strategyName}
          data-testid="service-model-strategy"
          onChange={(e) => onStrategyChange(e.target.value)}
        >
          {groups.map((group) => (
            <optgroup key={group.category} label={group.label}>
              {group.items.map((s) => (
                <option key={s.name} value={s.name}>
                  {strategyTitle(t, s.name, s.title || s.name)}
                </option>
              ))}
            </optgroup>
          ))}
          {ungrouped.map((s) => (
            <option key={s.name} value={s.name}>
              {strategyTitle(t, s.name, s.title || s.name)}
            </option>
          ))}
        </Select>
      </Field>

      <Field
        label={t("serviceModels.classificationFrequency")}
        hint={t("serviceModels.classificationFrequencyHint")}
      >
        <Select
          value={frequency}
          data-testid="service-model-classification-frequency"
          onChange={(e) => onFrequencyChange(e.target.value)}
        >
          {CLASSIFICATION_FREQUENCIES.map((value) => (
            <option key={value} value={value}>
              {t(CLASSIFICATION_FREQUENCY_LABEL[value])}
            </option>
          ))}
        </Select>
      </Field>

      <div className="border-t border-line pt-4">
        <div className="mb-2 text-sm font-medium text-slate-700">{t("serviceModels.strategyConfig")}</div>
        <div className="space-y-3">
          {fields.map((field) => (
            <StrategyFieldInput
              key={field.key}
              strategyName={activeStrategy?.name ?? strategyName}
              field={field}
              value={config[field.key]}
              onChange={(v) => onConfigChange({ ...config, [field.key]: v })}
              excludeServiceModelID={excludeServiceModelID}
            />
          ))}
        </div>
      </div>
    </>
  );
}

/**
 * hasValidKeywordRule 判断配置数组里是否至少有一条有效规则（关键字非空、目标上游为正整数）。
 * 供 missingStrategyFields 判空：入参是配置数组，不是行草稿。
 */
function hasValidKeywordRule(value: unknown): boolean {
  return keywordRuleObject(value).length > 0;
}

/**
 * missingStrategyFields 收集策略描述表里标了 required 但仍是空值的字段。
 *
 * 不能只按「名字非空」放行：decision 策略的 decision_model_id 是必填且默认 0，
 * 让用户能点 Save 只会换来一次必然的 400。判空口径与 StrategyFieldInput 的控件一致：
 * bool 恒有值，int/model 按 0 视为未填，string/enum 按空串视为未填；
 * keyword_rules 按 hasValidKeywordRule 判断（配置数组里至少一条有效规则）。
 */
function missingStrategyFields(
  strategy: RouterStrategy | undefined,
  config: Record<string, unknown>,
): RouterStrategyField[] {
  return (strategy?.fields ?? []).filter((field) => {
    if (!field.required) return false;
    const raw = config[field.key];
    if (field.type === "bool") return false;
    if (isKeywordRulesField(field)) return !hasValidKeywordRule(raw);
    if (field.type === "int" || field.type === "model") {
      return !Number.isSafeInteger(Number(raw)) || Number(raw) <= 0;
    }
    return String(raw ?? "").trim() === "";
  });
}

/** RequiredStrategyHint 提示缺失的必填策略字段（新建/路由设置抽屉共用）。 */
function RequiredStrategyHint({
  strategy,
  missing,
}: {
  strategy: RouterStrategy | undefined;
  missing: RouterStrategyField[];
}) {
  const { t } = useI18n();
  if (missing.length === 0) return null;
  return (
    <p className="text-xs text-amber-700" data-testid="service-model-required-hint">
      {t("serviceModels.requiredFields", {
        fields: missing.map((field) => strategyFieldTitle(t, strategy?.name ?? "", field)).join(", "),
      })}
    </p>
  );
}

/** AliasField 用本地草稿承接逗号分隔文本，变更时把解析后的别名数组同步回表单。 */
function AliasField({ aliases, onChange }: { aliases: string[]; onChange: (next: string[]) => void }) {
  const { t } = useI18n();
  // 草稿保留用户键入的逗号与空格：受控值不能直接回写解析结果，否则敲不出分隔符。
  const [draft, setDraft] = useState(() => aliases.join(", "));
  return (
    <Field label={t("serviceModels.aliases")} hint={t("serviceModels.aliasesHint")}>
      <Input
        value={draft}
        onChange={(e) => {
          setDraft(e.target.value);
          onChange(parseAliases(e.target.value));
        }}
        data-testid="service-model-aliases"
      />
    </Field>
  );
}

/**
 * EditDrawer 只渲染模型自身信息与能力声明。
 *
 * 策略与候选上游由路由设置抽屉管理；这里不发 routing_strategy*，一次改名不会
 * 把路由配置悄悄覆盖掉。name_key 只读派生，不随 PUT 回传。
 */
function EditDrawer({
  model,
  onClose,
  onSaved,
}: {
  model: ServiceModel;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [form, setForm] = useState<ServiceModelInput>(() => formFrom(model));
  const { tokenDraft, tokenError, setTokens } = useCapabilityInputs(model);

  const set = <K extends keyof ServiceModelInput>(key: K, value: ServiceModelInput[K]) =>
    setForm((f) => ({ ...f, [key]: value }));

  const canSave = form.name.trim() !== "" && tokenError === null;

  async function save() {
    setSaving(true);
    setError(null);
    try {
      // PUT 是局部更新：明确不带 routing_strategy* 与只读 name_key。
      const body = {
        name: form.name,
        display_name: form.display_name,
        description: form.description,
        enabled: form.enabled,
        aliases: form.aliases ?? [],
        context_window: form.context_window,
        max_output_tokens: form.max_output_tokens,
        supports_image: form.supports_image,
        effort_levels: form.effort_levels,
      };
      await api("/admin/service-models/" + model.id, { method: "PUT", body: JSON.stringify(body) });
      toast(t("common.saved"), "success");
      await onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Drawer
      open
      title={t("serviceModels.editTitle")}
      onClose={onClose}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => void save()} disabled={saving || !canSave} data-testid="service-model-save">
            {t("common.save")}
          </Button>
        </div>
      }
    >
      <div className="space-y-4">
        {error ? <div className="rounded bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div> : null}

        <Field label={t("serviceModels.name")} hint={t("serviceModels.nameHint")}>
          <Input
            value={form.name}
            onChange={(e) => set("name", e.target.value)}
            data-testid="service-model-name"
          />
        </Field>
        <p className="-mt-2 text-xs text-slate-500">
          {t("serviceModels.nameKey")}: <span className="font-mono">{model.name_key}</span>
        </p>

        <Field label={t("serviceModels.displayName")} hint={t("serviceModels.displayNameHint")}>
          <Input
            value={form.display_name ?? ""}
            onChange={(e) => set("display_name", e.target.value)}
            data-testid="service-model-display-name"
          />
        </Field>

        <Field label={t("serviceModels.description")}>
          <Input value={form.description ?? ""} onChange={(e) => set("description", e.target.value)} />
        </Field>

        <AliasField aliases={form.aliases ?? []} onChange={(next) => set("aliases", next)} />

        <label className="flex items-center gap-2 text-sm text-slate-700">
          <input
            type="checkbox"
            checked={form.enabled ?? true}
            onChange={(e) => set("enabled", e.target.checked)}
            data-testid="service-model-form-enabled"
          />
          {t("serviceModels.enabled")}
        </label>

        <div className="border-t border-line pt-4" data-testid="service-model-capabilities">
          <div className="mb-2 text-sm font-medium text-slate-700">{t("serviceModels.capabilities")}</div>
          <CapabilityFields
            contextWindow={tokenDraft.contextWindow}
            maxOutputTokens={tokenDraft.maxOutputTokens}
            onTokens={(field, raw) => {
              const parsed = setTokens(field, raw);
              if (parsed !== null) {
                set(field === "contextWindow" ? "context_window" : "max_output_tokens", parsed);
              }
            }}
            error={tokenError}
            supportsImage={form.supports_image ?? false}
            onSupportsImage={(next) => set("supports_image", next)}
            effortLevels={form.effort_levels ?? []}
            onEffortLevels={(next) => set("effort_levels", next)}
          />
        </div>
      </div>
    </Drawer>
  );
}

/** TargetRowDraft 是候选边表单行：字符串承接草稿，保存时再校验并转数字。 */
type TargetRowDraft = {
  provider_model_id: number;
  priority: string;
};

/** TargetDraft 是校验通过、待提交的候选边。 */
type TargetDraft = {
  /** id 是草稿的稳定客户端标识：增删/重排后重试仍能识别已成功提交的边。 */
  id: string;
  provider_model_id: number;
  priority: number;
  tier?: string;
};

// draftIDSeq 跨草稿编辑区挂载单调递增，避免删空再新增时复用已提交的 ID。
let draftIDSeq = 0;

function nextDraftID(): string {
  draftIDSeq += 1;
  return "draft-" + draftIDSeq;
}

const emptyTargetRow: TargetRowDraft = { provider_model_id: 0, priority: "0" };

/** draftToTarget 按路由设置抽屉的同一口径校验一行草稿；非法时返回错误文案。 */
function draftToTarget(
  row: TargetRowDraft,
  t: Translate,
  tier?: string,
): Omit<TargetDraft, "id"> | string {
  if (row.provider_model_id <= 0) return t("serviceModels.targetRequired");
  const priority = parsePriority(row.priority);
  if (priority === null) return t("model.positiveIntegerRequired");
  return tier === undefined
    ? { provider_model_id: row.provider_model_id, priority }
    : { provider_model_id: row.provider_model_id, priority, tier };
}

/**
 * TargetDraftEditor 是新建抽屉里的候选边区：内存草稿列表 + 新增区。
 *
 * 不即时写库——边要等服务创建成功拿到 id 后才能逐条 POST。新增区沿用路由设置
 * 抽屉的 testid 与校验，保存时把每条草稿转成 TargetDraft。
 */
function TargetDraftEditor({
  drafts,
  onChange,
  excludeServiceModelID,
  tiers,
  fallbackTier,
}: {
  drafts: TargetDraft[];
  onChange: (next: TargetDraft[]) => void;
  excludeServiceModelID?: number | null;
  /** tiers 仅在 decision 策略下传入：每行草稿都要选归属层级。 */
  tiers?: TierDraft[];
  fallbackTier?: string;
}) {
  const { t } = useI18n();
  const [adding, setAdding] = useState<TargetRowDraft>(emptyTargetRow);
  const [error, setError] = useState("");
  const catalog = useCandidateCatalog(excludeServiceModelID);

  function add() {
    const tier = tiers ? fallbackTier || tiers[0]?.id : undefined;
    const parsed = draftToTarget(adding, t, tier);
    if (typeof parsed === "string") {
      setError(parsed);
      return;
    }
    setError("");
    onChange([...drafts, { ...parsed, id: nextDraftID() }]);
    setAdding(emptyTargetRow);
  }

  return (
    <div className="space-y-3">
      <p className="text-xs text-slate-500">{t("serviceModels.routingHint")}</p>
      {drafts.length === 0 ? (
        <p className="text-xs text-slate-500">{t("serviceModels.targetsEmpty")}</p>
      ) : (
        <div className="space-y-1">
          {drafts.map((draft, index) => (
            <div
              key={draft.id}
              className="flex items-center justify-between gap-2 rounded border border-line px-2 py-1 text-sm"
              data-testid={"new-target-row-" + index}
            >
              <span className="min-w-0 truncate">
                {(catalog.labelOf(draft.provider_model_id) ?? "—") +
                  " · " +
                  draft.priority}
              </span>
              {tiers ? (
                <Select
                  value={draft.tier ?? fallbackTier ?? ""}
                  data-testid={"new-target-tier-" + index}
                  onChange={(e) =>
                    onChange(
                      drafts.map((item, i) =>
                        i === index ? { ...item, tier: e.target.value } : item,
                      ),
                    )
                  }
                >
                  {tiers.map((tier) => (
                    <option key={tier.id} value={tier.id}>
                      {tier.name.trim() || tier.id}
                    </option>
                  ))}
                </Select>
              ) : null}
              <Button
                variant="danger-ghost"
                onClick={() => onChange(drafts.filter((_, i) => i !== index))}
                data-testid={"new-target-remove-" + index}
              >
                {t("common.delete")}
              </Button>
            </div>
          ))}
        </div>
      )}

      <div className="space-y-2 rounded-lg border border-line p-3">
        <div className="text-sm font-medium text-slate-700">{t("serviceModels.addTarget")}</div>
        <Field label={t("serviceModels.target")}>
          <Select
            value={adding.provider_model_id}
            data-testid="new-target-provider"
            onChange={(e) => setAdding({ ...adding, provider_model_id: Number(e.target.value) })}
          >
            <option value={0}>{t("common.select")}</option>
            {catalog.choices.map((c) => (
              <option key={c.id} value={c.id}>
                {c.label}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t("serviceModels.priority")}>
          <Input
            type="number"
            value={adding.priority}
            data-testid="new-target-priority"
            onChange={(e) => setAdding({ ...adding, priority: e.target.value })}
          />
        </Field>
        {error ? <ErrorText>{error}</ErrorText> : null}
        <Button onClick={add} data-testid="new-target-add">
          {t("serviceModels.addTarget")}
        </Button>
      </div>
    </div>
  );
}

/**
 * NewServiceDrawer 新建一个下游名：一个表单配齐基础信息、策略与参数、候选边与能力声明。
 *
 * 候选边是内存草稿：保存时先 POST 创建下游名拿到 id，再按顺序 POST 每条候选边；
 * 某条边失败就停下报错（服务本身已建好，后续保存不再重复 POST 服务）。
 */
function NewServiceDrawer({
  strategies,
  category,
  onClose,
  onSaved,
}: {
  strategies: RouterStrategy[];
  /** category 是当前 Tab 的分类：默认策略按类决定（简单 → simple-shuffle，自动 → decision）。 */
  category: StrategyCategory;
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [form, setForm] = useState<ServiceModelInput>(() => emptyForm(strategies, category));
  const [config, setConfig] = useState<Record<string, unknown>>(() =>
    defaultConfig(defaultStrategy(strategies, category)),
  );
  const [drafts, setDrafts] = useState<TargetDraft[]>([]);
  const { tokenDraft, tokenError, setTokens } = useCapabilityInputs(null);
  // 建服务成功后记下 id：候选边重试时不再重复 POST 服务本身。
  const [createdID, setCreatedID] = useState<number | null>(null);
  // 已成功 POST 的草稿稳定 ID：某条边失败后重试时只补发剩下的边，
  // 否则已建成功的边会被重复 POST（候选边二元组唯一，后端会 409）。
  const [postedDrafts, setPostedDrafts] = useState<Set<string>>(() => new Set());

  const activeStrategy = strategies.find((s) => s.name === form.routing_strategy);
  const derivedCandidates = activeStrategy?.candidate_source === "derived";
  const decisionState =
    activeStrategy?.name === DECISION_STRATEGY ? decisionTierState(config) : null;
  const set = <K extends keyof ServiceModelInput>(key: K, value: ServiceModelInput[K]) =>
    setForm((f) => ({ ...f, [key]: value }));

  const missingRequired = missingStrategyFields(activeStrategy, config);
  const canSave = form.name.trim() !== "" && missingRequired.length === 0 && tokenError === null;

  function switchStrategy(name: string) {
    set("routing_strategy", name);
    setConfig(defaultConfig(strategies.find((x) => x.name === name)));
  }

  async function save() {
    let args: Record<string, unknown>;
    try {
      args = strategyArgs(activeStrategy, config);
    } catch {
      setError(t("serviceModels.strategyJsonInvalid"));
      return;
    }
    setSaving(true);
    setError(null);
    try {
      let id = createdID;
      const body: ServiceModelInput = { ...form, routing_strategy_args: JSON.stringify(args) };
      if (id === null) {
        const created = await api<{ id: number }>("/admin/service-models", {
          method: "POST",
          body: JSON.stringify(body),
        });
        id = created.id;
        setCreatedID(id);
      } else {
        // 服务已建好但候选边上次失败：这次保存要把期间改过的字段一并 PUT（PUT 是局部更新，
        // 传完整表单即可），否则用户改过的名字/描述会被静默丢弃。
        await api("/admin/service-models/" + id, { method: "PUT", body: JSON.stringify(body) });
      }
      if (!derivedCandidates) {
        for (const draft of drafts) {
          if (postedDrafts.has(draft.id)) continue;
          const targetBody: Record<string, unknown> = {
            provider_model_id: draft.provider_model_id,
            priority: draft.priority,
            enabled: true,
          };
          if (decisionState) {
            targetBody.tier = draft.tier ?? decisionState.fallbackTier;
          }
          await api("/admin/service-models/" + id + "/targets", {
            method: "POST",
            body: JSON.stringify(targetBody),
          });
          setPostedDrafts((prev) => new Set(prev).add(draft.id));
        }
      }
      toast(t("common.saved"), "success");
      await onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Drawer
      open
      title={t("serviceModels.newTitle")}
      onClose={onClose}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => void save()} disabled={saving || !canSave} data-testid="service-model-save">
            {t("common.save")}
          </Button>
        </div>
      }
    >
      <div className="space-y-4">
        {error ? <div className="rounded bg-red-50 px-3 py-2 text-sm text-red-700">{error}</div> : null}
        <RequiredStrategyHint strategy={activeStrategy} missing={missingRequired} />

        <Field label={t("serviceModels.name")} hint={t("serviceModels.nameHint")}>
          <Input
            value={form.name}
            onChange={(e) => set("name", e.target.value)}
            data-testid="service-model-name"
          />
        </Field>

        <Field label={t("serviceModels.displayName")} hint={t("serviceModels.displayNameHint")}>
          <Input
            value={form.display_name ?? ""}
            onChange={(e) => set("display_name", e.target.value)}
            data-testid="service-model-display-name"
          />
        </Field>

        <Field label={t("serviceModels.description")}>
          <Input value={form.description ?? ""} onChange={(e) => set("description", e.target.value)} />
        </Field>

        <AliasField aliases={form.aliases ?? []} onChange={(next) => set("aliases", next)} />

        <label className="flex items-center gap-2 text-sm text-slate-700">
          <input
            type="checkbox"
            checked={form.enabled ?? true}
            onChange={(e) => set("enabled", e.target.checked)}
            data-testid="service-model-form-enabled"
          />
          {t("serviceModels.enabled")}
        </label>

        <StrategyEditor
          strategies={strategies}
          strategyName={form.routing_strategy}
          config={config}
          frequency={form.classification_frequency ?? "every_request"}
          onStrategyChange={switchStrategy}
          onConfigChange={setConfig}
          onFrequencyChange={(next) => set("classification_frequency", next)}
          excludeServiceModelID={createdID}
        />

        {!derivedCandidates ? (
          <div className="border-t border-line pt-4">
            <div className="mb-2 text-sm font-medium text-slate-700">{t("serviceModels.candidates")}</div>
            <TargetDraftEditor
              drafts={drafts}
              onChange={setDrafts}
              excludeServiceModelID={createdID}
              tiers={decisionState?.tiers}
              fallbackTier={decisionState?.fallbackTier}
            />
          </div>
        ) : null}

        <div className="border-t border-line pt-4">
          <div className="mb-2 text-sm font-medium text-slate-700">{t("serviceModels.capabilities")}</div>
          <CapabilityFields
            contextWindow={tokenDraft.contextWindow}
            maxOutputTokens={tokenDraft.maxOutputTokens}
            onTokens={(field, raw) => {
              const parsed = setTokens(field, raw);
              if (parsed !== null) {
                set(field === "contextWindow" ? "context_window" : "max_output_tokens", parsed);
              }
            }}
            error={tokenError}
            supportsImage={form.supports_image ?? false}
            onSupportsImage={(next) => set("supports_image", next)}
            effortLevels={form.effort_levels ?? []}
            onEffortLevels={(next) => set("effort_levels", next)}
          />
        </div>
      </div>
    </Drawer>
  );
}

/** CapabilityFields 是下游名对外能力声明的输入块（仅展示，不参与网关强制）。 */
function CapabilityFields({
  contextWindow,
  maxOutputTokens,
  onTokens,
  error,
  supportsImage,
  onSupportsImage,
  effortLevels,
  onEffortLevels,
}: {
  /** 两个上限的输入草稿原文（保留 "128K" 这类写法直到解析成功）。 */
  contextWindow: string;
  maxOutputTokens: string;
  onTokens: (field: "contextWindow" | "maxOutputTokens", raw: string) => void;
  /** error 是两个 token 输入的本地校验错误（null 表示无错）。 */
  error: string | null;
  supportsImage: boolean;
  onSupportsImage: (next: boolean) => void;
  effortLevels: string[];
  onEffortLevels: (next: string[]) => void;
}) {
  const { t } = useI18n();
  return (
    <div className="space-y-2">
      <p className="text-xs text-slate-500">{t("serviceModels.capabilitiesHint")}</p>
      <Field label={t("model.contextWindow")} hint={t("model.contextWindowHint")}>
        <Input
          inputMode="text"
          value={contextWindow}
          onChange={(e) => onTokens("contextWindow", e.target.value)}
          placeholder="128000 或 128K"
          data-testid="service-model-context-window"
        />
      </Field>
      <Field label={t("model.maxOutputTokens")} hint={t("model.maxOutputTokensHint")}>
        <Input
          inputMode="text"
          value={maxOutputTokens}
          onChange={(e) => onTokens("maxOutputTokens", e.target.value)}
          placeholder="8192 或 8K"
          data-testid="service-model-max-output-tokens"
        />
      </Field>
      {error ? <ErrorText>{error}</ErrorText> : null}
      <label className="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          checked={supportsImage}
          onChange={(e) => onSupportsImage(e.target.checked)}
          data-testid="service-model-supports-image"
        />
        {t("model.supportsImage")}
      </label>
      <div className="text-sm">{t("model.effortLevels")}</div>
      <div className="flex flex-wrap gap-3 text-sm" data-testid="service-model-effort-levels">
        {EFFORT_OPTIONS.map((level) => (
          <label key={level} className="flex items-center gap-1">
            <input
              type="checkbox"
              checked={effortLevels.includes(level)}
              onChange={(e) => {
                onEffortLevels(
                  e.target.checked ? [...effortLevels, level] : effortLevels.filter((item) => item !== level),
                );
              }}
            />
            {level}
          </label>
        ))}
      </div>
    </div>
  );
}

/** upstreamLabel 是上游模型下拉与卡片共用的展示名：模型名 · 凭据 · (#id)。 */
function upstreamLabel(model: ProviderModel, credential: string): string {
  return (model.model_name || model.model_id) + (credential ? " · " + credential : "") + " (#" + model.id + ")";
}

/**
 * useUpstreamCatalog 拉取上游模型清单与凭据名，供参数编辑器与预览图共用。
 * 展示口径与候选边下拉一致：模型名 · 凭据 · (#id)；无凭据时用本地免认证文案。
 */
function useUpstreamCatalog() {
  const { t } = useI18n();
  const providers = useQuery({
    queryKey: ["provider-models"],
    queryFn: () => api<{ models: ProviderModel[] }>("/admin/provider-models"),
  });
  const credentials = useQuery({
    queryKey: ["credentials"],
    queryFn: () => api<{ credentials: Credential[] }>("/admin/credentials"),
  });
  const credentialName = useMemo(() => {
    const map = new Map<number, string>();
    (credentials.data?.credentials ?? []).forEach((c) => map.set(c.id, c.name));
    return map;
  }, [credentials.data]);
  /** credentialLabel 给出一行的凭据展示名；未知凭据返回空串（与候选边下拉一致）。 */
  const credentialLabel = useMemo(() => {
    const map = new Map<number, string>();
    (providers.data?.models ?? []).forEach((m) => {
      map.set(m.id, m.credential_id > 0 ? credentialName.get(m.credential_id) ?? "" : t("provider.noCredential"));
    });
    return map;
  }, [providers.data, credentialName, t]);
  return { models: providers.data?.models ?? [], credentialLabel, isLoading: providers.isLoading };
}

/** CandidateChoice 是「可作为上游」的统一下拉项：供应商 up 行与服务模型 down 行合并。 */
interface CandidateChoice {
  id: number;
  label: string;
}

/**
 * useCandidateCatalog 合并 /admin/provider-models 与 /admin/service-models 两个目录，
 * 排除当前正在编辑的服务模型自身。up 行沿用「模型名 · 凭据 · (#id)」，down 行带「服务模型」标识。
 */
function useCandidateCatalog(excludeID?: number | null) {
  const { t } = useI18n();
  const providers = useQuery({
    queryKey: ["provider-models"],
    queryFn: () => api<{ models: ProviderModel[] }>("/admin/provider-models"),
  });
  const services = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
  });
  const credentials = useQuery({
    queryKey: ["credentials"],
    queryFn: () => api<{ credentials: Credential[] }>("/admin/credentials"),
  });
  const all: CandidateChoice[] = useMemo(() => {
    const credentialName = new Map<number, string>();
    (credentials.data?.credentials ?? []).forEach((c) => credentialName.set(c.id, c.name));
    const choices: CandidateChoice[] = [];
    (providers.data?.models ?? []).forEach((m) => {
      const credential =
        m.credential_id > 0 ? (credentialName.get(m.credential_id) ?? "") : t("provider.noCredential");
      choices.push({ id: m.id, label: upstreamLabel(m, credential) });
    });
    (services.data?.service_models ?? []).forEach((s) => {
      choices.push({
        id: s.id,
        label: (s.display_name || s.name) + " · " + t("serviceModels.serviceModelTag") + " (#" + s.id + ")",
      });
    });
    return choices;
  }, [providers.data, services.data, credentials.data, t]);
  const choices = useMemo(() => all.filter((c) => c.id !== excludeID), [all, excludeID]);
  const labels = useMemo(() => {
    const map = new Map<number, string>();
    all.forEach((c) => map.set(c.id, c.label));
    return map;
  }, [all]);
  return {
    choices,
    labelOf: (id: number) => labels.get(id),
    isLoading: providers.isLoading || services.isLoading,
  };
}

/** WeightRowDraft 是权重行草稿：weight 用字符串承接，清空输入框不会立刻塌成 0。 */
type WeightRowDraft = { id: number; providerID: string; weight: string };

let weightRowSeq = 0;

/**
 * weightsToRows 把保存的 weights 对象转成行草稿。
 * 按 provider_model_id 升序（数字键在 JSON.parse 后本就自动升序），回显顺序稳定。
 */
function weightsToRows(value: unknown): WeightRowDraft[] {
  return Object.entries(weightObject(value))
    .sort(([a], [b]) => Number(a) - Number(b))
    .map(([providerID, weight]) => ({
      id: ++weightRowSeq,
      providerID,
      weight: String(weight),
    }));
}

/**
 * rowsToWeights 把行草稿收敛成待提交的 weights 对象：空行/非法行一律忽略。
 *
 * 键由数字 ID 归一化（"09" 与 "9" 是同一个上游），行序即对象键序，
 * 这样 <select> 的数值回写不会被 JSON 的"整数键自动升序"打乱。
 */
function rowsToWeights(rows: WeightRowDraft[]): Record<string, number> {
  const out: Record<string, number> = {};
  for (const row of rows) {
    const id = Number(row.providerID);
    const weight = Number(row.weight);
    if (!Number.isSafeInteger(id) || id <= 0) continue;
    if (!Number.isInteger(weight) || weight < 1 || weight > 10000) continue;
    out[String(id)] = weight;
  }
  return out;
}


/**
 * WeightsEditor 是 weights 字段的行编辑器：逐行选上游 + 填权重（1..10000），增删行。
 *
 * 行草稿在组件内维护（value 是收敛后的对象），行变化时把 rowsToWeights 的结果回写表单；
 * 空行与非法权重不写入对象，因此清空输入不会把权重塌成 0，也不会留下 "0": 0 的脏数据。
 */
function WeightsEditor({
  value,
  onChange,
  excludeServiceModelID,
}: {
  value: Record<string, number>;
  onChange: (next: Record<string, number>) => void;
  excludeServiceModelID?: number | null;
}) {
  const { t } = useI18n();
  const catalog = useCandidateCatalog(excludeServiceModelID);
  // 行草稿自身便是受控状态；只有 value 不是本组件最近一次提交的那份时（例如切换策略
  // 重置配置、抽屉重新打开）才按外部值重建行。不能按对象 keys 回显：JSON 对象的整数键
  // 会自动升序，"12" 在 "9" 前，按回显重建会把行顺序悄悄换掉。
  const [rows, setRows] = useState<WeightRowDraft[]>(() => weightsToRows(value));
  // emittedRef 记最近一次提交给表单的对象：父组件回显它时不重建行，也不重跑下方 effect
  // （行增删会改动 rows，若用 state 做依赖会造成父子互相触发）。
  const emittedRef = useRef("");
  const externalKey = JSON.stringify(weightObject(value));
  useEffect(() => {
    if (externalKey === emittedRef.current) return;
    emittedRef.current = externalKey;
    setRows(weightsToRows(value));
  }, [externalKey]);

  function update(next: WeightRowDraft[]) {
    setRows(next);
    const emitted = rowsToWeights(next);
    emittedRef.current = JSON.stringify(emitted);
    onChange(emitted);
  }

  function setRow(id: number, patch: Partial<WeightRowDraft>) {
    update(rows.map((row) => (row.id === id ? { ...row, ...patch } : row)));
  }

  return (
    <div className="space-y-2">
      {rows.length === 0 ? (
        <p className="text-xs text-slate-500">{t("serviceModels.weights.empty")}</p>
      ) : (
        <div className="space-y-1">
          {rows.map((row, index) => {
            const known = catalog.choices.some((m) => String(m.id) === row.providerID);
            return (
              <div
                key={row.id}
                className="flex items-center gap-2 rounded border border-line px-2 py-1"
                data-testid={"weights-row-" + index}
              >
                <Select
                  className="min-w-0 flex-1"
                  value={row.providerID}
                  data-testid={"weights-provider-" + index}
                  onChange={(e) => setRow(row.id, { providerID: e.target.value })}
                >
                  <option value="">{t("serviceModels.target")}</option>
                  {/* 已保存但上游清单里没有的 ID（已删/未加载）保留为选项，否则回显会悄悄丢权重。 */}
                  {known || row.providerID === "" ? null : (
                    <option value={row.providerID}>#{row.providerID}</option>
                  )}
                  {catalog.choices.map((m) => (
                    <option key={m.id} value={String(m.id)}>
                      {m.label}
                    </option>
                  ))}
                </Select>
                <Input
                  className="w-24"
                  type="number"
                  min={1}
                  max={10000}
                  value={row.weight}
                  aria-label={t("serviceModels.weights.weight")}
                  data-testid={"weights-value-" + index}
                  onChange={(e) => setRow(row.id, { weight: e.target.value })}
                />
                <Button
                  variant="danger-ghost"
                  onClick={() => update(rows.filter((item) => item.id !== row.id))}
                  data-testid={"weights-remove-" + index}
                >
                  {t("serviceModels.weights.remove")}
                </Button>
              </div>
            );
          })}
        </div>
      )}
      <Button onClick={() => update([...rows, { id: ++weightRowSeq, providerID: "", weight: "" }])} data-testid="weights-add">
        {t("serviceModels.weights.add")}
      </Button>
    </div>
  );
}

/** KeywordRuleRow 是关键字规则行草稿：keywords 用逗号分隔的原文承接，清空输入框不会立刻塌成空数组。 */
type KeywordRuleRow = { id: number; keywords: string; providerID: string };

/** KeywordRuleConfig 是 keyword_rules 字段的配置数组元素（与后端规则结构同形）。 */
type KeywordRuleConfig = { keywords: string[]; provider_model_id: number };

let keywordRuleSeq = 0;

/** splitKeywords 把逗号分隔的关键字原文拆成词：中英文逗号都认，trim 后丢空串。 */
function splitKeywords(raw: string): string[] {
  return raw
    .split(/[,，]/)
    .map((word) => word.trim())
    .filter((word) => word !== "");
}

/** keywordRuleObject 把任意值收敛成规则配置数组：只保留结构完整、关键字非空且目标上游为正整数的规则。 */
function keywordRuleObject(raw: unknown): KeywordRuleConfig[] {
  if (!Array.isArray(raw)) return [];
  const out: KeywordRuleConfig[] = [];
  for (const item of raw) {
    if (typeof item !== "object" || item === null) continue;
    const entry = item as Record<string, unknown>;
    const keywords = Array.isArray(entry.keywords)
      ? entry.keywords.filter((word): word is string => typeof word === "string" && word.trim() !== "")
      : [];
    const providerID = Number(entry.provider_model_id);
    if (keywords.length === 0 || !Number.isInteger(providerID) || providerID <= 0) continue;
    out.push({ keywords, provider_model_id: providerID });
  }
  return out;
}

/** keywordRulesToRows 把配置数组转成行草稿：keywords 用 ", " 拼接，回显顺序保持配置顺序。 */
function keywordRulesToRows(value: unknown): KeywordRuleRow[] {
  return keywordRuleObject(value).map((rule) => ({
    id: ++keywordRuleSeq,
    keywords: rule.keywords.join(", "),
    providerID: String(rule.provider_model_id),
  }));
}

/**
 * rowsToKeywordRules 把行草稿收敛成配置数组：关键字按中英文逗号拆分、trim、丢空串；
 * 关键字为空或目标上游不是正整数的行一律忽略（既不报错，也不产出脏规则）。
 */
function rowsToKeywordRules(rows: KeywordRuleRow[]): KeywordRuleConfig[] {
  const out: KeywordRuleConfig[] = [];
  for (const row of rows) {
    const keywords = splitKeywords(row.keywords);
    const providerID = Number(row.providerID);
    if (keywords.length === 0) continue;
    if (!Number.isInteger(providerID) || providerID <= 0) continue;
    out.push({ keywords, provider_model_id: providerID });
  }
  return out;
}

/**
 * KeywordRulesEditor 是 keyword_rules 字段的行编辑器：逐行填关键字（逗号分隔）+ 选目标上游，增删行。
 *
 * 行草稿在组件内维护（value 是配置数组），四种变更（关键字、上游、新增、删除）都把
 * rowsToKeywordRules 的结果回写表单：空行与非法目标上游不写入配置数组，因此清空输入不会
 * 把规则塌成空数组，也不会留下缺目标上游的脏规则。
 */
function KeywordRulesEditor({
  value,
  onChange,
  excludeServiceModelID,
}: {
  value: unknown;
  onChange: (next: unknown) => void;
  excludeServiceModelID?: number | null;
}) {
  const { t } = useI18n();
  const catalog = useCandidateCatalog(excludeServiceModelID);
  // 行草稿自身便是受控状态；只有 value 不是本组件最近一次提交的那份时（例如切换策略
  // 重置配置、抽屉重新打开）才按外部值重建行。不能按回显重建：输入 "refund, 退款" 时
  // 每敲一个字父组件都会回显，重写文本会吞掉逗号与空格。
  const [rows, setRows] = useState<KeywordRuleRow[]>(() => keywordRulesToRows(value));
  // emittedRef 记最近一次提交给表单的配置数组：父组件回显它时不重建行，也不重跑下方 effect
  // （行增删会改动 rows，若用 state 做依赖会造成父子互相触发）。
  const emittedRef = useRef("");
  const externalKey = JSON.stringify(keywordRuleObject(value));
  useEffect(() => {
    if (externalKey === emittedRef.current) return;
    emittedRef.current = externalKey;
    setRows(keywordRulesToRows(value));
  }, [externalKey]);

  function update(next: KeywordRuleRow[]) {
    setRows(next);
    const emitted = rowsToKeywordRules(next);
    emittedRef.current = JSON.stringify(emitted);
    onChange(emitted);
  }

  function setRow(id: number, patch: Partial<KeywordRuleRow>) {
    update(rows.map((row) => (row.id === id ? { ...row, ...patch } : row)));
  }

  return (
    <div className="space-y-2">
      {rows.length === 0 ? (
        <p className="text-xs text-slate-500">{t("serviceModels.keywordRules.empty")}</p>
      ) : (
        <div className="space-y-1">
          {rows.map((row, index) => {
            const known = catalog.choices.some((m) => String(m.id) === row.providerID);
            return (
              <div
                key={row.id}
                className="flex items-center gap-2 rounded border border-line px-2 py-1"
                data-testid={"keyword-rule-row-" + index}
              >
                <Input
                  className="min-w-0 flex-1"
                  value={row.keywords}
                  aria-label={t("serviceModels.keywordRules.keywords")}
                  data-testid={"keyword-rule-keywords-" + index}
                  onChange={(e) => setRow(row.id, { keywords: e.target.value })}
                />
                <Select
                  className="min-w-0 flex-1"
                  value={row.providerID}
                  aria-label={t("serviceModels.keywordRules.target")}
                  data-testid={"keyword-rule-provider-" + index}
                  onChange={(e) => setRow(row.id, { providerID: e.target.value })}
                >
                  <option value="">{t("serviceModels.keywordRules.target")}</option>
                  {/* 已保存但上游清单里没有的 ID（已删/未加载）保留为选项，否则回显会悄悄丢规则。 */}
                  {known || row.providerID === "" ? null : (
                    <option value={row.providerID}>#{row.providerID}</option>
                  )}
                  {catalog.choices.map((m) => (
                    <option key={m.id} value={String(m.id)}>
                      {m.label}
                    </option>
                  ))}
                </Select>
                <Button
                  variant="danger-ghost"
                  onClick={() => update(rows.filter((item) => item.id !== row.id))}
                  data-testid={"keyword-rule-remove-" + index}
                >
                  {t("serviceModels.keywordRules.remove")}
                </Button>
              </div>
            );
          })}
        </div>
      )}
      <Button
        onClick={() => update([...rows, { id: ++keywordRuleSeq, keywords: "", providerID: "" }])}
        data-testid="keyword-rule-add"
      >
        {t("serviceModels.keywordRules.add")}
      </Button>
    </div>
  );
}

/**
 * ModelSelect 是 model 类型字段的下拉：供应商 up 行按字段声明的 model_mode 过滤（缺省
 * decisions），并追加全部服务模型 down 行（排除正在编辑的服务模型自身）。
 *
 * 选项值是上游 provider_model_id 或服务模型 ID 的字符串（与其它字段的表单态一致：空串表示未选，
 * 必填判空与提交时 Number() 归一的既有口径都由上层处理）。目录外的已保存值不额外渲染
 * option，值仍留在表单态。没有符合要求的上游时给出空态提示，而不是让用户面对一个
 * 永远选不出来的必填项。
 */
function ModelSelect({
  fieldKey,
  modelMode,
  value,
  onChange,
  excludeServiceModelID,
}: {
  fieldKey: string;
  modelMode?: "chat" | "decisions";
  value: unknown;
  onChange: (v: unknown) => void;
  excludeServiceModelID?: number | null;
}) {
  const { t } = useI18n();
  const catalog = useUpstreamCatalog();
  const services = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
  });
  const models = catalog.models.filter((m) => m.kind !== "down" && m.mode === (modelMode ?? "decisions"));
  const serviceModels = (services.data?.service_models ?? []).filter((s) => s.id !== excludeServiceModelID);
  const current = String(value ?? "");
  const hasCurrent = current !== "" && Number(current) > 0;
  const isLoading = catalog.isLoading || services.isLoading;

  return (
    <>
      <Select
        value={hasCurrent ? current : ""}
        onChange={(e) => onChange(e.target.value)}
        data-testid={"strategy-field-" + fieldKey}
      >
        <option value="">{t("serviceModels.modelSelect.placeholder")}</option>
        {models.map((m) => (
          <option key={m.id} value={String(m.id)}>
            #{m.id} · {m.model_name || m.model_id}
            {catalog.credentialLabel.get(m.id) ? " · " + catalog.credentialLabel.get(m.id) : ""}
          </option>
        ))}
        {serviceModels.map((s) => (
          <option key={"down-" + s.id} value={String(s.id)}>
            {(s.display_name || s.name) + " · " + t("serviceModels.serviceModelTag") + " (#" + s.id + ")"}
          </option>
        ))}
      </Select>
      {!isLoading && models.length === 0 && serviceModels.length === 0 ? (
        <p className="mt-1 text-xs text-amber-700" data-testid="model-select-empty">
          {t("serviceModels.modelSelect.empty")}
        </p>
      ) : null}
    </>
  );
}

/** StrategyFieldInput 按字段类型渲染控件（当前支持 string/int/bool/enum/model/json/keyword_rules）。 */
function StrategyFieldInput({
  strategyName,
  field,
  value,
  onChange,
  excludeServiceModelID,
}: {
  strategyName: string;
  field: RouterStrategyField;
  value: unknown;
  onChange: (v: unknown) => void;
  excludeServiceModelID?: number | null;
}) {
  const { t } = useI18n();
  const title = strategyFieldTitle(t, strategyName, field);
  const description = strategyFieldDescription(t, strategyName, field);

  if (field.type === "bool") {
    return (
      <label className="flex items-center gap-2 text-sm text-slate-700">
        <input type="checkbox" checked={Boolean(value)} onChange={(e) => onChange(e.target.checked)} />
        <span>{title}</span>
      </label>
    );
  }

  if (field.type === "enum") {
    return (
      <Field label={title} hint={description}>
        <Select value={String(value ?? "")} onChange={(e) => onChange(e.target.value)}>
          {(field.enum ?? []).map((o) => (
            <option key={o} value={o}>
              {o}
            </option>
          ))}
        </Select>
      </Field>
    );
  }

  if (field.type === "int") {
    return (
      <Field label={title} hint={description}>
        <Input
          type="number"
          min={field.min}
          max={field.max}
          value={Number(value ?? 0)}
          onChange={(e) => onChange(Number(e.target.value))}
          data-testid={"strategy-field-" + field.key}
        />
      </Field>
    );
  }

  if (field.type === "keyword_rules") {
    // keyword_rules 是规则数组：逐行填关键字 + 选目标上游，提交仍是配置数组。
    return (
      <Field label={title} hint={description}>
        <KeywordRulesEditor value={value} onChange={onChange} excludeServiceModelID={excludeServiceModelID} />
      </Field>
    );
  }

  if (field.type === "json") {
    if (isWeightsField(field)) {
      // weights 是唯一有行编辑器的 json 字段：逐行选上游 + 权重，提交回 {"<id>": n} 对象。
      return (
        <Field label={title} hint={description}>
          <WeightsEditor
            value={weightObject(value)}
            onChange={(next) => onChange(next)}
            excludeServiceModelID={excludeServiceModelID}
          />
        </Field>
      );
    }
    // 其余 json 字段保存策略的复合配置，用文本域承接原始 JSON（未知字段不丢编辑能力）。
    return (
      <Field label={title} hint={description}>
        <textarea
          className="h-28 w-full rounded-md border border-line-strong px-3 py-2 font-mono text-xs outline-none focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/40"
          value={String(value ?? "")}
          onChange={(e) => onChange(e.target.value)}
          data-testid={"strategy-field-" + field.key}
        />
      </Field>
    );
  }

  if (field.type === "model") {
    // model 类型指 ai_model 行 ID：up 行按字段声明的 model_mode 过滤协议族，
    // down 服务模型全部列出，运行时按其路由策略递归解析到匹配协议族的 up 行。
    return (
      <Field label={title} hint={description}>
        <ModelSelect
          fieldKey={field.key}
          modelMode={field.model_mode}
          value={value}
          onChange={onChange}
          excludeServiceModelID={excludeServiceModelID}
        />
      </Field>
    );
  }

  return (
    <Field label={title} hint={description}>
      <Input
        value={String(value ?? "")}
        onChange={(e) => onChange(e.target.value)}
        data-testid={"strategy-field-" + field.key}
      />
    </Field>
  );
}

/**
 * RoutingDrawer（路由设置）管理这个下游名的路由配置：策略下拉 + 参数表单 +
 * 候选上游关联边（优先级 / 启停）。
 *
 * 策略与参数由底部「保存」提交 PUT /admin/service-models/{id}；候选边仍是即时
 * 增删改（与之前 TargetsDrawer 行为一致）；删除层级/恢复默认引发的目标层级迁移
 * 随底部保存提交。
 */
function RoutingDrawer({
  model,
  strategies,
  onClose,
  onSaved,
}: {
  model: ServiceModel;
  strategies: RouterStrategy[];
  onClose: () => void;
  onSaved: () => Promise<void>;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const client = useQueryClient();
  const [saving, setSaving] = useState(false);
  const [strategyError, setStrategyError] = useState<string | null>(null);
  const [strategyName, setStrategyName] = useState(model.routing_strategy);
  // 分类频率与策略同属路由配置：随底部「保存」一起 PUT。
  const [frequency, setFrequency] = useState(model.classification_frequency ?? "every_request");
  const [config, setConfig] = useState<Record<string, unknown>>(() =>
    formConfig(
      model.routing_strategy_args,
      strategies.find((s) => s.name === model.routing_strategy),
    ),
  );
  // 新建边也用字符串承接 priority：空格与 "128K" 式误输入不该变成 0。
  const [adding, setAdding] = useState<{
    provider_model_id: number;
    priority: string;
  }>({ provider_model_id: 0, priority: "0" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // 每行一个草稿：输入框按键只改草稿，blur/Enter 才发 PUT，
  // 否则输入 "12" 会先写 1 再写 12。
  const [drafts, setDrafts] = useState<Record<number, { priority: string }>>({});

  const targets = useQuery({
    queryKey: ["service-model-targets", model.id],
    queryFn: () => api<{ targets: ServiceModelTarget[] }>("/admin/service-models/" + model.id + "/targets"),
  });
  // 候选上游清单：合并供应商与服务模型，排除当前路由自身。
  const catalog = useCandidateCatalog(model.id);

  async function refresh() {
    await client.invalidateQueries({ queryKey: ["service-model-targets", model.id] });
    await client.invalidateQueries({ queryKey: ["service-models"] });
  }

  const activeStrategy = strategies.find((s) => s.name === strategyName);
  const derivedCandidates = activeStrategy?.candidate_source === "derived";
  const isDecision = strategyName === DECISION_STRATEGY;
  const decisionState = isDecision ? decisionTierState(config) : null;
  const missingRequired = missingStrategyFields(activeStrategy, config);
  const tierValidationError =
    isDecision && decisionState ? validateTiers(decisionState.tiers) : "";
  const canSaveStrategy = missingRequired.length === 0 && tierValidationError === "";

  function switchStrategy(name: string) {
    setStrategyName(name);
    setConfig(defaultConfig(strategies.find((x) => x.name === name)));
  }

  async function saveStrategy() {
    if (isDecision && tierValidationError !== "") {
      setStrategyError(t(tierValidationError));
      return;
    }
    let args: Record<string, unknown>;
    try {
      args = strategyArgs(activeStrategy, config);
    } catch {
      setStrategyError(t("serviceModels.strategyJsonInvalid"));
      return;
    }
    setSaving(true);
    setStrategyError(null);
    // 已迁移到回退层级的目标及其原 tier：迁移或路由定义保存失败时需要回滚。
    const migrated: { targetID: number; originalTier: string }[] = [];
    let routeSaved = false;
    try {
      if (isDecision && decisionState) {
        const tierIDs = new Set(decisionState.tiers.map((tier) => tier.id));
        const fallbackTier = decisionState.fallbackTier;
        if (fallbackTier === "") {
          setStrategyError(t("serviceModels.tier.minOne"));
          return;
        }
        const rows = targets.data?.targets ?? (await targets.refetch()).data?.targets ?? [];
        for (const target of rows) {
          if (!target.enabled || tierIDs.has(target.tier)) continue;
          await api("/admin/service-models/" + model.id + "/targets/" + target.id, {
            method: "PUT",
            body: JSON.stringify({ tier: fallbackTier }),
          });
          migrated.push({ targetID: target.id, originalTier: target.tier });
        }
      }
      await api("/admin/service-models/" + model.id, {
        method: "PUT",
        body: JSON.stringify({
          routing_strategy: strategyName,
          routing_strategy_args: JSON.stringify(args),
          classification_frequency: frequency,
        }),
      });
      routeSaved = true;
      if (migrated.length > 0 || derivedCandidates) await refresh();
      toast(t("common.saved"), "success");
      await onSaved();
    } catch (err) {
      if (!routeSaved) {
        // 路由定义未落库：尽力把已迁移的目标恢复原 tier，避免 tiers 与目标归属不一致。
        for (const move of migrated.reverse()) {
          try {
            await api("/admin/service-models/" + model.id + "/targets/" + move.targetID, {
              method: "PUT",
              body: JSON.stringify({ tier: move.originalTier }),
            });
          } catch {
            // 回滚失败不掩盖原始错误；下面的 invalidate 会让界面重新拉取服务端真值。
          }
        }
      }
      await client.invalidateQueries({ queryKey: ["service-model-targets", model.id] });
      setStrategyError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  async function add() {
    if (adding.provider_model_id <= 0) {
      setError(t("serviceModels.targetRequired"));
      return;
    }
    const priority = parsePriority(adding.priority);
    if (priority === null) {
      setError(t("model.positiveIntegerRequired"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api("/admin/service-models/" + model.id + "/targets", {
        method: "POST",
        body: JSON.stringify({
          provider_model_id: adding.provider_model_id,
          priority,
          enabled: true,
        }),
      });
      toast(t("common.saved"), "success");
      setAdding({ provider_model_id: 0, priority: "0" });
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function patch(target: ServiceModelTarget, body: Partial<ServiceModelTargetInput>) {
    try {
      await api("/admin/service-models/" + model.id + "/targets/" + target.id, {
        method: "PUT",
        body: JSON.stringify(body),
      });
      // 提交成功后丢掉该行草稿，回到服务端真值，避免草稿与服务端漂移。
      setDrafts((prev) => {
        const next = { ...prev };
        delete next[target.id];
        return next;
      });
      await refresh();
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    }
  }

  async function addTierTarget(providerModelID: number, tier: string) {
    if (providerModelID <= 0) {
      setError(t("serviceModels.targetRequired"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api("/admin/service-models/" + model.id + "/targets", {
        method: "POST",
        body: JSON.stringify({
          provider_model_id: providerModelID,
          priority: parsePriority(adding.priority) ?? 0,
          enabled: true,
          tier,
        }),
      });
      toast(t("common.saved"), "success");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function moveTierTarget(targetID: number, tier: string) {
    const target = (targets.data?.targets ?? []).find((row) => row.id === targetID);
    if (!target) return;
    await patch(target, { tier });
  }

  function removeTierTarget(targetID: number) {
    const target = (targets.data?.targets ?? []).find((row) => row.id === targetID);
    if (target) void remove(target);
  }

  /** draftOf 取行草稿；未编辑过时回落到服务端的当前值。 */
  function draftOf(row: ServiceModelTarget) {
    return {
      priority: drafts[row.id]?.priority ?? String(row.priority),
    };
  }

  function setDraft(row: ServiceModelTarget, next: Partial<{ priority: string }>) {
    setDrafts((prev) => ({
      ...prev,
      [row.id]: { ...draftOf(row), ...prev[row.id], ...next },
    }));
  }

  /** commitPriority 在输入结束时提交优先级；空串不改动。 */
  async function commitPriority(row: ServiceModelTarget) {
    const priority = parsePriority(draftOf(row).priority);
    if (priority === null) return;
    if (priority === row.priority) return;
    await patch(row, { priority });
  }

  async function remove(target: ServiceModelTarget) {
    try {
      await api("/admin/service-models/" + model.id + "/targets/" + target.id, { method: "DELETE" });
      if (
        isDecision &&
        decisionState &&
        target.provider_model_id === decisionState.defaultModelID
      ) {
        setConfig((prev) => ({ ...prev, default_model_id: 0 }));
      }
      await refresh();
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    }
  }

  const columns: Column<ServiceModelTarget>[] = [
    {
      key: "provider",
      header: t("serviceModels.target"),
      render: (row) => {
        const label = catalog.labelOf(row.provider_model_id);
        return (
          <span className="text-sm" data-testid={"target-provider-" + row.provider_model_id}>
            {label ?? "—"}
            {!label ? (
              <span className="ml-1 font-mono text-xs text-slate-500">#{row.provider_model_id}</span>
            ) : null}
            {row.auto_created ? (
              <span className="ml-2 align-middle" data-testid={"target-auto-" + row.id}>
                <Badge tone="amber">{t("serviceModels.autoCreated")}</Badge>
              </span>
            ) : null}
          </span>
        );
      },
    },
    {
      key: "priority",
      header: t("serviceModels.priority"),
      render: (row) => (
        <Input
          type="number"
          value={draftOf(row).priority}
          data-testid={"target-priority-" + row.id}
          onChange={(e) => setDraft(row, { priority: e.target.value })}
          onBlur={() => void commitPriority(row)}
          onKeyDown={(e) => {
            if (e.key === "Enter") void commitPriority(row);
          }}
        />
      ),
    },
    {
      key: "enabled",
      header: t("serviceModels.enabled"),
      render: (row) => (
        <input
          type="checkbox"
          checked={row.enabled}
          data-testid={"target-enabled-" + row.id}
          onChange={(e) => void patch(row, { enabled: e.target.checked })}
        />
      ),
    },
    {
      key: "actions",
      header: "",
      className: "text-right",
      render: (row) => (
        <Button variant="danger-ghost" onClick={() => void remove(row)}>
          {t("common.delete")}
        </Button>
      ),
    },
  ];

  return (
    <Drawer
      open
      title={t("serviceModels.routingTitle", { name: model.name })}
      onClose={onClose}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            {t("common.close")}
          </Button>
          <Button
            onClick={() => void saveStrategy()}
            disabled={saving || !canSaveStrategy}
            data-testid="service-model-save"
          >
            {t("common.save")}
          </Button>
        </div>
      }
    >
      <div className="space-y-4">
        {strategyError ? (
          <div className="rounded bg-red-50 px-3 py-2 text-sm text-red-700">{strategyError}</div>
        ) : null}
        <RequiredStrategyHint strategy={activeStrategy} missing={missingRequired} />
        {tierValidationError ? (
          <p className="text-xs text-amber-700" data-testid="service-model-tier-error">
            {t(tierValidationError)}
          </p>
        ) : null}

        <StrategyEditor
          strategies={strategies}
          strategyName={strategyName}
          config={config}
          frequency={frequency}
          onStrategyChange={switchStrategy}
          onConfigChange={setConfig}
          onFrequencyChange={setFrequency}
          excludeServiceModelID={model.id}
        />

        <div className="border-t border-line pt-4">
          {isDecision ? (
            <>
              {targets.isError ? (
                <QueryError error={targets.error} onRetry={() => void targets.refetch()} />
              ) : targets.isLoading ? (
                <Spinner label={t("common.loading")} />
              ) : (
                <TierEditor
                  tiers={decisionState?.tiers ?? []}
                  fallbackTier={decisionState?.fallbackTier ?? ""}
                  defaultModelID={decisionState?.defaultModelID ?? 0}
                  targets={targets.data?.targets ?? []}
                  catalog={catalog}
                  onChangeTiers={(tiers) => setConfig((prev) => ({ ...prev, tiers }))}
                  onChangeFallback={(fallback) =>
                    setConfig((prev) => ({ ...prev, fallback_tier: fallback }))
                  }
                  onChangeDefault={(id) => setConfig((prev) => ({ ...prev, default_model_id: id }))}
                  onAddTarget={(id, tier) => void addTierTarget(id, tier)}
                  onRemoveTarget={removeTierTarget}
                  onMoveTarget={(id, tier) => void moveTierTarget(id, tier)}
                  busy={busy}
                />
              )}
              {error ? <ErrorText>{error}</ErrorText> : null}
            </>
          ) : derivedCandidates ? (
            <p className="text-xs text-slate-500">{t("serviceModels.candidatesDerivedHint")}</p>
          ) : (
            <>
              <p className="text-xs text-slate-500">{t("serviceModels.routingHint")}</p>

              {targets.isError ? (
                <QueryError error={targets.error} onRetry={() => void targets.refetch()} />
              ) : targets.isLoading ? (
                <Spinner label={t("common.loading")} />
              ) : (
                <Table
                  columns={columns}
                  rows={targets.data?.targets ?? []}
                  rowKey={(row) => row.id}
                  empty={<EmptyState title={t("serviceModels.targetsEmpty")} />}
                />
              )}
            </>
          )}
        </div>

        {!isDecision && !derivedCandidates ? (
          <div className="space-y-2 rounded-lg border border-line p-3">
            <div className="text-sm font-medium text-slate-700">{t("serviceModels.addTarget")}</div>
            <Field label={t("serviceModels.target")}>
              <Select
                value={adding.provider_model_id}
                data-testid="new-target-provider"
                onChange={(e) => setAdding({ ...adding, provider_model_id: Number(e.target.value) })}
              >
                <option value={0}>{t("common.select")}</option>
                {catalog.choices.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.label}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label={t("serviceModels.priority")}>
              <Input
                type="number"
                value={adding.priority}
                data-testid="new-target-priority"
                onChange={(e) => setAdding({ ...adding, priority: e.target.value })}
              />
            </Field>
            {error ? <ErrorText>{error}</ErrorText> : null}
            <Button onClick={() => void add()} disabled={busy} data-testid="new-target-add">
              {t("serviceModels.addTarget")}
            </Button>
          </div>
        ) : null}
      </div>
    </Drawer>
  );
}

/**
 * PreviewDrawer 打开即展示这个下游名的路由定义（SVG 动态图），与具体请求无关。
 *
 * 数据全部来自已保存配置：候选边（GET /targets）+ 策略参数（routing_strategy_args）+ 上游/凭据目录。
 * 不调用 /preview，不需要填密钥或消息；三层从上游模型 → 路由策略 → 下游模型。
 */
function PreviewDrawer({
  model,
  strategies,
  serviceModels,
  onClose,
}: {
  model: ServiceModel | null;
  strategies: RouterStrategy[];
  serviceModels: ServiceModel[];
  onClose: () => void;
}) {
  const { t } = useI18n();
  const catalog = useUpstreamCatalog();
  // 候选边只在抽屉打开时拉取：页面上的隐藏实例不该在列表页就发这个请求。
  const targets = useQuery({
    queryKey: ["service-model-targets", model?.id ?? 0],
    queryFn: () =>
      api<{ targets: ServiceModelTarget[] }>("/admin/service-models/" + (model?.id ?? 0) + "/targets"),
    enabled: model !== null,
  });

  return (
    <Drawer
      open={model !== null}
      title={t("serviceModels.previewTitle")}
      onClose={onClose}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>
            {t("common.close")}
          </Button>
        </div>
      }
    >
      {model ? (
        <RouteDefinitionDiagram
          model={model}
          strategies={strategies}
          targets={targets.data?.targets ?? []}
          targetsLoading={targets.isLoading}
          targetsError={targets.isError}
          catalog={catalog}
          serviceModels={serviceModels}
        />
      ) : null}
    </Drawer>
  );
}

/** DiagramUpstream 是路由定义图里的一个上游节点。 */
interface DiagramUpstream {
  id: number;
  name: string;
  credential: string;
  weight: number;
  tier: string;
}

const DIAGRAM_CARD_W = 168;
const DIAGRAM_CARD_GAP = 32;
const DIAGRAM_PAD = 24;
const DIAGRAM_TOP_CARD_H = 66;
const DIAGRAM_MID_BOX_H = 84;
const DIAGRAM_DOWN_W = 196;
const DIAGRAM_DOWN_H = 92;
const DIAGRAM_LABEL_H = 22;
// 各层纵坐标：顶部标签 → 上游卡 → 权重/连线区 → 策略盒 → 下游盒 → 底部标签。
const DIAGRAM_TOP_Y = DIAGRAM_LABEL_H + 6;
const DIAGRAM_WEIGHT_Y = DIAGRAM_TOP_Y + DIAGRAM_TOP_CARD_H + 30;
const DIAGRAM_MID_Y = DIAGRAM_WEIGHT_Y + 44;
const DIAGRAM_DOWN_Y = DIAGRAM_MID_Y + DIAGRAM_MID_BOX_H + 56;
const DIAGRAM_HEIGHT = DIAGRAM_DOWN_Y + DIAGRAM_DOWN_H + DIAGRAM_LABEL_H + 10;

/**
 * RouteDefinitionDiagram 是预览抽屉里的 SVG 路由定义图：
 * 上游模型（模型名 · 凭据名 · #id · Weight）→ 路由策略（simple-shuffle 为 Random Router + 权重比，
 * 其余策略为策略名 + 参数）→ 下游模型（路由名、展示名、#id）。
 *
 * 上游节点按 provider_model_id 去重并保持候选边顺序；权重取 routing_strategy_args.weights[id]，
 * 缺省用 default_weight，再缺省为 1。卡片的文本一律用 SVG <text>，避免 HTML 溢出 viewBox。
 */
function RouteDefinitionDiagram({
  model,
  strategies,
  targets,
  targetsLoading,
  targetsError,
  catalog,
  serviceModels,
}: {
  model: ServiceModel;
  strategies: RouterStrategy[];
  targets: ServiceModelTarget[];
  targetsLoading: boolean;
  targetsError: boolean;
  catalog: ReturnType<typeof useUpstreamCatalog>;
  serviceModels: ServiceModel[];
}) {
  const { t } = useI18n();
  // 权重配置只属于已保存策略；其他策略（如 decision）没有权重语义。
  const args = parseConfig(model.routing_strategy_args);
  const weights = weightObject(args.weights);
  const defaultWeight = Number.isInteger(args.default_weight) ? Number(args.default_weight) : 1;
  const isShuffle = model.routing_strategy === "simple-shuffle";
  const isDecision = model.routing_strategy === DECISION_STRATEGY;
  const strategy = strategies.find((s) => s.name === model.routing_strategy);
  const tiers = isDecision ? normalizeTiers(args.tiers) : [];
  const tierNameOf = (tierID: string) => {
    const tier = tiers.find((item) => item.id === tierID);
    return tier ? tier.name.trim() || tier.id : tierID;
  };

  // 候选上游按 provider_model_id 去重，保留第一条边的顺序（与路由优先级一致）。
  const seen = new Set<number>();
  const upstreams: DiagramUpstream[] = targets
    .filter((edge) => {
      if (seen.has(edge.provider_model_id)) return false;
      seen.add(edge.provider_model_id);
      return true;
    })
    .map((edge) => {
      const upstream = catalog.models.find((m) => m.id === edge.provider_model_id);
      // 候选边可能指向 down 行（下游模型）；provider-models 只返回 up 行，此时从服务模型列表取展示名。
      const downstream = serviceModels.find((s) => s.id === edge.provider_model_id);
      return {
        id: edge.provider_model_id,
        name: upstream
          ? upstream.model_name || upstream.model_id
          : downstream
            ? downstream.display_name || downstream.name
            : "#" + edge.provider_model_id,
        credential: upstream ? catalog.credentialLabel.get(edge.provider_model_id) ?? "" : "",
        weight: weights[String(edge.provider_model_id)] ?? defaultWeight,
        tier: edge.tier ?? "",
      };
    });

  // 策略参数逐项展示：字段标题走 strategyFieldTitle（按策略名/字段 key 本地化）。
  const fieldEntries = isShuffle || isDecision
    ? []
    : Object.entries(args).map(([key, value]) => {
        const field = strategy?.fields.find((f) => f.key === key);
        return {
          key,
          label: field ? strategyFieldTitle(t, model.routing_strategy, field) : key,
          value: typeof value === "object" && value !== null ? JSON.stringify(value) : String(value),
        };
      });
  // decision 策略盒只展示回退层级与默认模型（若设置），不展开原始配置。
  const decisionEntries: { key: string; label: string; value: string }[] = [];
  if (isDecision) {
    const fallbackTier = typeof args.fallback_tier === "string" ? args.fallback_tier.trim() : "";
    if (fallbackTier !== "") {
      decisionEntries.push({
        key: "fallback_tier",
        label: t("serviceModels.tier.fallback"),
        value: tierNameOf(fallbackTier),
      });
    }
    const defaultModelID = Number(args.default_model_id);
    if (Number.isInteger(defaultModelID) && defaultModelID > 0) {
      const upstream = catalog.models.find((m) => m.id === defaultModelID);
      const downstream = serviceModels.find((m) => m.id === defaultModelID);
      const label = upstream
        ? upstream.model_name || upstream.model_id
        : downstream
          ? downstream.display_name || downstream.name
          : "#" + defaultModelID;
      decisionEntries.push({
        key: "default_model_id",
        label: t("serviceModels.tier.defaultModel"),
        value: label,
      });
    }
  }
  const entries = isDecision ? decisionEntries : fieldEntries;

  const contentW =
    upstreams.length > 0
      ? upstreams.length * (DIAGRAM_CARD_W + DIAGRAM_CARD_GAP) - DIAGRAM_CARD_GAP
      : 0;
  const width = Math.max(DIAGRAM_MIN_WIDTH, contentW + DIAGRAM_PAD * 2);
  const midX = width / 2;
  const busY = DIAGRAM_WEIGHT_Y + 16;
  // 卡片行整体居中：上游不足一行宽时也要以 midX 为轴，否则单卡会偏左。
  const rowStartX = (width - contentW) / 2;

  return (
    <div className="overflow-x-auto rounded-lg border border-line bg-surface-muted p-2">
      <svg
        data-testid="service-model-preview-diagram"
        className="block"
        width={width}
        height={DIAGRAM_HEIGHT}
        viewBox={`0 0 ${width} ${DIAGRAM_HEIGHT}`}
        style={{ minWidth: width }}
        role="img"
        aria-label={t("serviceModels.previewTitle")}
      >
        <style>{DIAGRAM_CSS}</style>
        <text x={midX} y={DIAGRAM_LABEL_H - 4} textAnchor="middle" className="fill-slate-500" fontSize={12}>
          {t("serviceModels.preview.upstream")}
        </text>

        {targetsLoading ? (
          <text
            x={midX}
            y={DIAGRAM_TOP_Y + DIAGRAM_TOP_CARD_H / 2}
            textAnchor="middle"
            className="fill-slate-500"
            fontSize={13}
            data-testid="preview-upstream-loading"
          >
            {t("serviceModels.preview.upstreamLoading")}
          </text>
        ) : targetsError ? (
          <text
            x={midX}
            y={DIAGRAM_TOP_Y + DIAGRAM_TOP_CARD_H / 2}
            textAnchor="middle"
            className="fill-red-600"
            fontSize={13}
            data-testid="preview-upstream-error"
          >
            {t("serviceModels.preview.upstreamError")}
          </text>
        ) : upstreams.length === 0 ? (
          <text
            x={midX}
            y={DIAGRAM_TOP_Y + DIAGRAM_TOP_CARD_H / 2}
            textAnchor="middle"
            className="fill-slate-500"
            fontSize={13}
            data-testid="preview-upstream-empty"
          >
            {t("serviceModels.preview.upstreamEmpty")}
          </text>
        ) : (
          upstreams.map((upstream, index) => {
            const cx = rowStartX + index * (DIAGRAM_CARD_W + DIAGRAM_CARD_GAP) + DIAGRAM_CARD_W / 2;
            const x = cx - DIAGRAM_CARD_W / 2;
            // 连线朝中心线弯曲：左侧卡片向右拐，右侧卡片向左拐，居中的单卡直落。
            const bendDir = Math.sign(midX - cx);
            const bendX = cx + bendDir * 28;
            return (
              <g key={upstream.id} data-testid={"preview-upstream-" + upstream.id}>
                <rect
                  x={x}
                  y={DIAGRAM_TOP_Y}
                  width={DIAGRAM_CARD_W}
                  height={DIAGRAM_TOP_CARD_H}
                  rx={8}
                  className="fill-surface stroke-line-strong"
                  strokeWidth={1}
                />
                <text x={cx} y={DIAGRAM_TOP_Y + 20} textAnchor="middle" className="fill-slate-800" fontSize={12} fontWeight={600}>
                  {truncateText(upstream.name, 22)}
                </text>
                <text x={cx} y={DIAGRAM_TOP_Y + 36} textAnchor="middle" className="fill-slate-500" fontSize={11}>
                  {truncateText(upstream.credential, 24)}
                </text>
                <text x={cx} y={DIAGRAM_TOP_Y + 52} textAnchor="middle" className="fill-slate-400" fontSize={11}>
                  #{upstream.id}
                </text>
                <text x={cx} y={DIAGRAM_WEIGHT_Y} textAnchor="middle" className="fill-slate-600" fontSize={11}>
                  {isShuffle
                    ? t("serviceModels.preview.weight") + ": " + upstream.weight
                    : isDecision
                      ? truncateText(tierNameOf(upstream.tier) || "—", 24)
                      : "#" + upstream.id}
                </text>
                <path
                  d={`M ${cx} ${DIAGRAM_TOP_Y + DIAGRAM_TOP_CARD_H} L ${cx} ${DIAGRAM_WEIGHT_Y - 14}`}
                  className="diagram-link"
                  fill="none"
                  strokeWidth={1.5}
                />
                <path
                  d={
                    bendDir === 0
                      ? `M ${cx} ${busY - 14} L ${cx} ${busY}`
                      : `M ${cx} ${busY - 14} Q ${cx} ${busY} ${bendX} ${busY} L ${midX} ${busY}`
                  }
                  className="diagram-link"
                  fill="none"
                  strokeWidth={1.5}
                />
              </g>
            );
          })
        )}

        {/* 中间层：策略盒。simple-shuffle 展示 Random Router 与权重比，其余策略展示策略名与参数。 */}
        <g data-testid="preview-strategy">
          <path d={`M ${midX} ${busY} L ${midX} ${DIAGRAM_MID_Y}`} className="diagram-link" fill="none" strokeWidth={1.5} />
          <rect
            x={midX - DIAGRAM_MID_W / 2}
            y={DIAGRAM_MID_Y}
            width={DIAGRAM_MID_W}
            height={DIAGRAM_MID_BOX_H}
            rx={8}
            className="fill-surface stroke-line-strong"
            strokeWidth={1}
          />
          <path
            d={`M ${midX} ${DIAGRAM_MID_Y + DIAGRAM_MID_BOX_H} L ${midX} ${DIAGRAM_DOWN_Y}`}
            className="diagram-link"
            fill="none"
            strokeWidth={1.5}
          />
          <text x={midX} y={DIAGRAM_MID_Y + 24} textAnchor="middle" className="fill-slate-800" fontSize={13} fontWeight={600}>
            {isShuffle ? t("serviceModels.preview.randomRouter") : strategyTitle(t, model.routing_strategy, strategy?.title)}
          </text>
          {isShuffle ? (
            <>
              <text x={midX} y={DIAGRAM_MID_Y + 46} textAnchor="middle" className="fill-slate-500" fontSize={11}>
                {t("serviceModels.preview.routingWeights")}
              </text>
              <text x={midX} y={DIAGRAM_MID_Y + 66} textAnchor="middle" className="fill-slate-700" fontSize={12} fontWeight={600}>
                {upstreams.length > 0 ? upstreams.map((u) => u.weight).join(" : ") : "—"}
              </text>
            </>
          ) : entries.length === 0 ? (
            <text x={midX} y={DIAGRAM_MID_Y + 48} textAnchor="middle" className="fill-slate-500" fontSize={11}>
              {t("serviceModels.preview.noParams")}
            </text>
          ) : (
            entries.slice(0, 2).map((entry, index) => (
              <text
                key={entry.key}
                x={midX}
                y={DIAGRAM_MID_Y + 44 + index * 16}
                textAnchor="middle"
                className="fill-slate-600"
                fontSize={11}
              >
                {truncateText(entry.label + " " + entry.value, 30)}
              </text>
            ))
          )}
        </g>

        {/* 下层：下游模型（路由名主标题、展示名副标题、#id）与 Unified Model 标注。 */}
        <g data-testid="preview-downstream">
          <rect
            x={midX - DIAGRAM_DOWN_W / 2}
            y={DIAGRAM_DOWN_Y}
            width={DIAGRAM_DOWN_W}
            height={DIAGRAM_DOWN_H}
            rx={8}
            className="fill-surface stroke-line-strong"
            strokeWidth={1}
          />
          <text x={midX} y={DIAGRAM_DOWN_Y + 20} textAnchor="middle" className="fill-slate-500" fontSize={10} fontWeight={600}>
            {t("serviceModels.preview.unifiedModel")}
          </text>
          <text x={midX} y={DIAGRAM_DOWN_Y + 42} textAnchor="middle" className="fill-slate-800" fontSize={13} fontWeight={600}>
            {truncateText(model.name, 24)}
          </text>
          <text x={midX} y={DIAGRAM_DOWN_Y + 60} textAnchor="middle" className="fill-slate-500" fontSize={11}>
            {truncateText(model.display_name || model.name, 26)}
          </text>
          <text x={midX} y={DIAGRAM_DOWN_Y + 78} textAnchor="middle" className="fill-slate-400" fontSize={11}>
            #{model.id}
          </text>
        </g>

        <text x={midX} y={DIAGRAM_HEIGHT - 8} textAnchor="middle" className="fill-slate-500" fontSize={12}>
          {t("serviceModels.preview.downstream")}
        </text>
      </svg>
    </div>
  );
}

const DIAGRAM_MIN_WIDTH = 360;
const DIAGRAM_MID_W = 240;

/** truncateText 把 SVG 文本截到 max 个字符，超长以省略号收尾，避免溢出卡片。 */
function truncateText(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + "…" : text;
}

// DIAGRAM_CSS 是流动虚线动画：虚线偏移持续左移，表示路由流向；减少动态偏好时停止。
const DIAGRAM_CSS = `
.diagram-link { stroke: rgb(var(--slate-400)); stroke-dasharray: 6 4; animation: diagram-dash 1.2s linear infinite; }
@keyframes diagram-dash { to { stroke-dashoffset: -20; } }
@media (prefers-reduced-motion: reduce) { .diagram-link { animation: none; } }
`;
