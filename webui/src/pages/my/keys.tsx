import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import type { ApiKey, BindingRequest, KeyServiceModelBinding } from "@/api/types";
import { TokenDialog } from "@/components/TokenDialog";
import { ConfirmDialog, Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { Badge, Button, EmptyState, Field, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";

export type UserServiceModel = { id: number; name: string };

type UserKeyInput = {
  name: string;
  max_tokens: number;
  enabled: boolean;
  bindings: BindingRequest[];
};

/** MyKeysPage 是普通用户的自助密钥页：只访问 /api/user/*，不涉及管理端接口；项目管理员传 projectId 管理项目密钥。 */
export function MyKeysPage({ projectId }: { projectId?: number }) {
  const { t } = useI18n();
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<ApiKey | null>(null);
  const [deleting, setDeleting] = useState<ApiKey | null>(null);
  const [rotating, setRotating] = useState<ApiKey | null>(null);
  const [viewingBindings, setViewingBindings] = useState<ApiKey | null>(null);
  const [plainToken, setPlainToken] = useState("");
  const projectQuery = projectId === undefined ? "" : "?project_id=" + projectId;

  const list = useQuery({
    queryKey: projectId === undefined ? ["my-keys"] : ["my-keys", projectId],
    queryFn: () => api<{ keys: ApiKey[] }>("/api/user/keys" + projectQuery),
  });
  const models = useQuery({
    queryKey: projectId === undefined ? ["my-models"] : ["my-models", projectId],
    queryFn: () => api<{ service_models: UserServiceModel[] }>("/api/user/models" + projectQuery),
  });

  const remove = useApiMutation(
    [["my-keys"], ["my-models"]],
    (id: number) => api("/api/user/keys/" + id + projectQuery, { method: "DELETE" }),
    {
      onSuccess: () => setDeleting(null),
    },
  );
  const rotate = useApiMutation([["my-keys"]], (id: number) =>
    api<ApiKey>("/api/user/keys/" + id + "/rotate" + projectQuery, { method: "POST" }), {
    onSuccess: (data) => {
      setRotating(null);
      if (data.token) setPlainToken(data.token);
    },
  });

  const columns: Column<ApiKey>[] = [
    { key: "name", header: t("key.name"), render: (k) => <span className="font-medium">{k.name}</span> },
    { key: "prefix", header: t("key.prefix"), render: (k) => <span className="font-mono text-xs">{k.proxy_token_prefix}…</span> },
    {
      key: "models",
      header: t("key.bindings"),
      render: (k) => <BindingsCell bindings={k.bindings} onOpen={() => setViewingBindings(k)} />,
    },
    {
      key: "status",
      header: t("common.enabled"),
      render: (k) => (k.enabled ? <Badge tone="green">{t("common.enabled")}</Badge> : <Badge>{t("common.disabled")}</Badge>),
    },
    { key: "expires", header: t("key.expiresAt"), render: (k) => (k.expires_at ? formatDateTime(k.expires_at) : t("common.never")) },
    {
      key: "actions",
      header: t("common.actions"),
      render: (k) => (
        <div className="flex gap-1">
          <Button variant="ghost" onClick={() => setEditing(k)}>
            {t("common.edit")}
          </Button>
          <Button variant="ghost" onClick={() => setRotating(k)}>
            {t("key.rotate")}
          </Button>
          <Button variant="danger-ghost" onClick={() => setDeleting(k)}>
            {t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  const availableModels = models.data?.service_models ?? [];

  return (
    <section>
      <PageHeader title={t("nav.myKeys")} actions={<Button onClick={() => setCreating(true)}>{t("key.new")}</Button>} />
      {models.isSuccess && availableModels.length === 0 ? (
        <p className="mb-3 text-sm text-slate-500">{t("key.noModels")}</p>
      ) : null}
      {list.isError ? (
        <QueryError error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <Table
          columns={columns}
          rows={list.data?.keys ?? []}
          rowKey={(k) => k.id}
          empty={
            <EmptyState
              title={t("key.emptyTitle")}
              description={t("key.emptyHint")}
              action={<Button onClick={() => setCreating(true)}>{t("key.new")}</Button>}
            />
          }
        />
      )}

      {creating || editing ? (
        <KeyDrawer
          apiKey={editing}
          models={availableModels}
          modelsLoaded={models.isSuccess}
          projectId={projectId}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
          onCreated={setPlainToken}
        />
      ) : null}

      {plainToken ? <TokenDialog token={plainToken} onClose={() => setPlainToken("")} /> : null}

      {viewingBindings ? (
        <Drawer open title={t("key.bindings")} onClose={() => setViewingBindings(null)}>
          <p className="mb-2 text-sm text-slate-600">
            <span className="font-medium text-slate-800">{viewingBindings.name}</span>
            {" · "}
            {t("key.bindingsCount", { count: viewingBindings.bindings.length })}
          </p>
          <ul className="space-y-1 text-sm">
            {viewingBindings.bindings.map((binding) => (
              <li key={binding.service_model_id}>{bindingName(binding, t)}</li>
            ))}
          </ul>
        </Drawer>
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
      <ConfirmDialog
        open={rotating !== null}
        title={t("key.rotateConfirm")}
        description={rotating?.name}
        confirmLabel={t("key.rotate")}
        busy={rotate.isPending}
        onCancel={() => setRotating(null)}
        onConfirm={() => rotating && rotate.mutate(rotating.id)}
      />
    </section>
  );
}

/** BindingsCell 把多个绑定折叠成数量，点击后在抽屉中展示全部名称。 */
function BindingsCell({
  bindings,
  onOpen,
}: {
  bindings: KeyServiceModelBinding[];
  onOpen: () => void;
}) {
  const { t } = useI18n();
  if (bindings.length === 0) return <>—</>;
  if (bindings.length === 1) return <>{bindingName(bindings[0], t)}</>;
  return (
    <Button variant="ghost" size="none" aria-haspopup="dialog" onClick={onOpen}>
      {t("key.bindingsCount", { count: bindings.length })}
    </Button>
  );
}

function bindingName(binding: KeyServiceModelBinding, t: ReturnType<typeof useI18n>["t"]): string {
  return binding.service_model_id === 0 ? t("key.allModels") : binding.name;
}

function KeyDrawer({
  apiKey,
  models,
  modelsLoaded,
  projectId,
  onClose,
  onCreated,
}: {
  apiKey: ApiKey | null;
  models: UserServiceModel[];
  modelsLoaded: boolean;
  projectId?: number;
  onClose: () => void;
  onCreated: (token: string) => void;
}) {
  const { t } = useI18n();
  const projectQuery = projectId === undefined ? "" : "?project_id=" + projectId;
  const [form, setForm] = useState<UserKeyInput>({
    name: apiKey?.name ?? "",
    max_tokens: apiKey?.max_tokens ?? 0,
    enabled: apiKey?.enabled ?? true,
    bindings: (apiKey?.bindings ?? []).map((b) => ({ service_model_id: b.service_model_id })),
  });
  // 管理员授予的全模型绑定（id 0）不可经用户端改写，编辑时只读并在 PUT 中省略 bindings。
  const bindingsLocked = (apiKey?.bindings ?? []).some((b) => b.service_model_id === 0);

  // 已绑定但当前不可选的模型（如被停用）也要展示并保留，避免编辑时静默解绑。
  const options: UserServiceModel[] = [...models];
  for (const binding of apiKey?.bindings ?? []) {
    if (!options.some((m) => m.id === binding.service_model_id)) {
      options.push({ id: binding.service_model_id, name: bindingName(binding, t) });
    }
  }

  const save = useApiMutation([["my-keys"], ["my-models"]], () => {
    const payload = apiKey
      ? {
          name: form.name,
          max_tokens: form.max_tokens,
          enabled: form.enabled,
          ...(bindingsLocked ? {} : { bindings: form.bindings }),
        }
      : { name: form.name, max_tokens: form.max_tokens, bindings: form.bindings };
    return api<ApiKey>(
      apiKey ? "/api/user/keys/" + apiKey.id + projectQuery : "/api/user/keys" + projectQuery,
      {
        method: apiKey ? "PUT" : "POST",
        body: JSON.stringify(payload),
      },
    );
  }, {
    onSuccess: (data: ApiKey) => {
      onClose();
      if (!apiKey && data.token) onCreated(data.token);
    },
  });

  const set = <K extends keyof UserKeyInput>(key: K, value: UserKeyInput[K]) =>
    setForm((f) => ({ ...f, [key]: value }));
  const toggleBinding = (id: number) =>
    setForm((f) => ({
      ...f,
      bindings: f.bindings.some((b) => b.service_model_id === id)
        ? f.bindings.filter((b) => b.service_model_id !== id)
        : [...f.bindings, { service_model_id: id }],
    }));

  return (
    <Drawer
      open
      title={apiKey ? t("key.edit") : t("key.new")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || form.name.trim() === ""}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Field label={t("key.name")}>
          <Input value={form.name} onChange={(e) => set("name", e.target.value)} />
        </Field>
        <Field label={t("key.maxTokens")}>
          <Input
            type="number"
            min={0}
            value={form.max_tokens}
            onChange={(e) => set("max_tokens", Number(e.target.value))}
          />
        </Field>
        {apiKey ? (
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={form.enabled}
              onChange={(e) => set("enabled", e.target.checked)}
            />
            <span>{t("common.enabled")}</span>
          </label>
        ) : null}
        <div className="space-y-2">
          <div className="text-sm font-medium text-slate-700">{t("key.bindings")}</div>
          {modelsLoaded && options.length === 0 ? (
            <p className="text-xs text-slate-500">{t("key.noModels")}</p>
          ) : (
            <div className="space-y-1">
              {options.map((m) => (
                <label key={m.id} className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    aria-label={m.name}
                    checked={form.bindings.some((b) => b.service_model_id === m.id)}
                    disabled={bindingsLocked}
                    onChange={() => toggleBinding(m.id)}
                  />
                  <span>{m.name}</span>
                </label>
              ))}
            </div>
          )}
        </div>
      </div>
    </Drawer>
  );
}
