import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

import type {
  QuotaRequest,
  QuotaRequestListResponse,
  QuotaRequestStatus,
  QuotaUnit,
  QuotaUsageResponse,
} from "@/api/types";
import { Drawer } from "@/components/ui/Overlay";
import { QueryError } from "@/components/ui/QueryError";
import { Table, type Column } from "@/components/ui/Table";
import {
  Badge,
  Button,
  EmptyState,
  ErrorText,
  Field,
  Input,
  PageHeader,
  Spinner,
} from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { formatQuotaAmount } from "@/lib/quotaRules";

import { RuleUsageList } from "../summary/RuleUsageList";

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

/** formatRequestAmount 把请求单的整数量额按单位格式化为展示文本（cost 先换算成纳元字符串）。 */
function formatRequestAmount(amount: number, unit: QuotaUnit, currency: string): string {
  return formatQuotaAmount(
    unit === "cost" ? (BigInt(amount) * 1_000_000_000n).toString() : String(amount),
    unit,
    currency,
  );
}

/** MyQuotaPage 是普通用户的自助配额页：只访问 /api/user/quota 与 /api/user/quota-requests；项目管理员传 projectId 查看项目配额。 */
export function MyQuotaPage({ projectId }: { projectId?: number }) {
  const { t } = useI18n();
  const [requesting, setRequesting] = useState(false);
  const projectQuery = projectId === undefined ? "" : "?project_id=" + projectId;
  const quota = useQuery({
    queryKey: projectId === undefined ? ["my-quota"] : ["my-quota", projectId],
    queryFn: () => api<QuotaUsageResponse>("/api/user/quota" + projectQuery),
  });
  const requests = useQuery({
    queryKey: projectId === undefined ? ["my-quota-requests"] : ["my-quota-requests", projectId],
    queryFn: () => api<QuotaRequestListResponse>("/api/user/quota-requests" + projectQuery),
  });
  const usages = quota.data?.usages ?? [];
  const monthly = requests.data?.monthly_increase;
  const eligible = monthly?.eligible === true;
  const currency = requests.data?.platform_currency ?? "";

  const withdraw = useApiMutation([["my-quota-requests"], ["my-quota"]], (id: number) =>
    api<QuotaRequest>("/api/user/quota-requests/" + id + "/withdraw" + projectQuery, {
      method: "POST",
    }),
  );

  const columns: Column<QuotaRequest>[] = [
    {
      key: "month",
      header: t("quotaRequest.month"),
      render: (r) => <span className="tabular-nums">{r.month}</span>,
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
      key: "submittedAt",
      header: t("quotaRequest.submittedAt"),
      render: (r) => formatDateTime(r.created_at),
    },
    {
      key: "actions",
      header: t("common.actions"),
      render: (r) =>
        r.status === "pending" ? (
          <Button variant="ghost" disabled={withdraw.isPending} onClick={() => withdraw.mutate(r.id)}>
            {t("quotaRequest.withdraw")}
          </Button>
        ) : null,
    },
  ];

  return (
    <section>
      <PageHeader title={t("nav.myQuota")} />
      {quota.isError ? (
        <QueryError error={quota.error} onRetry={() => void quota.refetch()} />
      ) : quota.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : usages.length === 0 ? (
        <EmptyState title={t("my.quota.empty")} />
      ) : (
        <div className="rounded-2xl border border-line bg-surface p-5 shadow-card">
          <h2 className="mb-3 text-sm font-medium text-slate-700">{t("my.quota.title")}</h2>
          <RuleUsageList rules={[]} usages={usages} currency="" />
        </div>
      )}

      <div className="mt-6">
        <div className="mb-3 flex flex-wrap items-end justify-between gap-2">
          <div>
            <h2 className="text-sm font-medium text-slate-700">{t("quotaRequest.listTitle")}</h2>
            {requests.isSuccess ? (
              eligible && monthly ? (
                <p className="mt-1 text-xs text-slate-500">
                  {t("quotaRequest.currentLimit")}:{" "}
                  {formatRequestAmount(monthly.limit, monthly.unit, currency)}
                  {" · "}
                  {t("quotaRequest.approvedThisMonth")}:{" "}
                  {formatRequestAmount(monthly.approved_amount, monthly.unit, currency)}
                </p>
              ) : (
                <p className="mt-1 text-xs text-slate-500">{t("quotaRequest.noEligible")}</p>
              )
            ) : null}
          </div>
          {eligible ? <Button onClick={() => setRequesting(true)}>{t("quotaRequest.apply")}</Button> : null}
        </div>
        {requests.isError ? (
          <QueryError error={requests.error} onRetry={() => void requests.refetch()} />
        ) : requests.isLoading ? (
          <Spinner label={t("common.loading")} />
        ) : (
          <Table
            columns={columns}
            rows={requests.data?.requests ?? []}
            rowKey={(r) => r.id}
            empty={<EmptyState title={t("quotaRequest.empty")} />}
          />
        )}
      </div>

      {eligible && requesting ? (
        <RequestDrawer projectQuery={projectQuery} onClose={() => setRequesting(false)} />
      ) : null}
    </section>
  );
}

/** RequestDrawer 收集追加额度和原因并提交提额申请；校验与接口错误都在对话框内展示。 */
function RequestDrawer({
  projectQuery,
  onClose,
}: {
  projectQuery: string;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const [amount, setAmount] = useState("");
  const [reason, setReason] = useState("");
  const [error, setError] = useState("");

  const submit = useApiMutation<QuotaRequest, { amount: number; reason: string }>(
    [["my-quota-requests"], ["my-quota"]],
    (body) =>
      api<QuotaRequest>("/api/user/quota-requests" + projectQuery, {
        method: "POST",
        body: JSON.stringify(body),
      }),
    {
      onSuccess: onClose,
      onError: (err) => setError(err.message),
    },
  );

  function handleSubmit() {
    setError("");
    const parsed = Number(amount);
    if (!Number.isSafeInteger(parsed) || parsed <= 0) {
      setError(t("quotaRequest.amountInvalid"));
      return;
    }
    if (reason.trim() === "") {
      setError(t("common.required"));
      return;
    }
    submit.mutate({ amount: parsed, reason: reason.trim() });
  }

  return (
    <Drawer
      open
      title={t("quotaRequest.applyTitle")}
      onClose={onClose}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button onClick={handleSubmit} disabled={submit.isPending}>
            {t("quotaRequest.submit")}
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        <Field label={t("quotaRequest.addAmount")}>
          <Input
            type="number"
            min={1}
            step={1}
            value={amount}
            onChange={(e) => setAmount(e.target.value)}
          />
        </Field>
        <Field label={t("quotaRequest.reason")}>
          <textarea
            className="min-h-24 w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm text-slate-900 shadow-sm outline-none placeholder:text-slate-500 hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            placeholder={t("quotaRequest.reasonPlaceholder")}
          />
        </Field>
        {error ? <ErrorText>{error}</ErrorText> : null}
      </div>
    </Drawer>
  );
}
