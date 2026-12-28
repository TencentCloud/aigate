import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";

import type {
  ApiKey,
  BudgetUsageOverview,
  Project,
  QuotaRuleUsage,
  Settings,
  User,
  UserGroup,
} from "@/api/types";
import { QuotaRuleEditor } from "@/components/QuotaRuleEditor";
import { Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Button, Field, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { Table, type Column } from "@/components/ui/Table";
import { useApiMutation } from "@/hooks/useApiMutation";
import type { MessageKey } from "@/i18n/en";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { parseQuotaRules } from "@/lib/quotaRules";

import { RuleUsageList } from "../summary/RuleUsageList";

type BudgetTab = "global" | "groups" | "users" | "keys";

const TABS: { key: BudgetTab; label: MessageKey }[] = [
  { key: "global", label: "budget.tabs.global" },
  { key: "groups", label: "budget.tabs.groups" },
  { key: "users", label: "budget.tabs.users" },
  { key: "keys", label: "budget.tabs.keys" },
];

// 保存成功后统一失效预算与实体列表缓存，表格中的用量与限额即时刷新。
const BUDGET_QUERY_KEYS: unknown[][] = [["settings"], ["usage-budgets"], ["groups"], ["users"], ["keys"]];

interface GlobalBudgetForm {
  rules: string;
  rpm: number;
  tpm: number;
  maxParallel: number;
}

type BudgetTarget =
  | { kind: "group"; group: UserGroup }
  | { kind: "user"; user: User }
  | { kind: "key"; key: ApiKey };

/** BudgetUsagePage 汇总全局、用户组、用户与 Key 四层预算规则及窗口用量。 */
export function BudgetUsagePage() {
  const { t } = useI18n();

  const budgets = useQuery({
    queryKey: ["usage-budgets"],
    queryFn: () => api<BudgetUsageOverview>("/admin/usage/budgets"),
  });
  const settings = useQuery({ queryKey: ["settings"], queryFn: () => api<Settings>("/admin/settings") });
  const groups = useQuery({
    queryKey: ["groups"],
    queryFn: () => api<{ user_groups: UserGroup[] }>("/admin/user-groups"),
  });
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<{ users: User[] }>("/admin/users") });
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: Project[] }>("/admin/projects"),
  });
  const keys = useQuery({ queryKey: ["keys"], queryFn: () => api<{ keys: ApiKey[] }>("/admin/keys") });

  const queries = [budgets, settings, groups, users, projects, keys];
  const failed = queries.find((query) => query.isError);

  if (failed) {
    return (
      <section>
        <PageHeader title={t("budget.title")} />
        <QueryError
          error={failed.error}
          onRetry={() => {
            queries.forEach((query) => {
              if (query.isError) void query.refetch();
            });
          }}
        />
      </section>
    );
  }

  if (queries.some((query) => query.isLoading)) {
    return (
      <section>
        <PageHeader title={t("budget.title")} />
        <Spinner label={t("common.loading")} />
      </section>
    );
  }

  if (
    !budgets.data ||
    !settings.data ||
    !groups.data ||
    !users.data ||
    !projects.data ||
    !keys.data
  ) {
    return (
      <section>
        <PageHeader title={t("budget.title")} />
        <Spinner label={t("common.loading")} />
      </section>
    );
  }

  return (
    <BudgetContent
      settings={settings.data}
      overview={budgets.data}
      groups={groups.data.user_groups ?? []}
      users={users.data.users ?? []}
      projects={projects.data.projects ?? []}
      keys={keys.data.keys ?? []}
    />
  );
}

