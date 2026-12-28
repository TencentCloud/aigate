import { useState } from "react";

import type { ServiceModelTarget } from "@/api/types";
import { Button, Field, Input, Select } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";

import {
  DEFAULT_TIERS,
  DEFAULT_FALLBACK_TIER_ID,
  MAX_TIER_DESCRIPTION_LENGTH,
  MAX_TIER_NAME_LENGTH,
  MAX_TIERS,
  defaultTiers,
  nextTierId,
  tierNameError,
  type TierDraft,
} from "./tierConfig";

/** TierCatalogChoice 是可分配到层级的统一上游下拉项。 */
export interface TierCatalogChoice {
  id: number;
  label: string;
}

/** TierCatalog 是分配模型池与回显标签所需的目录视图。 */
export interface TierCatalog {
  choices: TierCatalogChoice[];
  labelOf: (id: number) => string | undefined;
}

export interface TierEditorProps {
  tiers: TierDraft[];
  fallbackTier: string;
  defaultModelID: number;
  targets: ServiceModelTarget[];
  catalog: TierCatalog;
  onChangeTiers: (tiers: TierDraft[]) => void;
  onChangeFallback: (tierID: string) => void;
  onChangeDefault: (providerModelID: number) => void;
  onAddTarget: (providerModelID: number, tier: string) => void;
  onRemoveTarget: (targetID: number) => void;
  onMoveTarget: (targetID: number, tier: string) => void;
  busy?: boolean;
}

const BUILTIN_TIER_IDS = new Set(DEFAULT_TIERS.map((tier) => tier.id));

function tierLabel(tier: TierDraft): string {
  return tier.name.trim() || tier.id;
}

/**
 * TierEditor 编辑决策路由的层级：每层一张卡片（名称/说明/模型池）、未分配区域、
 * 回退层级与默认模型。层级与回退/默认模型随外层保存提交，模型分配即时回调；
 * 删除层级/恢复默认不立即写目标 tier，由外层保存时把失效归属迁移到回退层级。
 */
