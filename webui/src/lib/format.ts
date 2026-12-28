// 展示层格式化统一走 Intl，避免手写数字/日期拼接。
import { nanosToInput } from "./nanos";

let locale = "en";
let timeZone: string | undefined;

export function setLocale(next: string) {
  locale = next;
}

export function setTimeZone(next: string | undefined) {
  timeZone = next;
}

export function formatNumber(value: number): string {
  return new Intl.NumberFormat(locale).format(value);
}

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "short", timeZone }).format(d);
}

export function formatDate(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "—";
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeZone }).format(d);
}

export function formatLatency(ms: number): string {
  return ms >= 1000 ? (ms / 1000).toFixed(2) + " s" : ms + " ms";
}

const CURRENCY_SYMBOLS: Record<string, string> = {
  CNY: "¥",
  USD: "$",
  HKD: "HK$",
  EUR: "€",
  GBP: "£",
  JPY: "¥",
  SGD: "S$",
  AUD: "A$",
  CAD: "C$",
  KRW: "₩",
};

/**
 * formatNanos 把十进制纳元字符串渲染成金额文本：最多 9 位小数、去尾零、最少 2 位（"1.5" → "1.50"）。
 * 换算复用 nanosToInput（BigInt 字符串拆分，不经 Number）；符号取自币种，未知币种追加 ISO 代码。
 */
export function formatNanos(nanos: string, currency: string): string {
  const code = currency.trim().toUpperCase();
  const text0 = nanos.trim();
  const negative = text0.startsWith("-");
  const text = nanosToInput(negative ? text0.slice(1) : text0);
  const [whole, fraction = ""] = text.split(".");
  const amount = whole + "." + fraction.padEnd(2, "0");
  return formatCurrencyAmount(amount, negative, code);
}

/**
 * formatNanosCompact 把纳元字符串渲染成看板用的紧凑金额：千分位、最少 2 位小数、最多 4 位小数；
 * 极小非零金额（四舍五入到 4 位后为 0）保留原有精度，避免显示成 0.00。
 */
export function formatNanosCompact(nanos: string, currency: string): string {
  const code = currency.trim().toUpperCase();
  const text0 = nanos.trim();
  const negative = text0.startsWith("-");
  const digits = negative ? text0.slice(1) : text0;
  const value = /^\d+$/.test(digits) ? BigInt(digits) : 0n;
  const rounded = (value + 50_000n) / 100_000n;
  let amount: string;
  if (rounded === 0n && value > 0n) {
    const [whole, fraction = ""] = nanosToInput(value.toString()).split(".");
    amount = withThousands(whole) + "." + fraction.padEnd(2, "0");
  } else {
    const [whole, fraction = ""] = nanosToInput((rounded * 100_000n).toString()).split(".");
    amount = withThousands(whole) + "." + fraction.padEnd(2, "0");
  }
  return formatCurrencyAmount(amount, negative, code);
}

function withThousands(whole: string): string {
  return whole.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

function formatCurrencyAmount(amount: string, negative: boolean, code: string): string {
  const sign = negative ? "-" : "";
  const symbol = CURRENCY_SYMBOLS[code];
  if (symbol) return sign + symbol + amount;
  return sign + amount + (code ? " " + code : "");
}

export function todayISO(offsetDays = 0): string {
  const d = new Date();
  d.setDate(d.getDate() + offsetDays);
  const pad = (n: number) => String(n).padStart(2, "0");
  return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate());
}

/** isValidDateLabel 校验 YYYY-MM-DD 是真实日历日期（拒绝 2026-02-30 这类输入）。 */
export function isValidDateLabel(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
  const [year, month, day] = value.split("-").map(Number);
  const date = new Date(Date.UTC(year, month - 1, day));
  return date.getUTCFullYear() === year && date.getUTCMonth() === month - 1 && date.getUTCDate() === day;
}

/** toLocalInput 把 Date 换成 <input type="datetime-local"> 认的本地时刻文本（不带秒与时区）。 */
export function toLocalInput(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return (
    date.getFullYear() +
    "-" +
    pad(date.getMonth() + 1) +
    "-" +
    pad(date.getDate()) +
    "T" +
    pad(date.getHours()) +
    ":" +
    pad(date.getMinutes())
  );
}
