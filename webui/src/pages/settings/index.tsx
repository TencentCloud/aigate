import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";

import type { QuotaUnit, Settings } from "@/api/types";
import { AgentUASamplesTable } from "@/components/AgentUASamplesTable";
import { AgentUARulesEditor } from "@/components/AgentUARulesEditor";
import { QuotaRuleEditor } from "@/components/QuotaRuleEditor";
import { QueryError } from "@/components/ui/QueryError";
import { useToast } from "@/components/ui/Toast";
import { Button, Field, Input, PageHeader, Select, Spinner, Switch } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { useOptionalAuth } from "@/lib/auth";

// CURRENCY_OPTIONS 是常见 ISO 4217 结算币种选项。
const CURRENCY_OPTIONS = ["CNY", "USD", "HKD", "EUR", "GBP", "JPY", "SGD", "AUD", "CAD", "KRW"];

// settingsUpdatePayload 对齐 PUT /admin/settings：不回传只读的 smtp_password_set。
type SettingsUpdatePayload = Omit<Settings, "smtp_password_set"> & { smtp_password?: string };

// settingsPayload 仅在输入了新密码时带上 smtp_password，留空表示保持原密码不变。
function settingsPayload(form: Settings, smtpPassword: string): SettingsUpdatePayload {
  const payload: SettingsUpdatePayload = { ...form };
  delete (payload as Partial<Settings>).smtp_password_set;
  if (smtpPassword !== "") payload.smtp_password = smtpPassword;
  return payload;
}

