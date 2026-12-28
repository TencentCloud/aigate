import type { UsageSummaryRow } from "@/api/types";
import { useI18n } from "@/i18n";
import {
  addDaysUtc,
  diffDaysUtc,
  formatDateLabelUtc,
  parseDateLabelUtc,
  startOfWeekUtc,
} from "@/lib/dashboardRange";
import { formatNanosCompact, formatNumber } from "@/lib/format";

export interface ActivityHeatmapProps {
  start: string;
  end: string;
  rows: UsageSummaryRow[];
  currency: string;
}

// 固定日期只用来取星期缩写（Mon/Wed/Fri），经 UTC 时区格式化避免本地时区偏移；
// 非周一/三/五的行留空。
const WEEKDAY_ANCHORS: (Date | null)[] = [
  new Date(Date.UTC(2024, 0, 1)), // 周一
  null,
  new Date(Date.UTC(2024, 0, 3)), // 周三
  null,
  new Date(Date.UTC(2024, 0, 5)), // 周五
  null,
  null,
];

/** levelFor 把当日总 Token 映射到 0~4 级：0 与无数据恒为 0，非零按最大值线性分 4 档。 */
function levelFor(value: number, max: number): number {
  if (value <= 0 || max <= 0) return 0;
  return Math.min(4, Math.max(1, Math.ceil((value / max) * 4)));
}

/**
 * ActivityHeatmap 是个人看板的活动图：列=周（周一起始）、行=周一至周日，
 * 每格为某天的总 Token 活跃度；网格按 [start, end] 所在整周补齐，范围外显示占位。
 */
