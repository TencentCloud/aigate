import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router-dom";

import type { NotificationItem, NotificationList } from "@/api/types";
import { QueryError } from "@/components/ui/QueryError";
import { useToast } from "@/components/ui/Toast";
import { Button, EmptyState, PageHeader, Spinner } from "@/components/ui/primitives";
import { useApiMutation } from "@/hooks/useApiMutation";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { formatDateTime } from "@/lib/format";

type NotificationTab = "all" | "unread";
const PAGE_SIZE = 20;

/** MyNotificationsPage 是个人站内通知列表：支持未读筛选、分页与标记已读后跳转站内链接。 */
export function MyNotificationsPage() {
  const { t } = useI18n();
  const navigate = useNavigate();
  const client = useQueryClient();
  const toast = useToast();
  const [tab, setTab] = useState<NotificationTab>("all");
  const [page, setPage] = useState(1);

  const query = useQuery({
    queryKey: ["notifications", tab, page],
    queryFn: () =>
      api<NotificationList>(
        `/api/user/notifications?status=${tab}&page=${page}&page_size=${PAGE_SIZE}`,
      ),
  });
  const items = query.data?.notifications ?? [];
  const total = query.data?.total ?? 0;
  const unread = query.data?.unread_count ?? 0;

  const markAllRead = useApiMutation(
    [["notifications"], ["notifications-unread"]],
    () => api("/api/user/notifications/read-all", { method: "POST" }),
  );

  function selectTab(next: NotificationTab) {
    setTab(next);
    setPage(1);
  }

  async function openItem(item: NotificationItem) {
    if (!item.read_at) {
      try {
        await api(`/api/user/notifications/${item.id}/read`, { method: "POST" });
        await client.invalidateQueries({ queryKey: ["notifications"] });
        await client.invalidateQueries({ queryKey: ["notifications-unread"] });
      } catch (err) {
        toast(err instanceof Error && err.message ? err.message : String(err));
      }
    }
    // 只跟随站内绝对路径，拒绝 //host 这类协议相对外链；正文按纯文本渲染。
    if (item.link.startsWith("/") && !item.link.startsWith("//")) {
      navigate(item.link);
    }
  }

  return (
    <section>
      <PageHeader
        title={t("nav.myNotifications")}
        actions={
          <Button
            variant="secondary"
            onClick={() => markAllRead.mutate()}
            disabled={unread === 0 || markAllRead.isPending}
          >
            {t("notification.markAllRead")}
          </Button>
        }
      />
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <Button
          size="sm"
          variant={tab === "all" ? "primary" : "secondary"}
          aria-pressed={tab === "all"}
          onClick={() => selectTab("all")}
        >
          {t("notification.all")}
        </Button>
        <Button
          size="sm"
          variant={tab === "unread" ? "primary" : "secondary"}
          aria-pressed={tab === "unread"}
          onClick={() => selectTab("unread")}
        >
          {t("notification.unread")}
        </Button>
      </div>
      {query.isError ? (
        <QueryError error={query.error} onRetry={() => void query.refetch()} />
      ) : query.isLoading ? (
        <Spinner label={t("common.loading")} />
      ) : items.length === 0 ? (
        <EmptyState
          title={tab === "unread" ? t("notification.emptyUnread") : t("notification.empty")}
        />
      ) : (
        <>
          <ul className="divide-y divide-line overflow-hidden rounded-2xl border border-line bg-surface shadow-card">
            {items.map((item) => {
              const isUnread = !item.read_at;
              return (
                <li
                  key={item.id}
                  data-testid={`notification-${item.id}`}
                  className="flex cursor-pointer gap-3 px-4 py-3 transition-colors hover:bg-surface-hover/70"
                  onClick={() => void openItem(item)}
                >
                  <span className="mt-1.5 flex h-2 w-2 shrink-0 items-center justify-center">
                    {isUnread ? (
                      <span
                        data-testid="notification-unread-dot"
                        aria-hidden="true"
                        className="h-2 w-2 rounded-full bg-blue-600"
                      />
                    ) : null}
                  </span>
                  <div className="min-w-0 flex-1 space-y-1">
                    <span
                      className={
                        "block text-sm " +
                        (isUnread ? "font-semibold text-slate-900" : "font-medium text-slate-700")
                      }
                    >
                      {item.title}
                    </span>
                    {item.body ? (
                      <p className="whitespace-pre-wrap break-words text-sm text-slate-600">
                        {item.body}
                      </p>
                    ) : null}
                    <div className="text-xs text-slate-500">{formatDateTime(item.created_at)}</div>
                  </div>
                  {item.link ? (
                    <Button
                      variant="secondary"
                      size="sm"
                      className="self-start"
                      onClick={(event) => {
                        event.stopPropagation();
                        void openItem(item);
                      }}
                    >
                      {t("notification.open")}
                    </Button>
                  ) : null}
                </li>
              );
            })}
          </ul>
          <div className="mt-4 flex items-center justify-end gap-2">
            <Button
              variant="secondary"
              size="sm"
              disabled={page <= 1}
              onClick={() => setPage((current) => Math.max(1, current - 1))}
            >
              {t("notification.prev")}
            </Button>
            <Button
              variant="secondary"
              size="sm"
              disabled={page * PAGE_SIZE >= total}
              onClick={() => setPage((current) => current + 1)}
            >
              {t("notification.next")}
            </Button>
          </div>
        </>
      )}
    </section>
  );
}