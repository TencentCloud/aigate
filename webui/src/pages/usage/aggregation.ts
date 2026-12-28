// 用量 Dashboard 的纯计算函数：比率、纳元比较与占比，一律走整数/BigInt，避免精度丢失。

function parseNanos(value: string): bigint {
  const text = value.trim();
  return /^\d+$/.test(text) ? BigInt(text) : 0n;
}

/** successRate 返回已记账请求成功率百分比；分母为 0 返回 null。 */
export function successRate(success: number, requestCount: number): number | null {
  if (requestCount <= 0) return null;
  return (success * 100) / requestCount;
}

/** cacheReadRatio 返回缓存读占比百分比；分母是 prompt_tokens，为 0 返回 null。 */
export function cacheReadRatio(cacheRead: number, promptTokens: number): number | null {
  if (promptTokens <= 0) return null;
  return (cacheRead * 100) / promptTokens;
}

/** compareNanos 比较两个纳元十进制字符串；无效或负值按 0 处理。 */
export function compareNanos(a: string, b: string): number {
  const left = parseNanos(a);
  const right = parseNanos(b);
  return left === right ? 0 : left > right ? 1 : -1;
}

/** sharePercent 返回 part 占 total 的整数百分比，限制在 0–100；total<=0 或无效串返回 0。 */
export function sharePercent(part: string, total: string): number {
  const totalValue = parseNanos(total);
  if (totalValue <= 0n) return 0;
  const partValue = parseNanos(part);
  if (partValue <= 0n) return 0;
  const percent = Number((partValue * 100n) / totalValue);
  return Math.min(100, percent);
}

/** averageLatency 返回平均延迟（毫秒）；timed_requests 为 0 返回 null。 */
export function averageLatency(row: { latency_sum_ms?: number; timed_requests?: number }): number | null {
  const timed = row.timed_requests ?? 0;
  if (timed <= 0) return null;
  return (row.latency_sum_ms ?? 0) / timed;
}