export function ActivityHeatmap({ start, end, rows, currency }: ActivityHeatmapProps): JSX.Element | null {
  const { lang, t } = useI18n();
  const startUtc = parseDateLabelUtc(start);
  const endUtc = parseDateLabelUtc(end);
  if (!startUtc || !endUtc || startUtc.getTime() > endUtc.getTime()) return null;

  const startLabel = formatDateLabelUtc(startUtc);
  const endLabel = formatDateLabelUtc(endUtc);

  // 只取范围内按日行：row.date 兼容 RFC3339（截前 10 位），缺失日期跳过。
  const dateByLabel = new Map<string, { total: number; cost: string }>();
  let maxTotal = 0;
  for (const row of rows) {
    const label = row.date?.slice(0, 10);
    if (!label || label < startLabel || label > endLabel) continue;
    const total = row.total_tokens;
    dateByLabel.set(label, { total, cost: row.cost_platform_nanos ?? "0" });
    if (total > maxTotal) maxTotal = total;
  }
  const hasActivity = maxTotal > 0;

  const gridStart = startOfWeekUtc(startUtc);
  const weekCount = diffDaysUtc(startOfWeekUtc(endUtc), gridStart) / 7 + 1;

  // 月份标签：对 [start, end] 覆盖到的每个自然月取锚点 max(该月 1 日, start)，
  // 放到包含锚点的周列。11px 窄列下相邻列的标签会重叠，因此锚点落在同列或相邻周列时
  // 合并为一个标签（如 "Nov / Dec"），落在较早列；相隔多周的月份仍各自独立成标签。
  const monthFormatter = new Intl.DateTimeFormat(lang, { month: "short", timeZone: "UTC" });
  const monthAnchors: { weekIndex: number; text: string }[] = [];
  let cursor = new Date(Date.UTC(startUtc.getUTCFullYear(), startUtc.getUTCMonth(), 1));
  const lastMonthStart = new Date(Date.UTC(endUtc.getUTCFullYear(), endUtc.getUTCMonth(), 1));
  while (cursor.getTime() <= lastMonthStart.getTime()) {
    const anchor = cursor.getTime() < startUtc.getTime() ? startUtc : cursor;
    if (anchor.getTime() <= endUtc.getTime()) {
      monthAnchors.push({
        weekIndex: diffDaysUtc(startOfWeekUtc(anchor), gridStart) / 7,
        text: monthFormatter.format(anchor),
      });
    }
    cursor = new Date(Date.UTC(cursor.getUTCFullYear(), cursor.getUTCMonth() + 1, 1));
  }
  const monthLabels: { weekIndex: number; text: string }[] = [];
  let lastAnchorWeek = Number.NaN;
  for (const anchor of monthAnchors) {
    const group = monthLabels[monthLabels.length - 1];
    if (group && anchor.weekIndex - lastAnchorWeek <= 1) {
      group.text += " / " + anchor.text;
    } else {
      monthLabels.push({ weekIndex: anchor.weekIndex, text: anchor.text });
    }
    lastAnchorWeek = anchor.weekIndex;
  }

  // 星期标签只用固定日期取缩写，与网格行一一对应。
  const weekdayFormatter = new Intl.DateTimeFormat(lang, { weekday: "short", timeZone: "UTC" });

  const cells: JSX.Element[] = [];
  for (let weekIndex = 0; weekIndex < weekCount; weekIndex += 1) {
    for (let dayIndex = 0; dayIndex < 7; dayIndex += 1) {
      const date = addDaysUtc(gridStart, weekIndex * 7 + dayIndex);
      const inRange = date.getTime() >= startUtc.getTime() && date.getTime() <= endUtc.getTime();
      if (!inRange) {
        cells.push(
          <div
            key={"empty-" + formatDateLabelUtc(date)}
            data-empty="true"
            aria-hidden="true"
            className="h-[11px] w-[11px] rounded-[2px]"
            style={{ gridColumn: weekIndex + 1, gridRow: dayIndex + 2 }}
          />,
        );
        continue;
      }
      const label = formatDateLabelUtc(date);
      const usage = dateByLabel.get(label);
      const total = usage?.total ?? 0;
      const cost = usage?.cost ?? "0";
      const level = levelFor(total, maxTotal);
      const cellText = t("my.dashboard.heatCell", {
        date: label,
        tokens: formatNumber(total),
        cost: formatNanosCompact(cost, currency),
      });
      cells.push(
        <div
          key={label}
          data-date={label}
          data-level={level}
          role="img"
          title={cellText}
          aria-label={cellText}
          className="h-[11px] w-[11px] rounded-[2px]"
          style={{
            gridColumn: weekIndex + 1,
            gridRow: dayIndex + 2,
            backgroundColor: "rgb(var(--heat-" + level + "))",
          }}
        />,
      );
    }
  }

  return (
    <section
      data-testid="activity-heatmap"
      className="rounded-2xl border border-line bg-surface p-4 shadow-card sm:p-5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold text-slate-900">{t("my.dashboard.activityTitle")}</h2>
        {!hasActivity ? (
          <span className="text-xs text-slate-500">{t("my.dashboard.activityEmpty")}</span>
        ) : null}
      </div>
      <div className="mt-3 flex min-w-0 gap-1.5">
        {/* 左侧星期标签列：首行 16px 占位与网格的月份标签行对齐（含 3px 行间距）。 */}
        <div className="grid shrink-0 grid-rows-[16px_repeat(7,11px)] gap-[3px]">
          <span aria-hidden="true" />
          {WEEKDAY_ANCHORS.map((anchor, dayIndex) => (
            <span
              key={dayIndex}
              className="text-[10px] leading-[11px] text-slate-500"
              style={{ gridRow: dayIndex + 2 }}
            >
              {anchor ? weekdayFormatter.format(anchor) : ""}
            </span>
          ))}
        </div>
        <div className="overflow-x-auto">
          <div
            className="grid"
            style={{
              gridTemplateColumns: "repeat(" + weekCount + ", 11px)",
              gridTemplateRows: "16px repeat(7, 11px)",
              gap: "3px",
            }}
          >
            {monthLabels.map((label) => (
              <span
                key={label.weekIndex}
                data-month-label="true"
                className="whitespace-nowrap text-[10px] leading-4 text-slate-500"
                style={{ gridColumn: label.weekIndex + 1, gridRow: 1 }}
              >
                {label.text}
              </span>
            ))}
            {cells}
          </div>
        </div>
      </div>
      <div className="mt-3 flex items-center justify-end gap-1.5 text-xs text-slate-500">
        <span>{t("my.dashboard.legendLess")}</span>
        <span className="flex items-center gap-[3px]" aria-hidden="true">
          {[0, 1, 2, 3, 4].map((level) => (
            <span
              key={level}
              className="h-[11px] w-[11px] rounded-[2px]"
              style={{ backgroundColor: "rgb(var(--heat-" + level + "))" }}
            />
          ))}
        </span>
        <span>{t("my.dashboard.legendMore")}</span>
      </div>
    </section>
  );
}
