import clsx from "clsx";
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, SelectHTMLAttributes } from "react";

export function Button({
  variant = "primary",
  size,
  className,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: "primary" | "secondary" | "danger" | "ghost" | "danger-ghost";
  size?: "md" | "sm" | "xs" | "none";
}) {
  const styles = {
    primary: "bg-blue-600 text-[rgb(var(--c-on-accent))] shadow-sm hover:bg-blue-700 active:bg-blue-800 dark:hover:bg-blue-600",
    secondary: "border border-line bg-surface text-slate-700 shadow-sm hover:border-line-strong hover:bg-surface-hover",
    danger: "bg-red-600 text-[rgb(var(--c-on-accent))] shadow-sm hover:bg-red-700 active:bg-red-800 dark:hover:bg-red-600",
    ghost: "text-slate-600 hover:bg-surface-hover hover:text-slate-900",
    "danger-ghost":
      "text-red-600 hover:bg-red-50 hover:text-red-700 dark:text-red-400 dark:hover:bg-red-500/10 dark:hover:text-red-300",
  }[variant];
  // ghost / danger-ghost 多用于表格行内等紧凑操作，未指定尺寸时默认取 sm。
  const resolvedSize = size ?? (variant === "ghost" || variant === "danger-ghost" ? "sm" : "md");
  const sizes = {
    md: "px-3.5 py-2 text-sm",
    sm: "px-2.5 py-1.5 text-xs",
    xs: "px-2 py-1 text-xs",
    none: "",
  }[resolvedSize];
  return (
    <button
      type="button"
      className={clsx(
        "inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-lg font-medium transition-colors duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-50",
        styles,
        sizes,
        className,
      )}
      {...props}
    />
  );
}

