import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import type { AgentDiscoverResponse, AgentResponse, Credential } from "@/api/types";
import { Drawer } from "@/components/ui/Overlay";
import { Badge, Button, ErrorText, Field, Input, Select } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";

interface Form {
  name: string;
  card_url: string;
  auth_mode: string;
  credential_id: number;
  timeout_seconds: number;
  description: string;
}

function initialForm(agent: AgentResponse | null): Form {
  return {
    name: agent?.name ?? "",
    card_url: agent?.card_url ?? "",
    auth_mode: agent?.auth_mode ?? "none",
    credential_id: agent?.credential_id ?? 0,
    timeout_seconds: agent?.timeout_seconds ?? 60,
    description: agent?.description ?? "",
  };
}

/** 表单转入参：凭据只在 credential 模式下提交，避免服务端拒绝残留的 credential_id。 */
function toInput(form: Form, includeName: boolean) {
  return {
    ...(includeName ? { name: form.name.trim() } : {}),
    card_url: form.card_url.trim(),
    auth_mode: form.auth_mode,
    credential_id: form.auth_mode === "credential" ? form.credential_id : 0,
    timeout_seconds: form.timeout_seconds,
    description: form.description,
  };
}

/** 探测端点只接受保存前的连接参数，不带描述等展示字段。 */
function toDiscoverInput(form: Form) {
  return {
    name: form.name.trim(),
    card_url: form.card_url.trim(),
    auth_mode: form.auth_mode,
    credential_id: form.auth_mode === "credential" ? form.credential_id : 0,
    timeout_seconds: form.timeout_seconds,
  };
}

/** 能力值按标量原样展示，对象/数组以 JSON 文本展示。 */
function formatCapability(value: unknown): string {
  if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") return String(value);
  return JSON.stringify(value);
}

export function AgentDrawer({ agent, onClose }: { agent: AgentResponse | null; onClose: () => void }) {
  const { t } = useI18n();
  const [form, setForm] = useState<Form>(() => initialForm(agent));
  const [error, setError] = useState("");
  const [discovery, setDiscovery] = useState<AgentDiscoverResponse | null>(null);
  const [discovering, setDiscovering] = useState(false);

  // 复用现有凭据下拉；响应里只有凭据名与 id，没有明文 token。
  const credentials = useQuery({
    queryKey: ["credentials"],
    queryFn: () => api<{ credentials: Credential[] }>("/admin/credentials"),
  });

  const save = useApiMutation([["agents"]], () =>
    api<AgentResponse>(agent ? "/admin/agents/" + agent.id : "/admin/agents", {
      method: agent ? "PUT" : "POST",
      body: JSON.stringify(toInput(form, agent === null)),
    }), { onSuccess: onClose });

  const set = <K extends keyof Form>(key: K, value: Form[K]) => setForm((f) => ({ ...f, [key]: value }));

  async function runDiscover() {
    setDiscovering(true);
    setError("");
    setDiscovery(null);
    try {
      setDiscovery(await api<AgentDiscoverResponse>("/admin/agents/discover", {
        method: "POST",
        body: JSON.stringify(toDiscoverInput(form)),
      }));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setDiscovering(false);
    }
  }

  function submit() {
    if (agent === null && form.name.trim() === "") {
      setError(t("agent.nameRequired"));
      return;
    }
    if (form.card_url.trim() === "") {
      setError(t("agent.cardUrlRequired"));
      return;
    }
    save.mutate();
  }

  const preview = discovery?.public_card;
  const skills = preview?.skills ?? [];
  const capabilities = Object.entries(preview?.capabilities ?? {});

  return (
    <Drawer
      open
      title={agent ? t("agent.edit") : t("agent.new")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={save.isPending} onClick={submit}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Field label={t("agent.name")} hint={agent ? t("agent.nameImmutable") : undefined}>
          <Input value={form.name} disabled={agent !== null} onChange={(e) => set("name", e.target.value)} />
        </Field>
        <Field label={t("agent.cardUrl")}>
          <Input value={form.card_url} onChange={(e) => set("card_url", e.target.value)} />
        </Field>
        <Field label={t("agent.authMode")}>
          <Select value={form.auth_mode} onChange={(e) => set("auth_mode", e.target.value)}>
            <option value="none">{t("agent.authNone")}</option>
            <option value="credential">{t("agent.credential")}</option>
          </Select>
        </Field>
        {form.auth_mode === "credential" ? (
          <Field label={t("agent.credential")}>
            <Select value={form.credential_id} onChange={(e) => set("credential_id", Number(e.target.value))}>
              <option value={0}>{t("agent.selectCredential")}</option>
              {(credentials.data?.credentials ?? []).map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </Select>
          </Field>
        ) : null}
        <Field label={t("agent.timeout")}>
          <Input
            type="number"
            min={1}
            value={form.timeout_seconds}
            onChange={(e) => set("timeout_seconds", Number(e.target.value))}
          />
        </Field>
        <Field label={t("agent.description")}>
          <Input value={form.description} onChange={(e) => set("description", e.target.value)} />
        </Field>
        <div className="space-y-2">
          <Button variant="secondary" onClick={() => void runDiscover()} disabled={discovering}>
            {t("agent.discover")}
          </Button>
          {preview ? (
            <div className="space-y-2 rounded-md border border-line p-2" data-testid="agent-discover-preview">
              <div className="text-sm font-medium">{preview.name || form.name}</div>
              <div className="text-xs text-slate-500">
                {t("agent.protocolVersion")}: {discovery?.protocol_version || "—"}
              </div>
              <div className="break-all font-mono text-xs text-slate-500">{discovery?.jsonrpc_url}</div>
              <div>
                <div className="mb-1 text-xs font-medium text-slate-700">{t("agent.skills")}</div>
                {skills.length === 0 ? (
                  <p className="text-xs text-slate-500">—</p>
                ) : (
                  <ul className="list-disc pl-5 text-xs text-slate-600">
                    {skills.map((skill, index) => (
                      <li key={(skill.id ?? "") + index}>
                        {[skill.name || skill.id || "—", skill.description].filter(Boolean).join(" · ")}
                      </li>
                    ))}
                  </ul>
                )}
              </div>
              <div>
                <div className="mb-1 text-xs font-medium text-slate-700">{t("agent.capabilities")}</div>
                {capabilities.length === 0 ? (
                  <p className="text-xs text-slate-500">—</p>
                ) : (
                  <div className="flex flex-wrap gap-1">
                    {capabilities.map(([key, value]) => (
                      <Badge key={key}>
                        {key}: {formatCapability(value)}
                      </Badge>
                    ))}
                  </div>
                )}
              </div>
            </div>
          ) : null}
        </div>
        {error ? <ErrorText>{error}</ErrorText> : null}
      </div>
    </Drawer>
  );
}
