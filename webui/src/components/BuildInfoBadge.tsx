import { useEffect, useState } from "react";

import type { BuildInfo } from "@/api/types";
import { useI18n } from "@/i18n";

/** 构建信息展示在侧栏底部：版本号常显，commit/构建时间等细节走 title 悬浮提示。 */

export function BuildInfoBadge() {
  const { t } = useI18n();
  const [info, setInfo] = useState<BuildInfo | null>(null);

  // 仅取一次：构建信息随二进制固定，不轮询。失败时静默隐藏，不影响侧栏。
  useEffect(() => {
    let cancelled = false;
    fetch("/version")
      .then((res) => (res.ok ? (res.json() as Promise<BuildInfo>) : null))
      .then((body) => {
        if (!cancelled && body) setInfo(body);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  if (!info) return null;

  const unknown = t("version.unknown");
  const value = (raw: string) => (raw && raw !== "unknown" ? raw : unknown);
  const tooltip = [
    `${t("version.commit")}: ${value(info.commit)}`,
    `${t("version.buildTime")}: ${value(info.build_time)}`,
    `${t("version.startedAt")}: ${value(info.started_at)}`,
    `${t("version.goVersion")}: ${value(info.go_version)}`,
    ...(info.dirty ? [t("version.dirty")] : []),
  ].join("\n");

  return (
    <div
      className="flex items-center gap-2 border-t border-line px-4 py-3 text-slate-500"
      title={tooltip}
      data-testid="build-info"
    >
      <span className="relative flex h-2 w-2 shrink-0">
        <span className="absolute inline-flex h-full w-full rounded-full bg-emerald-400 opacity-50" />
        <span className="relative inline-flex h-2 w-2 rounded-full bg-emerald-500" />
      </span>
      <span className="truncate text-xs font-medium text-slate-600">{value(info.version)}</span>
      {info.dirty ? (
        <>
          <span className="ml-1 shrink-0 text-amber-700" aria-hidden="true">*</span>
          <span className="sr-only">{t("version.dirty")}</span>
        </>
      ) : null}
    </div>
  );
}
