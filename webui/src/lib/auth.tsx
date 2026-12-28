import { createContext, useContext } from "react";

import type { QuotaUnit } from "@/api/types";

/** AuthUser 是 GET /api/user/me 返回的当前登录身份。 */
export type AuthUser = {
  id: number;
  username: string;
  display_name?: string;
  email: string;
  role: "admin" | "group_admin" | "project_admin" | "user";
  group_id: number;
  group_name: string;
  quota_unit?: QuotaUnit;
};

/** AuthContext 由 AuthGuard 填充；未登录时为 null。 */
export const AuthContext = createContext<AuthUser | null>(null);

/** useAuth 在 Provider 内返回当前用户，在 Provider 外调用直接抛错。 */
export function useAuth(): AuthUser {
  const user = useContext(AuthContext);
  if (!user) throw new Error("useAuth must be used within AuthContext.Provider");
  return user;
}

/** useOptionalAuth 供布局等可在组件测试中脱离 Provider 独立渲染的组件使用。 */
export function useOptionalAuth(): AuthUser | null {
  return useContext(AuthContext);
}

/** homePathForRole 返回角色对应的工作区首页。 */
export function homePathForRole(role: AuthUser["role"]): string {
  if (role === "admin") return "/";
  if (role === "group_admin") return "/groups";
  return "/my";
}
