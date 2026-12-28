import type { ReactNode } from "react";

/** MetricIconName 是概览/用量指标卡使用的线性图标集合。 */
export type MetricIconName =
  | "requests"
  | "tokens"
  | "models"
  | "keys"
  | "projects"
  | "users"
  | "spend"
  | "success"
  | "cache";

const PATHS: Record<MetricIconName, ReactNode> = {
  requests: <path d="M2.8 10h3l2.2-4.8 3.8 9.6 2.4-4.8h3" />,
  tokens: (
    <>
      <path d="M10 2.5 16.8 6 10 9.5 3.2 6 10 2.5Z" />
      <path d="m3.2 10 6.8 3.5 6.8-3.5M3.2 14l6.8 3.5 6.8-3.5" />
    </>
  ),
  models: (
    <>
      <path d="M10 2.5 16.5 6v8L10 17.5 3.5 14V6L10 2.5Z" />
      <path d="M3.5 6 10 9.5 16.5 6M10 9.5v8" />
    </>
  ),
  keys: (
    <>
      <circle cx="6.4" cy="10" r="2.8" />
      <path d="M9.2 10h8.2M14 10v2.8M16.8 10v2" />
    </>
  ),
  projects: (
    <path d="M2.8 6.2A1.5 1.5 0 0 1 4.3 4.7h3.1l1.6 1.8h6.7a1.5 1.5 0 0 1 1.5 1.5v5.5a1.5 1.5 0 0 1-1.5 1.5h-11a1.5 1.5 0 0 1-1.5-1.5l-.4-7.3Z" />
  ),
  users: (
    <>
      <circle cx="8" cy="7" r="2.6" />
      <path d="M3.2 16.2c.5-2.4 2.4-4 4.8-4s4.3 1.6 4.8 4M13.2 9.8a2.2 2.2 0 1 0 0-4.4M14.2 12.6c1.5.4 2.5 1.6 2.8 3.2" />
    </>
  ),
  spend: (
    <>
      <rect x="2.5" y="4.5" width="15" height="11" rx="2" />
      <path d="M2.5 8.5h15M6 12.5h2.5" />
    </>
  ),
  success: (
    <>
      <circle cx="10" cy="10" r="7.4" />
      <path d="m6.6 10.2 1.8 1.8 3.8-4" />
    </>
  ),
  cache: (
    <>
      <ellipse cx="10" cy="5.4" rx="6.4" ry="2.4" />
      <path d="M3.6 5.4v4.2c0 1.3 2.9 2.4 6.4 2.4s6.4-1.1 6.4-2.4V5.4M3.6 9.6v4.2c0 1.3 2.9 2.4 6.4 2.4s6.4-1.1 6.4-2.4V9.6" />
    </>
  ),
};

/** MetricIcon 渲染 20×20 线性图标，颜色随 currentColor 变化。 */
export function MetricIcon({
  name,
  className = "h-[18px] w-[18px]",
}: {
  name: MetricIconName;
  className?: string;
}) {
  return (
    <svg
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      data-metric-icon={name}
      className={className}
    >
      {PATHS[name]}
    </svg>
  );
}
