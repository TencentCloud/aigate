// 个人看板的时间范围工具：预设范围按调用方本地自然日计算，日期标签运算统一走 UTC 零点。

export type RangePreset = "today" | "yesterday" | "week" | "month" | "30d";

export interface DateRange {
  start: string;
  end: string;
}

const DATE_LABEL_RE = /^\d{4}-\d{2}-\d{2}$/;
const DAY_MS = 86_400_000;

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

/** formatLocalDate 用本地年月日拼 YYYY-MM-DD，避免 toISOString 的时区偏移。 */
function formatLocalDate(date: Date): string {
  return date.getFullYear() + "-" + pad2(date.getMonth() + 1) + "-" + pad2(date.getDate());
}

/** presetRange 按调用方本地日期计算预设范围（含首尾），today 默认当前时间。 */
export function presetRange(preset: RangePreset, today: Date = new Date()): DateRange {
  // 全部用本地日历的 new Date(y, m, d ± n) 做日期加减，避免夏令时造成的 23/25 小时日。
  const year = today.getFullYear();
  const month = today.getMonth();
  const day = today.getDate();
  const end = formatLocalDate(today);
  switch (preset) {
    case "today":
      return { start: end, end };
    case "yesterday": {
      const start = formatLocalDate(new Date(year, month, day - 1));
      return { start, end: start };
    }
    case "week": {
      // 周一为一周起点：getDay() 周日为 0，回退 (getDay()+6)%7 天。
      const start = formatLocalDate(new Date(year, month, day - ((today.getDay() + 6) % 7)));
      return { start, end };
    }
    case "month":
      return { start: formatLocalDate(new Date(year, month, 1)), end };
    case "30d":
      return { start: formatLocalDate(new Date(year, month, day - 29)), end };
  }
}

/** parseDateLabelUtc 把 YYYY-MM-DD 解析为 UTC 零点；格式或日历日期非法时返回 null。 */
export function parseDateLabelUtc(label: string): Date | null {
  if (!DATE_LABEL_RE.test(label)) return null;
  const [year, month, day] = label.split("-").map(Number);
  const date = new Date(Date.UTC(year, month - 1, day));
  if (
    date.getUTCFullYear() !== year ||
    date.getUTCMonth() !== month - 1 ||
    date.getUTCDate() !== day
  ) {
    return null;
  }
  return date;
}

/** formatDateLabelUtc 把 Date 的 UTC 年月日渲染成 YYYY-MM-DD。 */
export function formatDateLabelUtc(date: Date): string {
  return (
    String(date.getUTCFullYear()).padStart(4, "0") +
    "-" +
    pad2(date.getUTCMonth() + 1) +
    "-" +
    pad2(date.getUTCDate())
  );
}

/** addDaysUtc 在 UTC 日历上加减整天数。 */
export function addDaysUtc(date: Date, days: number): Date {
  return new Date(Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate() + days));
}

/** startOfWeekUtc 返回包含 date 的那一周的周一 UTC 零点。 */
export function startOfWeekUtc(date: Date): Date {
  return addDaysUtc(date, -((date.getUTCDay() + 6) % 7));
}

/** diffDaysUtc 返回 a - b 的整天数（两者均为 UTC 零点时无夏令时误差）。 */
export function diffDaysUtc(a: Date, b: Date): number {
  return Math.round((a.getTime() - b.getTime()) / DAY_MS);
}

/** isValidDashboardRange 严格校验 YYYY-MM-DD 真实日历日期、start<=end、含首尾跨度<=366 天。 */
export function isValidDashboardRange(start: string, end: string): boolean {
  const startUtc = parseDateLabelUtc(start);
  const endUtc = parseDateLabelUtc(end);
  if (!startUtc || !endUtc) return false;
  if (startUtc.getTime() > endUtc.getTime()) return false;
  return diffDaysUtc(endUtc, startUtc) + 1 <= 366;
}
