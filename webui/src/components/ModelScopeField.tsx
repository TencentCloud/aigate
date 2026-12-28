import type { ID, ServiceModel } from "@/api/types";
import { useI18n } from "@/i18n";

/** ModelScopeField 多选允许使用的下游模型；空集合表示不额外限制。 */
export function ModelScopeField({
  value,
  onChange,
  models,
  label,
  hint,
  testIdPrefix = "model-scope",
}: {
  value: ID[];
  onChange: (next: ID[]) => void;
  models: ServiceModel[];
  label?: string;
  hint?: string;
  testIdPrefix?: string;
}) {
  const { t } = useI18n();
  const toggle = (id: ID) =>
    onChange(value.includes(id) ? value.filter((item) => item !== id) : [...value, id]);
  return (
    <div className="space-y-1">
      <div className="text-sm font-medium text-slate-700">{label ?? t("modelScope.label")}</div>
      <p className="text-xs text-slate-500">{hint ?? t("modelScope.hint")}</p>
      {models.length === 0 ? (
        <p className="text-xs text-slate-500">{t("common.empty")}</p>
      ) : (
        <div className="max-h-40 space-y-1 overflow-y-auto rounded-md border border-line p-2">
          {models.map((model) => (
            <label key={model.id} className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                aria-label={model.name}
                data-testid={testIdPrefix + "-" + model.id}
                checked={value.includes(model.id)}
                onChange={() => toggle(model.id)}
              />
              <span>{model.display_name || model.name}</span>
              {model.enabled === false ? <span className="text-xs text-slate-500">{t("common.disabled")}</span> : null}
            </label>
          ))}
        </div>
      )}
    </div>
  );
}
