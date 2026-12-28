import { Navigate, Outlet, useLocation } from "react-router-dom";

import { homePathForRole, useAuth } from "@/lib/auth";
import { canAccessPath } from "./sidebarNav";

/** RequireRole 按当前登录角色放行路由组；角色不符时回到该角色自己的工作区首页。 */
export function RequireRole({ role, to }: { role: "admin" | "user"; to?: string }) {
  const user = useAuth();
  if (user.role !== role) return <Navigate to={to ?? homePathForRole(user.role)} replace />;
  return <Outlet />;
}

/** RequirePersonalAccess 放行普通用户与项目管理员进入个人工作区。 */
export function RequirePersonalAccess() {
  const user = useAuth();
  if (user.role !== "user" && user.role !== "project_admin") {
    return <Navigate to={homePathForRole(user.role)} replace />;
  }
  return <Outlet />;
}

/** RequireConsoleAccess 按角色限制控制台路由：admin 全部放行，group_admin 仅限其可访问的前缀。 */
export function RequireConsoleAccess() {
  const user = useAuth();
  const location = useLocation();
  if (user.role === "user" || !canAccessPath(user.role, location.pathname)) {
    return <Navigate to={homePathForRole(user.role)} replace />;
  }
  return <Outlet />;
}
