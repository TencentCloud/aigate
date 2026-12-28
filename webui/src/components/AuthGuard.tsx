import { useEffect, useState } from "react";
import { Navigate, Outlet, useLocation, useNavigate } from "react-router-dom";

import { MeContext } from "@/components/MeContext";
import { RouteFallback } from "@/components/RouteFallback";
import { UNAUTHORIZED_EVENT, api } from "@/lib/api";
import { AuthContext, type AuthUser } from "@/lib/auth";
import { clearCSRFToken, setCSRFToken } from "@/lib/session";

type MeResponse = AuthUser & { csrf_token?: string };

// AuthGuard 调用 /api/user/me 确认登录态，把身份与 CSRF token 交给路由组，并接管任意请求返回的 401。
export function AuthGuard() {
  const location = useLocation();
  const navigate = useNavigate();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const onUnauthorized = () => navigate("/login", { replace: true });
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, [navigate]);

  useEffect(() => {
    let active = true;
    api<MeResponse>("/api/user/me")
      .then((me) => {
        if (!active) return;
        if (me.csrf_token) setCSRFToken(me.csrf_token);
        else clearCSRFToken();
        setUser({
          id: me.id,
          username: me.username,
          display_name: me.display_name,
          email: me.email,
          role: me.role,
          group_id: me.group_id,
          group_name: me.group_name,
          quota_unit: me.quota_unit,
        });
      })
      .catch(() => {
        if (!active) return;
        setFailed(true);
      });
    return () => {
      active = false;
    };
  }, []);

  if (failed) return <Navigate to="/login" replace state={{ from: location }} />;
  if (!user) return <RouteFallback />;
  return (
    <AuthContext.Provider value={user}>
      <MeContext.Provider value={user}>
        <Outlet />
      </MeContext.Provider>
    </AuthContext.Provider>
  );
}
