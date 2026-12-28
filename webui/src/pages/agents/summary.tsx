import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState, type ReactNode } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";

import type {
  AgentErrorKindStat,
  AgentKeyAuthorization,
  AgentMethodStat,
  AgentRecentFailure,
  AgentResponse,
  AgentSummary,
  Credential,
} from "@/api/types";
import type { MessageKey } from "@/i18n/en";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import { Badge, Button, Card, Field, Input, PageHeader, Spinner } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { ApiError } from "@/lib/errors";
import { formatDateTime, formatLatency, formatNumber, isValidDateLabel, todayISO } from "@/lib/format";

type SummaryTab = "method" | "error" | "failure";

const SUMMARY_TABS: readonly SummaryTab[] = ["method", "error", "failure"];
const SUMMARY_TAB_KEYS: Record<SummaryTab, MessageKey> = {
  method: "agent.summary.tabMethod",
  error: "agent.summary.tabError",
  failure: "agent.summary.tabFailure",
};

// 调用失败类型到文案的映射；空串单独表示未知错误。
const CALL_ERROR_KEYS: Record<string, MessageKey> = {
  invalid_request: "agent.errorKind.invalid_request",
  client_canceled: "agent.errorKind.client_canceled",
  upstream_timeout: "agent.errorKind.upstream_timeout",
  upstream_unreachable: "agent.errorKind.upstream_unreachable",
  upstream_error: "agent.errorKind.upstream_error",
};

// 探测失败类型到文案的映射；与服务端健康缓存的封闭集合一致。
const PROBE_ERROR_KEYS: Record<string, MessageKey> = {
  timeout: "agent.probeError.timeout",
  unauthorized: "agent.probeError.unauthorized",
  unreachable: "agent.probeError.unreachable",
  invalid_card: "agent.probeError.invalid_card",
  invalid_config: "agent.probeError.invalid_config",
};

// 鉴权方式到文案的映射；与服务端允许的 auth_mode 取值一致。
const AUTH_MODE_KEYS: Record<string, MessageKey> = {
  none: "agent.authNone",
  credential: "agent.credential",
};

/** 失败率：没有调用时显示占位；否则保留一位小数并去掉尾随零。 */
function failureRateText(errorCalls: number, totalCalls: number): string {
  if (totalCalls <= 0) return "—";
  const percent = Math.round((errorCalls / totalCalls) * 1000) / 10;
  return (Number.isInteger(percent) ? percent.toFixed(0) : percent.toFixed(1)) + "%";
}

function InfoItem({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-slate-500">{label}</dt>
      <dd className="mt-0.5 break-words text-sm text-slate-800">{children}</dd>
    </div>
  );
}

/** OwnerCell 展示密钥所有者；名称为空时回退 #id，项目账号追加项目标签。 */
function OwnerCell({ name, id, type, projectLabel }: { name: string; id: number; type: string; projectLabel: string }) {
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      <span>{name || "#" + id}</span>
      {type === "project" ? <Badge>{projectLabel}</Badge> : null}
    </span>
  );
}

function SummaryNotFound({ title, hint, backLabel }: { title: string; hint: string; backLabel: string }) {
  return (
    <section className="space-y-4">
      <PageHeader title={title} />
      <p className="text-sm text-slate-600">{hint}</p>
      <Link className="text-sm font-medium text-blue-600 hover:underline dark:text-blue-300" to="/agents">
        <span aria-hidden="true">← </span>
        {backLabel}
      </Link>
    </section>
  );
}

/** RefreshGlyph 是刷新 icon：请求中使用旋转弧线表示进行中。 */
function RefreshGlyph({ spinning }: { spinning: boolean }) {
  return (
    <svg
      viewBox="0 0 16 16"
      aria-hidden="true"
      className={"h-3.5 w-3.5" + (spinning ? " animate-spin" : "")}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      {spinning ? (
        <path d="M8 1.8a6.2 6.2 0 1 1-4.4 1.8" />
      ) : (
        <>
          <path d="M12.9 8a4.9 4.9 0 1 1-1.4-3.4" />
          <path d="M13.1 2.6v2.8h-2.8" />
        </>
      )}
    </svg>
  );
}

