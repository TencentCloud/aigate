import type { AgentUARule } from "@/api/types";
import { Button, Field, Input } from "@/components/ui/primitives";
import { useI18n } from "@/i18n";

/** AgentUARulesEditor 按顺序编辑 User-Agent 规范化规则；顺序即优先级。 */
export function AgentUARulesEditor({
  value,
  onChange,
}: {
  value: AgentUARule[];
  onChange: (next: AgentUARule[]) => void;
}) {
  const { t } = useI18n();

  function setPattern(index: number, pattern: string) {
    onChange(value.map((rule, i) => (i === index ? { ...rule, pattern } : rule)));
  }

  // 名称留空即省略字段（走捕获组模式），不要写入空串。
  function setName(index: number, name: string) {
    onChange(
      value.map((rule, i) => {
        if (i !== index) return rule;
        if (!name) return { pattern: rule.pattern };
        return { pattern: rule.pattern, name };
      }),
    );
  }

  function move(index: number, offset: number) {
    const target = index + offset;
    if (target < 0 || target >= value.length) return;
    const next = [...value];
    [next[index], next[target]] = [next[target], next[index]];
    onChange(next);
  }

  return (
    <div className="space-y-2">
      {value.length === 0 ? <p className="text-xs text-slate-500">{t("settings.agentUARulesEmpty")}</p> : null}
      {value.map((rule, index) => (
        <div
          key={index}
          className="flex flex-wrap items-end gap-2 rounded-lg border border-line p-3"
          data-testid="agent-ua-rule-row"
        >
          <span className="pb-2 text-xs font-medium text-slate-500" data-testid="agent-ua-index">
            {index + 1}
          </span>
          <div className="min-w-[16rem] flex-1">
            <Field label={t("settings.agentUAPattern")}>
              <Input
                value={rule.pattern}
                onChange={(e) => setPattern(index, e.target.value)}
                className="font-mono"
                data-testid="agent-ua-pattern"
              />
            </Field>
          </div>
          <div className="min-w-[10rem] flex-1">
            <Field label={t("settings.agentUAName")}>
              <Input
                value={rule.name ?? ""}
                placeholder={t("settings.agentUANamePlaceholder")}
                onChange={(e) => setName(index, e.target.value)}
                data-testid="agent-ua-name"
              />
            </Field>
          </div>
          <div className="flex items-center gap-1">
            <Button
              variant="secondary"
              size="sm"
              onClick={() => move(index, -1)}
              disabled={index === 0}
              aria-label={t("settings.agentUAMoveUp")}
              data-testid="agent-ua-up"
            >
              ↑
            </Button>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => move(index, 1)}
              disabled={index === value.length - 1}
              aria-label={t("settings.agentUAMoveDown")}
              data-testid="agent-ua-down"
            >
              ↓
            </Button>
            <Button
              variant="danger-ghost"
              onClick={() => onChange(value.filter((_, i) => i !== index))}
              aria-label={t("settings.agentUARemove")}
              data-testid="agent-ua-remove"
            >
              {t("settings.agentUARemove")}
            </Button>
          </div>
        </div>
      ))}
      <Button variant="secondary" onClick={() => onChange([...value, { pattern: "" }])} data-testid="agent-ua-add">
        {t("settings.agentUAAddRule")}
      </Button>
    </div>
  );
}
