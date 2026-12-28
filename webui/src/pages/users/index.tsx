import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router-dom";

import type { ServiceModel, User, UserGroup } from "@/api/types";
import { useMe } from "@/components/MeContext";
import { ModelScopeField } from "@/components/ModelScopeField";
import { QuotaRuleEditor } from "@/components/QuotaRuleEditor";
import { ConfirmDialog, Drawer } from "@/components/ui/Overlay";
import { Table, type Column } from "@/components/ui/Table";
import { QueryError } from "@/components/ui/QueryError";
import { Badge, Button, EmptyState, Field, Input, PageHeader, Select, Spinner } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";

export function UsersPage() {
  const { t } = useI18n();
  const me = useMe();
  const isAdmin = me?.role === "admin";
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<User | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);

  const list = useQuery({ queryKey: ["users"], queryFn: () => api<{ users: User[] }>("/admin/users") });
  const groups = useQuery({ queryKey: ["groups"], queryFn: () => api<{ user_groups: UserGroup[] }>("/admin/user-groups") });
  const serviceModels = useQuery({
    queryKey: ["service-models"],
    queryFn: () => api<{ service_models: ServiceModel[] }>("/admin/service-models"),
  });
  const models = serviceModels.data?.service_models ?? [];
  const groupName = new Map<number, string>();
  (groups.data?.user_groups ?? []).forEach((g) => groupName.set(g.id, g.name));
  const users = list.data?.users ?? [];
  // 后端对「最后一个启用中的管理员」的删除返回 409，前端同步禁用删除按钮。
  const lastEnabledAdminId =
    users.filter((u) => u.role === "admin" && u.enabled).length === 1
      ? users.find((u) => u.role === "admin" && u.enabled)?.id
      : undefined;

  const remove = useApiMutation([["users"]], (id: number) => api("/admin/users/" + id, { method: "DELETE" }), {
    onSuccess: () => setDeleting(null),
  });

  const columns: Column<User>[] = [
    {
      key: "username",
      header: t("user.username"),
      render: (u) => (
        <Link className="font-medium text-blue-600 dark:text-blue-300 hover:underline" to={"/users/" + u.id}>
          {u.username}
        </Link>
      ),
    },
    { key: "display_name", header: t("user.displayName"), render: (u) => u.display_name || "—" },
    { key: "email", header: t("user.email"), render: (u) => u.email || "—" },
    { key: "role", header: t("user.role"), render: (u) => t(("user.role." + u.role) as "user.role.admin") },
    { key: "group", header: t("user.group"), render: (u) => groupName.get(u.group_id) ?? "—" },
    {
      key: "password",
      header: t("user.password"),
      render: (u) =>
        u.has_password ? (
          <Badge tone="green">{t("user.passwordSet")}</Badge>
        ) : (
          <Badge>{t("user.passwordNotSet")}</Badge>
        ),
    },
    {
      key: "status",
      header: t("common.enabled"),
      render: (u) => (u.enabled ? <Badge tone="green">{t("common.enabled")}</Badge> : <Badge>{t("common.disabled")}</Badge>),
    },
    {
      key: "actions",
      header: t("common.actions"),
      render: (u) => (
        <div className="flex gap-1">
          <Button variant="ghost" onClick={() => setEditing(u)}>
            {t("common.edit")}
          </Button>
          {isAdmin ? (
            <Button
              variant="danger-ghost"
              onClick={() => setDeleting(u)}
              disabled={u.id === lastEnabledAdminId}
              title={u.id === lastEnabledAdminId ? t("user.lastAdminHint") : undefined}
            >
              {t("common.delete")}
            </Button>
          ) : null}
        </div>
      ),
    },
  ];

  return (
    <section>
      <PageHeader
        title={t("user.title")}
        actions={isAdmin ? <Button onClick={() => setCreating(true)}>{t("user.new")}</Button> : undefined}
      />
      {list.isError ? (
        <QueryError error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <Table
          columns={columns}
          rows={users}
          rowKey={(u) => u.id}
          empty={
            <EmptyState
              title={t("user.emptyTitle")}
              action={isAdmin ? <Button onClick={() => setCreating(true)}>{t("user.new")}</Button> : undefined}
            />
          }
        />
      )}

      {creating || editing ? (
        <UserDrawer
          user={editing}
          groups={groups.data?.user_groups ?? []}
          models={models}
          isAdmin={isAdmin}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
        />
      ) : null}

      <ConfirmDialog
        open={deleting !== null}
        title={t("common.deleteConfirm")}
        description={deleting?.username}
        danger
        busy={remove.isPending}
        onCancel={() => setDeleting(null)}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
      />
    </section>
  );
}

