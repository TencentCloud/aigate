import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { ReactNode } from "react";

import { useI18n } from "@/i18n";

type Labels = {
  expand: string;
  collapse: string;
  objectSummary: (count: number) => string;
  arraySummary: (count: number) => string;
};

function literalClass(value: unknown): string {
  if (typeof value === "string") return "text-emerald-700";
  if (typeof value === "number") return "text-amber-700";
  if (typeof value === "boolean") return "text-blue-700";
  return "text-slate-500";
}

function childPath(parent: string, key: string): string {
  return `${parent}/${encodeURIComponent(key)}`;
}

function collectContainerPaths(value: unknown, path: string, out: Set<string>): void {
  if (Array.isArray(value)) {
    if (value.length === 0) return;
    out.add(path);
    value.forEach((item, index) => collectContainerPaths(item, childPath(path, String(index)), out));
    return;
  }
  if (value !== null && typeof value === "object") {
    const entries = Object.entries(value as Record<string, unknown>);
    if (entries.length === 0) return;
    out.add(path);
    for (const [key, child] of entries) collectContainerPaths(child, childPath(path, key), out);
  }
}

function CopyIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" className="h-3.5 w-3.5" aria-hidden="true">
      <rect x="5.5" y="5.5" width="8" height="8" rx="1.5" />
      <path d="M3 10.5V4a1 1 0 0 1 1-1h6.5" />
    </svg>
  );
}

function CheckIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" className="h-3.5 w-3.5" aria-hidden="true">
      <path d="M3 8.5l3.2 3.2L13 4.8" />
    </svg>
  );
}

function UnfoldIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" className="h-3.5 w-3.5" aria-hidden="true">
      <path d="M5 5.5L8 2.5l3 3M8 2.5v4.5M11 10.5l-3 3-3-3M8 13.5V9" />
    </svg>
  );
}

function FoldIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" className="h-3.5 w-3.5" aria-hidden="true">
      <path d="M5 3.5L8 6.5l3-3M8 6.5V2M11 12.5l-3-3-3 3M8 9.5V14" />
    </svg>
  );
}

function FullscreenIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" className="h-3.5 w-3.5" aria-hidden="true">
      <path d="M2.5 6V2.5H6M10 2.5h3.5V6M13.5 10v3.5H10M6 13.5H2.5V10" />
    </svg>
  );
}

function CloseIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" className="h-3.5 w-3.5" aria-hidden="true">
      <path d="M3.5 3.5l9 9M12.5 3.5l-9 9" />
    </svg>
  );
}

function IconButton({
  label,
  onClick,
  active = false,
  children,
}: {
  label: string;
  onClick: () => void;
  active?: boolean;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      onClick={onClick}
      className={
        "inline-flex h-6 w-6 items-center justify-center rounded hover:bg-surface hover:text-slate-800 " +
        (active ? "bg-surface text-slate-800" : "text-slate-500")
      }
    >
      {children}
    </button>
  );
}

async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // 落到下面的兼容路径。
    }
  }
  const el = document.createElement("textarea");
  el.value = text;
  el.setAttribute("readonly", "");
  el.style.position = "fixed";
  el.style.opacity = "0";
  document.body.appendChild(el);
  el.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  document.body.removeChild(el);
  return ok;
}

/** CopyIconButton 是内容框右上角的复制图标按钮。 */
export function CopyIconButton({ text }: { text: string }) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  return (
    <IconButton
      label={copied ? t("common.copied") : t("common.copy")}
      onClick={() => {
        void copyText(text).then((ok) => {
          if (!ok) return;
          setCopied(true);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(() => setCopied(false), 1500);
        });
      }}
    >
      {copied ? <CheckIcon /> : <CopyIcon />}
    </IconButton>
  );
}

function JsonNode({
  value,
  path,
  depth,
  name,
  comma,
  labels,
  collapsedPaths,
  onToggle,
}: {
  value: unknown;
  path: string;
  depth: number;
  name?: string;
  comma: boolean;
  labels: Labels;
  collapsedPaths: ReadonlySet<string>;
  onToggle: (path: string) => void;
}) {
  const open = !collapsedPaths.has(path);
  const isArray = Array.isArray(value);
  const entries: [string, unknown][] | null = isArray
    ? value.map((item, index) => [String(index), item])
    : value !== null && typeof value === "object"
      ? Object.entries(value as Record<string, unknown>)
      : null;
  const padding = { paddingLeft: depth * 16 };

  if (!entries || entries.length === 0) {
    const literal =
      entries !== null ? (isArray ? "[]" : "{}") : value === null ? "null" : JSON.stringify(value) ?? String(value);
    return (
      <div style={padding} className="whitespace-pre">
        <span className="inline-block w-4 shrink-0" />
        {name !== undefined ? (
          <>
            <span className="text-blue-700">&quot;{name}&quot;</span>
            <span className="text-slate-500">: </span>
          </>
        ) : null}
        <span className={literalClass(value)}>{literal}</span>
        {comma ? <span className="text-slate-500">,</span> : null}
      </div>
    );
  }

  const openBracket = isArray ? "[" : "{";
  const closeBracket = isArray ? "]" : "}";
  const summary = isArray ? labels.arraySummary(entries.length) : labels.objectSummary(entries.length);

  return (
    <div>
      <div style={padding} className="whitespace-pre">
        <button
          type="button"
          aria-expanded={open}
          aria-label={open ? labels.collapse : labels.expand}
          className="inline-block w-4 shrink-0 cursor-pointer select-none text-left text-slate-500 hover:text-slate-700"
          onClick={() => onToggle(path)}
        >
          {open ? "▾" : "▸"}
        </button>
        {name !== undefined ? (
          <>
            <span className="text-blue-700">&quot;{name}&quot;</span>
            <span className="text-slate-500">: </span>
          </>
        ) : null}
        <span className="text-slate-500">{openBracket}</span>
        {open ? null : (
          <>
            <span className="text-slate-500"> {summary} </span>
            <span className="text-slate-500">{closeBracket}</span>
            {comma ? <span className="text-slate-500">,</span> : null}
          </>
        )}
      </div>
      {open ? (
        <>
          {entries.map(([key, child], index) => (
            <JsonNode
              key={key}
              value={child}
              path={childPath(path, key)}
              depth={depth + 1}
              name={isArray ? undefined : key}
              comma={index < entries.length - 1}
              labels={labels}
              collapsedPaths={collapsedPaths}
              onToggle={onToggle}
            />
          ))}
          <div style={padding} className="whitespace-pre text-slate-500">
            <span className="inline-block w-4 shrink-0" />
            {closeBracket}
            {comma ? <span className="text-slate-500">,</span> : null}
          </div>
        </>
      ) : null}
    </div>
  );
}

