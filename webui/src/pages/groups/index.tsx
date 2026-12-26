import { useQuery } from "@tanstack/react-query";
import { useMemo, useState, type ReactNode } from "react";
import { Link } from "react-router-dom";

import type {
  GroupAdmin,
  GroupInput,
  GroupTreeResponse,
  GroupUsageMetrics,
  Project,
  ServiceModel,
  Settings,
  User,
  UserGroup,
} from "@/api/types";
import { useMe } from "@/components/MeContext";
import { ModelScopeField } from "@/components/ModelScopeField";
import { QuotaRuleEditor } from "@/components/QuotaRuleEditor";
import { ConfirmDialog, Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Button, EmptyState, Field, Input, PageHeader, Select, Spinner } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { useOptionalAuth } from "@/lib/auth";
import { formatNanosCompact, formatNumber, todayISO } from "@/lib/format";

type GroupNode = {
  group: UserGroup;
  depth: number;
  children: GroupNode[];
};

/** buildGroupTree 按 parent_group_id 建树；悬空父分组兜底为根，纯环路每节点只渲染一次。 */
function buildGroupTree(groups: UserGroup[]): GroupNode[] {
  const byId = new Map<number, UserGroup>();
  for (const g of groups) {
    if (!byId.has(g.id)) byId.set(g.id, g);
  }
  const childrenOf = new Map<number, UserGroup[]>();
  const roots: UserGroup[] = [];
  for (const g of byId.values()) {
    const parentId = g.parent_group_id;
    if (parentId && parentId !== g.id && byId.has(parentId)) {
      const siblings = childrenOf.get(parentId) ?? [];
      siblings.push(g);
      childrenOf.set(parentId, siblings);
    } else {
      roots.push(g);
    }
  }
  const emitted = new Set<number>();
  const walk = (g: UserGroup, depth: number): GroupNode => {
    emitted.add(g.id);
    const children: GroupNode[] = [];
    for (const child of childrenOf.get(g.id) ?? []) {
      if (!emitted.has(child.id)) children.push(walk(child, depth + 1));
    }
    return { group: g, depth, children };
  };
  const result: GroupNode[] = [];
  for (const root of roots) {
    if (!emitted.has(root.id)) result.push(walk(root, 0));
  }
  for (const g of byId.values()) {
    if (!emitted.has(g.id)) result.push(walk(g, 0));
  }
  return result;
}

/** excludedGroupIds 返回自身及其全部后代，用作编辑时的父分组禁选项。 */
function excludedGroupIds(groups: UserGroup[], selfId: number): Set<number> {
  const blocked = new Set<number>([selfId]);
  let grew = true;
  while (grew) {
    grew = false;
    for (const g of groups) {
      if (!blocked.has(g.id) && blocked.has(g.parent_group_id)) {
        blocked.add(g.id);
        grew = true;
      }
    }
  }
  return blocked;
}

/** parseNullableNumber 把覆盖输入转成请求值：空串表示继承（null），否则取数值。 */
function parseNullableNumber(value: string): number | null {
  if (value.trim() === "") return null;
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : null;
}

