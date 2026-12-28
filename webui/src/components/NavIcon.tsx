import type { ReactNode } from "react";

/** NavIconName 是侧栏可用的内联线性图标名集合。 */
export type NavIconName =
  | "dashboard"
  | "usage"
  | "requestLogs"
  | "auditLogs"
  | "providers"
  | "credentials"
  | "serviceModels"
  | "mcp"
  | "agents"
  | "context"
  | "keys"
  | "users"
  | "projects"
  | "groups"
  | "guardrails"
  | "billingCalendar"
  | "currencyRates"
  | "budgetUsage"
  | "notifications"
  | "settings"
  | "webhooks"
  | "import";

// ICON_SHAPES 集中定义每个图标的线稿路径，全局仅绘制一次，展开态与窄栏共用。
const ICON_SHAPES: Record<NavIconName, ReactNode> = {
  // 仪表盘 / 概览网格
  dashboard: (
    <>
      <rect x="3" y="3" width="6" height="6" rx="1.5" />
      <rect x="11" y="3" width="6" height="6" rx="1.5" />
      <rect x="3" y="11" width="6" height="6" rx="1.5" />
      <rect x="11" y="11" width="6" height="6" rx="1.5" />
    </>
  ),
  // 用量柱状图
  usage: (
    <>
      <path d="M2.8 16.8h14.4" />
      <path d="M5.8 16.8v-5.2M10 16.8V6.2M14.2 16.8V9.4" />
    </>
  ),
  // 请求日志文档 / 列表
  requestLogs: (
    <>
      <rect x="4.5" y="3" width="11" height="14" rx="2" />
      <path d="M7.5 7.2h5M7.5 10h5M7.5 12.8h3" />
    </>
  ),
  // 审计日志：带对勾的文档
  auditLogs: (
    <>
      <rect x="4.5" y="3" width="11" height="14" rx="2" />
      <path d="M7.2 10.2l1.9 1.9 3.8-4" />
    </>
  ),
  // 上游服务器
  providers: (
    <>
      <rect x="3" y="3.5" width="14" height="5.8" rx="1.5" />
      <rect x="3" y="10.7" width="14" height="5.8" rx="1.5" />
      <path d="M6 6.4h2.4M6 13.6h2.4" />
    </>
  ),
  // 凭据：带核对徽记的钥匙
  credentials: (
    <>
      <circle cx="5.4" cy="10" r="2.8" />
      <path d="M8.2 10h8.6" />
      <path d="M13.6 10v2.6M16.4 10v2" />
      <circle cx="16" cy="4.6" r="2.4" />
      <path d="M14.9 4.6l.8.8 1.4-1.5" />
    </>
  ),
  // 模型服务：路由节点与连线
  serviceModels: (
    <>
      <circle cx="10" cy="4.4" r="1.8" />
      <circle cx="4.6" cy="15.2" r="1.8" />
      <circle cx="15.4" cy="15.2" r="1.8" />
      <path d="M9.1 6l-3 7.6M10.9 6l3 7.6" />
    </>
  ),
  // MCP：插头
  mcp: (
    <>
      <path d="M8.2 2.8v3.6M11.8 2.8v3.6" />
      <path d="M6.2 6.4h7.6v3.4a3.8 3.8 0 01-7.6 0V6.4z" />
      <path d="M10 13.6v3.6" />
    </>
  ),
  // Agent：机器人头像
  agents: (
    <>
      <rect x="4" y="6" width="12" height="10.5" rx="2" />
      <path d="M10 6V3.2" />
      <circle cx="10" cy="2.6" r="0.8" />
      <circle cx="7.6" cy="10.6" r="1" />
      <circle cx="12.4" cy="10.6" r="1" />
      <path d="M7.6 13.6h4.8" />
    </>
  ),
  // 上下文：带文本行的对话气泡
  context: (
    <>
      <path d="M4 4.2h12a1.8 1.8 0 011.8 1.8v6.2a1.8 1.8 0 01-1.8 1.8H8.6L5 16.8V14H4a1.8 1.8 0 01-1.8-1.8V6A1.8 1.8 0 014 4.2z" />
      <path d="M6.2 7.7h7.6M6.2 10.3h4.8" />
    </>
  ),
  // 密钥：斜向钥匙
  keys: (
    <>
      <circle cx="6.8" cy="13.2" r="2.8" />
      <path d="M8.8 11.2l6.8-6.8" />
      <path d="M12.4 7.6l2 2M14.6 5.4l2 2" />
    </>
  ),
  // 用户
  users: (
    <>
      <circle cx="10" cy="6.6" r="3" />
      <path d="M4.2 16.8c0-2.9 2.7-5.2 5.8-5.2s5.8 2.3 5.8 5.2" />
    </>
  ),
  // 项目：文件夹
  projects: (
    <>
      <path d="M3.2 6.6a1.8 1.8 0 011.8-1.8h3.2l1.8 2h5a1.8 1.8 0 011.8 1.8v5.6a1.8 1.8 0 01-1.8 1.8H5a1.8 1.8 0 01-1.8-1.8V6.6z" />
    </>
  ),
  // 分组：标签
  groups: (
    <>
      <path d="M4 4h4.6l7.6 7.6-4.2 4.2L4.4 8.2 4 4z" />
      <circle cx="6.8" cy="6.8" r="0.9" />
    </>
  ),
  // 护栏：盾牌
  guardrails: (
    <>
      <path d="M10 2.8l6 2.2v5.2c0 3.6-2.5 6.2-6 7.4-3.5-1.2-6-3.8-6-7.4V5l6-2.2z" />
      <path d="M7.4 10.2l1.8 1.8 3.4-3.6" />
    </>
  ),
  // 计费日历
  billingCalendar: (
    <>
      <rect x="3" y="4.6" width="14" height="12.4" rx="2" />
      <path d="M3 8.6h14M7 2.8v3.2M13 2.8v3.2" />
    </>
  ),
  // 汇率：货币
  currencyRates: (
    <>
      <circle cx="10" cy="10" r="7.2" />
      <path d="M10 5.6v8.8M7.5 8h5M7.5 10.4h5" />
    </>
  ),
  // 预算与用量：钱包 / 卡片
  budgetUsage: (
    <>
      <rect x="2.8" y="4.8" width="14.4" height="10.4" rx="2" />
      <path d="M2.8 8.2h14.4" />
      <path d="M13.2 11.4h2.2" />
    </>
  ),
  // 通知：铃铛
  notifications: (
    <>
      <path d="M10 3.2a4.6 4.6 0 014.6 4.6c0 3.2 1 4.6 1.8 5.4H3.6c.8-.8 1.8-2.2 1.8-5.4A4.6 4.6 0 0110 3.2z" />
      <path d="M8 16.2a2.2 2.2 0 004 0" />
    </>
  ),
  // 设置：齿轮
  settings: (
    <>
      <circle cx="10" cy="10" r="2.5" />
      <path d="M10 2.8v2.4M10 14.8v2.4M2.8 10h2.4M14.8 10h2.4M4.9 4.9l1.7 1.7M13.4 13.4l1.7 1.7M15.1 4.9l-1.7 1.7M6.6 13.4l-1.7 1.7" />
    </>
  ),
  // Webhook：广播信号
  webhooks: (
    <>
      <circle cx="10" cy="16" r="1.5" />
      <path d="M6.3 12.4a5.2 5.2 0 017.4 0M3.6 9.4a9 9 0 0112.8 0" />
    </>
  ),
  // 导入：上传
  import: (
    <>
      <path d="M10 3.2v9.4M6.6 6.8L10 3.4l3.4 3.4" />
      <path d="M4 13.6v1.9A1.5 1.5 0 005.5 17h9a1.5 1.5 0 001.5-1.5v-1.9" />
    </>
  ),
};

/** NavIcon 渲染 20×20 线性图标，颜色随 currentColor 变化。 */
export function NavIcon({ name, className = "" }: { name: NavIconName; className?: string }) {
  return (
    <svg
      viewBox="0 0 20 20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      data-nav-icon={name}
      className={"h-[18px] w-[18px] shrink-0 " + className}
    >
      {ICON_SHAPES[name]}
    </svg>
  );
}
