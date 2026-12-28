import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";

import { Brand } from "@/components/Brand";
import { LangSwitch } from "@/components/LangSwitch";
import { ThemeSwitch } from "@/components/ThemeSwitch";
import { useI18n } from "@/i18n";
import { api } from "@/lib/api";
import { homePathForRole, type AuthUser } from "@/lib/auth";
import { clearCSRFToken, clearToken, setCSRFToken, setToken } from "@/lib/session";

type Mode = "password" | "token";

type LoginResponse = {
  user: Pick<AuthUser, "id" | "username" | "email" | "role">;
  csrf_token: string;
};

type MeResponse = AuthUser & { csrf_token?: string };

export function LoginPage() {
  const { t } = useI18n();
  const navigate = useNavigate();
  const [mode, setMode] = useState<Mode>("password");
  const [account, setAccount] = useState("");
  const [password, setPassword] = useState("");
  const [token, setValue] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  function switchMode(next: Mode) {
    setMode(next);
    setError("");
  }

  async function onPasswordSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    // 邮箱登录走 Cookie 会话；清掉旧 token，避免 Authorization 覆盖 Cookie。
    clearToken();
    clearCSRFToken();
    try {
      const res = await api<LoginResponse>("/api/auth/login", {
        method: "POST",
        body: JSON.stringify({ identifier: account.trim(), password }),
      });
      setCSRFToken(res.csrf_token);
      navigate(homePathForRole(res.user.role), { replace: true });
    } catch (err) {
      setError(
        err instanceof Error && err.message !== "unauthorized"
          ? err.message
          : t("login.invalidCredentials"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function onTokenSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    // 先用候选 token 打一次 /api/user/me 校验身份与角色，失败即丢弃。
    setToken(token.trim());
    try {
      const me = await api<MeResponse>("/api/user/me");
      clearCSRFToken();
      navigate(homePathForRole(me.role), { replace: true });
    } catch (err) {
      clearToken();
      setError(
        err instanceof Error && err.message !== "unauthorized" ? err.message : t("login.invalid"),
      );
    } finally {
      setBusy(false);
    }
  }

  const isToken = mode === "token";
  const canSubmit = isToken
    ? token.trim() !== ""
    : account.trim() !== "" && password !== "";

  return (
    <div className="flex min-h-full flex-col lg:flex-row">
      <div className="absolute right-4 top-4 z-20 flex items-center gap-4">
        <LangSwitch />
        <ThemeSwitch />
      </div>
      <section className="relative hidden overflow-hidden bg-[#0b1220] p-10 lg:flex lg:w-[46%] lg:flex-col lg:justify-between">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0"
          style={{
            background:
              "radial-gradient(720px 420px at 15% 10%, rgba(37,99,235,0.45), transparent 62%), " +
              "radial-gradient(640px 480px at 90% 90%, rgba(14,165,233,0.32), transparent 60%), " +
              "linear-gradient(150deg, #0b1220 0%, #0f1e3d 55%, #102a56 100%)",
          }}
        />
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 opacity-[0.18]"
          style={{
            backgroundImage:
              "linear-gradient(to right, rgba(148,163,184,0.25) 1px, transparent 1px), " +
              "linear-gradient(to bottom, rgba(148,163,184,0.25) 1px, transparent 1px)",
            backgroundSize: "48px 48px",
            maskImage: "radial-gradient(ellipse at 50% 35%, black 35%, transparent 78%)",
            WebkitMaskImage: "radial-gradient(ellipse at 50% 35%, black 35%, transparent 78%)",
          }}
        />
        <div className="relative">
          <Brand name={t("app.name")} subtitle={t("app.subtitle")} size="lg" inverted />
        </div>
        <div className="relative max-w-md">
          <h1 className="text-3xl font-semibold leading-tight tracking-tight text-[#f8fafc]">{t("login.heroTitle")}</h1>
          <p className="mt-4 text-[15px] leading-relaxed text-sky-100/80">{t("login.heroSubtitle")}</p>
          <ul className="mt-8 space-y-3 text-sm text-sky-50/90">
            {[t("login.featureRouting"), t("login.featureQuota"), t("login.featureObservability")].map((item) => (
              <li key={item} className="flex items-center gap-3">
                <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-sky-500/25 text-sky-200 ring-1 ring-sky-400/30">
                  <svg viewBox="0 0 16 16" aria-hidden="true" className="h-3 w-3" fill="none" stroke="currentColor" strokeWidth="2">
                    <path d="M3.4 8.4 6.4 11.4 12.6 4.8" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                </span>
                {item}
              </li>
            ))}
          </ul>
        </div>
        <p className="relative text-xs text-sky-200/80">{t("login.selfHosted")}</p>
      </section>

      <section className="relative flex flex-1 items-center justify-center p-6 sm:p-10">
        <form
          className="w-full max-w-sm rounded-2xl border border-line bg-surface p-7 shadow-card"
          onSubmit={isToken ? onTokenSubmit : onPasswordSubmit}
        >
          <div className="mb-6 lg:hidden">
            <Brand name={t("app.name")} subtitle={t("app.subtitle")} size="lg" />
          </div>
          <h1 className="text-xl font-semibold tracking-tight text-slate-900">{t("login.title")}</h1>
          <p className="mt-1.5 text-sm leading-relaxed text-slate-500">
            {isToken ? t("login.tokenHint") : t("login.hint")}
          </p>

          {isToken ? (
            <>
              <label className="mt-6 block text-[13px] font-medium text-slate-700" htmlFor="token">
                {t("login.token")}
              </label>
              <input
                id="token"
                type="password"
                autoComplete="off"
                autoFocus
                className="mt-1.5 h-10 w-full rounded-lg border border-line bg-surface px-3 text-sm text-slate-900 shadow-sm outline-none transition-colors hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20"
                value={token}
                onChange={(e) => setValue(e.target.value)}
              />
            </>
          ) : (
            <>
              <label className="mt-6 block text-[13px] font-medium text-slate-700" htmlFor="account">
                {t("login.account")}
              </label>
              <input
                id="account"
                type="text"
                autoComplete="username"
                autoFocus
                className="mt-1.5 h-10 w-full rounded-lg border border-line bg-surface px-3 text-sm text-slate-900 shadow-sm outline-none transition-colors hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20"
                value={account}
                onChange={(e) => setAccount(e.target.value)}
              />
              <label className="mt-4 block text-[13px] font-medium text-slate-700" htmlFor="password">
                {t("login.password")}
              </label>
              <input
                id="password"
                type="password"
                autoComplete="current-password"
                className="mt-1.5 h-10 w-full rounded-lg border border-line bg-surface px-3 text-sm text-slate-900 shadow-sm outline-none transition-colors hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </>
          )}

          {error ? (
            <p className="mt-2 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700 dark:bg-red-500/10 dark:text-red-400" role="alert">
              {error}
            </p>
          ) : null}
          <button
            type="submit"
            disabled={busy || !canSubmit}
            className="mt-6 w-full rounded-lg bg-blue-600 px-3 py-2.5 text-sm font-medium text-[rgb(var(--c-on-accent))] shadow-sm transition-colors hover:bg-blue-700 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t("login.submit")}
          </button>
          <button
            type="button"
            className="mt-4 w-full rounded-lg px-2 py-1 text-center text-[13px] font-medium text-blue-600 transition-colors hover:text-blue-700 dark:text-blue-300 dark:hover:text-blue-200"
            onClick={() => switchMode(isToken ? "password" : "token")}
          >
            {isToken ? t("login.usePassword") : t("login.useToken")}
          </button>
        </form>
      </section>
    </div>
  );
}
