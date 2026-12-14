// 上下文窗口 / 输出上限支持 K/M 简写的录入换算；存库一律是整数 token 数。

const MULTIPLIERS: Record<string, number> = { "": 1, k: 1_000, m: 1_000_000 };
const TOKEN_PATTERN = /^(\d+)(?:\.(\d+))?\s*([km]?)$/;

/**
 * parseTokenCount 把录入文本换成整数 token 数：128000、128K、1.5M、512 K 都认。
 * 留空表示未配置，按 0；K = 1000、M = 1000000（十进制口径）；裸数字必须整数。
 * 非法、负数或超出安全整数返回 null。
 */
export function parseTokenCount(raw: string): number | null {
  const text = raw.trim().toLowerCase();
  if (text === "") return 0;
  const match = TOKEN_PATTERN.exec(text);
  if (!match) return null;
  const [, whole, fraction = "", suffix] = match;
  if (suffix === "" && fraction !== "") return null;
  const value = Math.round(Number(fraction ? whole + "." + fraction : whole) * MULTIPLIERS[suffix]);
  return Number.isSafeInteger(value) ? value : null;
}