function UserDrawer({
  user,
  groups,
  models,
  isAdmin,
  onClose,
}: {
  user: User | null;
  groups: UserGroup[];
  models: ServiceModel[];
  isAdmin: boolean;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const [username, setUsername] = useState(user?.username ?? "");
  const [displayName, setDisplayName] = useState(user?.display_name ?? "");
  const [role, setRole] = useState(user?.role ?? "user");
  const [groupId, setGroupId] = useState(user?.group_id ?? 0);
  const [enabled, setEnabled] = useState(user?.enabled ?? true);
  const [email, setEmail] = useState(user?.email ?? "");
  const [password, setPassword] = useState("");
  const [quota, setQuota] = useState(user?.token_quota_rules ?? "");
  const [rpm, setRpm] = useState(user?.rpm_limit ?? 0);
  const [tpm, setTpm] = useState(user?.tpm_limit ?? 0);
  const [maxParallel, setMaxParallel] = useState(user?.max_parallel_requests ?? 0);
  const [allowedModels, setAllowedModels] = useState<number[]>(user?.allowed_model_ids ?? []);
  const trimmedEmail = email.trim();
  const passwordTooShort = password !== "" && password.length < 8;
  const canSave =
    username.trim() !== "" &&
    !passwordTooShort &&
    (user ? password === "" || trimmedEmail !== "" : trimmedEmail !== "" && password !== "");

  const save = useApiMutation([["users"]], () => {
    const payload: Record<string, unknown> = {
      username,
      display_name: displayName,
      enabled,
      token_quota_rules: quota,
      rpm_limit: rpm,
      tpm_limit: tpm,
      max_parallel_requests: maxParallel,
      allowed_model_ids: allowedModels,
    };
    if (isAdmin) {
      payload.role = role;
      payload.group_id = groupId;
    }
    if (trimmedEmail !== "") payload.email = trimmedEmail;
    if (password !== "") payload.password = password;
    return api<User>(user ? "/admin/users/" + user.id : "/admin/users", {
      method: user ? "PUT" : "POST",
      body: JSON.stringify(payload),
    });
  }, {
    onSuccess: () => onClose(),
  });

  return (
    <Drawer
      open
      title={user ? t("user.edit") : t("user.new")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || !canSave}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Field label={t("user.username")}>
          <Input value={username} onChange={(e) => setUsername(e.target.value)} disabled={!!user} />
        </Field>
        <Field label={t("user.displayName")}>
          <Input value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
        </Field>
        <Field label={t("user.email")}>
          <Input type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} />
        </Field>
        <Field label={t("user.password")} hint={user ? t("user.passwordKeepHint") : t("user.passwordHint")}>
          <Input
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
        </Field>
        {isAdmin ? (
          <Field label={t("user.role")}>
            <Select value={role} onChange={(e) => setRole(e.target.value)}>
              <option value="user">{t("user.role.user")}</option>
              <option value="group_admin">{t("user.role.group_admin")}</option>
              <option value="project_admin">{t("user.role.project_admin")}</option>
              <option value="admin">{t("user.role.admin")}</option>
            </Select>
          </Field>
        ) : null}
        {isAdmin ? (
          <Field label={t("user.group")}>
            <Select value={groupId} onChange={(e) => setGroupId(Number(e.target.value))}>
              <option value={0}>{t("common.select")}</option>
              {groups.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name}
                </option>
              ))}
            </Select>
          </Field>
        ) : null}
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          {t("common.enabled")}
        </label>
        <div>
          <div className="mb-1 text-sm font-medium text-slate-700">{t("user.quotaRules")}</div>
          <QuotaRuleEditor value={quota} onChange={setQuota} />
        </div>
        <div className="flex items-end gap-3">
          <div className="flex-1">
            <Field label={t("user.rpm")}>
              <Input type="number" min={0} value={rpm} onChange={(e) => setRpm(Number(e.target.value))} />
            </Field>
          </div>
          <div className="flex-1">
            <Field label={t("user.tpm")}>
              <Input type="number" min={0} value={tpm} onChange={(e) => setTpm(Number(e.target.value))} />
            </Field>
          </div>
          <div className="flex-1">
            <Field label={t("user.maxParallel")}>
              <Input
                type="number"
                min={0}
                value={maxParallel}
                onChange={(e) => setMaxParallel(Number(e.target.value))}
              />
            </Field>
          </div>
        </div>
        <ModelScopeField value={allowedModels} onChange={setAllowedModels} models={models} />
      </div>
    </Drawer>
  );
}
