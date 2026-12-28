import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import type {
  AdminQuotaRequestListResponse,
  QuotaRequest,
  QuotaRequestStatus,
  QuotaUnit,
} from "@/api/types";
import { Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import {
  Badge,
  Button,
  EmptyState,
  Field,
  PageHeader,
  Spinner,
} from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { formatQuotaAmount } from "@/lib/quotaRules";

const STATUS_KEYS: Record<QuotaRequestStatus, MessageKey> = {
  pending: "quotaRequest.statusPending",
  approved: "quotaRequest.statusApproved",
  rejected: "quotaRequest.statusRejected",
  withdrawn: "quotaRequest.statusWithdrawn",
  expired: "quotaRequest.statusExpired",
};

const STATUS_TONES: Record<QuotaRequestStatus, "amber" | "green" | "red" | "slate"> = {
  pending: "amber",
  approved: "green",
  rejected: "red",
  withdrawn: "slate",
  expired: "slate",
};

type Tab = "pending" | "processed";
type Decision = "approve" | "reject";

/** formatRequestAmount 把请求单的整数量额按单位格式化为展示文本（cost 先换算成纳元字符串）。 */
function formatRequestAmount(amount: number, unit: QuotaUnit, currency: string): string {
  return formatQuotaAmount(
    unit === "cost" ? (BigInt(amount) * 1_000_000_000n).toString() : String(amount),
    unit,
    currency,
  );
}

/** QuotaRequestsPage 是管理员的提额审批页：待审批单可批准/拒绝，已处理单只读展示处理结果。 */
export function QuotaRequestsPage() {
  const { t } = useI18n();
  const [tab, setTab] = useState<Tab>("pending");
  const [deciding, setDeciding] = useState<{ request: QuotaRequest; decision: Decision } | null>(
    null,
  );
  const list = useQuery({
    queryKey: ["quota-requests"],
    queryFn: () => api<AdminQuotaRequestListResponse>("/admin/quota-requests"),
  });
  const requests = list.data?.requests ?? [];
  const currency = list.data?.platform_currency ?? "";
  const pending = requests.filter((r) => r.status === "pending");
  const processed = requests.filter((r) => r.status !== "pending");

  const decide = useApiMutation<QuotaRequest, { request: QuotaRequest; decision: Decision; note: string }>(
    [["quota-requests"]],
    ({ request, decision, note }) =>
      api<QuotaRequest>("/admin/quota-requests/" + request.id + "/" + decision, {
        method: "POST",
        body: JSON.stringify(note === "" ? {} : { note }),
      }),
    { onSuccess: () => setDeciding(null) },
  );

  const baseColumns: Column<QuotaRequest>[] = [
    {
      key: "month",
      header: t("quotaRequest.month"),
      render: (r) => <span className="tabular-nums">{r.month}</span>,
    },
    {
      key: "target",
      header: t("quotaRequest.target"),
      render: (r) => r.target_name || "—",
    },
    {
      key: "applicant",
      header: t("quotaRequest.applicant"),
      render: (r) => r.requester_name || "—",
    },
    {
      key: "amount",
      header: t("quotaRequest.addAmount"),
      render: (r) => (
        <span className="tabular-nums">{formatRequestAmount(r.amount, r.unit, currency)}</span>
      ),
    },
    {
      key: "reason",
      header: t("quotaRequest.reason"),
      render: (r) => <span className="text-slate-700">{r.reason}</span>,
    },
  ];

  const columns: Column<QuotaRequest>[] =
    tab === "pending"
      ? [
          ...baseColumns,
          {
            key: "submittedAt",
            header: t("quotaRequest.submittedAt"),
            render: (r) => formatDateTime(r.created_at),
          },
          {
            key: "actions",
            header: t("common.actions"),
            render: (r) => (
              <div className="flex gap-1">
                <Button
                  variant="ghost"
                  onClick={() => setDeciding({ request: r, decision: "approve" })}
                >
                  {t("quotaRequest.approve")}
                </Button>
                <Button
                  variant="danger-ghost"
                  onClick={() => setDeciding({ request: r, decision: "reject" })}
                >
                  {t("quotaRequest.reject")}
                </Button>
              </div>
            ),
          },
        ]
      : [
          ...baseColumns,
          {
            key: "status",
            header: t("quotaRequest.status"),
            render: (r) => <Badge tone={STATUS_TONES[r.status]}>{t(STATUS_KEYS[r.status])}</Badge>,
          },
          {
            key: "approver",
            header: t("quotaRequest.approver"),
            render: (r) => r.approver_name || "—",
          },
          {
            key: "approverNote",
            header: t("quotaRequest.approverNote"),
            render: (r) => r.approver_note || "—",
          },
          {
            key: "decidedAt",
            header: t("quotaRequest.decidedAt"),
            render: (r) => formatDateTime(r.decided_at),
          },
        ];

  const empty =
    tab === "pending" ? (
      <EmptyState title={t("quotaRequest.emptyPending")} />
    ) : (
      <EmptyState title={t("quotaRequest.emptyProcessed")} />
    );

  return (
    <section>
      <PageHeader title={t("nav.quotaRequests")} />
      <div
        role="tablist"
        aria-label={t("nav.quotaRequests")}
        className="mb-4 flex w-full gap-1 overflow-x-auto rounded-xl border border-line bg-surface p-1 shadow-sm sm:w-fit"
      >
        {(["pending", "processed"] as const).map((key) => (
          <button
            key={key}
            type="button"
            role="tab"
            id={"quota-requests-tab-" + key}
            aria-selected={tab === key}
            aria-controls={"quota-requests-panel-" + key}
            className={
              "whitespace-nowrap rounded-lg px-3 py-1.5 text-sm font-medium transition-colors " +
              (tab === key
                ? "bg-blue-600 text-[rgb(var(--c-on-accent))] shadow-sm"
                : "text-slate-600 hover:bg-surface-hover hover:text-slate-900")
            }
            onClick={() => setTab(key)}
          >
            {t(key === "pending" ? "quotaRequest.tabPending" : "quotaRequest.tabProcessed")}
          </button>
        ))}
      </div>

      <div
        role="tabpanel"
        id={"quota-requests-panel-" + tab}
        aria-labelledby={"quota-requests-tab-" + tab}
      >
        {list.isError ? (
          <QueryError error={list.error} onRetry={() => void list.refetch()} />
        ) : list.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : (
          <Table
            columns={columns}
            rows={tab === "pending" ? pending : processed}
            rowKey={(r) => r.id}
            empty={empty}
          />
        )}
      </div>

      {deciding ? (
        <DecisionDrawer
          key={deciding.request.id + ":" + deciding.decision}
          request={deciding.request}
          decision={deciding.decision}
          currency={currency}
          busy={decide.isPending}
          onCancel={() => setDeciding(null)}
          onConfirm={(note) => decide.mutate({ request: deciding.request, decision: deciding.decision, note })}
        />
      ) : null}
    </section>
  );
}

/** DecisionDrawer 收集审批备注并确认批准/拒绝；空备注提交时不带 note。 */
function DecisionDrawer({
  request,
  decision,
  currency,
  busy,
  onCancel,
  onConfirm,
}: {
  request: QuotaRequest;
  decision: Decision;
  currency: string;
  busy: boolean;
  onCancel: () => void;
  onConfirm: (note: string) => void;
}) {
  const { t } = useI18n();
  const [note, setNote] = useState("");
  const labelKey: MessageKey = decision === "approve" ? "quotaRequest.approve" : "quotaRequest.reject";

  return (
    <Drawer
      open
      title={t(labelKey)}
      onClose={onCancel}
      footer={
        <>
          <Button variant="secondary" onClick={onCancel}>
            {t("common.cancel")}
          </Button>
          <Button
            variant={decision === "reject" ? "danger" : "primary"}
            disabled={busy}
            onClick={() => onConfirm(note.trim())}
          >
            {t(labelKey)}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <p className="text-sm text-slate-600">
          {t("quotaRequest.target")}: {request.target_name || "—"}
          {" · "}
          {t("quotaRequest.applicant")}: {request.requester_name || "—"}
        </p>
        <p className="text-sm text-slate-600">
          {t("quotaRequest.month")}: {request.month}
          {" · "}
          {t("quotaRequest.addAmount")}: {formatRequestAmount(request.amount, request.unit, currency)}
        </p>
        <p className="text-sm text-slate-600">
          {t("quotaRequest.reason")}: {request.reason}
        </p>
        <Field label={t("quotaRequest.decisionNote")}>
          <textarea
            className="min-h-24 w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm text-slate-900 shadow-sm outline-none placeholder:text-slate-500 hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </Field>
      </div>
    </Drawer>
  );
}