function BudgetContent({
  settings,
  overview,
  groups,
  users,
  projects,
  keys,
}: {
  settings: Settings;
  overview: BudgetUsageOverview;
  groups: UserGroup[];
  users: User[];
  projects: Project[];
  keys: ApiKey[];
}) {
  const { t } = useI18n();
  const [tab, setTab] = useState<BudgetTab>("global");
  const [editing, setEditing] = useState<BudgetTarget | null>(null);
  const [globalForm, setGlobalForm] = useState<GlobalBudgetForm>({
    rules: settings.global_token_quota_rules,
    rpm: settings.global_rpm_limit,
    tpm: settings.global_tpm_limit,
    maxParallel: settings.global_max_parallel_requests,
  });
  const currency = settings.platform_currency;

  const globalSave = useApiMutation<unknown, GlobalBudgetForm>(
    BUDGET_QUERY_KEYS,
    (form) =>
      api("/admin/settings", {
        method: "PUT",
        body: JSON.stringify({
          global_token_quota_rules: form.rules,
          global_rpm_limit: form.rpm,
          global_tpm_limit: form.tpm,
          global_max_parallel_requests: form.maxParallel,
        }),
      }),
    { successKey: "common.saved" },
  );

  const groupUsages = new Map<number, QuotaRuleUsage[]>();
  overview.groups.forEach((group) => groupUsages.set(group.group_id, group.usages));
  const userUsages = new Map<number, QuotaRuleUsage[]>();
  overview.users.forEach((user) => userUsages.set(user.user_id, user.usages));
  const keyUsages = new Map<number, QuotaRuleUsage[]>();
  overview.keys.forEach((key) => keyUsages.set(key.api_key_id, key.usages));

  const ownerNames = new Map<number, string>();
  users.forEach((user) => ownerNames.set(user.id, user.username));
  projects.forEach((project) => ownerNames.set(project.id, `${project.name} (${t("project.tag")})`));

  return (
    <section>
      <PageHeader title={t("budget.title")} />
      <p className="mb-3 text-xs text-slate-500">{t("budget.hint")}</p>

      <div role="tablist" aria-label={t("budget.title")} className="mb-3 flex gap-2 overflow-x-auto border-b border-line">
        {TABS.map((item) => (
          <button
            key={item.key}
            type="button"
            role="tab"
            id={"budget-tab-" + item.key}
            aria-selected={tab === item.key}
            aria-controls={"budget-panel-" + item.key}
            className={
              "whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium " +
              (tab === item.key
                ? "border-blue-600 text-blue-700"
                : "border-transparent text-slate-500 hover:text-slate-700")
            }
            onClick={() => setTab(item.key)}
          >
            {t(item.label)}
          </button>
        ))}
      </div>

      <div role="tabpanel" id={"budget-panel-" + tab} aria-labelledby={"budget-tab-" + tab}>
        {tab === "global" ? (
          <div className="space-y-4">
            <div className="rounded-xl border border-line bg-surface p-4">
              <h2 className="mb-3 text-sm font-medium text-slate-700">{t("budget.globalRules")}</h2>
              <QuotaRuleEditor
                detailed
                value={globalForm.rules}
                onChange={(rules) => setGlobalForm((form) => (form ? { ...form, rules } : form))}
              />
              <div className="mt-4 border-t border-line pt-3">
                <BudgetRules
                  raw={settings.global_token_quota_rules}
                  usages={overview.global}
                  currency={currency}
                />
              </div>
            </div>

            <div className="rounded-xl border border-line bg-surface p-4">
              <h2 className="mb-3 text-sm font-medium text-slate-700">{t("budget.globalLimits")}</h2>
              <div className="grid gap-3 sm:grid-cols-3">
                <Field label={t("user.summary.rpm")}>
                  <Input
                    type="number"
                    min={0}
                    step={1}
                    value={globalForm.rpm}
                    onChange={(e) => setGlobalForm((form) => (form ? { ...form, rpm: Number(e.target.value) } : form))}
                  />
                </Field>
                <Field label={t("user.summary.tpm")}>
                  <Input
                    type="number"
                    min={0}
                    step={1}
                    value={globalForm.tpm}
                    onChange={(e) => setGlobalForm((form) => (form ? { ...form, tpm: Number(e.target.value) } : form))}
                  />
                </Field>
                <Field label={t("user.summary.maxParallel")}>
                  <Input
                    type="number"
                    min={0}
                    step={1}
                    value={globalForm.maxParallel}
                    onChange={(e) =>
                      setGlobalForm((form) => (form ? { ...form, maxParallel: Number(e.target.value) } : form))
                    }
                  />
                </Field>
              </div>
              {globalSave.error ? (
                <p role="alert" className="mt-3 text-sm text-red-600 dark:text-red-400">
                  {globalSave.error.message}
                </p>
              ) : null}
              <div className="mt-3 flex justify-end">
                <Button onClick={() => globalSave.mutate(globalForm)} disabled={globalSave.isPending}>
                  {t("common.save")}
                </Button>
              </div>
            </div>
          </div>
        ) : tab === "groups" ? (
          <BudgetTable
            headerName={t("group.name")}
            rows={groups}
            rowKey={(group) => group.id}
            renderName={(group) => group.name}
            renderRules={(group) => (
              <BudgetRules
                raw={group.global_token_quota_rules}
                usages={groupUsages.get(group.id) ?? []}
                currency={currency}
              />
            )}
            renderMember={(group) => (
              <span className="break-all text-xs text-slate-600">
                {group.token_quota_rules.trim() ? group.token_quota_rules : "—"}
              </span>
            )}
            renderLimits={(group) => limitsText(group.rpm_limit, group.tpm_limit, group.max_parallel_requests, t)}
            onEdit={(group) => setEditing({ kind: "group", group })}
          />
        ) : tab === "users" ? (
          <BudgetTable
            headerName={t("user.username")}
            rows={users}
            rowKey={(user) => user.id}
            renderName={(user) => user.username}
            renderRules={(user) => (
              <BudgetRules
                raw={user.token_quota_rules}
                usages={userUsages.get(user.id) ?? []}
                currency={currency}
                emptyText={t("budget.noExplicitRules")}
              />
            )}
            renderLimits={(user) => limitsText(user.rpm_limit, user.tpm_limit, user.max_parallel_requests, t)}
            onEdit={(user) => setEditing({ kind: "user", user })}
          />
        ) : (
          <BudgetTable
            headerName={t("key.name")}
            rows={keys}
            rowKey={(key) => key.id}
            renderName={(key) => key.name}
            renderOwner={(key) => ownerNames.get(key.user_id) ?? "#" + key.user_id}
            renderRules={(key) => (
              <BudgetRules raw={key.token_quota_rules} usages={keyUsages.get(key.id) ?? []} currency={currency} />
            )}
            renderLimits={(key) => limitsText(key.rpm_limit, key.tpm_limit, key.max_parallel_requests, t)}
            onEdit={(key) => setEditing({ kind: "key", key })}
          />
        )}
      </div>

      {editing ? (
        <EditBudgetDrawer
          key={editing.kind === "group" ? `group-${editing.group.id}` : editing.kind === "user" ? `user-${editing.user.id}` : `key-${editing.key.id}`}
          target={editing}
          onClose={() => setEditing(null)}
        />
      ) : null}
    </section>
  );
}