export function SettingsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const me = useOptionalAuth();
  const query = useQuery({ queryKey: ["settings"], queryFn: () => api<Settings>("/admin/settings") });
  const [form, setForm] = useState<Settings | null>(null);
  const [smtpPassword, setSmtpPassword] = useState("");
  const [testEmailTo, setTestEmailTo] = useState("");
  const [sendingTestEmail, setSendingTestEmail] = useState(false);

  useEffect(() => {
    if (query.data) setForm(query.data);
  }, [query.data]);

  // 保存规则后同时失效观察列表查询，让实时分类结果随新规则刷新。
  const save = useApiMutation([["settings"], ["agent-ua-samples"]], (next: SettingsUpdatePayload) =>
    api<Settings>("/admin/settings", { method: "PUT", body: JSON.stringify(next) }), {
    onSuccess: (data) => {
      setForm(data);
      setSmtpPassword("");
      toast(t("common.saved"), "success");
    },
  });

  async function sendTestEmail() {
    if (sendingTestEmail) return;
    setSendingTestEmail(true);
    try {
      await api("/admin/settings/test-email", {
        method: "POST",
        body: JSON.stringify({ to: testEmailTo }),
      });
      toast(t("settings.testEmailSent"), "success");
    } catch (err) {
      const message = err instanceof Error && err.message ? err.message : "";
      toast(message ? `${t("settings.testEmailFailed")}: ${message}` : t("settings.testEmailFailed"));
    } finally {
      setSendingTestEmail(false);
    }
  }

  // 失败必须先于 loading 判断，否则 form 永远为 null，页面会一直转圈。
  if (query.isError) return <QueryError error={query.error} onRetry={() => void query.refetch()} />;
  if (!form) return <Spinner label={t("common.loading")} />;

  const set = <K extends keyof Settings>(key: K, value: Settings[K]) => setForm((f) => (f ? { ...f, [key]: value } : f));

  return (
    <section className="max-w-6xl">
      <PageHeader title={t("settings.title")} />
      <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
        <div className="mb-2 text-sm font-medium text-slate-700">{t("settings.scope")}</div>
        <Select value={form.global_quota_scope} onChange={(e) => set("global_quota_scope", e.target.value)}>
          <option value="site">{t("settings.scope.site")}</option>
          <option value="group">{t("settings.scope.group")}</option>
        </Select>
      </div>
      <div className="mt-4 space-y-4 rounded-2xl border border-line bg-surface p-5 shadow-card">
        <Field label={t("settings.quotaUnit")} hint={t("settings.quotaUnitHint")}>
          <Select
            value={form.quota_unit}
            onChange={(e) => set("quota_unit", e.target.value as QuotaUnit)}
            data-testid="settings-quota-unit"
          >
            <option value="token">{t("quota.unit.token")}</option>
            <option value="cost">{t("quota.unit.cost")}</option>
          </Select>
        </Field>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("settings.defaultQuota")}</div>
          <QuotaRuleEditor
            value={form.default_token_quota_rules}
            unit={form.quota_unit}
            onChange={(next) => set("default_token_quota_rules", next)}
          />
        </div>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("settings.globalQuota")}</div>
          <QuotaRuleEditor
            value={form.global_token_quota_rules}
            unit={form.quota_unit}
            onChange={(next) => set("global_token_quota_rules", next)}
          />
        </div>
        <Field label={t("settings.platformCurrency")} hint={t("settings.platformCurrencyHint")}>
          <Select
            value={form.platform_currency}
            onChange={(e) => set("platform_currency", e.target.value)}
            data-testid="settings-platform-currency"
          >
            {CURRENCY_OPTIONS.map((code) => (
              <option key={code} value={code}>
                {code}
              </option>
            ))}
            {/* 已配置但不常见的币种也要能显示并保存回去，否则一改别处就被压成默认值。 */}
            {CURRENCY_OPTIONS.includes(form.platform_currency) ? null : (
              <option value={form.platform_currency}>{form.platform_currency}</option>
            )}
          </Select>
        </Field>
        <Field label={t("settings.userKeyLimit")}>
          <Input
            type="number"
            min={0}
            value={form.user_key_limit}
            onChange={(e) => set("user_key_limit", Number(e.target.value))}
          />
        </Field>
      </div>
      <div className="mt-4 space-y-4 rounded-2xl border border-line bg-surface p-5 shadow-card">
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("settings.costAlert")}</div>
          <p className="text-xs leading-relaxed text-slate-500">{t("settings.costAlertHint")}</p>
        </div>
        <Field label={t("settings.costAlertEnabled")}>
          <Switch
            checked={form.cost_alert_enabled}
            onChange={(e) => set("cost_alert_enabled", e.target.checked)}
            data-testid="settings-cost-alert-enabled"
          />
        </Field>
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label={t("settings.costBurnThreshold")}>
            <Input
              type="number"
              min={1}
              max={100}
              step={1}
              value={form.cost_burn_threshold_percent}
              onChange={(e) => set("cost_burn_threshold_percent", Number(e.target.value))}
              data-testid="settings-cost-burn-threshold-percent"
            />
          </Field>
          <Field label={t("settings.costSpikeMultiplier")}>
            <Input
              type="number"
              min={1}
              max={1000}
              step="any"
              value={form.cost_spike_multiplier}
              onChange={(e) => set("cost_spike_multiplier", Number(e.target.value))}
              data-testid="settings-cost-spike-multiplier"
            />
          </Field>
          <Field label={t("settings.costSpikeMinAmount")}>
            <Input
              type="number"
              min={0}
              step={1}
              value={form.cost_spike_min_amount}
              onChange={(e) => set("cost_spike_min_amount", Number(e.target.value))}
              data-testid="settings-cost-spike-min-amount"
            />
          </Field>
        </div>
      </div>
      <div className="mt-4 rounded-2xl border border-line bg-surface p-5 shadow-card">
        <div className="mb-1 text-sm font-medium text-slate-700">{t("settings.agentUARules")}</div>
        <p className="mb-3 text-xs leading-relaxed text-slate-500">{t("settings.agentUARulesHint")}</p>
        <AgentUARulesEditor
          value={form.agent_ua_rules}
          onChange={(next) => set("agent_ua_rules", next)}
        />
      </div>
      <AgentUASamplesTable />
      <div className="mt-4 space-y-4 rounded-2xl border border-line bg-surface p-5 shadow-card">
        <div className="text-sm font-medium text-slate-700">{t("settings.emailSection")}</div>
        <Field label={t("settings.smtpHost")}>
          <Input
            value={form.smtp_host}
            onChange={(e) => set("smtp_host", e.target.value)}
            data-testid="settings-smtp-host"
          />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t("settings.smtpPort")}>
            <Input
              type="number"
              min={0}
              value={form.smtp_port}
              onChange={(e) => set("smtp_port", Number(e.target.value))}
              data-testid="settings-smtp-port"
            />
          </Field>
          <Field label={t("settings.smtpSecurity")}>
            <Select
              value={form.smtp_security}
              onChange={(e) => set("smtp_security", e.target.value)}
              data-testid="settings-smtp-security"
            >
              <option value="starttls">starttls</option>
              <option value="tls">tls</option>
              <option value="none">none</option>
            </Select>
          </Field>
        </div>
        <Field label={t("settings.smtpUsername")}>
          <Input
            value={form.smtp_username}
            onChange={(e) => set("smtp_username", e.target.value)}
            data-testid="settings-smtp-username"
          />
        </Field>
        <Field
          label={t("settings.smtpPassword")}
          hint={form.smtp_password_set ? t("settings.smtpPasswordHint") : undefined}
        >
          <Input
            type="password"
            value={smtpPassword}
            placeholder={t("settings.smtpPasswordHint")}
            onChange={(e) => setSmtpPassword(e.target.value)}
            data-testid="settings-smtp-password"
          />
        </Field>
        <Field label={t("settings.smtpFrom")}>
          <Input
            type="email"
            value={form.smtp_from}
            onChange={(e) => set("smtp_from", e.target.value)}
            data-testid="settings-smtp-from"
          />
        </Field>
        <Field label={t("settings.publicBaseUrl")} hint={t("settings.publicBaseUrlHint")}>
          <Input
            value={form.public_base_url}
            onChange={(e) => set("public_base_url", e.target.value)}
            data-testid="settings-public-base-url"
          />
        </Field>
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-[220px] flex-1">
            <Field label={t("settings.testEmailTo")}>
              <Input
                type="email"
                value={testEmailTo}
                placeholder={me?.email ?? ""}
                onChange={(e) => setTestEmailTo(e.target.value)}
                data-testid="settings-test-email-to"
              />
            </Field>
          </div>
          <Button
            variant="secondary"
            onClick={() => void sendTestEmail()}
            disabled={sendingTestEmail}
            data-testid="settings-send-test-email"
          >
            {t("settings.sendTestEmail")}
          </Button>
        </div>
      </div>
      <div
        className="sticky bottom-0 z-10 mt-6 flex flex-wrap items-center justify-end gap-2 rounded-2xl border border-line bg-surface p-3 shadow-lg"
        data-testid="settings-actions"
      >
        <Button
          variant="secondary"
          onClick={() => {
            setForm(query.data ?? form);
            setSmtpPassword("");
          }}
          disabled={save.isPending}
        >
          {t("common.cancel")}
        </Button>
        <Button
          onClick={() => save.mutate(settingsPayload(form, smtpPassword))}
          disabled={save.isPending}
        >
          {t("common.save")}
        </Button>
      </div>
    </section>
  );
}
