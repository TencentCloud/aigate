import { useQuery } from "@tanstack/react-query";
import { createContext, useContext } from "react";

import type { Me } from "@/api/types";
import { api } from "@/lib/api";
import { getToken } from "@/lib/session";

/** MeContext 把当前登录身份传给布局和页面，避免各处重复请求 /api/user/me。 */
export const MeContext = createContext<Me | null>(null);

/** useMe 读取当前登录身份；脱离 Provider 时为 null。 */
export function useMe() {
  return useContext(MeContext);
}

/** useMeQuery 请求当前登录身份；AuthGuard 与布局共用同一份缓存，token 变化时重新获取。 */
export function useMeQuery(enabled = true) {
  const token = getToken();
  return useQuery({
    queryKey: ["me", token],
    queryFn: () => api<Me>("/api/user/me"),
    enabled: enabled && !!token,
    staleTime: Number.POSITIVE_INFINITY,
    retry: false,
  });
}