export function Input({ className, ...props }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      className={clsx(
        "h-9 w-full rounded-lg border border-line bg-surface px-3 text-sm text-slate-900 shadow-sm transition-colors outline-none placeholder:text-slate-500 hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20 disabled:cursor-not-allowed disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}

/** Switch 是布尔开关；沿用原生 checkbox，保留键盘操作与表单语义。 */
export function Switch({ className, ...props }: Omit<InputHTMLAttributes<HTMLInputElement>, "type">) {
  return (
    <input
      type="checkbox"
      className={clsx(
        "h-4 w-4 cursor-pointer rounded border-line accent-blue-600 disabled:cursor-not-allowed disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}

export function Select({ className, ...props }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select
      className={clsx(
        "h-9 w-full rounded-lg border border-line bg-surface px-3 pr-2 text-sm text-slate-900 shadow-sm transition-colors outline-none hover:border-line-strong focus-visible:border-blue-500 focus-visible:ring-2 focus-visible:ring-blue-500/20 disabled:cursor-not-allowed disabled:opacity-60",
        className,
      )}
      {...props}
    />
  );
}

export function Field({
  label,
  hint,
  error,
  hintId,
  children,
}: {
  label: string;
  hint?: string;
  error?: string;
  hintId?: string;
  children: ReactNode;
}) {
  return (
    <label className="block">
      <span className="mb-1.5 block text-[13px] font-medium text-slate-700">{label}</span>
      {children}
      {error ? <span className="mt-1 block text-xs text-red-600 dark:text-red-400">{error}</span> : null}
      {hint && !error ? (
        <span id={hintId} className="mt-1.5 block text-xs leading-relaxed text-slate-500">
          {hint}
        </span>
      ) : null}
    </label>
  );
}

const cardTones = {
  blue: "bg-blue-50 text-blue-700 ring-blue-100 dark:bg-blue-500/10 dark:text-blue-300 dark:ring-blue-500/20",
  emerald: "bg-emerald-50 text-emerald-700 ring-emerald-100 dark:bg-emerald-500/10 dark:text-emerald-400 dark:ring-emerald-500/20",
  amber: "bg-amber-50 text-amber-700 ring-amber-100 dark:bg-amber-500/10 dark:text-amber-400 dark:ring-amber-500/20",
  violet: "bg-violet-50 text-violet-700 ring-violet-100 dark:bg-violet-500/10 dark:text-violet-400 dark:ring-violet-500/20",
  rose: "bg-rose-50 text-rose-700 ring-rose-100 dark:bg-rose-500/10 dark:text-rose-400 dark:ring-rose-500/20",
  slate: "bg-slate-100 text-slate-700 ring-slate-200 dark:bg-slate-500/10 dark:text-slate-300 dark:ring-slate-500/20",
};

export function Card({
  title,
  value,
  hint,
  valueTestId,
  icon,
  tone = "blue",
  className,
}: {
  title: string;
  value: string;
  hint?: string;
  valueTestId?: string;
  icon?: ReactNode;
  tone?: keyof typeof cardTones;
  className?: string;
}) {
  return (
    <div className={clsx("h-full min-w-0 rounded-2xl border border-line bg-surface p-4 shadow-card sm:p-5", className)}>
      <div className="flex min-h-8 items-start justify-between gap-2">
        <div className="min-w-0 text-xs font-semibold leading-tight tracking-wide text-slate-500">{title}</div>
        {icon ? (
          <span className={clsx("flex h-7 w-7 shrink-0 items-center justify-center rounded-lg ring-1", cardTones[tone])}>
            {icon}
          </span>
        ) : null}
      </div>
      <div className="mt-2 break-words text-lg font-semibold tabular-nums tracking-tight text-slate-900 sm:text-xl lg:text-2xl" data-testid={valueTestId}>
        {value}
      </div>
      {hint ? <div className="mt-1.5 text-xs leading-relaxed text-slate-500">{hint}</div> : null}
    </div>
  );
}

export function Badge({ tone = "slate", children }: { tone?: "slate" | "green" | "red" | "amber"; children: ReactNode }) {
  const tones = {
    slate: "bg-slate-100 text-slate-600 ring-slate-200/70",
    green: "bg-emerald-50 text-emerald-700 ring-emerald-200/70",
    red: "bg-red-50 text-red-700 ring-red-200/70",
    amber: "bg-amber-50 text-amber-700 ring-amber-200/70",
  }[tone];
  return <span className={clsx("inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium ring-1 ring-inset", tones)}>{children}</span>;
}

export function PageHeader({ title, description, actions }: { title: string; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="mb-5 flex flex-wrap items-end justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-[26px] font-semibold leading-tight tracking-tight text-slate-900">{title}</h1>
        {description ? <p className="mt-1.5 max-w-3xl text-pretty text-sm leading-relaxed text-slate-500">{description}</p> : null}
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-2">{actions}</div> : null}
    </div>
  );
}

export function ErrorText({ children }: { children: ReactNode }) {
  return <p className="text-sm text-red-600 dark:text-red-400">{children}</p>;
}

export function Spinner({ label }: { label: string }) {
  return <p role="status" className="py-10 text-center text-sm text-slate-500">{label}</p>;
}

export function EmptyState({ title, description, action }: { title: string; description?: string; action?: ReactNode }) {
  return (
    <div className="rounded-2xl border border-dashed border-line-strong bg-surface-muted/40 px-6 py-12 text-center">
      <div className="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-blue-50 text-blue-500 ring-1 ring-blue-100 dark:bg-blue-500/10 dark:text-blue-300 dark:ring-blue-500/20">
        <svg viewBox="0 0 20 20" aria-hidden="true" className="h-5 w-5" fill="none" stroke="currentColor" strokeWidth="1.6">
          <path d="M3.5 6.5h13M3.5 10h9M3.5 13.5h5.5" strokeLinecap="round" />
        </svg>
      </div>
      <p className="text-sm font-medium text-slate-800">{title}</p>
      {description ? <p className="mx-auto mt-1 max-w-md text-sm text-slate-500">{description}</p> : null}
      {action ? <div className="mt-4 flex justify-center">{action}</div> : null}
    </div>
  );
}