function BudgetTable<T>({
  headerName,
  rows,
  rowKey,
  renderName,
  renderOwner,
  renderRules,
  renderMember,
  renderLimits,
  onEdit,
}: {
  headerName: string;
  rows: T[];
  rowKey: (row: T) => string | number;
  renderName: (row: T) => string;
  renderOwner?: (row: T) => string;
  renderRules: (row: T) => ReactNode;
  renderMember?: (row: T) => ReactNode;
  renderLimits: (row: T) => string;
  onEdit: (row: T) => void;
}) {
  const { t } = useI18n();
  const columns: Column<T>[] = [
    { key: "name", header: headerName, render: (row) => <span className="font-medium">{renderName(row)}</span> },
  ];
  if (renderOwner) columns.push({ key: "owner", header: t("budget.owner"), render: renderOwner });
  columns.push({ key: "rules", header: t("budget.rules"), render: renderRules });
  if (renderMember) columns.push({ key: "member", header: t("budget.memberRules"), render: renderMember });
  columns.push(
    { key: "limits", header: t("group.limits"), className: "text-xs text-slate-600", render: renderLimits },
    {
      key: "actions",
      header: t("common.actions"),
      render: (row) => (
        <Button variant="ghost" onClick={() => onEdit(row)}>
          {t("budget.edit")}
        </Button>
      ),
    },
  );
  return (
    <Table
      columns={columns}
      rows={rows}
      rowKey={rowKey}
      empty={<p className="text-sm text-slate-500">{t("common.empty")}</p>}
    />
  );
}

