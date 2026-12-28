import { useMutation } from "@tanstack/react-query";
import { useState } from "react";

import type { QuotaRule } from "@/api/types";
import { QuotaRuleEditor } from "@/components/QuotaRuleEditor";
import { Drawer } from "@/components/ui/Overlay";
import { Button, Field, Input, Select } from "@/components/ui/primitives";
import type { MessageKey } from "@/i18n/en";
import { useI18n } from "@/i18n";
import {
  parseQuotaRules,
  quotaPolicy,
  storedQuotaRules,
  validateQuotaRules,
  type QuotaPolicy,
  type QuotaRuleError,
  type QuotaSource,
} from "@/lib/quotaRules";

import type { SaveSummaryQuota, SummaryCopy, SummaryEntity } from "./types";

const DEFAULT_RULE: QuotaRule = { mode: "day", limit: -1 };

const RULE_ERROR_KEYS: Record<QuotaRuleError, MessageKey> = {
  empty: "user.summary.validation.empty",
  duplicateMode: "user.summary.validation.duplicateMode",
  mode: "user.summary.validation.mode",
  limit: "user.summary.validation.limit",
  softLimit: "user.summary.validation.softLimit",
  dateRange: "user.summary.validation.dateRange",
};

export function QuotaDrawer({
  entity,
  inheritedRules,
  source,
  copy,
  saveQuota,
  onClose,
  onSaved,
}: {
  entity: SummaryEntity;
  inheritedRules: QuotaRule[];
  source: QuotaSource;
  copy: Pick<SummaryCopy, "unlimitedPolicyHint">;
  saveQuota: SaveSummaryQuota;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [policy, setPolicy] = useState<QuotaPolicy>(() => quotaPolicy(entity.tokenQuotaRules));
  const [rules, setRules] = useState<QuotaRule[]>(() => parseQuotaRules(entity.tokenQuotaRules) ?? []);
  const [rpm, setRpm] = useState(entity.rpmLimit);
  const [tpm, setTpm] = useState(entity.tpmLimit);
  const [maxParallel, setMaxParallel] = useState(entity.maxParallelRequests);
  const [validationError, setValidationError] = useState<string | null>(null);

  const save = useMutation({
    mutationFn: () =>
      saveQuota({
        token_quota_rules: storedQuotaRules(policy, rules),
        rpm_limit: rpm,
        tpm_limit: tpm,
        max_parallel_requests: maxParallel,
      }),
    onSuccess: onSaved,
  });

  function changePolicy(next: QuotaPolicy) {
    if (next === "custom" && policy !== "custom") {
      if (source === "unknown") return;
      if (rules.length === 0) {
        setRules(policy === "inherit" && inheritedRules.length > 0 ? inheritedRules : [DEFAULT_RULE]);
      }
    }
    setValidationError(null);
    setPolicy(next);
  }

  function submit() {
    if (policy === "custom") {
      const error = validateQuotaRules(rules);
      if (error) {
        setValidationError(t(RULE_ERROR_KEYS[error]));
        return;
      }
    }
    if (![rpm, tpm, maxParallel].every((value) => Number.isSafeInteger(value) && value >= 0)) {
      setValidationError(t("user.summary.validation.rate"));
      return;
    }
    setValidationError(null);
    save.mutate();
  }

  return (
    <Drawer
      open
      title={t("user.summary.editQuota")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={submit} disabled={save.isPending}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field label={t("user.summary.quotaPolicy")}>
          <Select value={policy} onChange={(e) => changePolicy(e.target.value as QuotaPolicy)}>
            <option value="inherit">{t("user.summary.policy.inherit")}</option>
            <option value="custom" disabled={source === "unknown"}>
              {t("user.summary.policy.custom")}
            </option>
            <option value="unlimited">{t("user.summary.policy.unlimited")}</option>
          </Select>
        </Field>
        {source === "unknown" ? (
          <p role="status" className="text-xs text-amber-700">
            {t("user.summary.inheritedUnavailable")}
          </p>
        ) : null}
        {policy === "inherit" ? (
          <p className="text-xs text-slate-500">{t("user.summary.policy.inheritHint")}</p>
        ) : null}
        {policy === "unlimited" ? (
          <p className="text-xs text-slate-500">{copy.unlimitedPolicyHint}</p>
        ) : null}
        {policy === "custom" ? (
          <div>
            <div className="mb-1 text-sm font-medium text-slate-700">{t("user.summary.rules")}</div>
            <QuotaRuleEditor
              detailed
              emptyHint={t("user.summary.validation.empty")}
              value={rules.length === 0 ? "" : JSON.stringify(rules)}
              onChange={(next) => {
                setRules(parseQuotaRules(next) ?? []);
                setValidationError(null);
              }}
            />
            <p className="mt-1 text-xs text-slate-500">{t("user.summary.quotaCustomHint")}</p>
          </div>
        ) : null}
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label={t("user.summary.rpm")}>
            <Input type="number" min={0} step={1} value={rpm} onChange={(e) => setRpm(Number(e.target.value))} />
          </Field>
          <Field label={t("user.summary.tpm")}>
            <Input type="number" min={0} step={1} value={tpm} onChange={(e) => setTpm(Number(e.target.value))} />
          </Field>
          <Field label={t("user.summary.maxParallel")}>
            <Input
              type="number"
              min={0}
              step={1}
              value={maxParallel}
              onChange={(e) => setMaxParallel(Number(e.target.value))}
            />
          </Field>
        </div>
        {validationError ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {validationError}
          </p>
        ) : null}
        {save.error ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {save.error.message}
          </p>
        ) : null}
      </div>
    </Drawer>
  );
}