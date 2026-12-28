import { useState } from "react";

import type { Guardrail } from "@/api/guardrails";
import { PageHeader } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";
import type { MessageKey } from "@/i18n/en";

import { GuardrailForm } from "./GuardrailForm";
import { GuardrailList } from "./GuardrailList";
import { RunList } from "./RunList";
import { TemplatePanel } from "./TemplatePanel";
import { TestPanel } from "./TestPanel";

type Tab = "config" | "templates" | "runs" | "test";

const TABS: { key: Tab; label: MessageKey }[] = [
  { key: "config", label: "guardrail.tab.config" },
  { key: "templates", label: "guardrail.tab.templates" },
  { key: "runs", label: "guardrail.tab.runs" },
  { key: "test", label: "guardrail.tab.test" },
];

export function GuardrailsPage() {
  const { t } = useI18n();
  const [tab, setTab] = useState<Tab>("config");
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<Guardrail | null>(null);

  function closeForm() {
    setCreating(false);
    setEditing(null);
  }

  return (
    <section>
      <PageHeader title={t("guardrail.title")} />
      <div className="mb-4 flex w-fit gap-1 rounded-xl border border-line bg-surface p-1 shadow-sm">
        {TABS.map((item) => (
          <button
            key={item.key}
            type="button"
            className={
              "rounded-lg px-3 py-1.5 text-sm transition-colors " +
              (tab === item.key
                ? "bg-blue-600 font-medium text-[rgb(var(--c-on-accent))] shadow-sm"
                : "text-slate-600 hover:bg-surface-hover hover:text-slate-900")
            }
            onClick={() => setTab(item.key)}
          >
            {t(item.label)}
          </button>
        ))}
      </div>

      {tab === "config" ? (
        <GuardrailList onCreate={() => setCreating(true)} onEdit={setEditing} />
      ) : tab === "templates" ? (
        <TemplatePanel />
      ) : tab === "runs" ? (
        <RunList />
      ) : (
        <TestPanel />
      )}

      {creating || editing ? <GuardrailForm guardrail={editing} onClose={closeForm} /> : null}
    </section>
  );
}
