import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import type { AgentUASample, AgentUASamplesResponse } from "@/api/types";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime, formatNumber } from "@/lib/format";

import { Badge, Button, EmptyState, ErrorText, Input, Spinner } from "./ui/primitives";

// 三种分类结果与状态徽标一一对应：显式规则命中 / 默认前缀回退 / 未匹配。
const KIND_KEYS = {
  rule: "settings.agentUASampleKindRule",
  prefix: "settings.agentUASampleKindPrefix",
  none: "settings.agentUASampleKindNone",
} as const;

const KIND_TONES = { rule: "green", prefix: "amber", none: "slate" } as const;

function matches(sample: AgentUASample, search: string): boolean {
  const q = search.trim().toLowerCase();
  if (!q) return true;
  return sample.user_agent.toLowerCase().includes(q) || sample.agent.toLowerCase().includes(q);
}

/** AgentUASamplesTable 展示已观察到的原始 User-Agent 及按当前规则的实时分类。 */
export function AgentUASamplesTable() {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const query = useQuery({
    queryKey: ["agent-ua-samples"],
    queryFn: () => api<AgentUASamplesResponse>("/admin/settings/agent-ua-samples"),
  });

  const samples = query.data?.samples ?? [];
  const rows = samples.filter((sample) => matches(sample, search));
  const message = query.error instanceof Error ? query.error.message : String(query.error ?? "");

  return (
    <div className="mt-4 rounded-2xl border border-line bg-surface p-5 shadow-card" data-testid="agent-ua-samples">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm font-medium text-slate-700">{t("settings.agentUASamples")}</div>
        <Button
          variant="secondary"
          size="sm"
          onClick={() => void query.refetch()}
          disabled={query.isFetching}
          data-testid="agent-ua-samples-refresh"
        >
          {t("settings.agentUASamplesRefresh")}
        </Button>
      </div>
      <p className="mb-3 mt-1 text-xs leading-relaxed text-slate-500">{t("settings.agentUASamplesHint")}</p>
      <div className="mb-3 max-w-sm">
        <Input
          type="search"
          value={search}
          placeholder={t("settings.agentUASamplesSearch")}
          aria-label={t("settings.agentUASamplesSearch")}
          onChange={(e) => setSearch(e.target.value)}
          data-testid="agent-ua-samples-search"
        />
      </div>
      {query.isError ? (
        <div data-testid="agent-ua-samples-error">
          <ErrorText>{message}</ErrorText>
        </div>
      ) : query.isPending ? (
        <Spinner label={t("common.loading")} />
      ) : rows.length === 0 ? (
        <div data-testid="agent-ua-samples-empty">
          <EmptyState title={t(samples.length > 0 ? "settings.agentUASamplesNoMatch" : "settings.agentUASamplesEmpty")} />
        </div>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-line">
          <table className="min-w-full divide-y divide-line text-sm">
            <thead className="bg-surface-muted/70 text-left text-[11px] font-semibold uppercase tracking-wide text-slate-500">
              <tr>
                <th scope="col" className="px-4 py-3">{t("settings.agentUASamplesColumnUA")}</th>
                <th scope="col" className="px-4 py-3">{t("settings.agentUASamplesColumnCount")}</th>
                <th scope="col" className="px-4 py-3">{t("settings.agentUASamplesColumnLastSeen")}</th>
                <th scope="col" className="px-4 py-3">{t("settings.agentUASamplesColumnAgent")}</th>
                <th scope="col" className="px-4 py-3">{t("settings.agentUASamplesColumnStatus")}</th>
                <th scope="col" className="px-4 py-3">{t("settings.agentUASamplesColumnRule")}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {rows.map((sample) => (
                <tr key={sample.user_agent} className="transition-colors hover:bg-surface-hover/70" data-testid="agent-ua-samples-row">
                  <td className="max-w-[320px] px-4 py-3 align-middle">
                    <span
                      className="block truncate font-mono text-xs"
                      title={`${sample.user_agent}\n${t("settings.agentUASamplesFirstSeen", { date: formatDateTime(sample.first_seen_at) })}`}
                      data-testid="agent-ua-samples-ua"
                    >
                      {sample.user_agent}
                    </span>
                  </td>
                  <td className="px-4 py-3 align-middle tabular-nums" data-testid="agent-ua-samples-count">
                    {formatNumber(sample.request_count)}
                  </td>
                  <td className="whitespace-nowrap px-4 py-3 align-middle" data-testid="agent-ua-samples-last-seen">
                    {formatDateTime(sample.last_seen_at)}
                  </td>
                  <td className="px-4 py-3 align-middle" data-testid="agent-ua-samples-agent">
                    {sample.agent || "—"}
                  </td>
                  <td className="px-4 py-3 align-middle" data-testid="agent-ua-samples-status">
                    <Badge tone={KIND_TONES[sample.match_kind]}>{t(KIND_KEYS[sample.match_kind])}</Badge>
                  </td>
                  <td className="px-4 py-3 align-middle tabular-nums" data-testid="agent-ua-samples-rule">
                    {/* 界面用 1-based 编号，接口的 matched_rule_index 是 0-based。 */}
                    {sample.match_kind === "rule" ? `#${sample.matched_rule_index + 1}` : "—"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
