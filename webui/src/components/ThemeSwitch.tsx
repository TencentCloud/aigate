import { useI18n } from "@/i18n";
import { useTheme, type Theme } from "@/theme";

function SunIcon() {
  return (
    <svg
      viewBox="0 0 20 20"
      aria-hidden="true"
      className="h-3.5 w-3.5 shrink-0 sm:h-4 sm:w-4"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <circle cx="10" cy="10" r="3.2" />
      <path d="M10 2.5v2M10 15.5v2M2.5 10h2M15.5 10h2M4.7 4.7l1.4 1.4M13.9 13.9l1.4 1.4M15.3 4.7l-1.4 1.4M6.1 13.9l-1.4 1.4" />
    </svg>
  );
}

export function ThemeSwitch() {
  const { pref, setTheme } = useTheme();
  const { t } = useI18n();
  return (
    <label className="flex items-center gap-1.5 text-sm text-slate-600 sm:gap-2">
      <SunIcon />
      <span className="hidden font-medium sm:inline">{t("theme.label")}</span>
      <select
        aria-label={t("theme.label")}
        className="h-9 max-w-[104px] rounded-lg border border-line bg-surface px-2 text-[13px] text-slate-700 shadow-sm outline-none transition-colors hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20 sm:max-w-none"
        value={pref}
        onChange={(e) => setTheme(e.target.value as Theme)}
      >
        <option value="system">{t("theme.system")}</option>
        <option value="light">{t("theme.light")}</option>
        <option value="dark">{t("theme.dark")}</option>
      </select>
    </label>
  );
}
