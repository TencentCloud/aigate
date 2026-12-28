import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useState } from "react";

import type { Credential } from "@/api/types";
import { ConfirmDialog } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { useToast } from "@/components/ui/Toast";
import { Badge, Button, EmptyState, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";

import { CredentialFormDialog } from "./CredentialFormDialog";

function maskOf(c: Credential): string {
  const header = c.secrets.find((s) => (s.location || "header") === "header");
  return header?.value || "—";
}

const MAX_MASK_DISPLAY = 16;

/** compactMask 压缩已掩码的展示值：超长掩码只留前 4 位与后 2 位，避免长串 * 撑开列宽。 */
function compactMask(mask: string): string {
  const chars = Array.from(mask);
  if (chars.length <= MAX_MASK_DISPLAY) return mask;
  return chars.slice(0, 4).join("") + "…" + chars.slice(-2).join("");
}

export function CredentialsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const client = useQueryClient();
  const [query, setQuery] = useState("");
  const [editing, setEditing] = useState<Credential | null>(null);
  const [creating, setCreating] = useState(false);
  const [deleting, setDeleting] = useState<Credential | null>(null);
  const [deletingBusy, setDeletingBusy] = useState(false);

  const credentials = useQuery({
    queryKey: ["credentials"],
    queryFn: () => api<{ credentials: Credential[] }>("/admin/credentials"),
  });
  const list = credentials.data?.credentials ?? [];
  const needle = query.trim().toLowerCase();
  const visible = useMemo(
    () => list.filter((c) => needle === "" || c.name.toLowerCase().includes(needle)),
    [list, needle],
  );

  async function remove(target: Credential) {
    setDeletingBusy(true);
    try {
      await api("/admin/credentials/" + target.id, { method: "DELETE" });
      await client.invalidateQueries({ queryKey: ["credentials"] });
      toast(t("common.deleted"), "success");
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err));
    } finally {
      setDeletingBusy(false);
      setDeleting(null);
    }
  }

  return (
    <section>
      <PageHeader
        title={t("credential.title")}
        actions={
          <>
            <span className="w-64">
              <Input placeholder={t("credential.search")} value={query} onChange={(e) => setQuery(e.target.value)} />
            </span>
            <Button onClick={() => setCreating(true)}>{t("credential.new")}</Button>
          </>
        }
      />
      {credentials.isError ? (
        <QueryError error={credentials.error} onRetry={() => void credentials.refetch()} />
      ) : credentials.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : visible.length === 0 ? (
        <EmptyState
          title={t("credential.emptyTitle")}
          description={t("credential.emptyHint")}
          action={<Button onClick={() => setCreating(true)}>{t("credential.new")}</Button>}
        />
      ) : (
        <div className="overflow-x-auto rounded-2xl border border-line bg-surface shadow-card">
          <table className="w-full min-w-[720px] text-sm">
            <thead className="bg-surface-muted text-left text-xs font-medium text-slate-500">
              <tr>
                <th scope="col" className="px-4 py-2.5">{t("credential.name")}</th>
                <th scope="col" className="px-4 py-2.5">{t("credential.apiKey")}</th>
                <th scope="col" className="px-4 py-2.5">{t("credential.references")}</th>
                <th scope="col" className="px-4 py-2.5">{t("credential.status")}</th>
                <th scope="col" className="px-4 py-2.5 text-right">{t("common.actions")}</th>
              </tr>
            </thead>
            <tbody>
              {visible.map((c) => {
                const refs: string[] = [];
                if (c.model_refs > 0) refs.push(t("credential.refModels", { count: c.model_refs }));
                if (c.mcp_refs > 0) refs.push(t("credential.refMCP", { count: c.mcp_refs }));
                const mask = maskOf(c);
                return (
                  <tr key={c.id} className="border-t border-line" data-testid={"credential-row-" + c.name}>
                    <td className="px-4 py-2.5 font-medium">{c.name}</td>
                    <td className="px-4 py-2.5 font-mono text-xs text-slate-600">
                      <span className="block max-w-[12rem] truncate" title={mask}>
                        {compactMask(mask)}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 text-xs text-slate-600">{refs.join(" · ") || "—"}</td>
                    <td className="px-4 py-2.5">
                      {c.enabled ? <Badge tone="green">{t("common.enabled")}</Badge> : <Badge>{t("common.disabled")}</Badge>}
                    </td>
                    <td className="px-4 py-2.5">
                      <div className="flex justify-end gap-1">
                        <Button variant="ghost" onClick={() => setEditing(c)}>{t("common.edit")}</Button>
                        <Button variant="danger-ghost" onClick={() => setDeleting(c)}>
                          {t("common.delete")}
                        </Button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {creating || editing ? (
        <CredentialFormDialog credential={editing} onClose={() => { setCreating(false); setEditing(null); }} />
      ) : null}
      <ConfirmDialog
        open={deleting !== null}
        title={deleting ? t("credential.deleteConfirm", { name: deleting.name }) : ""}
        danger
        busy={deletingBusy}
        onCancel={() => setDeleting(null)}
        onConfirm={() => !deletingBusy && deleting && void remove(deleting)}
      />
    </section>
  );
}