export function GroupsPage() {
  const { t } = useI18n();
  const me = useMe();
  const auth = useOptionalAuth();
  const isAdmin = me?.role === "admin";
  // 成本告警覆盖仅管理员可改；角色未知（如脱离 Provider 的组件测试）时仍渲染。
  const authRole = auth?.role ?? me?.role;
  const canEditCostOverride = authRole === undefined || authRole === "admin";
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<UserGroup | null>(null);
  const [adminsFor, setAdminsFor] = useState<UserGroup | null>(null);
  const [membersFor, setMembersFor] = useState<UserGroup | null>(null);
  const [deleting, setDeleting] = useState<UserGroup | null>(null);
  const [expanded, setExpanded] = useState<Set<number>>(new Set());

  const start = todayISO(-6);
  const end = todayISO();
  const list = useQuery({ queryKey: ["groups"], queryFn: () => api<{ user_groups: UserGroup[] }>("/admin/user-groups") });
  const usage = useQuery({
    queryKey: ["group-tree", start, end],
    queryFn: () => api<GroupTreeResponse>("/admin/usage/group-tree?start=" + start + "&end=" + end),
    enabled: isAdmin,
  });
  const users = useQuery({ queryKey: ["users"], queryFn: () => api<{ users: User[] }>("/admin/users") });
  const projects = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: Project[] }>("/admin/projects"),
  });
  const serviceModels = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
  });
  const models = serviceModels.data?.service_models ?? [];
  const remove = useApiMutation([["groups"], ["group-tree"]], (id: number) => api("/admin/user-groups/" + id, { method: "DELETE" }), {
    onSuccess: () => setDeleting(null),
  });

  const groups = list.data?.user_groups ?? [];
  const tree = useMemo(() => buildGroupTree(groups), [groups]);

  const subtreeById = new Map<number, GroupUsageMetrics>();
  (usage.data?.groups ?? []).forEach((g) => subtreeById.set(g.id, g.subtree));
  const currency = usage.data?.platform_currency ?? "";

  const membersByGroup = new Map<number, string[]>();
  const addMember = (groupId: number, name: string) => {
    const names = membersByGroup.get(groupId) ?? [];
    names.push(name);
    membersByGroup.set(groupId, names);
  };
  (users.data?.users ?? []).forEach((u) => addMember(u.group_id, u.username));
  (projects.data?.projects ?? []).forEach((p) => addMember(p.group_id, p.name));

  const toggle = (id: number) =>
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  const renderRows = (nodes: GroupNode[]): ReactNode[] =>
    nodes.flatMap((node) => {
      const g = node.group;
      const open = expanded.has(g.id);
      const subtree = subtreeById.get(g.id);
      const names = membersByGroup.get(g.id) ?? [];
      const expandable = node.children.length > 0 || names.length > 0;
      const limits = [
        g.rpm_limit > 0 ? t("key.rpm") + " " + formatNumber(g.rpm_limit) : null,
        g.tpm_limit > 0 ? t("key.tpm") + " " + formatNumber(g.tpm_limit) : null,
        g.max_parallel_requests > 0 ? t("group.parallel") + " " + formatNumber(g.max_parallel_requests) : null,
      ]
        .filter((part): part is string => part !== null)
        .join(" · ");
      const rows: ReactNode[] = [
        <tr key={"group-" + g.id} className="transition-colors hover:bg-surface-hover">
          <td className="px-4 py-2.5 align-middle">
            <div className="flex items-center gap-1" style={{ paddingLeft: node.depth * 16 }}>
              {expandable ? (
                <button
                  type="button"
                  aria-label={open ? t("common.collapse") : t("common.expand")}
                  aria-expanded={open}
                  onClick={() => toggle(g.id)}
                  className="inline-flex h-5 w-5 items-center justify-center rounded text-slate-500 hover:bg-surface-hover"
                >
                  {open ? "▾" : "▸"}
                </button>
              ) : (
                <span className="inline-block h-5 w-5" aria-hidden="true" />
              )}
              <Link className="text-sm font-medium text-blue-600 dark:text-blue-300 hover:underline" to={`/groups/${g.id}`}>
                {g.name}
              </Link>
            </div>
          </td>
          <td className="px-4 py-2.5 align-middle">{g.token_quota_rules || "—"}</td>
          <td className="px-4 py-2.5 align-middle">{g.global_token_quota_rules || "—"}</td>
          {isAdmin ? (
            <>
              <td className="px-4 py-2.5 align-middle tabular-nums">
                {subtree ? formatNumber(subtree.total_tokens) : "—"}
              </td>
              <td className="px-4 py-2.5 align-middle tabular-nums">
                {subtree ? formatNanosCompact(subtree.cost_platform_nanos, currency) : "—"}
              </td>
            </>
          ) : null}
          <td className="px-4 py-2.5 align-middle tabular-nums">{limits || "—"}</td>
          <td className="px-4 py-2.5 align-middle">
            <div className="flex flex-wrap gap-1">
              <Button variant="ghost" onClick={() => setEditing(g)}>
                {t("common.edit")}
              </Button>
              <Button variant="ghost" onClick={() => setMembersFor(g)}>
                {t("group.membersButton")}
              </Button>
              {isAdmin ? (
                <Button variant="ghost" onClick={() => setAdminsFor(g)}>
                  {t("group.adminsButton")}
                </Button>
              ) : null}
              {isAdmin ? (
                <Button variant="danger-ghost" onClick={() => setDeleting(g)}>
                  {t("common.delete")}
                </Button>
              ) : null}
            </div>
          </td>
        </tr>,
      ];
      if (open) {
        rows.push(...renderRows(node.children));
        if (names.length > 0) {
          rows.push(
            <tr key={"members-" + g.id} className="bg-surface-muted/40">
              <td colSpan={isAdmin ? 7 : 5} className="px-4 py-2 align-middle text-xs">
                <div className="flex flex-wrap items-center gap-2" style={{ paddingLeft: (node.depth + 1) * 16 }}>
                  <span className="font-medium text-slate-500">{t("group.members")}</span>
                  {names.map((name, index) => (
                    <span key={name + "-" + index} className="rounded-full bg-surface px-2 py-0.5 text-slate-700">
                      {name}
                    </span>
                  ))}
                </div>
              </td>
            </tr>,
          );
        }
      }
      return rows;
    });

  return (
    <section>
      <PageHeader
        title={t("group.title")}
        actions={isAdmin ? <Button onClick={() => setCreating(true)}>{t("group.new")}</Button> : undefined}
      />
      {usage.isError ? (
        <div className="mb-3">
          <QueryError error={usage.error} onRetry={() => void usage.refetch()} />
        </div>
      ) : null}
      {remove.error ? (
        <p role="alert" data-testid="group-delete-error" className="mb-3 text-sm text-red-600 dark:text-red-400">
          {remove.error.message}
        </p>
      ) : null}
      {list.isError ? (
        <QueryError error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : groups.length === 0 ? (
        <EmptyState title={t("group.emptyTitle")} />
      ) : (
        <div className="overflow-x-auto rounded-2xl border border-line bg-surface shadow-card">
          <table className="min-w-full divide-y divide-line text-sm">
            <thead className="bg-surface-muted text-left text-[11px] font-semibold uppercase tracking-wide text-slate-500">
              <tr>
                <th scope="col" className="px-4 py-2.5">{t("group.name")}</th>
                <th scope="col" className="px-4 py-2.5">{t("group.quota")}</th>
                <th scope="col" className="px-4 py-2.5">{t("group.globalQuota")}</th>
                {isAdmin ? <th scope="col" className="px-4 py-2.5">{t("group.subtreeTokens")}</th> : null}
                {isAdmin ? <th scope="col" className="px-4 py-2.5">{t("group.subtreeCost")}</th> : null}
                <th scope="col" className="px-4 py-2.5">{t("group.limits")}</th>
                <th scope="col" className="px-4 py-2.5">{t("common.actions")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">{renderRows(tree)}</tbody>
          </table>
        </div>
      )}

      {creating || editing ? (
        <GroupDrawer
          group={editing}
          groups={groups}
          models={models}
          isAdmin={isAdmin}
          canEditCostOverride={canEditCostOverride}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
        />
      ) : null}

      {membersFor ? (
        <GroupMembersDialog group={membersFor} users={users.data?.users ?? []} onClose={() => setMembersFor(null)} />
      ) : null}

      {adminsFor ? (
        <GroupAdminsDialog group={adminsFor} users={users.data?.users ?? []} onClose={() => setAdminsFor(null)} />
      ) : null}

      <ConfirmDialog
        open={deleting !== null}
        title={t("common.deleteConfirm")}
        description={deleting?.name}
        danger
        busy={remove.isPending}
        onCancel={() => setDeleting(null)}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
      />
    </section>
  );
}

function GroupDrawer({
  group,
  groups,
  models,
  isAdmin,
  canEditCostOverride,
  onClose,
}: {
  group: UserGroup | null;
  groups: UserGroup[];
  models: ServiceModel[];
  isAdmin: boolean;
  canEditCostOverride: boolean;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState(group?.name ?? "");
  const [parentId, setParentId] = useState(group?.parent_group_id ?? 0);
  const [quota, setQuota] = useState(group?.token_quota_rules ?? "");
  const [globalQuota, setGlobalQuota] = useState(group?.global_token_quota_rules ?? "");
  const [rpm, setRpm] = useState(group?.rpm_limit ?? 0);
  const [tpm, setTpm] = useState(group?.tpm_limit ?? 0);
  const [maxParallel, setMaxParallel] = useState(group?.max_parallel_requests ?? 0);
  const [allowedModels, setAllowedModels] = useState<number[]>(group?.allowed_model_ids ?? []);
  const [modelCap, setModelCap] = useState<number[]>(group?.allowed_model_ids_cap ?? []);
  const [rpmCap, setRpmCap] = useState(group?.rpm_limit_cap ?? 0);
  const [tpmCap, setTpmCap] = useState(group?.tpm_limit_cap ?? 0);
  const [maxParallelCap, setMaxParallelCap] = useState(group?.max_parallel_requests_cap ?? 0);
  const [memberCap, setMemberCap] = useState(group?.member_token_quota_cap ?? "");
  const [sharedCap, setSharedCap] = useState(group?.shared_token_quota_cap ?? "");
  const [costMultiplier, setCostMultiplier] = useState(
    group?.cost_spike_multiplier == null ? "" : String(group.cost_spike_multiplier),
  );
  const [costMinAmount, setCostMinAmount] = useState(
    group?.cost_spike_min_amount == null ? "" : String(group.cost_spike_min_amount),
  );
  // 覆盖字段只在编辑且可改时展示，故仅此时请求全站设置供空白继承提示使用。
  const showCostOverride = group !== null && canEditCostOverride;
  const settings = useQuery({
    queryKey: ["settings"],
    queryFn: () => api<Settings>("/admin/settings"),
    enabled: showCostOverride,
  });

  const parentOptions = useMemo(() => {
    const blocked = group ? excludedGroupIds(groups, group.id) : new Set<number>();
    const options: { id: number; name: string }[] = [];
    const walk = (nodes: GroupNode[]) => {
      for (const node of nodes) {
        if (!blocked.has(node.group.id)) options.push({ id: node.group.id, name: node.group.name });
        walk(node.children);
      }
    };
    walk(buildGroupTree(groups));
    return options;
  }, [groups, group]);

  const save = useApiMutation([["groups"], ["group-tree"]], () => {
    const payload: GroupInput = {
      name,
      token_quota_rules: quota,
      global_token_quota_rules: globalQuota,
      rpm_limit: rpm,
      tpm_limit: tpm,
      max_parallel_requests: maxParallel,
      allowed_model_ids: allowedModels,
    };
    if (isAdmin) {
      payload.parent_group_id = parentId;
      payload.allowed_model_ids_cap = modelCap;
      payload.rpm_limit_cap = rpmCap;
      payload.tpm_limit_cap = tpmCap;
      payload.max_parallel_requests_cap = maxParallelCap;
      payload.member_token_quota_cap = memberCap;
      payload.shared_token_quota_cap = sharedCap;
    }
    // 覆盖字段仅编辑时提交：空输入映射为 null（继承），创建接口不接收该字段。
    if (group && canEditCostOverride) {
      payload.cost_spike_multiplier = parseNullableNumber(costMultiplier);
      payload.cost_spike_min_amount = parseNullableNumber(costMinAmount);
    }
    return api(group ? "/admin/user-groups/" + group.id : "/admin/user-groups", {
      method: group ? "PUT" : "POST",
      body: JSON.stringify(payload),
    });
  }, { onSuccess: onClose });

  const modelNames = new Map(models.map((model) => [model.id, model.display_name || model.name]));
  const capModelText =
    (group?.allowed_model_ids_cap ?? []).length === 0
      ? t("user.summary.unlimited")
      : (group?.allowed_model_ids_cap ?? []).map((id) => modelNames.get(id) ?? "#" + id).join(", ");

  return (
    <Drawer
      open
      title={group ? t("group.edit") : t("group.new")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || name.trim() === ""}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field label={t("group.name")}>
          <Input value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        {isAdmin ? (
          <Field label={t("group.parent")}>
            <Select value={parentId} onChange={(e) => setParentId(Number(e.target.value))}>
              <option value={0}>{t("group.parentNone")}</option>
              {parentOptions.map((option) => (
                <option key={option.id} value={option.id}>
                  {option.name}
                </option>
              ))}
            </Select>
          </Field>
        ) : null}
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("group.limits")}</div>
          <div className="grid gap-3 sm:grid-cols-3">
            <Field label={t("key.rpm")}>
              <Input type="number" min={0} step={1} value={rpm} onChange={(e) => setRpm(Number(e.target.value))} />
            </Field>
            <Field label={t("key.tpm")}>
              <Input type="number" min={0} step={1} value={tpm} onChange={(e) => setTpm(Number(e.target.value))} />
            </Field>
            <Field label={t("project.maxParallel")}>
              <Input
                type="number"
                min={0}
                step={1}
                value={maxParallel}
                onChange={(e) => setMaxParallel(Number(e.target.value))}
              />
            </Field>
          </div>
          <p className="mt-1 text-xs text-slate-500">{t("group.rateHint")}</p>
        </div>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("group.quota")}</div>
          <QuotaRuleEditor value={quota} onChange={setQuota} />
        </div>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("group.globalQuota")}</div>
          <QuotaRuleEditor value={globalQuota} onChange={setGlobalQuota} />
        </div>
        <ModelScopeField value={allowedModels} onChange={setAllowedModels} models={models} />
        {showCostOverride ? (
          <div>
            <div className="mb-1 text-sm font-medium text-slate-700">{t("settings.costAlert")}</div>
            <p className="mb-2 text-xs text-slate-500">{t("finops.overrideHint")}</p>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field
                label={t("finops.overrideMultiplier")}
                hint={
                  costMultiplier.trim() === "" && settings.data
                    ? t("finops.inheritGlobalMultiplier", { value: settings.data.cost_spike_multiplier })
                    : undefined
                }
              >
                <Input
                  type="number"
                  min={1}
                  max={1000}
                  step="any"
                  value={costMultiplier}
                  onChange={(e) => setCostMultiplier(e.target.value)}
                  data-testid="group-cost-spike-multiplier"
                />
              </Field>
              <Field
                label={t("finops.overrideMinAmount")}
                hint={
                  costMinAmount.trim() === "" && settings.data
                    ? t("finops.inheritGlobalMinAmount", { value: settings.data.cost_spike_min_amount })
                    : undefined
                }
              >
                <Input
                  type="number"
                  min={0}
                  step={1}
                  value={costMinAmount}
                  onChange={(e) => setCostMinAmount(e.target.value)}
                  data-testid="group-cost-spike-min-amount"
                />
              </Field>
            </div>
          </div>
        ) : null}
        {isAdmin ? (
          <div>
            <div className="mb-1 text-sm font-medium text-slate-700">{t("group.caps")}</div>
            <p className="mb-2 text-xs text-slate-500">{t("group.capsHint")}</p>
            <div className="space-y-3">
              <ModelScopeField
                value={modelCap}
                onChange={setModelCap}
                models={models}
                label={t("group.allowedModelsCap")}
                testIdPrefix="group-model-cap"
              />
              <div className="grid gap-3 sm:grid-cols-3">
                <Field label={t("group.rpmCap")}>
                  <Input type="number" min={0} step={1} value={rpmCap} onChange={(e) => setRpmCap(Number(e.target.value))} />
                </Field>
                <Field label={t("group.tpmCap")}>
                  <Input type="number" min={0} step={1} value={tpmCap} onChange={(e) => setTpmCap(Number(e.target.value))} />
                </Field>
                <Field label={t("group.maxParallelCap")}>
                  <Input
                    type="number"
                    min={0}
                    step={1}
                    value={maxParallelCap}
                    onChange={(e) => setMaxParallelCap(Number(e.target.value))}
                  />
                </Field>
              </div>
              <div>
                <div className="mb-1 text-sm font-medium text-slate-700">{t("group.memberQuotaCap")}</div>
                <QuotaRuleEditor value={memberCap} onChange={setMemberCap} />
              </div>
              <div>
                <div className="mb-1 text-sm font-medium text-slate-700">{t("group.sharedQuotaCap")}</div>
                <QuotaRuleEditor value={sharedCap} onChange={setSharedCap} />
              </div>
            </div>
          </div>
        ) : (
          <div>
            <div className="mb-1 text-sm font-medium text-slate-700">{t("group.caps")}</div>
            <p className="mb-2 text-xs text-slate-500">{t("group.capsHint")}</p>
            <ul className="space-y-1 text-sm text-slate-700">
              <li>
                {t("group.rpmCap")}: {group?.rpm_limit_cap ? group.rpm_limit_cap : t("user.summary.unlimited")}
              </li>
              <li>
                {t("group.tpmCap")}: {group?.tpm_limit_cap ? group.tpm_limit_cap : t("user.summary.unlimited")}
              </li>
              <li>
                {t("group.maxParallelCap")}:{" "}
                {group?.max_parallel_requests_cap ? group.max_parallel_requests_cap : t("user.summary.unlimited")}
              </li>
              <li>{t("group.allowedModelsCap")}: {capModelText}</li>
              <li>{t("group.memberQuotaCap")}: {group?.member_token_quota_cap || "—"}</li>
              <li>{t("group.sharedQuotaCap")}: {group?.shared_token_quota_cap || "—"}</li>
            </ul>
          </div>
        )}
      </div>
    </Drawer>
  );
}