/** JsonViewer 展示可折叠的 JSON 树，并在框内右上角提供复制、全屏、展开/收起按钮。 */
export function JsonViewer({ text, className = "h-80" }: { text: string; className?: string }) {
  const { t } = useI18n();
  const [collapsedPaths, setCollapsedPaths] = useState<Set<string>>(() => new Set());
  const [fullscreen, setFullscreen] = useState(false);
  const labels: Labels = {
    expand: t("json.expand"),
    collapse: t("json.collapse"),
    objectSummary: (count) => t("json.objectSummary", { n: count }),
    arraySummary: (count) => t("json.arraySummary", { n: count }),
  };

  useEffect(() => {
    if (!fullscreen) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") setFullscreen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [fullscreen]);

  let parsed: unknown;
  let isJSON = true;
  try {
    parsed = JSON.parse(text);
  } catch {
    isJSON = false;
  }

  if (!isJSON) {
    return (
      <div className={className + " relative overflow-hidden rounded-md border border-line bg-surface-muted"}>
        <div className="absolute right-2 top-2 z-10 flex items-center gap-0.5 rounded border border-line bg-surface/95 p-0.5 shadow-sm">
          <CopyIconButton text={text || "—"} />
        </div>
        <pre className="h-full overflow-auto whitespace-pre-wrap break-all p-3 pr-10 font-mono text-xs text-slate-800">
          {text || "—"}
        </pre>
      </div>
    );
  }

  const actions = (
    <>
      <IconButton label={t("json.expandAll")} onClick={() => setCollapsedPaths(new Set())}>
        <UnfoldIcon />
      </IconButton>
      <IconButton
        label={t("json.collapseAll")}
        onClick={() => {
          const paths = new Set<string>();
          collectContainerPaths(parsed, "$", paths);
          setCollapsedPaths(paths);
        }}
      >
        <FoldIcon />
      </IconButton>
      <IconButton label={t("json.fullscreen")} onClick={() => setFullscreen(true)}>
        <FullscreenIcon />
      </IconButton>
      <CopyIconButton text={text} />
    </>
  );

  const tree = (
    <JsonNode
      path="$"
      value={parsed}
      depth={0}
      comma={false}
      labels={labels}
      collapsedPaths={collapsedPaths}
      onToggle={(path) =>
        setCollapsedPaths((current) => {
          const next = new Set(current);
          if (next.has(path)) next.delete(path);
          else next.add(path);
          return next;
        })
      }
    />
  );

  return (
    <>
      <div className={className + " relative overflow-hidden rounded-md border border-line bg-surface-muted"}>
        <div className="absolute right-2 top-2 z-10 flex items-center gap-0.5 rounded border border-line bg-surface/95 p-0.5 shadow-sm">
          {actions}
        </div>
        <div className="h-full overflow-auto p-3 pr-28 font-mono text-xs leading-5 text-slate-800">{tree}</div>
      </div>
      {fullscreen && typeof document !== "undefined"
        ? createPortal(
            <div
              role="dialog"
              aria-modal="true"
              aria-label={t("json.fullscreen")}
              className="fixed inset-0 z-[100] flex items-center justify-center bg-slate-900/50 p-4"
              onClick={() => setFullscreen(false)}
            >
              <div
                className="flex h-full max-h-[90vh] w-full max-w-6xl flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-pop"
                onClick={(event) => event.stopPropagation()}
              >
                <div className="flex h-11 shrink-0 items-center gap-2 border-b border-line px-3">
                  <span className="text-sm font-semibold text-slate-800">JSON</span>
                  <div className="ml-auto flex items-center gap-0.5">{actions}</div>
                  <IconButton label={t("common.close")} onClick={() => setFullscreen(false)}>
                    <CloseIcon />
                  </IconButton>
                </div>
                <div className="min-h-0 flex-1 overflow-auto p-4 font-mono text-xs leading-5 text-slate-800">
                  {tree}
                </div>
              </div>
            </div>,
            document.body,
          )
        : null}
    </>
  );
}
