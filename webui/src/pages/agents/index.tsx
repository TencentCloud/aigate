import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "react-router-dom";

import type { AgentResponse } from "@/api/types";
import { ConfirmDialog } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { Badge, Button, EmptyState, PageHeader, Spinner } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";

import { AgentDrawer } from "./drawer";

export function AgentsPage() {
  const { t } = useI18n();
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<AgentResponse | null>(null);
  const [deleting, setDeleting] = useState<AgentResponse | null>(null);

  const list = useQuery({
    queryKey: ["agents"],
    queryFn: () => api<{ agents: AgentResponse[] }>("/admin/agents"),
  });

  const remove = useApiMutation([["agents"]], (id: number) => api("/admin/agents/" + id, { method: "DELETE" }), {
    onSuccess: () => setDeleting(null),
  });
  const toggle = useApiMutation([["agents"]], (agent: AgentResponse) =>
    api("/admin/agents/" + agent.id, { method: "PUT", body: JSON.stringify({ enabled: !agent.enabled }) }));
  const refresh = useApiMutation([["agents"]], (id: number) =>
    api("/admin/agents/" + id + "/refresh", { method: "POST" }));

  const columns: Column<AgentResponse>[] = [
    {
      key: "name",
      header: t("agent.name"),
      render: (a) => (
        <Link to={"/agents/" + a.id} className="font-medium hover:underline">
          {a.name}
        </Link>
      ),
    },
    { key: "description", header: t("agent.description"), render: (a) => a.description || "—" },
    { key: "cardUrl", header: t("agent.cardUrl"), render: (a) => <span className="font-mono text-xs">{a.card_url}</span> },
    {
      key: "protocol",
      header: t("agent.protocolVersion"),
      render: (a) => <Badge>{a.protocol_version || "—"}</Badge>,
    },
    { key: "updated", header: t("agent.updatedAt"), render: (a) => formatDateTime(a.updated_at) },
    {
      key: "status",
      header: t("agent.status"),
      render: (a) => (
        <div className="flex items-center gap-2">
          {a.enabled ? <Badge tone="green">{t("common.enabled")}</Badge> : <Badge>{t("common.disabled")}</Badge>}
          <Button variant="ghost" onClick={() => toggle.mutate(a)} disabled={toggle.isPending}>
            {a.enabled ? t("agent.disable") : t("agent.enable")}
          </Button>
        </div>
      ),
    },
    {
      key: "actions",
      header: t("common.actions"),
      render: (a) => (
        <div className="flex gap-1">
          <Button variant="ghost" onClick={() => setEditing(a)}>
            {t("common.edit")}
          </Button>
          <Button variant="ghost" onClick={() => refresh.mutate(a.id)} disabled={refresh.isPending}>
            {t("agent.refreshCard")}
          </Button>
          <Button variant="danger-ghost" onClick={() => setDeleting(a)}>
            {t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  return (
    <section>
      <PageHeader title={t("agent.title")} actions={<Button onClick={() => setCreating(true)}>{t("agent.new")}</Button>} />
      {list.isError ? (
        <QueryError error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : (
        <Table
          columns={columns}
          rows={list.data?.agents ?? []}
          rowKey={(a) => a.id}
          empty={<EmptyState title={t("agent.emptyTitle")} description={t("agent.emptyHint")} />}
        />
      )}

      {creating || editing ? (
        <AgentDrawer
          agent={editing}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
        />
      ) : null}

      <ConfirmDialog
        open={deleting !== null}
        title={t("agent.deleteConfirm")}
        description={deleting?.name}
        danger
        busy={remove.isPending}
        onCancel={() => setDeleting(null)}
        onConfirm={() => deleting && remove.mutate(deleting.id)}
      />
    </section>
  );
}