function BudgetRules({
  raw,
  usages,
  currency,
  emptyText,
}: {
  raw: string;
  usages: QuotaRuleUsage[];
  currency: string;
  emptyText?: string;
}) {
  const { t } = useI18n();
  if (raw.trim() === "") {
    return <p className="text-sm text-slate-500">{emptyText ?? t("budget.noRules")}</p>;
  }
  const rules = parseQuotaRules(raw);
  if (rules === null) {
    return <p className="text-sm text-slate-500">{t("budget.invalidRules")}</p>;
  }
  if (rules.length === 0) {
    return <p className="text-sm text-slate-500">{t("budget.unlimited")}</p>;
  }
  return <RuleUsageList rules={rules} usages={usages} currency={currency} />;
}

function limitsText(rpm: number, tpm: number, maxParallel: number, t: ReturnType<typeof useI18n>["t"]): string {
  const rateText = (value: number) => (value === 0 ? t("user.summary.unlimited") : String(value));
  return [
    t("user.summary.rpm") + " " + rateText(rpm),
    t("user.summary.tpm") + " " + rateText(tpm),
    t("user.summary.maxParallel") + " " + rateText(maxParallel),
  ].join(" · ");
}

function EditBudgetDrawer({
  target,
  onClose,
}: {
  target: BudgetTarget;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const group = target.kind === "group" ? target.group : null;
  const [sharedRules, setSharedRules] = useState(group?.global_token_quota_rules ?? "");
  const [ownRules, setOwnRules] = useState(
    target.kind === "group"
      ? target.group.token_quota_rules
      : target.kind === "user"
        ? target.user.token_quota_rules
        : target.key.token_quota_rules,
  );
  const [rpm, setRpm] = useState(
    target.kind === "group" ? target.group.rpm_limit : target.kind === "user" ? target.user.rpm_limit : target.key.rpm_limit,
  );
  const [tpm, setTpm] = useState(
    target.kind === "group" ? target.group.tpm_limit : target.kind === "user" ? target.user.tpm_limit : target.key.tpm_limit,
  );
  const [maxParallel, setMaxParallel] = useState(
    target.kind === "group"
      ? target.group.max_parallel_requests
      : target.kind === "user"
        ? target.user.max_parallel_requests
        : target.key.max_parallel_requests,
  );

  const save = useApiMutation<unknown, { path: string; body: Record<string, unknown> }>(
    BUDGET_QUERY_KEYS,
    ({ path, body }) => api(path, { method: "PUT", body: JSON.stringify(body) }),
    { successKey: "common.saved", onSuccess: onClose },
  );

  function submit() {
    if (target.kind === "group") {
      save.mutate({
        path: "/admin/user-groups/" + target.group.id,
        body: {
          global_token_quota_rules: sharedRules,
          token_quota_rules: ownRules,
          rpm_limit: rpm,
          tpm_limit: tpm,
          max_parallel_requests: maxParallel,
        },
      });
      return;
    }
    const id = target.kind === "user" ? target.user.id : target.key.id;
    save.mutate({
      path: target.kind === "user" ? "/admin/users/" + id : "/admin/keys/" + id,
      body: {
        token_quota_rules: ownRules,
        rpm_limit: rpm,
        tpm_limit: tpm,
        max_parallel_requests: maxParallel,
      },
    });
  }

  return (
    <Drawer
      open
      title={t("budget.editTitle")}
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
        {group ? (
          <div>
            <div className="mb-1 text-sm font-medium text-slate-700">{t("budget.rules")}</div>
            <QuotaRuleEditor detailed value={sharedRules} onChange={setSharedRules} />
          </div>
        ) : null}
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">
            {group ? t("budget.memberRules") : t("budget.rules")}
          </div>
          <QuotaRuleEditor detailed value={ownRules} onChange={setOwnRules} />
        </div>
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
        {group ? <p className="text-xs text-slate-500">{t("budget.groupHint")}</p> : null}
        {save.error ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {save.error.message}
          </p>
        ) : null}
      </div>
    </Drawer>
  );
}