function GroupMembersDialog({
  group,
  users,
  onClose,
}: {
  group: UserGroup;
  users: User[];
  onClose: () => void;
}) {
  const { t } = useI18n();
  const [keyword, setKeyword] = useState("");
  const candidatesQuery = useQuery({
    queryKey: ["users", "unassigned", keyword],
    queryFn: () => api<{ users: User[] }>("/admin/users?unassigned=1&q=" + encodeURIComponent(keyword)),
  });
  const members = users.filter((u) => u.role === "user" && u.group_id === group.id);
  const needle = keyword.trim().toLowerCase();
  const candidates = (candidatesQuery.data?.users ?? []).filter(
    (u) =>
      u.role === "user" &&
      u.group_id === 0 &&
      (needle === "" || u.username.toLowerCase().includes(needle)),
  );
  const add = useApiMutation([["users"]], (id: number) =>
    api("/admin/user-groups/" + group.id + "/members", {
      method: "POST",
      body: JSON.stringify({ user_id: id }),
    }),
  );
  const remove = useApiMutation([["users"]], (id: number) =>
    api("/admin/user-groups/" + group.id + "/members/" + id, { method: "DELETE" }),
  );

  return (
    <Drawer open title={t("group.membersButton") + " · " + group.name} onClose={onClose}>
      <div className="space-y-4">
        <p className="text-xs text-slate-500">{t("group.membersAdminHint")}</p>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("group.members")}</div>
          {members.length === 0 ? (
            <p className="text-xs text-slate-500">{t("group.membersEmpty")}</p>
          ) : (
            <ul className="space-y-1">
              {members.map((u) => (
                <li
                  key={u.id}
                  className="flex items-center justify-between gap-2 rounded-md border border-line px-2 py-1 text-sm"
                >
                  <span>{u.username}</span>
                  <Button variant="secondary" onClick={() => remove.mutate(u.id)} disabled={remove.isPending}>
                    {t("group.memberRemove")}
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <Field label={t("group.memberSearch")}>
          <Input value={keyword} onChange={(e) => setKeyword(e.target.value)} />
        </Field>
        {candidatesQuery.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : candidates.length === 0 ? (
          <p className="text-xs text-slate-500">{t("group.memberNoMatch")}</p>
        ) : (
          <ul className="space-y-1">
            {candidates.map((u) => (
              <li
                key={u.id}
                className="flex items-center justify-between gap-2 rounded-md border border-line px-2 py-1 text-sm"
              >
                <span>{u.username}</span>
                <Button variant="secondary" onClick={() => add.mutate(u.id)} disabled={add.isPending}>
                  {t("group.memberAdd")}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Drawer>
  );
}

function GroupAdminsDialog({
  group,
  users,
  onClose,
}: {
  group: UserGroup;
  users: User[];
  onClose: () => void;
}) {
  const { t } = useI18n();
  const admins = useQuery({
    queryKey: ["group-admins", group.id],
    queryFn: () => api<{ admins: GroupAdmin[] }>("/admin/user-groups/" + group.id + "/admins"),
  });
  const [selection, setSelection] = useState<number[] | null>(null);
  const candidates = users.filter((u) => u.role === "group_admin");
  const selected = selection ?? (admins.data?.admins ?? []).map((a) => a.id);
  const toggle = (id: number) =>
    setSelection(selected.includes(id) ? selected.filter((value) => value !== id) : [...selected, id]);
  const save = useApiMutation(
    [["group-admins", group.id]],
    () =>
      api("/admin/user-groups/" + group.id + "/admins", {
        method: "PUT",
        body: JSON.stringify({ user_ids: selected }),
      }),
    { onSuccess: onClose },
  );

  return (
    <Drawer
      open
      title={t("group.adminsTitle") + " · " + group.name}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => save.mutate()} disabled={admins.isLoading || admins.isError || save.isPending}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <p className="text-xs text-slate-500">{t("group.adminsHint")}</p>
        {admins.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : admins.isError ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {admins.error.message}
          </p>
        ) : candidates.length === 0 ? (
          <p className="text-xs text-slate-500">{t("group.adminsEmpty")}</p>
        ) : (
          candidates.map((u) => (
            <label key={u.id} className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                aria-label={u.username}
                checked={selected.includes(u.id)}
                onChange={() => toggle(u.id)}
              />
              <span>{u.username}</span>
            </label>
          ))
        )}
      </div>
    </Drawer>
  );
}