export function AgentSummaryPage(): JSX.Element {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const { agentId } = useParams<{ agentId: string }>();
  const [searchParams, setSearchParams] = useSearchParams();

  const parsedId = agentId && /^\d+$/.test(agentId) ? Number(agentId) : NaN;
  const id = Number.isSafeInteger(parsedId) && parsedId > 0 ? parsedId : null;

  const rawStart = searchParams.get("start") ?? "";
  const rawEnd = searchParams.get("end") ?? "";
  const hasRangeParams = rawStart !== "" || rawEnd !== "";
  const rangesValid = isValidDateLabel(rawStart) && isValidDateLabel(rawEnd) && rawStart <= rawEnd;
  const appliedStart = rangesValid ? rawStart : todayISO(-6);
  const appliedEnd = rangesValid ? rawEnd : todayISO();
  const [draftStart, setDraftStart] = useState(appliedStart);
  const [draftEnd, setDraftEnd] = useState(appliedEnd);
  const rawTab = searchParams.get("tab");
  const tab: SummaryTab = rawTab === "error" || rawTab === "failure" ? rawTab : "method";

  useEffect(() => {
    setDraftStart(appliedStart);
    setDraftEnd(appliedEnd);
  }, [appliedStart, appliedEnd]);

  // 非法或倒置的 URL 区间回退默认区间，并从 URL 清理，避免刷新后再次触发。
  useEffect(() => {
    if (!hasRangeParams || rangesValid) return;
    setSearchParams(
      (previous) => {
        const next = new URLSearchParams(previous);
        next.delete("start");
        next.delete("end");
        return next;
      },
      { replace: true },
    );
  }, [hasRangeParams, rangesValid, setSearchParams]);

  const basePath = id === null ? "" : "/admin/agents/" + id;
  const detailQuery = useQuery({
    queryKey: ["agent", id],
    queryFn: () => api<AgentResponse>(basePath),
    enabled: id !== null,
  });
  // 凭据名独立查询；失败或找不到时由 fallback 显示 #credential_id，不阻断其他区块。
  const credentialsQuery = useQuery({
    queryKey: ["credentials"],
    queryFn: () => api<{ credentials: Credential[] }>("/admin/credentials"),
    enabled: id !== null,
  });

  const summaryParams = new URLSearchParams();
  summaryParams.set("start", appliedStart);
  summaryParams.set("end", appliedEnd);
  const summaryQuery = useQuery({
    queryKey: ["agent-summary", id, appliedStart, appliedEnd],
    queryFn: () => api<AgentSummary>(basePath + "/summary?" + summaryParams.toString()),
    // 详情加载成功后才请求汇总：详情 404 表示 Agent 不存在，不请求汇总。
    enabled: Boolean(detailQuery.data),
  });

  const probe = useApiMutation<AgentResponse, number>(
    [],
    (agentID) => api<AgentResponse>("/admin/agents/" + agentID + "/refresh", { method: "POST" }),
    {
      // useApiMutation 的 keys 只在成功时失效；刷新成功、502 或请求报错都要失效三个查询。
      onSettled: (_data, _error, agentID) => {
        void queryClient.invalidateQueries({ queryKey: ["agent", agentID] });
        void queryClient.invalidateQueries({ queryKey: ["agent-summary", agentID] });
        void queryClient.invalidateQueries({ queryKey: ["agents"] });
      },
    },
  );

  const notFound = {
    title: t("agent.summary.notFound"),
    hint: t("agent.summary.notFoundHint"),
    backLabel: t("agent.summary.back"),
  };

  if (id === null) {
    return <SummaryNotFound {...notFound} />;
  }
  if (detailQuery.isLoading) {
    return <Spinner label={t("common.loading")} />;
  }
  if (detailQuery.isError) {
    if (detailQuery.error instanceof ApiError && detailQuery.error.status === 404) {
      return <SummaryNotFound {...notFound} />;
    }
    return <QueryError error={detailQuery.error} onRetry={() => void detailQuery.refetch()} />;
  }
  const agent = detailQuery.data;
  if (!agent) {
    return <SummaryNotFound {...notFound} />;
  }

  function changeDate(nextStart: string, nextEnd: string) {
    setDraftStart(nextStart);
    setDraftEnd(nextEnd);
    if (isValidDateLabel(nextStart) && isValidDateLabel(nextEnd) && nextStart <= nextEnd) {
      setSearchParams(
        (previous) => {
          const next = new URLSearchParams(previous);
          next.set("start", nextStart);
          next.set("end", nextEnd);
          return next;
        },
        { replace: true },
      );
    }
  }

  function selectTab(nextTab: SummaryTab) {
    setSearchParams(
      (previous) => {
        const params = new URLSearchParams(previous);
        params.set("tab", nextTab);
        return params;
      },
      { replace: true },
    );
  }

  function callErrorLabel(kind: string): string {
    if (kind === "") return t("agent.errorKind.unknown");
    const key = CALL_ERROR_KEYS[kind];
    return key ? t(key) : kind;
  }

  function probeErrorLabel(kind: string): string {
    if (kind === "") return "—";
    const key = PROBE_ERROR_KEYS[kind];
    return key ? t(key) : kind;
  }

  const credentialName = new Map<number, string>();
  (credentialsQuery.data?.credentials ?? []).forEach((credential) => credentialName.set(credential.id, credential.name));
  const credentialLabel =
    agent.credential_id === 0 ? "—" : credentialName.get(agent.credential_id) ?? "#" + agent.credential_id;
  const authModeKey = AUTH_MODE_KEYS[agent.auth_mode];
  const authModeLabel = authModeKey ? t(authModeKey) : agent.auth_mode || "—";
  const rangeInvalid = !isValidDateLabel(draftStart) || !isValidDateLabel(draftEnd) || draftStart > draftEnd;

  const summary = summaryQuery.data;
  const rawSkills = agent.card?.skills;
  const skills = Array.isArray(rawSkills)
    ? rawSkills.filter((skill) => skill !== null && typeof skill === "object")
    : [];

  const methodColumns: Column<AgentMethodStat>[] = [
    { key: "method", header: t("agent.summary.col.method"), render: (row) => row.method || "—" },
    { key: "calls", header: t("agent.summary.col.calls"), render: (row) => formatNumber(row.calls) },
    { key: "errors", header: t("agent.summary.col.errors"), render: (row) => formatNumber(row.errors) },
    {
      key: "avgLatency",
      header: t("agent.summary.col.avgLatency"),
      render: (row) => formatLatency(row.avg_latency_ms),
    },
  ];
  const errorKindColumns: Column<AgentErrorKindStat>[] = [
    {
      key: "errorType",
      header: t("agent.summary.col.errorType"),
      render: (row) => callErrorLabel(row.error_kind),
    },
    { key: "calls", header: t("agent.summary.col.count"), render: (row) => formatNumber(row.calls) },
  ];
  const failureColumns: Column<AgentRecentFailure>[] = [
    { key: "time", header: t("agent.summary.col.time"), render: (row) => formatDateTime(row.created_at) },
    { key: "method", header: t("agent.summary.col.method"), render: (row) => row.method || "—" },
    {
      key: "key",
      header: t("agent.summary.col.key"),
      render: (row) => row.api_key_name || "#" + row.api_key_id,
    },
    {
      key: "owner",
      header: t("agent.summary.col.owner"),
      render: (row) => (
        <OwnerCell name={row.user_name} id={row.user_id} type={row.user_type} projectLabel={t("project.tag")} />
      ),
    },
    {
      key: "errorType",
      header: t("agent.summary.col.errorType"),
      render: (row) => callErrorLabel(row.error_kind),
    },
    {
      key: "statusCode",
      header: t("agent.summary.col.statusCode"),
      render: (row) => (row.status_code === 0 ? "—" : String(row.status_code)),
    },
    {
      key: "latency",
      header: t("agent.summary.col.latency"),
      render: (row) => formatLatency(row.latency_ms),
    },
  ];
  const authColumns: Column<AgentKeyAuthorization>[] = [
    {
      key: "key",
      header: t("agent.summary.col.key"),
      render: (row) => (
        <span className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{row.api_key_name || "#" + row.api_key_id}</span>
          {row.api_key_prefix ? (
            <code className="rounded bg-surface-muted px-1 py-0.5 font-mono text-xs">{row.api_key_prefix}</code>
          ) : null}
        </span>
      ),
    },
    {
      key: "owner",
      header: t("agent.summary.col.owner"),
      render: (row) => (
        <OwnerCell name={row.user_name} id={row.user_id} type={row.user_type} projectLabel={t("project.tag")} />
      ),
    },
    {
      key: "status",
      header: t("agent.summary.col.keyStatus"),
      render: (row) =>
        row.api_key_enabled ? (
          <Badge tone="green">{t("common.enabled")}</Badge>
        ) : (
          <Badge>{t("common.disabled")}</Badge>
        ),
    },
  ];

  return (
    <section className="space-y-4">
      <PageHeader
        title={agent.name}
        actions={
          <Link className="text-sm font-medium text-blue-600 hover:underline dark:text-blue-300" to="/agents">
            <span aria-hidden="true">← </span>
            {t("agent.summary.back")}
          </Link>
        }
      />

      <div data-testid="agent-summary-basic" className="rounded-2xl border border-line bg-surface p-5 shadow-card">
        <Badge tone={agent.enabled ? "green" : undefined}>
          {agent.enabled ? t("common.enabled") : t("common.disabled")}
        </Badge>
        <dl className="mt-3 grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2 lg:grid-cols-3">
          <InfoItem label={t("agent.description")}>{agent.description || "—"}</InfoItem>
          <InfoItem label={t("agent.cardUrl")}>
            <span className="break-all font-mono text-xs">{agent.card_url || "—"}</span>
          </InfoItem>
          <InfoItem label={t("agent.summary.jsonrpcUrl")}>
            <span className="break-all font-mono text-xs">{agent.jsonrpc_url || "—"}</span>
          </InfoItem>
          <InfoItem label={t("agent.protocolVersion")}>
            <Badge>{agent.protocol_version || "—"}</Badge>
          </InfoItem>
          <InfoItem label={t("agent.authMode")}>{authModeLabel}</InfoItem>
          <InfoItem label={t("agent.credential")}>{credentialLabel}</InfoItem>
          <InfoItem label={t("agent.timeout")}>{formatNumber(agent.timeout_seconds)}</InfoItem>
          <InfoItem label={t("agent.summary.cardFetchedAt")}>{formatDateTime(agent.card_fetched_at)}</InfoItem>
          <InfoItem label={t("agent.summary.created")}>{formatDateTime(agent.created_at)}</InfoItem>
          <InfoItem label={t("agent.summary.updated")}>{formatDateTime(agent.updated_at)}</InfoItem>
        </dl>
        <div className="mt-4" data-testid="agent-skills-section">
          <h2 className="text-sm font-medium text-slate-700">{t("agent.summary.skillsTitle")}</h2>
          {skills.length === 0 ? (
            <p className="mt-1 text-xs text-slate-500">{t("agent.summary.noSkills")}</p>
          ) : (
            <ul className="mt-2 list-disc space-y-1 pl-5 text-sm text-slate-600">
              {skills.map((skill, index) => (
                <li key={(skill.id ?? "") + index}>
                  {[skill.name || skill.id || "—", skill.description].filter(Boolean).join(" · ")}
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>

      {summaryQuery.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : summaryQuery.isError ? (
        <QueryError error={summaryQuery.error} onRetry={() => void summaryQuery.refetch()} />
      ) : summary ? (
        <>
          <div data-testid="agent-health-section" className="rounded-2xl border border-line bg-surface p-5 shadow-card">
            <h2 className="text-sm font-medium text-slate-700">{t("agent.summary.healthTitle")}</h2>
            <div className="mt-3">
              <div className="flex flex-wrap items-center gap-2">
                {summary.health === null ? (
                  <Badge>{t("agent.summary.healthNever")}</Badge>
                ) : (
                  <Badge tone={summary.health.ok ? "green" : "red"}>
                    {t(summary.health.ok ? "agent.summary.healthOk" : "agent.summary.healthFail")}
                  </Badge>
                )}
                <Button
                  variant="ghost"
                  aria-label={t("agent.summary.probeAgain")}
                  title={t("agent.summary.probeAgain")}
                  onClick={() => probe.mutate(agent.id)}
                  disabled={probe.isPending}
                >
                  <RefreshGlyph spinning={probe.isPending} />
                </Button>
              </div>
              {summary.health === null ? null : (
                <dl className="mt-3 grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2 lg:grid-cols-3">
                  <InfoItem label={t("agent.summary.probedAt")}>{formatDateTime(summary.health.probed_at)}</InfoItem>
                  {summary.health.ok ? (
                    <InfoItem label={t("agent.summary.skillCount")}>
                      {formatNumber(summary.health.skill_count)}
                    </InfoItem>
                  ) : null}
                  {summary.health.ok || summary.health.latency_ms > 0 ? (
                    <InfoItem label={t("agent.summary.latency")}>
                      {formatLatency(summary.health.latency_ms)}
                    </InfoItem>
                  ) : null}
                  {summary.health.ok ? null : (
                    <InfoItem label={t("agent.summary.col.errorType")}>
                      {probeErrorLabel(summary.health.error_kind)}
                    </InfoItem>
                  )}
                </dl>
              )}
            </div>
          </div>

          <div data-testid="agent-calls-section" className="rounded-2xl border border-line bg-surface p-5 shadow-card">
            <div className="flex flex-wrap items-end justify-between gap-3">
              <h2 className="text-sm font-medium text-slate-700">{t("agent.summary.callsTitle")}</h2>
              <div className="flex flex-wrap items-end gap-2">
                <Field label={t("usage.start")}>
                  <Input
                    type="date"
                    value={draftStart}
                    onChange={(event) => changeDate(event.target.value, draftEnd)}
                  />
                </Field>
                <Field label={t("usage.end")}>
                  <Input
                    type="date"
                    value={draftEnd}
                    onChange={(event) => changeDate(draftStart, event.target.value)}
                  />
                </Field>
              </div>
            </div>
            {rangeInvalid ? (
              <p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-400">
                {t("agent.summary.rangeInvalid")}
              </p>
            ) : null}
            <div className="mt-3 grid grid-cols-2 gap-3 md:grid-cols-4">
              <Card
                title={t("agent.summary.totalCalls")}
                value={formatNumber(summary.calls.total_calls)}
                valueTestId="agent-summary-total-calls"
              />
              <Card
                title={t("agent.summary.errorCalls")}
                value={formatNumber(summary.calls.error_calls)}
                valueTestId="agent-summary-error-calls"
              />
              <Card
                title={t("agent.summary.failureRate")}
                value={failureRateText(summary.calls.error_calls, summary.calls.total_calls)}
                valueTestId="agent-summary-failure-rate"
              />
              <Card
                title={t("agent.summary.avgLatency")}
                value={formatLatency(summary.calls.avg_latency_ms)}
                valueTestId="agent-summary-avg-latency"
              />
            </div>
            <div
              className="mb-3 mt-4 flex w-fit gap-1 rounded-xl border border-line bg-surface-muted/60 p-1"
              role="tablist"
            >
              {SUMMARY_TABS.map((key) => (
                <button
                  key={key}
                  type="button"
                  role="tab"
                  id={`agent-summary-tab-${key}`}
                  aria-controls="agent-summary-tabpanel"
                  aria-selected={tab === key}
                  className={
                    "whitespace-nowrap rounded-lg px-3 py-1.5 text-sm font-medium transition-colors " +
                    (tab === key
                      ? "bg-surface text-blue-700 shadow-sm dark:text-blue-300"
                      : "text-slate-500 hover:text-slate-900")
                  }
                  onClick={() => selectTab(key)}
                >
                  {t(SUMMARY_TAB_KEYS[key])}
                </button>
              ))}
            </div>
            <div role="tabpanel" id="agent-summary-tabpanel" aria-labelledby={`agent-summary-tab-${tab}`}>
              {tab === "method" ? (
                <Table
                  columns={methodColumns}
                  rows={summary.calls.by_method}
                  rowKey={(row) => row.method || "(unknown)"}
                  empty={<p className="text-sm text-slate-500">{t("agent.summary.emptyByMethod")}</p>}
                />
              ) : tab === "error" ? (
                <Table
                  columns={errorKindColumns}
                  rows={summary.calls.by_error_kind}
                  rowKey={(row) => row.error_kind || "(empty)"}
                  empty={<p className="text-sm text-slate-500">{t("agent.summary.emptyByError")}</p>}
                />
              ) : (
                <Table
                  columns={failureColumns}
                  rows={summary.calls.recent_failures}
                  rowKey={(row) => `${row.created_at}-${row.request_id}-${row.method}-${row.api_key_id}`}
                  empty={<p className="text-sm text-slate-500">{t("agent.summary.emptyFailures")}</p>}
                />
              )}
            </div>
          </div>

          <div data-testid="agent-auth-section" className="rounded-2xl border border-line bg-surface p-5 shadow-card">
            <h2 className="text-sm font-medium text-slate-700">{t("agent.summary.authTitle")}</h2>
            <p className="mt-1 text-xs text-slate-500">{t("agent.summary.authHint")}</p>
            {summary.authorizations.length === 0 ? (
              <p className="mt-3 text-sm text-slate-500">{t("agent.summary.authEmpty")}</p>
            ) : (
              <div className="mt-3">
                <Table columns={authColumns} rows={summary.authorizations} rowKey={(row) => row.api_key_id} />
              </div>
            )}
          </div>
        </>
      ) : (
        <Spinner label={t("common.loading")} />
      )}
    </section>
  );
}