export function TierEditor({
  tiers,
  fallbackTier,
  defaultModelID,
  targets,
  catalog,
  onChangeTiers,
  onChangeFallback,
  onChangeDefault,
  onAddTarget,
  onRemoveTarget,
  onMoveTarget,
  busy,
}: TierEditorProps) {
  const { t } = useI18n();
  const [editing, setEditing] = useState<Set<string>>(() => new Set());
  const [restored, setRestored] = useState(false);
  // 本轮仅用于渲染：层级变化后旧草稿里的编辑态会随 id 失效（卡片卸载），无需清理。
  const tierIDs = new Set(tiers.map((tier) => tier.id));
  const assignedModelIDs = new Set(targets.map((target) => target.provider_model_id));
  const choices = catalog.choices.filter((choice) => !assignedModelIDs.has(choice.id));
  const unassigned = targets.filter((target) => !tierIDs.has(target.tier));
  const labelOf = (id: number) => catalog.labelOf(id) ?? "#" + id;

  function setEditingFor(id: string, on: boolean) {
    setEditing((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  }

  function updateTier(id: string, patch: Partial<TierDraft>) {
    onChangeTiers(tiers.map((tier) => (tier.id === id ? { ...tier, ...patch } : tier)));
  }

  function addTier() {
    if (tiers.length >= MAX_TIERS) return;
    const id = nextTierId(tiers);
    setEditingFor(id, true);
    onChangeTiers([...tiers, { id, name: "", description: "" }]);
  }

  function removeTier(id: string) {
    const remaining = tiers.filter((tier) => tier.id !== id);
    if (remaining.length === 0) return;
    onChangeTiers(remaining);
    setEditing((prev) => {
      if (!prev.has(id)) return prev;
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
    // 原属被移除层级的模型先显示为未分配，保存时由外层迁移，取消则不落库。
    if (fallbackTier === id) onChangeFallback(remaining[0].id);
  }

  function restoreDefaults() {
    onChangeTiers(defaultTiers());
    if (!BUILTIN_TIER_IDS.has(fallbackTier)) onChangeFallback(DEFAULT_FALLBACK_TIER_ID);
    setRestored(true);
  }

  return (
    <div className="space-y-3">
      {tiers.map((tier, index) => {
        const isEditing = editing.has(tier.id);
        const pool = targets.filter((target) => target.tier === tier.id);
        const nameError = tierNameError(tiers, tier.id);
        return (
          <div
            key={tier.id}
            className="space-y-3 rounded-lg border border-line p-3"
            data-testid={"tier-card-" + tier.id}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-500">
                {t(
                  "serviceModels.tier.cardHeader",
                  {
                    index: index + 1,
                    total: tiers.length,
                    kind: t(BUILTIN_TIER_IDS.has(tier.id) ? "serviceModels.tier.builtin" : "serviceModels.tier.custom"),
                  },
                )}
              </span>
              <div className="flex items-center gap-1">
                <Button
                  variant="ghost"
                  disabled={busy}
                  onClick={() => setEditingFor(tier.id, !isEditing)}
                  data-testid={"tier-edit-" + tier.id}
                >
                  {t(isEditing ? "serviceModels.tier.done" : "serviceModels.tier.edit")}
                </Button>
                <Button
                  variant="danger-ghost"
                  disabled={busy || tiers.length <= 1}
                  onClick={() => removeTier(tier.id)}
                  data-testid={"tier-remove-" + tier.id}
                >
                  {t("serviceModels.tier.remove")}
                </Button>
              </div>
            </div>

            {isEditing ? (
              <div className="grid gap-2 sm:grid-cols-2">
                <Field label={t("serviceModels.tier.name")} error={nameError ? t(nameError) : undefined}>
                  <Input
                    value={tier.name}
                    maxLength={MAX_TIER_NAME_LENGTH}
                    disabled={busy}
                    placeholder={t("serviceModels.tier.namePlaceholder")}
                    onChange={(event) => updateTier(tier.id, { name: event.target.value })}
                    data-testid={"tier-name-" + tier.id}
                  />
                </Field>
                <Field label={t("serviceModels.tier.description")}>
                  <Input
                    value={tier.description}
                    maxLength={MAX_TIER_DESCRIPTION_LENGTH}
                    disabled={busy}
                    placeholder={t("serviceModels.tier.descriptionPlaceholder")}
                    onChange={(event) => updateTier(tier.id, { description: event.target.value })}
                    data-testid={"tier-description-" + tier.id}
                  />
                </Field>
              </div>
            ) : (
              <div className="space-y-1">
                <div className="text-sm font-medium text-slate-700">{tierLabel(tier) || "—"}</div>
                {tier.description ? <p className="text-xs text-slate-500">{tier.description}</p> : null}
              </div>
            )}

            <div className="space-y-2">
              {pool.length === 0 ? (
                <p className="text-xs text-slate-500">{t("serviceModels.tier.noModels")}</p>
              ) : null}
              {pool.map((target) => (
                <div
                  key={target.id}
                  className="flex flex-wrap items-center gap-2 rounded border border-line px-2 py-1 text-sm"
                  data-testid={"tier-target-" + target.id}
                >
                  <span className="min-w-0 flex-1 truncate">{labelOf(target.provider_model_id)}</span>
                  <Select
                    value={tierIDs.has(target.tier) ? target.tier : ""}
                    disabled={busy}
                    onChange={(event) => onMoveTarget(target.id, event.target.value)}
                    data-testid={"tier-target-tier-" + target.id}
                  >
                    {tiers.map((option) => (
                      <option key={option.id} value={option.id}>
                        {tierLabel(option)}
                      </option>
                    ))}
                  </Select>
                  <Button
                    variant="danger-ghost"
                    disabled={busy}
                    onClick={() => onRemoveTarget(target.id)}
                    data-testid={"tier-target-remove-" + target.id}
                  >
                    {t("serviceModels.tier.removeTarget")}
                  </Button>
                </div>
              ))}
            </div>

            <Field label={t("serviceModels.tier.addModel")}>
              <Select
                value=""
                disabled={busy || choices.length === 0}
                onChange={(event) => {
                  if (event.target.value !== "") onAddTarget(Number(event.target.value), tier.id);
                }}
                data-testid={"tier-add-model-" + tier.id}
              >
                <option value="">
                  {choices.length === 0
                    ? t("serviceModels.tier.noAssignableModels")
                    : t("serviceModels.tier.addModelPlaceholder")}
                </option>
                {choices.map((choice) => (
                  <option key={choice.id} value={choice.id}>
                    {choice.label}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        );
      })}

      {unassigned.length > 0 ? (
        <div
          className="space-y-2 rounded-lg border border-amber-300 p-3"
          data-testid="tier-unassigned"
        >
          <div className="text-sm font-medium text-slate-700">{t("serviceModels.tier.unassigned")}</div>
          <p className="text-xs text-slate-500">{t("serviceModels.tier.unassignedHint")}</p>
          {unassigned.map((target) => (
            <div key={target.id} className="flex flex-wrap items-center gap-2 text-sm">
              <span className="min-w-0 flex-1 truncate">{labelOf(target.provider_model_id)}</span>
              <Select
                value=""
                disabled={busy}
                onChange={(event) => {
                  if (event.target.value !== "") onMoveTarget(target.id, event.target.value);
                }}
                data-testid={"tier-target-tier-" + target.id}
              >
                <option value="">{t("common.select")}</option>
                {tiers.map((option) => (
                  <option key={option.id} value={option.id}>
                    {tierLabel(option)}
                  </option>
                ))}
              </Select>
              <Button
                variant="danger-ghost"
                disabled={busy}
                onClick={() => onRemoveTarget(target.id)}
                data-testid={"tier-target-remove-" + target.id}
              >
                {t("serviceModels.tier.removeTarget")}
              </Button>
            </div>
          ))}
        </div>
      ) : null}

      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="secondary"
          onClick={addTier}
          disabled={busy || tiers.length >= MAX_TIERS}
          data-testid="tier-add"
        >
          {t("serviceModels.tier.add")}
        </Button>
        <Button variant="secondary" onClick={restoreDefaults} disabled={busy} data-testid="tier-restore-defaults">
          {t("serviceModels.tier.restoreDefaults")}
        </Button>
      </div>
      {tiers.length <= 1 ? (
        <p className="text-xs text-amber-700">{t("serviceModels.tier.minOne")}</p>
      ) : null}
      <p className="text-xs text-slate-500">{t("serviceModels.tier.autoAssignHint")}</p>
      {restored ? <p className="text-xs text-amber-700">{t("serviceModels.tier.restoreHint")}</p> : null}

      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={t("serviceModels.tier.fallback")} hint={t("serviceModels.tier.fallbackHint")}>
          <Select
            value={fallbackTier}
            disabled={busy}
            onChange={(event) => onChangeFallback(event.target.value)}
            data-testid="tier-fallback"
          >
            {!tierIDs.has(fallbackTier) ? (
              <option value={fallbackTier}>{fallbackTier || "—"}</option>
            ) : null}
            {tiers.map((tier) => (
              <option key={tier.id} value={tier.id}>
                {tierLabel(tier)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={t("serviceModels.tier.defaultModel")} hint={t("serviceModels.tier.defaultModelHint")}>
          <Select
            value={String(defaultModelID)}
            disabled={busy}
            onChange={(event) => onChangeDefault(Number(event.target.value))}
            data-testid="tier-default-model"
          >
            <option value="0">{t("serviceModels.tier.defaultModelNone")}</option>
            {defaultModelID !== 0 &&
            !targets.some((target) => target.provider_model_id === defaultModelID) ? (
              <option value={String(defaultModelID)}>{"#" + defaultModelID}</option>
            ) : null}
            {targets.map((target) => (
              <option key={target.id} value={String(target.provider_model_id)}>
                {labelOf(target.provider_model_id)}
              </option>
            ))}
          </Select>
        </Field>
      </div>
    </div>
  );
}
